package drive

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"sync"
	"time"

	"github.com/ppxb/miyabi/internal/domain"
	"github.com/ppxb/miyabi/internal/ent"
	"github.com/ppxb/miyabi/internal/ent/movie"
	"github.com/ppxb/miyabi/internal/ent/panaccount"
	"github.com/ppxb/miyabi/internal/export"
	"github.com/ppxb/miyabi/internal/pan"
)

const (
	accountRefreshTick   = 10 * time.Minute
	accountRefreshWindow = 30 * time.Minute
)

// accountRecord is one storage account's tokens and mounted directory. Each account
// is its own PanAccount row, so writes update a single row and need no global
// lock or in-memory mirror.
type accountRecord struct {
	Provider  string
	Tokens    pan.Tokens
	Directory mountRecord
}

func recordOf(row *ent.PanAccount) accountRecord {
	provider := row.Provider
	if provider == "" {
		provider = Provider115
	}
	return accountRecord{
		Provider: provider,
		Tokens:   pan.Tokens{AccessToken: row.AccessToken, RefreshToken: row.RefreshToken, ExpiresAt: row.ExpiresAt},
		Directory: mountRecord{
			AccountID:        row.AccountID,
			Provider:         provider,
			LibraryDirectory: domain.LibraryDirectory{ID: row.DirectoryID, Name: row.DirectoryName, Path: row.DirectoryPath},
		},
	}
}

// accountRecord reads one account. A missing account is an empty record.
func (d *Drive) accountRecord(ctx context.Context, accountID string) (accountRecord, error) {
	row, err := d.database.PanAccount.Query().Where(panaccount.AccountID(accountID)).Only(ctx)
	if ent.IsNotFound(err) {
		return accountRecord{}, nil
	}
	if err != nil {
		return accountRecord{}, err
	}
	return recordOf(row), nil
}

func (d *Drive) accountToken(ctx context.Context, accountID string) (pan.Tokens, error) {
	record, err := d.accountRecord(ctx, accountID)
	return record.Tokens, err
}

func (d *Drive) listAccounts(ctx context.Context) ([]*ent.PanAccount, error) {
	return d.database.PanAccount.Query().Order(ent.Asc(panaccount.FieldAccountID)).All(ctx)
}

// saveAccountTokens stores the tokens of a newly authorized account, creating
// its row when needed. Only login may create accounts.
func (d *Drive) saveAccountTokens(ctx context.Context, accountID string, tokens pan.Tokens, providers ...string) error {
	if accountID == "" {
		return nil
	}
	return d.withAccountCommit(ctx, accountID, func() error {
		return d.saveAccountTokensLocked(ctx, accountID, tokens, providers...)
	})
}

func (d *Drive) saveAccountTokensLocked(ctx context.Context, accountID string, tokens pan.Tokens, providers ...string) error {
	if accountID == "" {
		return nil
	}
	provider := Provider115
	if len(providers) > 0 && providers[0] != "" {
		provider = providers[0]
	}
	if err := d.database.PanAccount.Create().
		SetAccountID(accountID).
		SetProvider(provider).
		SetAccessToken(tokens.AccessToken).
		SetRefreshToken(tokens.RefreshToken).
		SetExpiresAt(tokens.ExpiresAt).
		OnConflictColumns(panaccount.FieldAccountID).
		Update(func(u *ent.PanAccountUpsert) {
			u.UpdateAccessToken()
			u.UpdateRefreshToken()
			u.UpdateExpiresAt()
			u.UpdateUpdatedAt()
		}).
		Exec(ctx); err != nil {
		return err
	}
	d.invalidateAccountStatus(accountID)
	return nil
}

// updateAccountTokens stores refreshed tokens of an existing account. It never
// recreates a row, and only applies while the rejected refresh token is still
// current, so a refresh that finishes after a re-login or disconnect reports
// ErrUnauthorized instead of overwriting the newer credentials.
func (d *Drive) updateAccountTokens(ctx context.Context, accountID, refreshToken string, tokens pan.Tokens) error {
	return d.withAccountCommit(ctx, accountID, func() error {
		updated, err := d.database.PanAccount.Update().
			Where(panaccount.AccountID(accountID), panaccount.RefreshTokenEQ(refreshToken)).
			SetAccessToken(tokens.AccessToken).
			SetRefreshToken(tokens.RefreshToken).
			SetExpiresAt(tokens.ExpiresAt).
			Save(ctx)
		if err == nil && updated == 0 {
			return pan.ErrUnauthorized
		}
		return err
	})
}

