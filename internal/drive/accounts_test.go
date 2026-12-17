package drive

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ppxb/miyabi/internal/domain"
	"github.com/ppxb/miyabi/internal/ent"
	entfile "github.com/ppxb/miyabi/internal/ent/file"
	entmovie "github.com/ppxb/miyabi/internal/ent/movie"
	"github.com/ppxb/miyabi/internal/pan"
)

type closeTrackingClient struct {
	*stubClient
	closes atomic.Int32
}

func (client *closeTrackingClient) Close() { client.closes.Add(1) }

func TestAccountRegistryAndMount(t *testing.T) {
	ctx := t.Context()
	d := newTestDrive(t, &stubClient{})
	tokens := testTokens("account")
	if err := d.saveAccountTokens(ctx, "A", tokens); err != nil {
		t.Fatal(err)
	}
	if got := testToken(t, d, "A"); got.AccessToken != tokens.AccessToken {
		t.Fatalf("cached token = %+v", got)
	}

	mount := mountRecord{
		AccountID:        "A",
		LibraryDirectory: domain.LibraryDirectory{ID: "10", Name: "Movies", Path: "/Movies"},
	}
	if err := d.saveAccountMount(ctx, "A", mount); err != nil {
		t.Fatal(err)
	}
	if source, ok, err := d.Mount(ctx, "A"); err != nil || !ok || source.Directory.ID != "10" || source.AccountID != "A" {
		t.Fatalf("mount = %+v, ok = %t, err = %v", source, ok, err)
	}

	if err := d.removeAccount(ctx, "A"); err != nil {
		t.Fatal(err)
	}
	if testToken(t, d, "A").AccessToken != "" {
		t.Fatal("account token was not cleared")
	}
	if _, ok, err := d.Mount(ctx, "A"); err != nil {
		t.Fatal(err)
	} else if ok {
		t.Fatal("account mount was not cleared")
	}
}

func TestOpenSourceForRegisteredAccount(t *testing.T) {
	ctx := t.Context()
	client := &stubClient{}
	d := newTestDrive(t, client)
	if err := d.saveAccountTokens(ctx, "A", testTokens("account")); err != nil {
		t.Fatal(err)
	}
	mount := mountRecord{
		AccountID:        "A",
		LibraryDirectory: domain.LibraryDirectory{ID: "10", Name: "Movies", Path: "/Movies"},
	}
	if err := d.saveAccountMount(ctx, "A", mount); err != nil {
		t.Fatal(err)
	}

	session, err := d.OpenSource(ctx, mount.source())
	if err != nil {
		t.Fatal(err)
	}
	if session.Source().Provider != Provider115 || session.Source().AccountID != "A" || session.Source().Directory.ID != "10" {
		t.Fatalf("session source = %+v", session.Source())
	}
	if _, err := session.List(ctx, "10", 0); err != nil {
		t.Fatalf("list through account session: %v", err)
	}
}

func TestRefreshAccountTokens(t *testing.T) {
	ctx := t.Context()
	client := &stubClient{
		refreshToken: func(context.Context, string) (pan.Tokens, error) {
			return testTokens("rotated"), nil
		},
	}
	d := newTestDrive(t, client)
	if err := d.saveAccountTokens(ctx, "A", pan.Tokens{
		AccessToken:  "old-access",
		RefreshToken: "old-refresh",
		ExpiresAt:    time.Now(),
	}); err != nil {
		t.Fatal(err)
	}

	if err := d.refreshAccountTokens(ctx, "A"); err != nil {
		t.Fatal(err)
	}
	if got := testToken(t, d, "A"); got.AccessToken != "rotated-access" {
		t.Fatalf("refreshed token = %+v", got)
	}
}

