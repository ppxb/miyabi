package drive

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/ppxb/miyabi/internal/domain"
	"github.com/ppxb/miyabi/internal/pan"
)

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
	if session.Source().AccountID != "A" || session.Source().Directory.ID != "10" {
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
