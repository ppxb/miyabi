package drive

import (
	"context"
	"net/http"
	"sync"
	"time"

	"github.com/ppxb/miyabi/internal/domain"
	"github.com/ppxb/miyabi/internal/ent"
	"github.com/ppxb/miyabi/internal/guangya"
	"github.com/ppxb/miyabi/internal/netx"
	"github.com/ppxb/miyabi/internal/pan"
	"github.com/ppxb/miyabi/internal/pikpak"
	"github.com/ppxb/miyabi/internal/syncx"
	"github.com/ppxb/miyabi/internal/ttlcache"
	"golang.org/x/sync/singleflight"
)

const (
	// Provider115, ProviderGuangya, and ProviderPikPak identify the storage
	// backend of an account.
	Provider115     = "115"
	ProviderGuangya = "guangya"
	ProviderPikPak  = "pikpak"

	accountCommitShards = 64
)

// Client abstracts the upstream pan API calls shared by storage providers.
type Client interface {
	Close()
	Account(context.Context, string) (pan.Account, error)
	RefreshToken(context.Context, string) (pan.Tokens, error)
	List(context.Context, string, string, int, int) (pan.FilePage, error)
	Info(context.Context, string, string) (pan.FileInfo, error)
	ReadMetadata(context.Context, string, string, int64) ([]byte, error)
	AddOffline(context.Context, string, string, string) (string, error)
	RemoveOffline(context.Context, string, string) error
	OfflineTasks(context.Context, string, int) (pan.OfflinePage, error)
	PlayURL(context.Context, string, string, string) ([]pan.PlaySource, error)
	DownloadURL(context.Context, string, string, string) (string, error)
	OpenMedia(context.Context, string, string, http.Header) (*http.Response, error)
}

type storageProvider struct {
	client      Client
	name        string
	begin       func(context.Context) (loginStart, error)
	sessionLock syncx.ContextLock
	generation  uint64
	session     *loginSession
}

type mountRecord struct {
	AccountID string `json:"account_id"`
	Provider  string `json:"provider,omitempty"`
	domain.LibraryDirectory
}

type accountStatusCacheEntry struct {
	status   AccountStatus
	cachedAt time.Time
}

func (r mountRecord) source() domain.LibrarySource {
	return domain.LibrarySource{
		Provider:  r.Provider,
		AccountID: r.AccountID,
		Directory: r.LibraryDirectory,
	}
}

// Drive coordinates the registry of storage accounts and their mounts. Every account
// is independent; there is no primary account.
type Drive struct {
	database  *ent.Client
	providers map[string]*storageProvider

	mu             sync.Mutex
	accountCommits [accountCommitShards]syncx.ContextLock
	work           sync.WaitGroup
	closed         bool
	closeOnce      sync.Once
	refreshOnce    sync.Once

	mountListener MountListener
	media         mediaResolver
	exportDir     func() string

	// Account profiles come from the provider; reuse them and invalidate when
	// the stored account or mount changes.
	statusMu                 sync.Mutex
	accountStatuses          map[string]accountStatusCacheEntry
	accountStatusGenerations map[string]uint64
	statusRefresh            singleflight.Group
	now                      func() time.Time

	// Credential/authorization versions are runtime invalidation counters for
	// in-flight sessions; account data itself lives in PanAccount rows.
	accountCredVersions map[string]uint64
	accountAuthVersions map[string]uint64
	mountVersion        uint64
	mountsCache         *mountsSnapshot
	accountRefresh      singleflight.Group
	folderRequests      singleflight.Group
	emptyFolders        *ttlcache.Cache[string, bool]
	refreshStop         chan struct{}
}

func New(_ context.Context, db *ent.Client, proxy *netx.ProxyManager) (*Drive, error) {
	return newDrive(db, map[string]*storageProvider{
		Provider115:     newQRProvider(pan.New()),
		ProviderGuangya: newGuangyaProvider(guangya.New()),
		ProviderPikPak:  newPikPakProvider(pikpak.New(proxy)),
	}), nil
}