func TestAccountsRefreshesExpiredTokens(t *testing.T) {
	ctx := t.Context()
	client := &stubClient{
		refreshToken: func(context.Context, string) (pan.Tokens, error) { return testTokens("rotated"), nil },
		account:      func(context.Context, string) (pan.Account, error) { return pan.Account{ID: "A", Name: "acc"}, nil },
	}
	d := newTestDrive(t, client)
	if err := d.saveAccountTokens(ctx, "A", pan.Tokens{
		AccessToken:  "old-access",
		RefreshToken: "old-refresh",
		ExpiresAt:    time.Now().Add(-time.Minute),
	}); err != nil {
		t.Fatal(err)
	}

	accounts, err := d.Accounts(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(accounts) != 1 || !accounts[0].Connected {
		t.Fatalf("accounts = %+v", accounts)
	}
	if got := testToken(t, d, "A"); got.AccessToken != "rotated-access" {
		t.Fatalf("refreshed token = %+v", got)
	}
}

func TestAccountsReusesCachedStatus(t *testing.T) {
	ctx := t.Context()
	d, client := mountedTestDrive(t)
	var mu sync.Mutex
	calls := 0
	client.account = func(context.Context, string) (pan.Account, error) {
		mu.Lock()
		calls++
		mu.Unlock()
		return pan.Account{ID: testSource.AccountID, Name: "cached"}, nil
	}

	first, err := d.Accounts(ctx)
	if err != nil || len(first) != 1 || first[0].Account == nil || first[0].Account.Name != "cached" {
		t.Fatalf("first accounts = %+v err=%v", first, err)
	}
	second, err := d.Accounts(ctx)
	if err != nil || len(second) != 1 || second[0].Account == nil || second[0].Account.Name != "cached" {
		t.Fatalf("cached accounts = %+v err=%v", second, err)
	}
	mu.Lock()
	defer mu.Unlock()
	if calls != 1 {
		t.Fatalf("account calls = %d, want 1", calls)
	}
}

func TestAccountsServesStaleStatusWhileRefreshing(t *testing.T) {
	ctx := t.Context()
	d, client := mountedTestDrive(t)
	var mu sync.Mutex
	calls := 0
	client.account = func(context.Context, string) (pan.Account, error) {
		mu.Lock()
		calls++
		version := calls
		mu.Unlock()
		return pan.Account{ID: testSource.AccountID, Name: fmt.Sprintf("v%d", version)}, nil
	}
	base := time.Now()
	d.now = func() time.Time { return base }

	if _, err := d.Accounts(ctx); err != nil {
		t.Fatal(err)
	}
	if status, fresh, cached := d.accountStatusSnapshot(testSource.AccountID); !cached || !fresh || status.Account == nil || status.Account.Name != "v1" {
		t.Fatalf("cached status = %+v fresh=%t cached=%t", status, fresh, cached)
	}

	d.now = func() time.Time { return base.Add(accountStatusTTL + time.Second) }
	accounts, err := d.Accounts(ctx)
	if err != nil || len(accounts) != 1 || accounts[0].Account == nil || accounts[0].Account.Name != "v1" {
		t.Fatalf("stale accounts = %+v err=%v", accounts, err)
	}
	awaitCondition(t, func() bool {
		status, _, cached := d.accountStatusSnapshot(testSource.AccountID)
		return cached && status.Account != nil && status.Account.Name == "v2"
	})
	accounts, err = d.Accounts(ctx)
	if err != nil || len(accounts) != 1 || accounts[0].Account == nil || accounts[0].Account.Name != "v2" {
		t.Fatalf("refreshed accounts = %+v err=%v", accounts, err)
	}
	mu.Lock()
	defer mu.Unlock()
	if calls != 2 {
		t.Fatalf("account calls = %d, want 2", calls)
	}
}

func TestRefreshExpiringAccountsSkipsFreshTokens(t *testing.T) {
	ctx := t.Context()
	called := false
	client := &stubClient{
		refreshToken: func(context.Context, string) (pan.Tokens, error) {
			called = true
			return testTokens("rotated"), nil
		},
	}
	d := newTestDrive(t, client)
	if err := d.saveAccountTokens(ctx, "A", testTokens("fresh")); err != nil {
		t.Fatal(err)
	}

	d.refreshExpiringAccounts(ctx)
	if called {
		t.Fatal("fresh token should not be refreshed")
	}
}

// TestSaveAccountTokensConcurrentPersistsAll guards the read-modify-write of the
// shared accounts setting: concurrent saves must not drop each other's tokens.
func TestSaveAccountTokensConcurrentPersistsAll(t *testing.T) {
	ctx := t.Context()
	d := newTestDrive(t, &stubClient{})
	const n = 16
	var wg sync.WaitGroup
	errs := make(chan error, n)
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			id := fmt.Sprintf("acct-%d", i)
			if err := d.saveAccountTokens(ctx, id, testTokens(id)); err != nil {
				errs <- err
			}
		}(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}

	rows, err := d.listAccounts(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != n {
		t.Fatalf("persisted accounts = %d, want %d", len(rows), n)
	}
	for i := 0; i < n; i++ {
		id := fmt.Sprintf("acct-%d", i)
		if got := testToken(t, d, id).AccessToken; got != id+"-access" {
			t.Fatalf("account %s access token = %q", id, got)
		}
	}
}

// testToken reads an account's stored tokens.
func testToken(t *testing.T, d *Drive, accountID string) pan.Tokens {
	t.Helper()
	tokens, err := d.accountToken(t.Context(), accountID)
	if err != nil {
		t.Fatal(err)
	}
	return tokens
}

// A rejected refresh invalidates the account's credentials but keeps the
// account, its mount and its library data; only an explicit disconnect removes
// them, and signing in again restores the account.
func TestUnauthorizedRefreshKeepsAccount(t *testing.T) {
	ctx := t.Context()
	var refreshCalls atomic.Int32
	var accountCalls atomic.Int32
	client := &stubClient{
		refreshToken: func(context.Context, string) (pan.Tokens, error) {
			refreshCalls.Add(1)
			return pan.Tokens{}, pan.ErrUnauthorized
		},
		account: func(context.Context, string) (pan.Account, error) {
			accountCalls.Add(1)
			return pan.Account{ID: "A", Name: "acc"}, nil
		},
	}
	d := newTestDrive(t, client)
	if err := d.saveAccountTokens(ctx, "A", pan.Tokens{
		AccessToken:  "old-access",
		RefreshToken: "old-refresh",
		ExpiresAt:    time.Now().Add(time.Hour),
	}); err != nil {
		t.Fatal(err)
	}
	mount := mountRecord{
		AccountID:        "A",
		LibraryDirectory: domain.LibraryDirectory{ID: "10", Name: "Movies", Path: "/Movies"},
	}
	if err := d.saveAccountMount(ctx, "A", mount); err != nil {
		t.Fatal(err)
	}
	movieRecord, err := d.database.Movie.Create().SetCode("ABC-123").Save(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.database.File.Create().
		SetFileID("file-1").
		SetName("ABC-123.mp4").
		SetSize(1).
		SetAccountID("A").
		SetMovieID(movieRecord.ID).
		Save(ctx); err != nil {
		t.Fatal(err)
	}

	if err := d.refreshAccountTokens(ctx, "A"); !errors.Is(err, pan.ErrUnauthorized) {
		t.Fatalf("refresh unauthorized: err = %v", err)
	}
	if rows, err := d.listAccounts(ctx); err != nil || len(rows) != 1 {
		t.Fatalf("account removed after rejected refresh: %d rows, err = %v", len(rows), err)
	}
	if got := testToken(t, d, "A"); got.AccessToken != "" || got.RefreshToken != "" || !got.ExpiresAt.IsZero() {
		t.Fatalf("invalidated account still has credentials: %+v", got)
	}
	if _, ok, err := d.Mount(ctx, "A"); err != nil || !ok {
		t.Fatalf("mount removed after rejected refresh: ok = %t, err = %v", ok, err)
	}
	if n, err := d.database.File.Query().Where(entfile.AccountIDEQ("A")).Count(ctx); err != nil || n != 1 {
		t.Fatalf("file index removed after rejected refresh: %d, err = %v", n, err)
	}
	if n, err := d.database.Movie.Query().Where(entmovie.CodeEQ("ABC-123")).Count(ctx); err != nil || n != 1 {
		t.Fatalf("movie removed after rejected refresh: %d, err = %v", n, err)
	}

	// The invalidated account is reported as disconnected without calling
	// upstream with an empty token.
	accounts, err := d.Accounts(ctx)
	if err != nil || len(accounts) != 1 || accounts[0].Connected {
		t.Fatalf("accounts after invalidation = %+v, err = %v", accounts, err)
	}
	if got := accountCalls.Load(); got != 0 {
		t.Fatalf("upstream account calls = %d, want 0", got)
	}

	// Once invalidated, later refreshes fail locally without reaching upstream.
	if err := d.refreshAccountTokens(ctx, "A"); !errors.Is(err, pan.ErrUnauthorized) {
		t.Fatalf("refresh after invalidation: err = %v", err)
	}
	if got := refreshCalls.Load(); got != 1 {
		t.Fatalf("refresh calls = %d, want 1", got)
	}

	// Signing in again replaces the credentials and restores access.
	if err := d.saveAccountTokens(ctx, "A", testTokens("relogin")); err != nil {
		t.Fatal(err)
	}
	source, ok, err := d.Mount(ctx, "A")
	if err != nil || !ok {
		t.Fatalf("mount after relogin: ok = %t, err = %v", ok, err)
	}
	session, err := d.OpenSource(ctx, source)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := session.List(ctx, source.Directory.ID, 0); err != nil {
		t.Fatalf("list after relogin: %v", err)
	}
}

// A refresh rejected after the user signed in again must not overwrite the new
// credentials or invalidate the account.
func TestRefreshRejectedAfterReloginKeepsNewCredentials(t *testing.T) {
	ctx := t.Context()
	started := make(chan struct{})
	release := make(chan struct{})
	client := &stubClient{
		refreshToken: func(context.Context, string) (pan.Tokens, error) {
			close(started)
			<-release
			return pan.Tokens{}, pan.ErrUnauthorized
		},
	}
	d := newTestDrive(t, client)
	if err := d.saveAccountTokens(ctx, "A", pan.Tokens{
		AccessToken:  "old-access",
		RefreshToken: "old-refresh",
		ExpiresAt:    time.Now().Add(time.Hour),
	}); err != nil {
		t.Fatal(err)
	}

	refreshed := make(chan error, 1)
	go func() { refreshed <- d.refreshAccountTokens(ctx, "A") }()
	<-started
	if err := d.saveAccountTokens(ctx, "A", testTokens("relogin")); err != nil {
		t.Fatal(err)
	}
	close(release)
	if err := <-refreshed; !errors.Is(err, pan.ErrUnauthorized) {
		t.Fatalf("refresh after relogin: err = %v", err)
	}
	got := testToken(t, d, "A")
	if got.AccessToken != "relogin-access" || got.RefreshToken != "relogin-refresh" {
		t.Fatalf("rejected refresh overwrote new credentials: %+v", got)
	}
}

// A session opened before invalidation must not commit after the credentials
// are cleared.
func TestInvalidAccountRejectsInFlightCommit(t *testing.T) {
	ctx := t.Context()
	client := &stubClient{
		refreshToken: func(context.Context, string) (pan.Tokens, error) {
			return pan.Tokens{}, pan.ErrUnauthorized
		},
	}
	d := newTestDrive(t, client)
	if err := d.saveAccountTokens(ctx, "A", pan.Tokens{
		AccessToken:  "old-access",
		RefreshToken: "old-refresh",
		ExpiresAt:    time.Now().Add(time.Hour),
	}); err != nil {
		t.Fatal(err)
	}
	mount := mountRecord{
		AccountID:        "A",
		LibraryDirectory: domain.LibraryDirectory{ID: "10", Name: "Movies", Path: "/Movies"},
	}
	if err := d.saveAccountMount(ctx, "A", mount); err != nil {
		t.Fatal(err)
	}
	source, ok, err := d.Mount(ctx, "A")
	if err != nil || !ok {
		t.Fatalf("mount: ok = %t, err = %v", ok, err)
	}
	session, err := d.OpenSource(ctx, source)
	if err != nil {
		t.Fatal(err)
	}

	if err := d.refreshAccountTokens(ctx, "A"); !errors.Is(err, pan.ErrUnauthorized) {
		t.Fatalf("refresh unauthorized: err = %v", err)
	}
	if err := session.CommitAccount(ctx, func(*ent.Tx) error { return nil }); !errors.Is(err, ErrSourceChanged) {
		t.Fatalf("commit after invalidation: err = %v", err)
	}
}

// A refresh that completes after the account was disconnected must not
// recreate it, and a mount for a removed account is rejected.
func TestRemovedAccountStaysRemoved(t *testing.T) {
	ctx := t.Context()
	var d *Drive
	client := &stubClient{
		refreshToken: func(ctx context.Context, _ string) (pan.Tokens, error) {
			// The user disconnects while the upstream refresh is in flight.
			if err := d.removeAccount(ctx, "A"); err != nil {
				t.Error(err)
			}
			return testTokens("rotated"), nil
		},
	}
	d = newTestDrive(t, client)
	if err := d.saveAccountTokens(ctx, "A", pan.Tokens{AccessToken: "old-access", RefreshToken: "old-refresh", ExpiresAt: time.Now()}); err != nil {
		t.Fatal(err)
	}

	if err := d.refreshAccountTokens(ctx, "A"); !errors.Is(err, pan.ErrUnauthorized) {
		t.Fatalf("refresh after disconnect: err = %v", err)
	}
	if rows, err := d.listAccounts(ctx); err != nil || len(rows) != 0 {
		t.Fatalf("account resurrected: %d rows, err = %v", len(rows), err)
	}
	mount := mountRecord{AccountID: "A", LibraryDirectory: domain.LibraryDirectory{ID: "10"}}
	if err := d.saveAccountMount(ctx, "A", mount); !errors.Is(err, pan.ErrUnauthorized) {
		t.Fatalf("mount for removed account: err = %v", err)
	}
}

func TestAccountsRetriesUnauthorizedThroughRefresh(t *testing.T) {
	ctx := t.Context()
	client := &stubClient{}
	d := newTestDrive(t, client)
	mountTestSource(t, d, client, testSource)
	var refreshed atomic.Int32
	client.refreshToken = func(context.Context, string) (pan.Tokens, error) {
		refreshed.Add(1)
		return testTokens("rotated"), nil
	}
	client.account = func(_ context.Context, token string) (pan.Account, error) {
		if token != "rotated-access" {
			return pan.Account{}, pan.ErrUnauthorized
		}
		return pan.Account{ID: testSource.AccountID, Name: "retried"}, nil
	}
	accounts, err := d.Accounts(ctx)
	if err != nil || len(accounts) != 1 || !accounts[0].Connected || accounts[0].Account == nil ||
		accounts[0].Account.Name != "retried" || refreshed.Load() != 1 {
		t.Fatalf("accounts=%+v refreshed=%d err=%v", accounts, refreshed.Load(), err)
	}
}

func TestAccountsPropagatesTransientFailure(t *testing.T) {
	ctx := t.Context()
	d, client := mountedTestDrive(t)
	sentinel := errors.New("temporary network failure")
	client.account = func(context.Context, string) (pan.Account, error) { return pan.Account{}, sentinel }
	accounts, err := d.Accounts(ctx)
	if accounts != nil || !errors.Is(err, sentinel) {
		t.Fatalf("accounts=%+v err=%v, want propagated error", accounts, err)
	}
}

func TestSaveAccountTokensInvalidatesCachedStatus(t *testing.T) {
	ctx := t.Context()
	d, client := mountedTestDrive(t)
	name := "first"
	client.account = func(context.Context, string) (pan.Account, error) {
		return pan.Account{ID: testSource.AccountID, Name: name}, nil
	}
	base := time.Now()
	d.now = func() time.Time { return base }
	if _, err := d.Accounts(ctx); err != nil {
		t.Fatal(err)
	}
	name = "relogin"
	if err := d.saveAccountTokens(ctx, testSource.AccountID, testTokens("relogin")); err != nil {
		t.Fatal(err)
	}
	status, err := d.AccountStatusFor(ctx, testSource.AccountID)
	if err != nil || status.Account == nil || status.Account.Name != "relogin" {
		t.Fatalf("status after relogin = %+v err=%v", status, err)
	}
}

func TestFailedStatusRefreshDropsStaleCache(t *testing.T) {
	ctx := t.Context()
	d, client := mountedTestDrive(t)
	sentinel := errors.New("temporary network failure")
	var fail atomic.Bool
	client.account = func(context.Context, string) (pan.Account, error) {
		if fail.Load() {
			return pan.Account{}, sentinel
		}
		return pan.Account{ID: testSource.AccountID, Name: "cached"}, nil
	}
	base := time.Now()
	d.now = func() time.Time { return base }
	if _, err := d.Accounts(ctx); err != nil {
		t.Fatal(err)
	}
	fail.Store(true)
	d.now = func() time.Time { return base.Add(accountStatusTTL + time.Second) }
	accounts, err := d.Accounts(ctx)
	if err != nil || len(accounts) != 1 || accounts[0].Account == nil || accounts[0].Account.Name != "cached" {
		t.Fatalf("stale accounts = %+v err=%v", accounts, err)
	}
	awaitCondition(t, func() bool {
		_, _, cached := d.accountStatusSnapshot(testSource.AccountID)
		return !cached
	})
	if accounts, err := d.Accounts(ctx); accounts != nil || !errors.Is(err, sentinel) {
		t.Fatalf("accounts after failed refresh = %+v err=%v", accounts, err)
	}
}

func TestAccountStatusForCoalescesConcurrentLoads(t *testing.T) {
	ctx := t.Context()
	client := &stubClient{}
	d := newTestDrive(t, client)
	mountTestSource(t, d, client, testSource)
	var calls atomic.Int32
	started := make(chan struct{})
	release := make(chan struct{})
	client.account = func(context.Context, string) (pan.Account, error) {
		if calls.Add(1) == 1 {
			close(started)
		}
		<-release
		return pan.Account{ID: testSource.AccountID, Name: "shared"}, nil
	}
	results := make(chan error, 2)
	for range 2 {
		go func() {
			status, err := d.AccountStatusFor(ctx, testSource.AccountID)
			if err != nil {
				results <- err
				return
			}
			if status.Account == nil || status.Account.Name != "shared" {
				results <- fmt.Errorf("status=%+v", status)
				return
			}
			results <- nil
		}()
	}
	await(t, started)
	close(release)
	for range 2 {
		if err := <-results; err != nil {
			t.Fatal(err)
		}
	}
	if calls.Load() != 1 {
		t.Fatalf("account calls = %d, want 1", calls.Load())
	}
}

func TestAccountsLoadConcurrently(t *testing.T) {
	ctx := t.Context()
	client := &stubClient{}
	d := newTestDrive(t, client)
	for _, id := range []string{"A", "B"} {
		if err := d.saveAccountTokens(ctx, id, testTokens(id)); err != nil {
			t.Fatal(err)
		}
	}
	var started atomic.Int32
	release := make(chan struct{})
	client.account = func(ctx context.Context, token string) (pan.Account, error) {
		if started.Add(1) == 2 {
			close(release)
		}
		select {
		case <-release:
		case <-time.After(2 * time.Second):
			return pan.Account{}, context.DeadlineExceeded
		}
		return pan.Account{ID: "user-" + token, Name: token}, nil
	}
	accounts, err := d.Accounts(ctx)
	if err != nil || len(accounts) != 2 || !accounts[0].Connected || !accounts[1].Connected ||
		accounts[0].Account == nil || accounts[0].Account.Name != "A-access" ||
		accounts[1].Account == nil || accounts[1].Account.Name != "B-access" {
		t.Fatalf("accounts=%+v err=%v", accounts, err)
	}
}

func TestAccountMutationsUseAccountCommitLock(t *testing.T) {
	tests := []struct {
		name   string
		mutate func(context.Context, *Drive) error
	}{
		{
			name: "save mount",
			mutate: func(ctx context.Context, d *Drive) error {
				return d.saveAccountMount(ctx, "A", mountRecord{
					AccountID:        "A",
					LibraryDirectory: domain.LibraryDirectory{ID: "10", Name: "Movies", Path: "/Movies"},
				})
			},
		},
		{
			name: "remove account",
			mutate: func(ctx context.Context, d *Drive) error {
				return d.removeAccount(ctx, "A")
			},
		},
		{
			name: "mark invalid",
			mutate: func(ctx context.Context, d *Drive) error {
				return d.markAccountInvalid(ctx, "A", "old-refresh")
			},
		},
		{
			name: "update tokens",
			mutate: func(ctx context.Context, d *Drive) error {
				return d.updateAccountTokens(ctx, "A", "old-refresh", testTokens("rotated"))
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx := t.Context()
			d := newTestDrive(t, &stubClient{})
			if err := d.saveAccountTokens(ctx, "A", pan.Tokens{
				AccessToken:  "old-access",
				RefreshToken: "old-refresh",
				ExpiresAt:    time.Now().Add(time.Hour),
			}); err != nil {
				t.Fatal(err)
			}

			lock := d.accountCommitLock("A")
			if err := lock.Lock(ctx); err != nil {
				t.Fatal(err)
			}
			locked := true
			defer func() {
				if locked {
					lock.Unlock()
				}
			}()

			started := make(chan struct{})
			done := make(chan error, 1)
			go func() {
				close(started)
				done <- tt.mutate(ctx, d)
			}()
			await(t, started)
			select {
			case err := <-done:
				t.Fatalf("mutation completed while account lock was held: %v", err)
			case <-time.After(30 * time.Millisecond):
			}

			lock.Unlock()
			locked = false
			select {
			case err := <-done:
				if err != nil {
					t.Fatalf("mutation failed after lock release: %v", err)
				}
			case <-time.After(2 * time.Second):
				t.Fatal("mutation did not resume after account lock release")
			}
		})
	}
}

func TestDriveCommitWaitsForAccountCommitLock(t *testing.T) {
	ctx := t.Context()
	d := newTestDrive(t, &stubClient{})
	lock := d.accountCommitLock("A")
	if err := lock.Lock(ctx); err != nil {
		t.Fatal(err)
	}
	locked := true
	defer func() {
		if locked {
			lock.Unlock()
		}
	}()

	done := make(chan error, 1)
	go func() {
		done <- d.Commit(ctx, func(*ent.Tx) error { return nil })
	}()
	select {
	case err := <-done:
		t.Fatalf("Drive.Commit completed while account lock was held: %v", err)
	case <-time.After(30 * time.Millisecond):
	}

	lock.Unlock()
	locked = false
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Drive.Commit failed after lock release: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Drive.Commit did not resume after account lock release")
	}
}

func TestAccountCommitsUseIndependentShards(t *testing.T) {
	ctx := t.Context()
	d := newTestDrive(t, &stubClient{})
	var ids []string
	for i := 0; len(ids) < 2; i++ {
		id := fmt.Sprintf("acct-%d", i)
		if len(ids) == 0 || accountCommitShard(id) != accountCommitShard(ids[0]) {
			ids = append(ids, id)
		}
	}
	for i, id := range ids {
		if err := d.saveAccountTokens(ctx, id, testTokens(id)); err != nil {
			t.Fatal(err)
		}
		if err := d.saveAccountMount(ctx, id, mountRecord{
			AccountID:        id,
			LibraryDirectory: domain.LibraryDirectory{ID: fmt.Sprintf("%d", 10+i), Name: "Movies", Path: "/Movies"},
		}); err != nil {
			t.Fatal(err)
		}
	}
	source, ok, err := d.Mount(ctx, ids[1])
	if err != nil || !ok {
		t.Fatalf("mount: ok = %t, err = %v", ok, err)
	}
	session, err := d.OpenSource(ctx, source)
	if err != nil {
		t.Fatal(err)
	}

	lock := d.accountCommitLock(ids[0])
	if err := lock.Lock(ctx); err != nil {
		t.Fatal(err)
	}
	defer lock.Unlock()

	done := make(chan error, 1)
	go func() {
		done <- session.Commit(ctx, func(*ent.Tx) error { return nil })
	}()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("commit for a different account blocked on the first account's shard")
	}
}

