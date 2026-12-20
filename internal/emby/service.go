package emby

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/ppxb/miyabi/internal/database"
	"github.com/ppxb/miyabi/internal/domain"
	"github.com/ppxb/miyabi/internal/ent"
	"github.com/ppxb/miyabi/internal/export"
	"github.com/ppxb/miyabi/internal/gfriends"
	"github.com/ppxb/miyabi/internal/settings"
)

// Service manages communication, configuration persistence, and batch notification to one media server.
type Service struct {
	kind              string
	db                *ent.Client
	mu                sync.RWMutex
	cfg               Config
	defaultPublicURL  string
	publicURL         string
	client            *embyClient
	actors            *actorSync
	wakeNotifications chan struct{}
	wakeWarm          chan struct{}
	warmRun           *warmRun // guarded by mu
	ctx               context.Context
	cancel            context.CancelFunc
	wg                sync.WaitGroup
	exportMgr         *export.Manager
	updateMu          sync.Mutex
	rewriteCancel     context.CancelFunc // guarded by updateMu
	scheduleLocalScan func(context.Context) error
	rewriteNotifier   func(context.Context, string) error // guarded by mu
}

type Dependencies struct {
	GFriends          *gfriends.Client
	Media             MediaFetcher
	Avatars           AvatarResolver
	ExportManager     *export.Manager
	ScheduleLocalScan func(context.Context) error
	// DefaultPublicURL is the LAN fallback used when no external address is saved.
	DefaultPublicURL string
}

// NewService restores Emby configuration and installs dependencies before starting workers.
func NewService(ctx context.Context, db *ent.Client, initial Config, deps Dependencies) (*Service, error) {
	return NewServerService(ctx, TypeEmby, db, initial, deps)
}

// NewServerService restores configuration for one media server type.
func NewServerService(ctx context.Context, kind string, db *ent.Client, initial Config, deps Dependencies) (*Service, error) {
	kind = normalizeKind(kind)
	loaded, found, err := database.LoadSetting[Config](ctx, db, SettingKeyFor(kind))
	if err != nil {
		return nil, fmt.Errorf("load %s setting: %w", serverLabel(kind), err)
	}

	cfg := initial
	if found {
		cfg = loaded
		if cfg.LocalDir == "" || kind == TypeJellyfin {
			cfg.LocalDir = initial.LocalDir
		}
	}
	defaultPublicURL := strings.TrimRight(strings.TrimSpace(deps.DefaultPublicURL), "/")
	if defaultPublicURL == "" && deps.ExportManager != nil {
		defaultPublicURL = strings.TrimRight(strings.TrimSpace(deps.ExportManager.Config().PublicURL), "/")
	}
	publicURL, err := loadPublicURL(ctx, db, defaultPublicURL, kind)
	if err != nil {
		return nil, err
	}

	subCtx, cancel := context.WithCancel(context.Background())
	s := &Service{
		kind:              kind,
		db:                db,
		cfg:               cfg,
		defaultPublicURL:  defaultPublicURL,
		publicURL:         publicURL,
		client:            newClientFor(kind),
		wakeNotifications: make(chan struct{}, 1),
		wakeWarm:          make(chan struct{}, 1),
		ctx:               subCtx,
		cancel:            cancel,
		exportMgr:         deps.ExportManager,
		scheduleLocalScan: deps.ScheduleLocalScan,
	}
	s.actors = newActorSync(db, s.client, s.currentConfig, deps.GFriends, deps.Media, deps.Avatars)
	if s.exportMgr != nil {
		cfgExport := s.exportMgr.Config()
		cfgExport.EmbyDir = cfg.LocalDir
		if publicURL != "" {
			cfgExport.PublicURL = publicURL
		}
		s.exportMgr.Set(cfgExport)
	}

	s.wg.Add(1)
	go s.worker(subCtx)
	s.wg.Add(1)
	go s.warmWorker(subCtx)

	if s.cfg.Enabled && s.cfg.IsSyncActors() {
		s.actors.schedule(10 * time.Second)
	}

	return s, nil
}

func (s *Service) serverKind() string { return normalizeKind(s.kind) }

func (s *Service) serverLabel() string { return serverLabel(s.serverKind()) }

func (s *Service) setLocalDir(dir string) {
	s.mu.Lock()
	s.cfg.LocalDir = dir
	s.mu.Unlock()
}

func (s *Service) setPublicURL(url string) {
	s.mu.Lock()
	s.publicURL = url
	s.mu.Unlock()
}

