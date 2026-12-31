package app

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"path/filepath"
	"sync"
	"time"

	"github.com/ppxb/miyabi"
	"github.com/ppxb/miyabi/internal/actors"
	"github.com/ppxb/miyabi/internal/api"
	"github.com/ppxb/miyabi/internal/catalogue"
	"github.com/ppxb/miyabi/internal/config"
	"github.com/ppxb/miyabi/internal/database"
	"github.com/ppxb/miyabi/internal/domain"
	"github.com/ppxb/miyabi/internal/drive"
	"github.com/ppxb/miyabi/internal/emby"
	"github.com/ppxb/miyabi/internal/embycompat"
	"github.com/ppxb/miyabi/internal/ent"
	"github.com/ppxb/miyabi/internal/export"
	"github.com/ppxb/miyabi/internal/freejavbt"
	"github.com/ppxb/miyabi/internal/gfriends"
	mediaimage "github.com/ppxb/miyabi/internal/image"
	"github.com/ppxb/miyabi/internal/javbus"
	"github.com/ppxb/miyabi/internal/library"
	"github.com/ppxb/miyabi/internal/library/scan"
	"github.com/ppxb/miyabi/internal/library/scrape"
	"github.com/ppxb/miyabi/internal/maintenance"
	"github.com/ppxb/miyabi/internal/metadata"
	"github.com/ppxb/miyabi/internal/metadata/providers"
	"github.com/ppxb/miyabi/internal/monitor"
	"github.com/ppxb/miyabi/internal/network"
	"github.com/ppxb/miyabi/internal/netx"
	"github.com/ppxb/miyabi/internal/offline"
	"github.com/ppxb/miyabi/internal/playback"
	"github.com/ppxb/miyabi/internal/projectjav"
	"github.com/ppxb/miyabi/internal/settings"
	"github.com/ppxb/miyabi/internal/source"
	"github.com/ppxb/miyabi/internal/strm"
	"github.com/ppxb/miyabi/internal/subtitle"
	"github.com/ppxb/miyabi/internal/sukebei"
	"github.com/ppxb/miyabi/internal/tasks"
)

const (
	offlineSyncInterval  = 30 * time.Second
	autoDownloadInterval = time.Minute
	monitorCheckInterval = 5 * time.Minute
	// Actor backfill imports one page per tick, far below the daily check.
	actorBackfillInterval = time.Minute
	actorEnrichInterval   = 2 * time.Minute
	// Finished tasks older than the retention window are pruned daily.
	taskRetention     = 30 * 24 * time.Hour
	taskPruneInterval = 24 * time.Hour
	// Expired metadata cache rows are pruned daily.
	metadataCachePruneInterval = 24 * time.Hour
	// Bound a remote offline submission after detaching from its caller.
	offlineSubmitTimeout = 2 * time.Minute
)

// App is the composition root assembling services, background workers, and the HTTP server.
type App struct {
	cfg         *config.Config
	logger      *slog.Logger
	store       *database.Store
	server      *http.Server
	pools       []*tasks.Pool
	offline     *offline.Service
	monitors    *monitor.Service
	driveSvc    *drive.Drive
	play        *playback.Service
	catalogue   *catalogue.Service
	metadata    *metadata.Service
	servers     *emby.Targets
	library     *library.Service
	export      *export.Manager
	actorsSvc   *actors.Service
	maintenance *maintenance.Service
}

// New initializes all services, database connections, and registers task handlers.
// cfg must be initialized by config.Load or supplied with explicit configuration.
// ctx covers startup work such as database migrations, so cancelling it aborts
// a slow startup instead of blocking process exit.
func newTaskService(database *ent.Client, registry *tasks.Registry) *tasks.Service {
	service := tasks.NewService(database, registry)
	service.SetErrorFormatter(domain.PublicMessage)
	return service
}