// markAccountInvalid clears the stored credentials of an account whose token
// refresh was rejected upstream. The account, its mount and its indexed library
// data stay in place so the user can sign in again; only an explicit disconnect
// removes them.
func (d *Drive) markAccountInvalid(ctx context.Context, accountID, refreshToken string) error {
	return d.withAccountCommit(ctx, accountID, func() error {
		updated, err := d.database.PanAccount.Update().
			Where(panaccount.AccountID(accountID), panaccount.RefreshTokenEQ(refreshToken)).
			SetAccessToken("").
			SetRefreshToken("").
			ClearExpiresAt().
			Save(ctx)
		if err != nil {
			return err
		}
		if updated == 0 {
			// The credentials changed while the refresh was in flight: the user
			// signed in again or removed the account. Keep the newer state.
			return nil
		}
		d.invalidateAccountStatus(accountID)
		d.bumpAccountCredential(accountID)
		return nil
	})
}

func (d *Drive) accountCredVersion(accountID string) uint64 {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.accountCredVersions[accountID]
}

// AuthorizationVersion reports the in-memory login/mount revision of an account.
// Playback sessions compare it to detect a replaced mount without reading the
// account row on every request.
func (d *Drive) AuthorizationVersion(accountID string) uint64 {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.accountAuthVersions[accountID]
}

func (d *Drive) bumpMountsVersion() {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.mountVersion++
}

