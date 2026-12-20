package source

import (
	"context"
	"fmt"
	"log/slog"
	"maps"
	"os"
	"strings"

	"github.com/google/uuid"
	"github.com/ppxb/miyabi/internal/domain"
	"github.com/ppxb/miyabi/internal/ent"
	"github.com/ppxb/miyabi/internal/ent/panaccount"
	"github.com/ppxb/miyabi/internal/ent/storagesource"
)

// Kind identifies how a storage source is reached.
type Kind string

const (
	KindLocal   Kind = "local"
	Kind115     Kind = "115"
	KindGuangya Kind = "guangya"
	KindPikPak  Kind = "pikpak"
)

// Source is a configurable storage location (a local folder or a cloud drive).
type Source struct {
	ID      string            `json:"id"`
	Kind    Kind              `json:"kind"`
	Name    string            `json:"name"`
	Enabled bool              `json:"enabled"`
	Config  map[string]string `json:"config,omitempty"`
}

// Service persists the configured storage sources, one StorageSource row each.
type Service struct {
	client *ent.Client
	mounts MountProvider
	logger *slog.Logger
	sync   SyncScheduler
}

// MountProvider lists every mounted 115 account directory.
type MountProvider interface {
	Mounts(context.Context) ([]domain.LibrarySource, error)
}

// SyncScheduler queues an incremental library scan after source changes.
type SyncScheduler interface {
	StartIncrementalSync(context.Context) (int, error)
}

// New creates the source service; mounts resolves 115 account mount directories.
func New(client *ent.Client, mounts MountProvider, logger *slog.Logger) *Service {
	if logger == nil {
		logger = slog.Default()
	}
	return &Service{client: client, mounts: mounts, logger: logger}
}

// SetSyncScheduler wires the library scan triggered when a save changes scan
// targets. It must be called during startup, before requests are served.
func (s *Service) SetSyncScheduler(sync SyncScheduler) {
	s.sync = sync
}

func (s *Service) List(ctx context.Context) ([]Source, error) {
	return sourceList(ctx, s.client.StorageSource.Query())
}

func sourceList(ctx context.Context, query *ent.StorageSourceQuery) ([]Source, error) {
	rows, err := query.Order(ent.Asc(storagesource.FieldPosition)).All(ctx)
	if err != nil {
		return nil, err
	}
	sources := make([]Source, 0, len(rows))
	for _, row := range rows {
		sources = append(sources, Source{ID: row.ID, Kind: Kind(row.Kind), Name: row.Name, Enabled: row.Enabled, Config: row.Config})
	}
	return sources, nil
}

// Replace saves the ordered source list in one transaction and queues an
// incremental scan after commit if the scan targets changed.
func (s *Service) Replace(ctx context.Context, sources []Source) ([]Source, error) {
	if sources == nil {
		sources = []Source{}
	}
	seen := make(map[string]bool, len(sources))
	cloudAccounts := make(map[string]bool, len(sources))
	for i := range sources {
		normalizeSource(&sources[i])
		if sources[i].ID == "" {
			sources[i].ID = uuid.NewString()
		}
		if seen[sources[i].ID] {
			return nil, domain.E(domain.KindInvalid, "存储源 ID 重复", nil)
		}
		seen[sources[i].ID] = true
		if err := validate(sources[i]); err != nil {
			return nil, err
		}
		if key := cloudAccountKey(sources[i]); key != "" {
			if cloudAccounts[key] {
				return nil, domain.E(domain.KindInvalid, "同一云盘账号不能重复绑定", nil)
			}
			cloudAccounts[key] = true
		}
	}
	var changed bool
	// The settings page submits the whole ordered list, so replace every row.
	err := ent.WithTx(ctx, s.client, func(tx *ent.Tx) error {
		before, err := sourceList(ctx, tx.StorageSource.Query())
		if err != nil {
			return err
		}
		changed = scanTargetsChanged(before, sources)
		if _, err := tx.StorageSource.Delete().Exec(ctx); err != nil {
			return err
		}
		builders := make([]*ent.StorageSourceCreate, 0, len(sources))
		for i, src := range sources {
			builders = append(builders, tx.StorageSource.Create().
				SetID(src.ID).SetKind(string(src.Kind)).SetName(src.Name).
				SetEnabled(src.Enabled).SetConfig(src.Config).SetPosition(i))
		}
		return tx.StorageSource.CreateBulk(builders...).Exec(ctx)
	})
	if err != nil {
		return nil, err
	}
	if changed && s.sync != nil {
		if _, err := s.sync.StartIncrementalSync(ctx); err != nil {
			s.logger.WarnContext(ctx, "queue scans after saving sources failed", "error", err)
		}
	}
	return sources, nil
}

// scanTargetsChanged reports whether a save adds or removes a source or edits
// its kind, enabled flag or config. Renaming or reordering alone does not.
func scanTargetsChanged(before, after []Source) bool {
	if len(before) != len(after) {
		return true
	}
	previous := make(map[string]Source, len(before))
	for _, src := range before {
		previous[src.ID] = src
	}
	for _, src := range after {
		old, ok := previous[src.ID]
		if !ok || old.Kind != src.Kind || old.Enabled != src.Enabled || !maps.Equal(old.Config, src.Config) {
			return true
		}
	}
	return false
}