func TestSessionCommitsUseAccountCommitLock(t *testing.T) {
	for _, tt := range []struct {
		name string
		call func(context.Context, *accountSession, func(*ent.Tx) error) error
	}{
		{
			name: "commit",
			call: func(ctx context.Context, session *accountSession, fn func(*ent.Tx) error) error {
				return session.Commit(ctx, fn)
			},
		},
		{
			name: "commit account",
			call: func(ctx context.Context, session *accountSession, fn func(*ent.Tx) error) error {
				return session.CommitAccount(ctx, fn)
			},
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			ctx := t.Context()
			d := newTestDrive(t, &stubClient{})
			if err := d.saveAccountTokens(ctx, "A", testTokens("account")); err != nil {
				t.Fatal(err)
			}
			if err := d.saveAccountMount(ctx, "A", mountRecord{
				AccountID:        "A",
				LibraryDirectory: domain.LibraryDirectory{ID: "10", Name: "Movies", Path: "/Movies"},
			}); err != nil {
				t.Fatal(err)
			}
			source, ok, err := d.Mount(ctx, "A")
			if err != nil || !ok {
				t.Fatalf("mount: ok = %t, err = %v", ok, err)
			}
			opened, err := d.OpenSource(ctx, source)
			if err != nil {
				t.Fatal(err)
			}
			session, ok := opened.(*accountSession)
			if !ok {
				t.Fatalf("opened session type = %T, want *accountSession", opened)
			}

			lock := d.accountCommitLock("A")
			if err := lock.Lock(ctx); err != nil {
				t.Fatal(err)
			}
			locked := true
			defer func() {
				if locked {
					lock.Unlock()
				}
			}()

			started := make(chan struct{})
			done := make(chan error, 1)
			go func() {
				close(started)
				done <- tt.call(ctx, session, func(*ent.Tx) error { return nil })
			}()
			await(t, started)
			select {
			case err := <-done:
				t.Fatalf("session commit completed while account lock was held: %v", err)
			case <-time.After(30 * time.Millisecond):
			}

			lock.Unlock()
			locked = false
			select {
			case err := <-done:
				if err != nil {
					t.Fatalf("session commit failed after lock release: %v", err)
				}
			case <-time.After(2 * time.Second):
				t.Fatal("session commit did not resume after account lock release")
			}
		})
	}
}

