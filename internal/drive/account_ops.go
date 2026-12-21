package drive

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/ppxb/miyabi/internal/domain"
	"github.com/ppxb/miyabi/internal/pan"
	"golang.org/x/sync/errgroup"
)

// accountStatusTTL bounds how long an account profile may be reused. The
// profile comes from a provider call; mount changes invalidate it explicitly.
const accountStatusTTL = 6 * time.Hour

func (d *Drive) accountSessionFor(ctx context.Context, accountID string) (*accountSession, error) {
	record, err := d.accountRecord(ctx, accountID)
	if err != nil {
		return nil, err
	}
	if record.Tokens.AccessToken == "" {
		return nil, pan.ErrUnauthorized
	}
	client, ok := d.providerClient(record.Provider)
	if !ok {
		return nil, domain.E(domain.KindInvalid, "存储账号的来源不受支持", nil)
	}
	return &accountSession{
		drive: d, client: client, provider: record.Provider,
		accountID: accountID,
	}, nil
}

// AccountStatusFor reports one stored account's profile and mounted directory.
// Concurrent callers for the same account and generation share one upstream call.
func (d *Drive) AccountStatusFor(ctx context.Context, accountID string) (AccountStatus, error) {
	if status, ok := d.cachedAccountStatus(accountID); ok {
		return status, nil
	}
	if err := ctx.Err(); err != nil {
		return AccountStatus{}, err
	}
	generation := d.accountStatusGeneration(accountID)
	result := d.statusRefresh.DoChan(accountStatusKey(accountID, generation), func() (any, error) {
		status, err := d.loadCachedAccountStatus(ctx, accountID, generation)
		if err != nil {
			return nil, err
		}
		return status, nil
	})
	select {
	case <-ctx.Done():
		return AccountStatus{}, ctx.Err()
	case completed := <-result:
		if completed.Err != nil {
			return AccountStatus{}, completed.Err
		}
		return completed.Val.(AccountStatus), nil
	}
}

func accountStatusKey(accountID string, generation uint64) string {
	return fmt.Sprintf("%d:%s", generation, accountID)
}

func (d *Drive) loadCachedAccountStatus(ctx context.Context, accountID string, generation uint64) (AccountStatus, error) {
	if status, ok := d.cachedAccountStatus(accountID); ok {
		return status, nil
	}
	lookupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), upstreamTimeout)
	defer cancel()
	session, err := d.accountSessionFor(lookupCtx, accountID)
	if err != nil {
		d.dropAccountStatus(accountID, generation)
		return AccountStatus{}, err
	}
	account, err := accountWithToken(lookupCtx, session, func(token string) (pan.Account, error) {
		return session.client.Account(lookupCtx, token)
	})
	if err != nil {
		d.dropAccountStatus(accountID, generation)
		return AccountStatus{}, fmt.Errorf("get pan account: %w", err)
	}
	status := AccountStatus{AccountID: account.ID, Provider: session.provider, Connected: true, Account: &account}
	if record, err := d.accountRecord(lookupCtx, accountID); err == nil && account.ID == accountID && len(record.Mounts) > 0 {
		status.Directories = record.directories()
	}
	d.storeAccountStatus(accountID, status, generation)
	return status, nil
}

func (d *Drive) cachedAccountStatus(accountID string) (AccountStatus, bool) {
	status, fresh, ok := d.accountStatusSnapshot(accountID)
	return status, ok && fresh
}

// accountStatusSnapshot returns a cached profile even after its TTL, so list
// requests can serve it while a refresh runs in the background.
func (d *Drive) accountStatusSnapshot(accountID string) (AccountStatus, bool, bool) {
	d.statusMu.Lock()
	defer d.statusMu.Unlock()
	entry, ok := d.accountStatuses[accountID]
	if !ok {
		return AccountStatus{}, false, false
	}
	return entry.status, d.now().Sub(entry.cachedAt) < accountStatusTTL, true
}