// LibrarySources returns the enabled cloud sources that have a mounted
// directory and a signed-in account. An account whose refresh was rejected
// keeps its mount so it can sign in again, but stays out of the library until
// then.
func (s *Service) LibrarySources(ctx context.Context) ([]domain.LibrarySource, error) {
	sources, err := s.List(ctx)
	if err != nil {
		return nil, err
	}
	mounted, err := s.mounts.Mounts(ctx)
	if err != nil {
		return nil, err
	}
	active, err := s.signedInAccounts(ctx)
	if err != nil {
		return nil, err
	}
	byAccount := make(map[string][]domain.LibrarySource, len(mounted))
	for _, mount := range mounted {
		provider := mount.Provider
		if provider == "" {
			provider = string(Kind115)
		}
		key := provider + "|" + mount.AccountID
		byAccount[key] = append(byAccount[key], mount)
	}
	result := make([]domain.LibrarySource, 0)
	for _, src := range sources {
		if !src.Enabled {
			continue
		}
		kind := string(src.Kind)
		if kind != string(Kind115) && kind != string(KindGuangya) && kind != string(KindPikPak) {
			continue
		}
		accountID := strings.TrimSpace(src.Config["account_id"])
		if accountID == "" || !active[accountID] {
			continue
		}
		result = append(result, byAccount[kind+"|"+accountID]...)
	}
	return result, nil
}

// signedInAccounts lists accounts that still store credentials. A rejected
// refresh clears both tokens, which is the durable "sign in again" state.
func (s *Service) signedInAccounts(ctx context.Context) (map[string]bool, error) {
	ids, err := s.client.PanAccount.Query().
		Where(panaccount.AccessTokenNEQ("")).
		Select(panaccount.FieldAccountID).
		Strings(ctx)
	if err != nil {
		return nil, fmt.Errorf("list signed-in pan accounts: %w", err)
	}
	active := make(map[string]bool, len(ids))
	for _, id := range ids {
		active[id] = true
	}
	return active, nil
}

// LocalTargets returns the enabled local source directories with their mode.
func (s *Service) LocalTargets(ctx context.Context) ([]domain.LocalScanTarget, error) {
	sources, err := s.List(ctx)
	if err != nil {
		return nil, err
	}
	targets := make([]domain.LocalScanTarget, 0)
	for _, src := range sources {
		if src.Kind != KindLocal || !src.Enabled {
			continue
		}
		if path := strings.TrimSpace(src.Config["path"]); path != "" {
			targets = append(targets, domain.LocalScanTarget{Path: path, MetadataOnly: localMetadataOnly(src)})
		}
	}
	return targets, nil
}

func localMetadataOnly(src Source) bool {
	return strings.TrimSpace(src.Config["scrape_mode"]) == "local"
}

// LocalRoots returns the enabled local source directories, for startup scanning.
func (s *Service) LocalRoots(ctx context.Context) ([]string, error) {
	targets, err := s.LocalTargets(ctx)
	if err != nil {
		return nil, err
	}
	roots := make([]string, 0, len(targets))
	for _, target := range targets {
		roots = append(roots, target.Path)
	}
	return roots, nil
}

func normalizeSource(src *Source) {
	src.ID = strings.TrimSpace(src.ID)
	src.Name = strings.TrimSpace(src.Name)
	if src.Config == nil {
		return
	}
	config := maps.Clone(src.Config)
	for _, key := range []string{"path", "account_id"} {
		if value, ok := config[key]; ok {
			config[key] = strings.TrimSpace(value)
		}
	}
	src.Config = config
}

// cloudAccountKey identifies enabled cloud sources that would attach the same
// mounted account twice. Disabled rows do not reach the library, and different
// providers may reuse an account id.
func cloudAccountKey(src Source) string {
	if !src.Enabled || (src.Kind != Kind115 && src.Kind != KindGuangya && src.Kind != KindPikPak) {
		return ""
	}
	if accountID := strings.TrimSpace(src.Config["account_id"]); accountID != "" {
		return string(src.Kind) + "|" + accountID
	}
	return ""
}

func validate(src Source) error {
	if strings.TrimSpace(src.Name) == "" {
		return domain.E(domain.KindInvalid, "存储源名称不能为空", nil)
	}
	switch src.Kind {
	case KindLocal:
		if !src.Enabled {
			// A disabled source may live on an offline disk; only its name and
			// kind are kept so it can be saved or disabled again later.
			return nil
		}
		path := strings.TrimSpace(src.Config["path"])
		if path == "" {
			return domain.E(domain.KindInvalid, "本地存储源需要目录路径", nil)
		}
		info, err := os.Stat(path)
		if err != nil {
			return domain.E(domain.KindInvalid, fmt.Sprintf("目录不可访问：%s", path), nil)
		}
		if !info.IsDir() {
			return domain.E(domain.KindInvalid, fmt.Sprintf("路径不是目录：%s", path), nil)
		}
	case Kind115, KindGuangya, KindPikPak:
		// Cloud sources are authenticated separately; nothing to validate here.
	default:
		return domain.E(domain.KindInvalid, "未知的存储源类型", nil)
	}
	return nil
}
