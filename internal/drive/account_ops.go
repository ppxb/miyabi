package drive

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/ppxb/miyabi/internal/domain"
	"github.com/ppxb/miyabi/internal/pan"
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
		accountID: accountID, source: record.Directory.source(),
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
	if record, err := d.accountRecord(lookupCtx, accountID); err == nil && record.Directory.ID != "" && record.Directory.AccountID == account.ID {
		directory := record.Directory.LibraryDirectory
		status.Directory = &directory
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

// SelectDirectoryForAccount mounts a media directory for a stored account.
func (d *Drive) SelectDirectoryForAccount(ctx context.Context, accountID, directoryID string) (domain.LibraryDirectory, error) {
	session, err := d.accountSessionFor(ctx, accountID)
	if err != nil {
		return domain.LibraryDirectory{}, err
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
	directory := domain.LibraryDirectory{
		ID:   directoryID,
		Name: files.Path[len(files.Path)-1].Name,
		Path: directoryPath(files.Path),
	}
	record := mountRecord{AccountID: accountID, Provider: session.provider, LibraryDirectory: directory}
	if err := d.saveAccountMount(ctx, accountID, record); err != nil {
		return domain.LibraryDirectory{}, err
	}
	// The library queues its scan from this event; a stored mount alone is silent.
	// The mount above is already persisted, so a failure here is surfaced to the
	// caller without rolling that change back.
	if err := d.publishMount(ctx, record.source()); err != nil {
		return domain.LibraryDirectory{}, err
	}
	return directory, nil
}

// ClearDirectoryForAccount unmounts a stored account's media directory.
func (d *Drive) ClearDirectoryForAccount(ctx context.Context, accountID string) error {
	return d.saveAccountMount(ctx, accountID, mountRecord{AccountID: accountID})
}

// DisconnectAccount removes a stored account and its mounted directory.
func (d *Drive) DisconnectAccount(ctx context.Context, accountID string) error {
	if accountID == "" {
		return nil
	}
	return d.removeAccount(ctx, accountID)
}