func New(ctx context.Context, cfg *config.Config, logger *slog.Logger) (_ *App, err error) {
	var cleanup []func()
	defer func() {
		if err != nil {
			for i := len(cleanup) - 1; i >= 0; i-- {
				cleanup[i]()
			}
		}
	}()

	store, err := database.Open(ctx, cfg.DataDir)
	if err != nil {
		return nil, fmt.Errorf("open database: %w", err)
	}
	cleanup = append(cleanup, func() { _ = store.Close() })

	networkSvc, err := network.New(ctx, store.Client)
	if err != nil {
		return nil, fmt.Errorf("initialize network service: %w", err)
	}

	taskRegistry := tasks.NewRegistry()
	taskSvc := newTaskService(store.Client, taskRegistry)
	driveSvc, err := drive.New(ctx, store.Client, networkSvc.ProxyManager())
	if err != nil {
		return nil, fmt.Errorf("initialize drive service: %w", err)
	}
	cleanup = append(cleanup, driveSvc.Close)
	sourceSvc := source.New(store.Client, driveSvc, logger)

	images, err := mediaimage.NewCache(cfg.DataDir)
	if err != nil {
		return nil, fmt.Errorf("initialize images cache: %w", err)
	}
	imageSigner, err := api.LoadImageSigner(cfg.DataDir)
	if err != nil {
		return nil, fmt.Errorf("initialize image signer: %w", err)
	}

	exportMgr := export.NewManager(export.Config{
		EmbyDir: cfg.EmbyDir, PublicURL: cfg.PublicURL, STRMToken: cfg.STRMToken,
	})
	driveSvc.SetExportDir(func() string { return exportMgr.Config().EmbyDir })
	playSvc := playback.New(store.Client, driveSvc, 8*time.Hour, sourceSvc.LocalRoots)
	libSvc := library.New(store.Client, driveSvc, taskSvc, images, library.Options{
		ExportManager: exportMgr,
		Sources:       sourceSvc.LibrarySources,
		LocalSources:  sourceSvc.LocalTargets,
		// Cloud-provider risk control is account-wide; pause the scan between
		// directory pages without slowing normal browsing or playback.
		Pacing: scan.NewCooldownPacing(100, time.Minute, 3*time.Minute),
	})
	// Saving sources queues an incremental scan from the source service, which
	// is constructed first because the library reads its source list.
	sourceSvc.SetSyncScheduler(libSvc)
	// Watch history follows the same visible library sources as the browse lists.
	playSvc.SetFileScope(libSvc.FileScope)
	var pendingMagnets []func()
	defer func() {
		if err != nil {
			for i := len(pendingMagnets) - 1; i >= 0; i-- {
				pendingMagnets[i]()
			}
		}
	}()
	javbusClient, err := javbus.New(javbus.Options{Proxy: networkSvc.ProxyManager()})
	if err != nil {
		return nil, fmt.Errorf("initialize JavBus source: %w", err)
	}
	pendingMagnets = append(pendingMagnets, javbusClient.Close)
	sukebeiClient, err := sukebei.New(sukebei.Options{Proxy: networkSvc.ProxyManager()})
	if err != nil {
		return nil, fmt.Errorf("initialize Sukebei magnet source: %w", err)
	}
	pendingMagnets = append(pendingMagnets, sukebeiClient.Close)
	freejavbtClient, err := freejavbt.New(freejavbt.Options{Proxy: networkSvc.ProxyManager()})
	if err != nil {
		return nil, fmt.Errorf("initialize freejavbt source: %w", err)
	}
	pendingMagnets = append(pendingMagnets, freejavbtClient.Close)
	projectjavClient, err := projectjav.New(projectjav.Options{Proxy: networkSvc.ProxyManager()})
	if err != nil {
		return nil, fmt.Errorf("initialize ProjectJav magnet source: %w", err)
	}
	pendingMagnets = append(pendingMagnets, projectjavClient.Close)
	// catalogue owns the magnet clients and metadata owns its providers: each
	// service's Close releases what it was given, so they are not registered
	// separately here. freejavbt is shared by both; its Close is idempotent.
	catalogueSvc, err := catalogue.New(ctx, store.Client, networkSvc.ProxyManager(), libSvc, javbusClient, sukebeiClient, freejavbtClient, projectjavClient)
	if err != nil {
		return nil, fmt.Errorf("initialize catalogue service: %w", err)
	}
	pendingMagnets = nil // ownership transferred to catalogueSvc
	cleanup = append(cleanup, catalogueSvc.Close)
	proxy := networkSvc.ProxyManager()
	// FANZA also lists followed actresses' works; metadata closes it.
	fanza := providers.NewFANZA(proxy)
	metadataSvc, err := metadata.New(ctx, store.Client,
		fanza,
		providers.NewAvwho(proxy),
		providers.NewFC2(proxy),
		providers.NewFC2DB(proxy),
		providers.NewHEYZO(proxy),
		providers.NewPacopacomama(proxy),
		providers.NewJavDB(catalogueSvc),
		providers.NewJavBus(javbusClient, proxy),
		providers.NewJavBooks(proxy),
		providers.NewR18(proxy),
		providers.NewOnePondo(proxy),
		providers.NewCodeAV(proxy),
		providers.NewJav321(proxy),
		providers.NewAvmoo(proxy),
		providers.NewTokyoHot(proxy),
		providers.NewHeydouga(proxy),
		providers.NewCaribbeancom(proxy),
		providers.NewCaribbeancomPremium(proxy),
		providers.NewC0930(proxy),
		providers.NewH0930(proxy),
		providers.NewH4610(proxy),
		providers.NewTenMusume(proxy),
		providers.NewMuraMura(proxy),
		providers.NewDahlia(proxy),
		providers.NewDuga(proxy),
		freejavbtClient,
	)
	if err != nil {
		return nil, err
	}
	cleanup = append(cleanup, metadataSvc.Close)
	// Discover details compose multi-source metadata with catalogue data and
	// local recommendations; metadata is built after the catalogue because its
	// JavDB provider consumes catalogue magnets.
	catalogueSvc.SetMetadataResolver(metadataSvc)

	offlineSvc := offline.New(store.Client, catalogueSvc, driveSvc, taskSvc, libSvc, metadataSvc, offlineSubmitTimeout)
	gfriendsClient := gfriends.New(cfg.DataDir, &http.Client{
		Timeout:   30 * time.Second,
		Transport: netx.NewTransport(networkSvc.ProxyManager()),
	})
	actorsSvc := actors.New(
		store.Client,
		gfriendsClient,
		cfg.DataDir,
		netx.NewStd(networkSvc.ProxyManager(), 30*time.Second, netx.Config{Source: "actors", MaxBody: 10 << 20}),
		actors.NewAVActress(networkSvc.ProxyManager()),
		actors.NewMinNano(networkSvc.ProxyManager()),
	)
	// Actors without a movie in the visible library sources stay out of the catalog.
	actorsSvc.SetFileScope(libSvc.FileScope)
	embyCompatSvc, err := embycompat.New(ctx, store.Client, libSvc, playSvc, images, actorsSvc, cfg.AccessPassword)
	if err != nil {
		return nil, fmt.Errorf("initialize emby compatibility service: %w", err)
	}
	monitorSvc := monitor.New(store.Client, catalogueSvc, fanza, followedActor(actorsSvc), followedFilmography(actorsSvc), taskSvc)
	monitorSvc.SetActorIDResolver(catalogueSvc)
	if err := monitorSvc.MigrateWorkKeys(ctx); err != nil {
		return nil, fmt.Errorf("migrate subscription work keys: %w", err)
	}
	embyDeps := emby.Dependencies{
		GFriends:          gfriendsClient,
		Media:             metadataSvc,
		Avatars:           actorsSvc,
		ExportManager:     exportMgr,
		ScheduleLocalScan: libSvc.ScheduleLocalScan,
		DefaultPublicURL:  cfg.PublicURL,
	}
	embySvc, err := emby.NewService(ctx, store.Client, emby.Config{
		LocalDir: cfg.EmbyDir,
	}, embyDeps)
	if err != nil {
		return nil, fmt.Errorf("initialize emby service: %w", err)
	}
	cleanup = append(cleanup, embySvc.Close)
	jellyfinSvc, err := emby.NewServerService(ctx, emby.TypeJellyfin, store.Client, emby.Config{
		LocalDir: exportMgr.Config().EmbyDir,
	}, embyDeps)
	if err != nil {
		return nil, fmt.Errorf("initialize jellyfin service: %w", err)
	}
	cleanup = append(cleanup, jellyfinSvc.Close)
	servers := emby.NewTargets(embySvc, jellyfinSvc)
	// This is the only cycle: library -> media servers -> catalogue -> library.
	// Bind it before starting task pools or accepting requests.
	libSvc.SetMediaNotifier(servers)
	subtitleSvc := subtitle.NewService(store.Client, subtitle.NewFinder(networkSvc.ProxyManager()),
		filepath.Join(cfg.DataDir, "subtitles"), func() string { return exportMgr.Config().EmbyDir }, servers)
	scrapeSvc := scrape.New(store.Client, driveSvc, metadataSvc, images, taskSvc, scrape.Dependencies{
		ExportManager: exportMgr, MediaNotifier: servers, Subtitles: subtitleSvc, Merger: actorsSvc,
	})
	maintenanceSvc, err := maintenance.New(cfg.DataDir, store.Client, images, scrapeSvc)
	if err != nil {
		return nil, fmt.Errorf("initialize maintenance service: %w", err)
	}

	taskRegistry.Register(tasks.NewHandler(tasks.KindScan, libSvc.Scan, libSvc.Finished).WithRetry(domain.RetryDelay))
	taskRegistry.Register(tasks.NewHandler(tasks.KindScrape, scrapeSvc.Scrape, scrapeSvc.Finished).WithRetry(domain.RetryDelay))

	pools := newTaskPools(taskSvc, logger)

	router := api.NewRouter(api.Dependencies{
		Logger:         logger,
		Access:         api.NewAccessGateService(cfg.AccessPassword, ""),
		Catalogue:      catalogueSvc,
		Metadata:       metadataSvc,
		Drive:          driveSvc,
		Offline:        offlineSvc,
		Monitor:        monitorSvc,
		Settings:       settings.NewStore(store.Client),
		Library:        libSvc,
		Play:           playSvc,
		STRM:           strm.New(store.Client, driveSvc),
		Tasks:          &taskViews{Service: taskSvc, database: store.Client, library: libSvc},
		Artwork:        scrapeSvc,
		Images:         images,
		ImageSigner:    imageSigner,
		Maintenance:    maintenanceSvc,
		Logs:           maintenanceSvc,
		Network:        networkSvc,
		MediaServers:   servers,
		Server:         servers,
		JavDB:          catalogueSvc,
		Sources:        sourceSvc,
		Actors:         actorsSvc,
		Subtitles:      subtitleSvc,
		EmbyCompat:     embyCompatSvc,
		Frontend:       miyabi.Frontend(),
		STRMToken:      cfg.STRMToken,
		TrustedProxies: cfg.TrustedProxies,
	})

	server := &http.Server{
		Addr:              cfg.Listen,
		Handler:           router,
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       60 * time.Second,
	}

	return &App{
		cfg:         cfg,
		logger:      logger,
		store:       store,
		server:      server,
		pools:       pools,
		offline:     offlineSvc,
		monitors:    monitorSvc,
		driveSvc:    driveSvc,
		play:        playSvc,
		catalogue:   catalogueSvc,
		metadata:    metadataSvc,
		servers:     servers,
		library:     libSvc,
		export:      exportMgr,
		actorsSvc:   actorsSvc,
		maintenance: maintenanceSvc,
	}, nil
}