// setRewriteNotifier routes rewrite notifications through the owning Targets.
func (s *Service) setRewriteNotifier(notify func(context.Context, string) error) {
	s.mu.Lock()
	s.rewriteNotifier = notify
	s.mu.Unlock()
}

func (s *Service) notifyRewrite(ctx context.Context, path string) error {
	s.mu.RLock()
	notify := s.rewriteNotifier
	s.mu.RUnlock()
	if notify == nil {
		return s.NotifyUpdated(ctx, path)
	}
	return notify(ctx, path)
}

// Close makes a final delivery attempt; outstanding updates remain in the database.
func (s *Service) Close() {
	s.cancel()
	// Let any update already starting a rewrite register it before Wait.
	s.updateMu.Lock()
	s.updateMu.Unlock()
	s.actors.close()
	s.wg.Wait()
}

// Config returns the current active configuration.
func (s *Service) Config(context.Context) (Config, error) { return s.currentConfig(), nil }

func (s *Service) currentConfig() Config {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.cfg
}

// PublicURL returns the externally reachable address used by exported STRM
// files and external player links.
func (s *Service) PublicURL() string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.publicURL
}

// UpdatePublicURL saves the standalone external address setting, updates the
// shared export configuration and rewrites existing STRM files.
func (s *Service) UpdatePublicURL(ctx context.Context, raw string) (string, error) {
	s.updateMu.Lock()
	defer s.updateMu.Unlock()
	serverCfg, err := settings.SaveServer(ctx, s.db, settings.Server{PublicURL: raw})
	if err != nil {
		return "", err
	}
	effective := serverCfg.PublicURL
	if effective == "" {
		effective = s.defaultPublicURL
	}
	s.mu.Lock()
	s.publicURL = effective
	s.mu.Unlock()
	if s.exportMgr == nil || effective == "" {
		return effective, nil
	}
	next := s.exportMgr.Config()
	if next.PublicURL == effective {
		return effective, nil
	}
	next.PublicURL = effective
	s.startSTRMRewrite(s.exportMgr, next)
	return effective, nil
}

// UpdateConfig validates and persists the new configuration to the database.
func (s *Service) UpdateConfig(ctx context.Context, cfg Config) error {
	return s.updateConfig(ctx, cfg, nil)
}

// updateConfig applies the configuration and invokes afterApply as soon as it
// is live, before any rewrite or scan notification can observe it.
func (s *Service) updateConfig(ctx context.Context, cfg Config, afterApply func(Config)) error {
	s.updateMu.Lock()
	defer s.updateMu.Unlock()
	s.mu.Lock()
	// Jellyfin shares Emby's export directory; local_dir is not its own setting.
	if cfg.LocalDir == "" || s.serverKind() == TypeJellyfin {
		cfg.LocalDir = s.cfg.LocalDir
	}
	oldServerURL := s.cfg.ServerURL
	token := s.exportMgr.Config().STRMToken
	s.mu.Unlock()

	if err := cfg.normalize(s.serverKind()); err != nil {
		return err
	}

	if err := database.SaveSetting(ctx, s.db, SettingKeyFor(s.serverKind()), cfg); err != nil {
		return fmt.Errorf("save %s setting: %w", s.serverLabel(), err)
	}

	s.mu.Lock()
	s.cfg = cfg
	exportMgr := s.exportMgr
	s.mu.Unlock()
	s.cancelWarm()
	if afterApply != nil {
		afterApply(cfg)
	}
	s.actors.reconfigure(oldServerURL != cfg.ServerURL)

	if exportMgr != nil && cfg.LocalDir != "" {
		next := exportMgr.Config()
		next.EmbyDir = cfg.LocalDir
		next.STRMToken = token
		if next != exportMgr.Config() {
			s.startSTRMRewrite(exportMgr, next)
		}
	}

	if cfg.Enabled && cfg.IsSyncActors() {
		s.actors.schedule(2 * time.Second)
	}
	if cfg.ready() && cfg.WarmMedia {
		s.requestWarm()
	}

	if s.scheduleLocalScan != nil {
		if err := s.scheduleLocalScan(ctx); err != nil {
			return domain.E(domain.KindBusy, fmt.Sprintf("%s 设置已保存，但本地扫描入队失败，请重新保存重试", s.serverLabel()), err)
		}
	}
	return s.RetryPending(ctx)
}

type legacyPublicURLConfig struct {
	PublicURL string `json:"public_url"`
}