// NewWithClient keeps the 115-only constructor used by tests.
func NewWithClient(_ context.Context, db *ent.Client, client Client) (*Drive, error) {
	return newDrive(db, map[string]*storageProvider{Provider115: newQRProvider(client)}), nil
}

func newDrive(db *ent.Client, providers map[string]*storageProvider) *Drive {
	return &Drive{
		database:                 db,
		providers:                providers,
		refreshStop:              make(chan struct{}),
		emptyFolders:             ttlcache.New[string, bool](30*time.Second, 256),
		accountCredVersions:      make(map[string]uint64),
		accountAuthVersions:      make(map[string]uint64),
		accountStatuses:          make(map[string]accountStatusCacheEntry),
		accountStatusGenerations: make(map[string]uint64),
		now:                      time.Now,
	}
}

func accountCommitShard(accountID string) int {
	hash := uint32(2166136261)
	for i := 0; i < len(accountID); i++ {
		hash ^= uint32(accountID[i])
		hash *= 16777619
	}
	return int(hash & (accountCommitShards - 1))
}

func (d *Drive) accountCommitLock(accountID string) *syncx.ContextLock {
	return &d.accountCommits[accountCommitShard(accountID)]
}

func (d *Drive) withAccountCommit(ctx context.Context, accountID string, fn func() error) error {
	lock := d.accountCommitLock(accountID)
	if err := lock.Lock(ctx); err != nil {
		return err
	}
	defer lock.Unlock()
	return fn()
}

func (d *Drive) withAllAccountCommits(ctx context.Context, fn func() error) error {
	locked := 0
	for i := range d.accountCommits {
		if err := d.accountCommits[i].Lock(ctx); err != nil {
			for j := locked - 1; j >= 0; j-- {
				d.accountCommits[j].Unlock()
			}
			return err
		}
		locked++
	}
	defer func() {
		for i := locked - 1; i >= 0; i-- {
			d.accountCommits[i].Unlock()
		}
	}()
	return fn()
}

func (d *Drive) providerClient(provider string) (Client, bool) {
	if provider == "" {
		provider = Provider115
	}
	entry := d.providers[provider]
	if entry == nil || entry.client == nil {
		return nil, false
	}
	return entry.client, true
}

// SetExportDir configures the live Emby export directory used for cleanup.
func (d *Drive) SetExportDir(dir func() string) {
	d.exportDir = dir
}

func (d *Drive) Close() {
	d.closeOnce.Do(func() {
		d.mu.Lock()
		d.closed = true
		if d.refreshStop != nil {
			close(d.refreshStop)
			d.refreshStop = nil
		}
		d.mu.Unlock()
		d.work.Wait()
		for _, provider := range d.providers {
			if provider.client != nil {
				provider.client.Close()
			}
		}
	})
}

func (d *Drive) closedState() bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.closed
}

// StartWork registers work that Close must wait for, such as a remote
// mutation that has to be recorded once started. It returns false once the
// drive is closed.
func (d *Drive) StartWork() (func(), bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed {
		return nil, false
	}
	d.work.Add(1)
	return d.work.Done, true
}

// Commit executes a database transaction under the drive commit lock.
func (d *Drive) Commit(ctx context.Context, fn func(tx *ent.Tx) error) error {
	return d.withAllAccountCommits(ctx, func() error {
		return ent.WithTx(ctx, d.database, fn)
	})
}

// OpenMediaFor streams media through the client that owns accountID.
func (d *Drive) OpenMediaFor(ctx context.Context, accountID, method, address string, headers http.Header) (*http.Response, error) {
	record, err := d.accountRecord(ctx, accountID)
	if err != nil {
		return nil, err
	}
	return d.OpenMediaByProvider(ctx, record.Provider, method, address, headers)
}

// OpenMediaByProvider streams media through a provider resolved by the caller.
// Playback sessions use it after caching the provider from their source.
func (d *Drive) OpenMediaByProvider(ctx context.Context, provider, method, address string, headers http.Header) (*http.Response, error) {
	client, ok := d.providerClient(provider)
	if !ok {
		return nil, domain.E(domain.KindInvalid, "存储账号的来源不受支持", nil)
	}
	return client.OpenMedia(ctx, method, address, headers)
}