// refreshAccountStatus reloads an expired cached profile without blocking the
// list request that served the stale copy. Concurrent refreshes share one call;
// a failed refresh drops the stale copy so later lists cannot report a
// unreachable account as still connected.
func (d *Drive) refreshAccountStatus(accountID string) {
	generation := d.accountStatusGeneration(accountID)
	d.statusRefresh.DoChan(accountStatusKey(accountID, generation), func() (any, error) {
		done, ok := d.StartWork()
		if !ok {
			return nil, context.Canceled
		}
		defer done()
		status, err := d.loadCachedAccountStatus(context.Background(), accountID, generation)
		if err != nil {
			slog.Warn("refresh pan account status", "account", accountID, "error", err)
			return nil, err
		}
		return status, nil
	})
}

func (d *Drive) accountStatusGeneration(accountID string) uint64 {
	d.statusMu.Lock()
	defer d.statusMu.Unlock()
	return d.accountStatusGenerations[accountID]
}

func (d *Drive) storeAccountStatus(accountID string, status AccountStatus, generation uint64) {
	d.statusMu.Lock()
	// Do not restore a profile read before a concurrent mount or account change.
	if d.accountStatusGenerations[accountID] == generation {
		d.accountStatuses[accountID] = accountStatusCacheEntry{status: status, cachedAt: d.now()}
	}
	d.statusMu.Unlock()
}

func (d *Drive) dropAccountStatus(accountID string, generation uint64) {
	d.statusMu.Lock()
	if d.accountStatusGenerations[accountID] == generation {
		delete(d.accountStatuses, accountID)
	}
	d.statusMu.Unlock()
}

func (d *Drive) invalidateAccountStatus(accountID string) {
	d.statusMu.Lock()
	d.accountStatusGenerations[accountID]++
	delete(d.accountStatuses, accountID)
	d.statusMu.Unlock()
}

// syncCachedAccountDirectories replaces the mount list stored with a cached
// profile. Mount changes do not affect the account identity or space usage, so
// the cached profile stays valid and no provider Account call is needed. The
// generation bump makes an older in-flight lookup discard its stale snapshot.
func (d *Drive) syncCachedAccountDirectories(accountID string, mounts []mountRecord) {
	var directories []domain.LibraryDirectory
	if len(mounts) > 0 {
		directories = make([]domain.LibraryDirectory, len(mounts))
		for i, mount := range mounts {
			directories[i] = mount.LibraryDirectory
		}
	}
	d.statusMu.Lock()
	defer d.statusMu.Unlock()
	d.accountStatusGenerations[accountID]++
	if entry, ok := d.accountStatuses[accountID]; ok {
		entry.status.Directories = directories
		d.accountStatuses[accountID] = entry
	}
}

// FilesPageSize is the page size of a stored account's file listing.
const FilesPageSize = 100

// FilesFor lists a directory of a stored account.
func (d *Drive) FilesFor(ctx context.Context, accountID, directoryID string, page int) (pan.FilePage, error) {
	page = max(page, 1)
	session, err := d.accountSessionFor(ctx, accountID)
	if err != nil {
		return pan.FilePage{}, err
	}
	return accountWithToken(ctx, session, func(token string) (pan.FilePage, error) {
		return session.client.List(ctx, token, directoryID, (page-1)*FilesPageSize, FilesPageSize)
	})
}