// start runs the startup side effects that New deliberately leaves out: the
// account token refresh loop, the startup scans and the STRM rewrite. Sources
// get a catalog sync: the root listing discovers new folders, while already
// indexed movies are not re-listed or re-scraped on every start.
func (a *App) start(ctx context.Context) {
	a.driveSvc.StartAccountRefresh(ctx)
	if err := a.library.ScheduleLocalScan(ctx); err != nil {
		a.logger.ErrorContext(ctx, "failed to queue startup Emby directory scan", "error", err)
	}
	if _, err := a.library.StartIncrementalSync(ctx); err != nil {
		a.logger.ErrorContext(ctx, "failed to queue startup source sync", "error", err)
	}
	if exportCfg := a.export.Config(); exportCfg.PublicURL != "" && exportCfg.EmbyDir != "" {
		a.servers.StartStartupSTRMRewrite()
	}
}

// runActorIdentityMaintenance performs the one-time actor alias backfill and
// full identity reconciliation after the HTTP server starts. Both passes can
// scan the whole actor catalog, so keeping them off the startup path avoids
// delaying the listener and first paint.
func (a *App) runActorIdentityMaintenance(ctx context.Context) {
	started := time.Now()
	a.logger.Info("actor identity maintenance started")
	reset, err := a.actorsSvc.BackfillActorAliases(ctx)
	if err != nil {
		a.logger.WarnContext(ctx, "actor alias backfill failed", "error", err)
	} else if reset > 0 {
		a.logger.InfoContext(ctx, "queued actor alias backfill", "profiles", reset)
	}
	if ctx.Err() != nil {
		a.logger.InfoContext(ctx, "actor identity maintenance stopped", "duration", time.Since(started))
		return
	}
	merged, err := a.actorsSvc.ReconcileIdentities(ctx)
	if err != nil {
		a.logger.WarnContext(ctx, "reconcile actor identities failed", "error", err)
	} else if merged > 0 {
		a.logger.InfoContext(ctx, "merged duplicate actor profiles", "count", merged)
	}
	a.logger.InfoContext(ctx, "actor identity maintenance finished",
		"duration", time.Since(started), "aliases_reset", reset, "profiles_merged", merged)
}