func TestMountChangeWaitsForSessionCommit(t *testing.T) {
	ctx := t.Context()
	d := newTestDrive(t, &stubClient{})
	if err := d.saveAccountTokens(ctx, "A", testTokens("account")); err != nil {
		t.Fatal(err)
	}
	if err := d.saveAccountMount(ctx, "A", mountRecord{
		AccountID:        "A",
		LibraryDirectory: domain.LibraryDirectory{ID: "10", Name: "Movies", Path: "/Movies"},
	}); err != nil {
		t.Fatal(err)
	}
	source, ok, err := d.Mount(ctx, "A")
	if err != nil || !ok {
		t.Fatalf("mount: ok = %t, err = %v", ok, err)
	}
	session, err := d.OpenSource(ctx, source)
	if err != nil {
		t.Fatal(err)
	}

	entered := make(chan struct{})
	release := make(chan struct{})
	commitDone := make(chan error, 1)
	go func() {
		commitDone <- session.Commit(ctx, func(*ent.Tx) error {
			close(entered)
			<-release
			return nil
		})
	}()
	await(t, entered)

	mountDone := make(chan error, 1)
	go func() {
		mountDone <- d.saveAccountMount(ctx, "A", mountRecord{
			AccountID:        "A",
			LibraryDirectory: domain.LibraryDirectory{ID: "20", Name: "Shows", Path: "/Shows"},
		})
	}()
	select {
	case err := <-mountDone:
		t.Fatalf("mount changed while session commit was active: %v", err)
	case <-time.After(30 * time.Millisecond):
	}

	close(release)
	if err := <-commitDone; err != nil {
		t.Fatalf("session commit: %v", err)
	}
	if err := <-mountDone; err != nil {
		t.Fatalf("mount change: %v", err)
	}
	if err := session.Commit(ctx, func(*ent.Tx) error { return nil }); !errors.Is(err, ErrSourceChanged) {
		t.Fatalf("old session commit after mount change: err = %v, want ErrSourceChanged", err)
	}
}