// loadPublicURL reads the standalone external address setting, migrating the
// value stored inside older Emby configs when the new setting is absent.
func loadPublicURL(ctx context.Context, db *ent.Client, defaultURL, kind string) (string, error) {
	serverCfg, found, err := settings.LoadServer(ctx, db)
	if err != nil {
		return "", fmt.Errorf("load server setting: %w", err)
	}
	if !found && normalizeKind(kind) == TypeEmby {
		legacy, legacyFound, err := database.LoadSetting[legacyPublicURLConfig](ctx, db, SettingKey)
		if err != nil {
			return "", fmt.Errorf("load legacy public URL: %w", err)
		}
		if legacyFound && strings.TrimSpace(legacy.PublicURL) != "" {
			migrated, saveErr := settings.SaveServer(ctx, db, settings.Server{PublicURL: legacy.PublicURL})
			if saveErr != nil {
				slog.Warn("skip invalid legacy public URL", "error", saveErr)
			} else {
				serverCfg = migrated
				found = true
			}
		}
	}
	if found && serverCfg.PublicURL != "" {
		return serverCfg.PublicURL, nil
	}
	return defaultURL, nil
}

// StartStartupSTRMRewrite uses the shared manager's current configuration.
func (s *Service) StartStartupSTRMRewrite() {
	s.updateMu.Lock()
	defer s.updateMu.Unlock()
	if s.exportMgr != nil && s.rewriteCancel == nil {
		s.startSTRMRewrite(s.exportMgr, s.exportMgr.Config())
	}
}

// Callers hold updateMu. Cancel before Set waits for the previous directory
// walk to release the export lock at its next cancellation point.
func (s *Service) startSTRMRewrite(mgr *export.Manager, cfg export.Config) {
	if s.ctx.Err() != nil {
		return
	}
	if s.rewriteCancel != nil {
		s.rewriteCancel()
	}
	if mgr.Config() != cfg {
		mgr.Set(cfg)
	}
	ctx, cancel := context.WithCancel(s.ctx)
	s.rewriteCancel = cancel
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		defer cancel()
		count, err := mgr.RewriteSTRM(ctx)
		if ctx.Err() != nil {
			return
		}
		if err != nil {
			slog.Error("failed to rewrite STRM files", "error", err)
		} else if count > 0 {
			slog.Info("rewrote STRM files", "count", count)
			if err := s.notifyRewrite(ctx, cfg.EmbyDir); err != nil && !errors.Is(err, context.Canceled) {
				slog.Error("persist media server notification", "error", err)
			}
		}
	}()
}

// Test validates connection parameters by querying /System/Info.
func (s *Service) Test(ctx context.Context, cfg Config) (ServerInfo, error) {
	if err := cfg.normalizeConnection(s.serverKind(), true); err != nil {
		return ServerInfo{}, err
	}
	return s.client.ping(ctx, cfg)
}

func (s *Service) sendBatch(ctx context.Context, cfg Config, localPaths []string) error {
	if !cfg.ready() || len(localPaths) == 0 {
		return nil
	}

	updates := make([]mediaUpdateItem, 0, len(localPaths))
	for _, lp := range localPaths {
		embyPath := translatePath(lp, cfg.LocalDir, cfg.MediaPath)
		if embyPath != "" {
			updateType := "Created"
			if _, err := os.Stat(lp); os.IsNotExist(err) {
				updateType = "Deleted"
			}
			updates = append(updates, mediaUpdateItem{
				Path:       embyPath,
				UpdateType: updateType,
			})
		}
	}

	if len(updates) == 0 {
		return nil
	}

	return s.client.notify(ctx, cfg, updates)
}

func translatePath(localPath, localDir, mediaPath string) string {
	localPath = filepath.Clean(localPath)
	if mediaPath == "" {
		if !filepath.IsAbs(localPath) && !strings.HasPrefix(localPath, "/") && !strings.HasPrefix(localPath, "\\") {
			if abs, err := filepath.Abs(localPath); err == nil {
				localPath = abs
			}
		}
		if filepath.IsAbs(localPath) && filepath.VolumeName(localPath) != "" {
			return filepath.Clean(localPath)
		}
		return filepath.ToSlash(localPath)
	}

	if localDir == "" {
		return ""
	}
	root, err := filepath.Abs(localDir)
	if err != nil {
		return ""
	}
	target, err := filepath.Abs(localPath)
	if err != nil {
		return ""
	}
	rel, err := filepath.Rel(root, target)
	if err != nil || !filepath.IsLocal(rel) {
		return ""
	}
	return path.Join(filepath.ToSlash(mediaPath), filepath.ToSlash(rel))
}