// Run binds the listening socket first, then runs the startup side effects,
// starts the task pools, the periodic workers and the HTTP server, and blocks
// until ctx is cancelled or one of them fails. Binding before the side effects
// means a port conflict exits immediately instead of after scans and syncs
// have already been queued. Every exit path shuts the server down gracefully
// and waits for the workers before returning.
func (a *App) Run(ctx context.Context) error {
	listener, err := net.Listen("tcp", a.cfg.Listen)
	if err != nil {
		return fmt.Errorf("listen on %s: %w", a.cfg.Listen, err)
	}
	// Serve stops closing the listener once shutdown begins, so close it on
	// every path, including a shutdown that races ahead of Serve.
	defer listener.Close()

	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	a.server.BaseContext = func(net.Listener) context.Context { return ctx }
	a.start(ctx)

	var workers sync.WaitGroup
	poolError := make(chan error, len(a.pools))
	for _, pool := range a.pools {
		workers.Go(func() {
			poolError <- pool.Run(ctx)
		})
	}
	workers.Go(func() {
		tasks.RunPeriodic(ctx, a.logger, "sync 115 offline tasks", offlineSyncInterval, a.offline.Pending(), a.offline.Sync)
	})
	workers.Go(func() {
		tasks.RunPeriodic(ctx, a.logger, "monitor", monitorCheckInterval, nil, a.monitors.Check)
	})
	workers.Go(func() {
		tasks.RunPeriodic(ctx, a.logger, "auto download", autoDownloadInterval, nil, a.offline.AutoDownload)
	})
	workers.Go(func() {
		tasks.RunPeriodic(ctx, a.logger, "actor backfill", actorBackfillInterval, nil, a.monitors.Backfill)
	})
	workers.Go(func() {
		tasks.RunPeriodic(ctx, a.logger, "actor enrich", actorEnrichInterval, nil, a.actorsSvc.EnrichPending)
	})
	workers.Go(func() {
		tasks.RunPeriodic(ctx, a.logger, "prune finished tasks", taskPruneInterval, nil, func(ctx context.Context) error {
			removed, err := a.maintenance.PruneTasks(ctx, time.Now().Add(-taskRetention))
			if err != nil {
				return err
			}
			if removed > 0 {
				a.logger.InfoContext(ctx, "pruned finished tasks", "count", removed)
			}
			return nil
		})
	})
	workers.Go(func() {
		tasks.RunPeriodic(ctx, a.logger, "prune expired metadata cache", metadataCachePruneInterval, nil, func(ctx context.Context) error {
			removed, err := a.maintenance.PruneExpiredMetadataCache(ctx, time.Now())
			if err != nil {
				return err
			}
			if removed > 0 {
				a.logger.InfoContext(ctx, "pruned expired metadata cache", "count", removed)
			}
			return nil
		})
	})
	workers.Go(func() {
		tasks.RunPeriodic(ctx, a.logger, "sweep thumbnail cache", mediaimage.ThumbnailSweepInterval, nil, a.maintenance.SweepThumbnails)
	})

	serverError := make(chan error, 1)
	go func() {
		a.logger.Info("HTTP server started", "address", a.cfg.Listen)
		serverError <- a.server.Serve(listener)
	}()

	workers.Go(func() {
		a.runActorIdentityMaintenance(ctx)
	})

	var runError error
	select {
	case err := <-serverError:
		if !errors.Is(err, http.ErrServerClosed) {
			runError = fmt.Errorf("serve HTTP: %w", err)
		}
	case err := <-poolError:
		if err != nil {
			runError = fmt.Errorf("run task pool: %w", err)
		}
	case <-ctx.Done():
	}

	cancel()
	shutdownContext, stop := context.WithTimeout(context.Background(), 10*time.Second)
	defer stop()
	if err := a.server.Shutdown(shutdownContext); err != nil {
		runError = errors.Join(runError, fmt.Errorf("shutdown HTTP server: %w", err))
	}
	workers.Wait()
	a.logger.Info("HTTP server stopped")
	return runError
}

// Close releases resources held by the application.
func (a *App) Close() error {
	a.offline.Close()
	a.servers.Close()
	a.metadata.Close()
	a.catalogue.Close()
	a.play.Close()
	a.driveSvc.Close()
	return a.store.Close()
}