// bumpAccountCredential invalidates commits that were authorized by older credentials.
func (d *Drive) bumpAccountCredential(accountID string) {
	if accountID == "" {
		return
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	d.accountCredVersions[accountID]++
}

// bumpAccountAuthorization invalidates reads tied to an older mount or login.
func (d *Drive) bumpAccountAuthorization(accountID string) {
	if accountID == "" {
		return
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	d.accountAuthVersions[accountID]++
}

// saveAccountMount stores the mounted directory of an existing account; an
// empty directory clears the mount. An account removed meanwhile reports
// ErrUnauthorized, so callers do not publish a mount for it.
func (d *Drive) saveAccountMount(ctx context.Context, accountID string, mount mountRecord) error {
	if accountID == "" {
		return nil
	}
	return d.withAccountCommit(ctx, accountID, func() error {
		updated, err := d.database.PanAccount.Update().
			Where(panaccount.AccountID(accountID)).
			SetDirectoryID(mount.ID).
			SetDirectoryName(mount.Name).
			SetDirectoryPath(mount.Path).
			Save(ctx)
		d.invalidateAccountStatus(accountID)
		if err == nil && updated == 0 {
			return pan.ErrUnauthorized
		}
		if err != nil {
			return err
		}
		// Bump after the write completes so a session created while the mount was
		// changing cannot pair the new version with the old directory snapshot.
		d.bumpAccountAuthorization(accountID)
		d.bumpMountsVersion()
		return nil
	})
}

func (d *Drive) removeAccount(ctx context.Context, accountID string) error {
	if accountID == "" {
		return nil
	}
	return d.withAccountCommit(ctx, accountID, func() error {
		tx, err := d.database.Tx(ctx)
		if err != nil {
			return err
		}
		defer func() { _ = tx.Rollback() }()
		removedMovies, err := removeAccountLibraryData(ctx, tx, accountID)
		if err != nil {
			return err
		}
		removed, err := tx.PanAccount.Delete().Where(panaccount.AccountID(accountID)).Exec(ctx)
		if err != nil {
			return err
		}
		if err := tx.Commit(); err != nil {
			return err
		}
		d.invalidateAccountStatus(accountID)
		if d.exportDir != nil {
			if dir := d.exportDir(); dir != "" {
				for _, removedMovie := range removedMovies {
					recreated, err := d.database.Movie.Query().Where(movie.CodeEQ(removedMovie.code)).Exist(ctx)
					if err != nil || recreated {
						continue
					}
					if _, err := export.RemoveMovieExport(dir, removedMovie.code, removedMovie.subtitles...); err != nil {
						slog.WarnContext(ctx, "remove account export failed", "account", accountID, "code", removedMovie.code, "error", err)
					}
				}
			}
		}
		if removed == 0 {
			return nil
		}
		d.bumpAccountCredential(accountID)
		d.bumpAccountAuthorization(accountID)
		d.bumpMountsVersion()
		return nil
	})
}

// Mount returns the stored library source of an account when it has one. A
// missing account or mount reports ok=false with a nil error.
func (d *Drive) Mount(ctx context.Context, accountID string) (domain.LibrarySource, bool, error) {
	record, err := d.accountRecord(ctx, accountID)
	if err != nil {
		return domain.LibrarySource{}, false, err
	}
	if record.Directory.ID == "" {
		return domain.LibrarySource{}, false, nil
	}
	return record.Directory.source(), true, nil
}

// MountTx returns the stored library source of an account within an existing
// database transaction, avoiding a second connection while a write tx is held.
func (d *Drive) MountTx(ctx context.Context, tx *ent.Tx, accountID string) (domain.LibrarySource, bool, error) {
	row, err := tx.PanAccount.Query().Where(panaccount.AccountIDEQ(accountID)).Only(ctx)
	if err != nil {
		if ent.IsNotFound(err) {
			return domain.LibrarySource{}, false, nil
		}
		return domain.LibrarySource{}, false, err
	}
	record := recordOf(row)
	if record.Directory.ID == "" {
		return domain.LibrarySource{}, false, nil
	}
	return record.Directory.source(), true, nil
}

// mountsSnapshot caches the mounted sources at one mount version.
type mountsSnapshot struct {
	version uint64
	sources []domain.LibrarySource
}

// Mounts returns every stored account's mounted library source, without
// verifying credentials, so callers can operate each account independently.
// The list is cached until a mount or account row changes.
func (d *Drive) Mounts(ctx context.Context) ([]domain.LibrarySource, error) {
	d.mu.Lock()
	version := d.mountVersion
	cache := d.mountsCache
	d.mu.Unlock()
	if cache != nil && cache.version == version {
		return slices.Clone(cache.sources), nil
	}
	rows, err := d.database.PanAccount.Query().
		Where(panaccount.DirectoryIDNEQ("")).
		Order(ent.Asc(panaccount.FieldAccountID), ent.Asc(panaccount.FieldDirectoryID)).
		All(ctx)
	if err != nil {
		return nil, err
	}
	result := make([]domain.LibrarySource, 0, len(rows))
	for _, row := range rows {
		result = append(result, recordOf(row).Directory.source())
	}
	d.mu.Lock()
	d.mountsCache = &mountsSnapshot{version: version, sources: slices.Clone(result)}
	d.mu.Unlock()
	return result, nil
}

// Accounts lists every stored account and its mounted directory. Accounts load
// concurrently through AccountStatusFor so duplicate requests share one
// upstream call and transient failures are returned instead of reported as
// disconnected accounts.
func (d *Drive) Accounts(ctx context.Context) ([]AccountStatus, error) {
	rows, err := d.listAccounts(ctx)
	if err != nil {
		return nil, err
	}
	result := make([]AccountStatus, len(rows))
	errs := make([]error, len(rows))
	var wg sync.WaitGroup
	for i, row := range rows {
		wg.Go(func() {
			id := row.AccountID
			record := recordOf(row)
			if record.Tokens.AccessToken == "" {
				// A rejected refresh clears the credentials but keeps the account so
				// the user can sign in again; do not call upstream with an empty token.
				result[i] = AccountStatus{AccountID: id, Provider: record.Provider, Connected: false}
				return
			}
			if status, fresh, cached := d.accountStatusSnapshot(id); cached {
				result[i] = status
				if !fresh {
					d.refreshAccountStatus(id)
				}
				return
			}
			status, err := d.AccountStatusFor(ctx, id)
			if err == nil {
				result[i] = status
				return
			}
			if errors.Is(err, pan.ErrUnauthorized) {
				result[i] = AccountStatus{AccountID: id, Provider: record.Provider, Connected: false}
				return
			}
			errs[i] = fmt.Errorf("load account %s: %w", id, err)
		})
	}
	wg.Wait()
	if err := errors.Join(errs...); err != nil {
		return nil, err
	}
	return result, nil
}

func tokensNeedRefresh(tokens pan.Tokens) bool {
	if tokens.RefreshToken == "" || tokens.ExpiresAt.IsZero() {
		return false
	}
	return time.Until(tokens.ExpiresAt) <= accountRefreshWindow
}

// StartAccountRefresh periodically refreshes expiring tokens of stored accounts.
func (d *Drive) StartAccountRefresh(ctx context.Context) {
	d.refreshOnce.Do(func() {
		d.mu.Lock()
		stop := d.refreshStop
		d.mu.Unlock()
		if stop == nil {
			return
		}
		done, ok := d.StartWork()
		if !ok {
			return
		}
		go func() {
			defer done()
			ticker := time.NewTicker(accountRefreshTick)
			defer ticker.Stop()
			for {
				if ctx.Err() != nil {
					return
				}
				d.refreshExpiringAccounts(ctx)
				select {
				case <-ctx.Done():
					return
				case <-stop:
					return
				case <-ticker.C:
				}
			}
		}()
	})
}

func (d *Drive) refreshExpiringAccounts(ctx context.Context) {
	rows, err := d.listAccounts(ctx)
	if err != nil {
		slog.Warn("load accounts for refresh", "error", err)
		return
	}
	for _, row := range rows {
		if tokensNeedRefresh(recordOf(row).Tokens) {
			if err := d.refreshAccountTokens(ctx, row.AccountID); err != nil {
				slog.Warn("refresh account tokens", "account", row.AccountID, "error", err)
			}
		}
	}
}