// SetMountsForAccount replaces the directories mounted for an account. New
// directories are validated upstream and published so their library scans
// start; removed directories stop being library sources without deleting
// indexed data. Directories that are already mounted keep their stored entry.
func (d *Drive) SetMountsForAccount(ctx context.Context, accountID string, directoryIDs []string) ([]domain.LibraryDirectory, error) {
	ids := make([]string, 0, len(directoryIDs))
	seen := make(map[string]bool, len(directoryIDs))
	for _, id := range directoryIDs {
		id = strings.TrimSpace(id)
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		ids = append(ids, id)
	}
	record, err := d.accountRecord(ctx, accountID)
	if err != nil {
		return nil, err
	}
	if record.Provider == "" {
		return nil, pan.ErrUnauthorized
	}
	existing := make(map[string]domain.LibraryDirectory, len(record.Mounts))
	for _, mount := range record.Mounts {
		existing[mount.ID] = mount.LibraryDirectory
	}
	directories := make([]domain.LibraryDirectory, len(ids))
	var pending []int
	for i, id := range ids {
		if directory, ok := existing[id]; ok {
			directories[i] = directory
			continue
		}
		pending = append(pending, i)
	}
	if len(pending) > 0 {
		var session *accountSession
		if session, err = d.accountSessionFor(ctx, accountID); err != nil {
			return nil, err
		}
		var group errgroup.Group
		group.SetLimit(2)
		for _, index := range pending {
			group.Go(func() error {
				directory, err := d.resolveMountedDirectory(ctx, session, ids[index])
				if err != nil {
					return err
				}
				directories[index] = directory
				return nil
			})
		}
		if err := group.Wait(); err != nil {
			return nil, err
		}
	}
	if err := rejectNestedMounts(directories); err != nil {
		return nil, err
	}
	mounts := make([]mountRecord, 0, len(directories))
	for _, directory := range directories {
		mounts = append(mounts, mountRecord{AccountID: accountID, Provider: record.Provider, LibraryDirectory: directory})
	}
	if err := d.replaceAccountMounts(ctx, accountID, record.Provider, mounts); err != nil {
		return nil, err
	}
	// The library queues its scan from this event; a stored mount alone is silent.
	// The mounts above are already persisted, so a failure here is surfaced to the
	// caller without rolling that change back.
	for _, mount := range mounts {
		if _, ok := existing[mount.ID]; ok {
			continue
		}
		if err := d.publishMount(ctx, mount.source()); err != nil {
			return nil, err
		}
	}
	return directories, nil
}

// directoryResolver is an optional provider capability for resolving a
// directory's name and path without listing its contents.
type directoryResolver interface {
	ResolveDirectory(context.Context, string, string) (pan.DirectoryInfo, error)
}

func (d *Drive) resolveMountedDirectory(ctx context.Context, session *accountSession, directoryID string) (domain.LibraryDirectory, error) {
	if resolver, ok := session.client.(directoryResolver); ok {
		info, err := accountWithToken(ctx, session, func(token string) (pan.DirectoryInfo, error) {
			return resolver.ResolveDirectory(ctx, token, directoryID)
		})
		if err != nil {
			return domain.LibraryDirectory{}, fmt.Errorf("get media directory: %w", err)
		}
		if len(info.Path) == 0 {
			return domain.LibraryDirectory{}, domain.E(domain.KindNotFound, "目录不存在或已被移除", nil)
		}
		name := info.Name
		if name == "" {
			name = info.Path[len(info.Path)-1].Name
		}
		return domain.LibraryDirectory{ID: directoryID, Name: name, Path: directoryPath(info.Path)}, nil
	}
	files, err := accountWithToken(ctx, session, func(token string) (pan.FilePage, error) {
		return session.client.List(ctx, token, directoryID, 0, 1)
	})
	if err != nil {
		return domain.LibraryDirectory{}, fmt.Errorf("get media directory: %w", err)
	}
	if len(files.Path) == 0 {
		return domain.LibraryDirectory{}, domain.E(domain.KindNotFound, "目录不存在或已被移除", nil)
	}
	return domain.LibraryDirectory{
		ID:   directoryID,
		Name: files.Path[len(files.Path)-1].Name,
		Path: directoryPath(files.Path),
	}, nil
}

// SelectDirectoryForAccount marks one directory as the account's only mount.
func (d *Drive) SelectDirectoryForAccount(ctx context.Context, accountID, directoryID string) (domain.LibraryDirectory, error) {
	if strings.TrimSpace(directoryID) == "" {
		return domain.LibraryDirectory{}, domain.E(domain.KindInvalid, "请选择媒体目录", nil)
	}
	directories, err := d.SetMountsForAccount(ctx, accountID, []string{directoryID})
	if err != nil {
		return domain.LibraryDirectory{}, err
	}
	return directories[0], nil
}

// ClearDirectoryForAccount unmounts every directory of a stored account.
func (d *Drive) ClearDirectoryForAccount(ctx context.Context, accountID string) error {
	_, err := d.SetMountsForAccount(ctx, accountID, nil)
	return err
}

// DisconnectAccount removes a stored account and its mounted directory.
func (d *Drive) DisconnectAccount(ctx context.Context, accountID string) error {
	if accountID == "" {
		return nil
	}
	return d.removeAccount(ctx, accountID)
}