func TestCloseWaitsForDetachedRefresh(t *testing.T) {
	ctx := t.Context()
	started := make(chan struct{})
	release := make(chan struct{})
	base := &stubClient{
		refreshToken: func(context.Context, string) (pan.Tokens, error) {
			close(started)
			<-release
			return testTokens("rotated"), nil
		},
	}
	client := &closeTrackingClient{stubClient: base}
	d := newTestDrive(t, base)
	d.providers[Provider115] = newQRProvider(client)
	if err := d.saveAccountTokens(ctx, "A", pan.Tokens{
		AccessToken:  "old-access",
		RefreshToken: "old-refresh",
		ExpiresAt:    time.Now(),
	}); err != nil {
		t.Fatal(err)
	}

	callerCtx, cancel := context.WithCancel(ctx)
	result := make(chan error, 1)
	go func() { result <- d.refreshAccountTokens(callerCtx, "A") }()
	await(t, started)
	cancel()
	if err := <-result; !errors.Is(err, context.Canceled) {
		t.Fatalf("refresh caller error = %v, want context.Canceled", err)
	}

	closed := make(chan struct{})
	go func() {
		d.Close()
		close(closed)
	}()
	select {
	case <-closed:
		t.Fatal("Close returned before detached refresh finished")
	case <-time.After(30 * time.Millisecond):
	}
	if client.closes.Load() != 0 {
		t.Fatal("client closed while detached refresh was still running")
	}

	close(release)
	await(t, closed)
	if client.closes.Load() != 1 {
		t.Fatalf("client closed %d times, want 1", client.closes.Load())
	}
	if got := testToken(t, d, "A"); got.AccessToken != "rotated-access" {
		t.Fatalf("refreshed token = %+v", got)
	}
}

func TestStartAccountRefreshSweepsImmediately(t *testing.T) {
	ctx := t.Context()
	started := make(chan struct{})
	var once sync.Once
	client := &stubClient{
		refreshToken: func(context.Context, string) (pan.Tokens, error) {
			once.Do(func() { close(started) })
			return testTokens("rotated"), nil
		},
	}
	d := newTestDrive(t, client)
	if err := d.saveAccountTokens(ctx, "A", pan.Tokens{
		AccessToken:  "old-access",
		RefreshToken: "old-refresh",
		ExpiresAt:    time.Now().Add(-time.Minute),
	}); err != nil {
		t.Fatal(err)
	}

	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	d.StartAccountRefresh(runCtx)
	d.StartAccountRefresh(runCtx)
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("initial account refresh did not run immediately")
	}
	awaitCondition(t, func() bool {
		tokens, err := d.accountToken(ctx, "A")
		return err == nil && tokens.AccessToken == "rotated-access"
	})
}
