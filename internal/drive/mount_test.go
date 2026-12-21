package drive

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/ppxb/miyabi/internal/domain"
	"github.com/ppxb/miyabi/internal/pan"
)

func TestSelectAndClearDirectoryPerAccount(t *testing.T) {
	d, _ := mountedTestDrive(t)
	source, ok, err := d.Mount(t.Context(), testSource.AccountID)
	if err != nil || !ok || source != testSource {
		t.Fatalf("mount = %+v ok=%t err=%v", source, ok, err)
	}
	mounts, err := d.Mounts(t.Context())
	if err != nil || len(mounts) != 1 || mounts[0] != testSource {
		t.Fatalf("mounts = %+v err=%v", mounts, err)
	}
	if err := d.ClearDirectoryForAccount(t.Context(), testSource.AccountID); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := d.Mount(t.Context(), testSource.AccountID); err != nil {
		t.Fatal(err)
	} else if ok {
		t.Fatal("clear kept the mount")
	}
	if mounts, err := d.Mounts(t.Context()); err != nil || len(mounts) != 0 {
		t.Fatalf("mounts after clear = %+v err=%v", mounts, err)
	}
}

func TestSelectDirectoryRequiresLogin(t *testing.T) {
	client := &stubClient{}
	d := newTestDrive(t, client)
	_, err := d.SelectDirectoryForAccount(t.Context(), testSource.AccountID, "10")
	if !errors.Is(err, pan.ErrUnauthorized) {
		t.Fatalf("select without login error = %v, want unauthorized", err)
	}
}

func TestSelectDirectoryForAccountIndependent(t *testing.T) {
	client := &stubClient{}
	d := newTestDrive(t, client)
	client.account = func(_ context.Context, token string) (pan.Account, error) {
		if token == "a-access" {
			return pan.Account{ID: "A"}, nil
		}
		return pan.Account{ID: "B"}, nil
	}
	// Log two accounts in (persist tokens into the account registry).
	for _, id := range []string{"A", "B"} {
		tokens := pan.Tokens{AccessToken: string(id) + "-access", RefreshToken: string(id) + "-refresh", ExpiresAt: futureTime()}
		if err := d.saveAccountTokens(t.Context(), id, tokens); err != nil {
			t.Fatal(err)
		}
	}
	selectTestDirectory(t, d, client, "A", domain.LibraryDirectory{ID: "10", Name: "A", Path: "/A"})
	selectTestDirectory(t, d, client, "B", domain.LibraryDirectory{ID: "20", Name: "B", Path: "/B"})
	if source, ok, err := d.Mount(t.Context(), "A"); err != nil || !ok || source.Directory.ID != "10" {
		t.Fatalf("account A mount = %+v ok=%t err=%v", source, ok, err)
	}
	if source, ok, err := d.Mount(t.Context(), "B"); err != nil || !ok || source.Directory.ID != "20" {
		t.Fatalf("account B mount = %+v ok=%t err=%v", source, ok, err)
	}
}

func TestSetMountsForAccountMountsMultipleDirectories(t *testing.T) {
	ctx := t.Context()
	client := &stubClient{}
	d := newTestDrive(t, client)
	if err := d.saveAccountTokens(ctx, "A", testTokens("account")); err != nil {
		t.Fatal(err)
	}
	movies := domain.LibraryDirectory{ID: "10", Name: "Movies", Path: "/Movies"}
	shows := domain.LibraryDirectory{ID: "20", Name: "Shows", Path: "/Shows"}
	client.list = func(_ context.Context, _, id string, _, _ int) (pan.FilePage, error) {
		switch id {
		case movies.ID:
			return directoryPage(movies), nil
		case shows.ID:
			return directoryPage(shows), nil
		}
		return pan.FilePage{}, nil
	}
	directories, err := d.SetMountsForAccount(ctx, "A", []string{movies.ID, shows.ID, movies.ID})
	if err != nil {
		t.Fatal(err)
	}
	if len(directories) != 2 || directories[0] != movies || directories[1] != shows {
		t.Fatalf("directories = %+v", directories)
	}
	mounts, err := d.Mounts(ctx)
	if err != nil || len(mounts) != 2 || mounts[0].Directory != movies || mounts[1].Directory != shows {
		t.Fatalf("mounts = %+v err=%v", mounts, err)
	}
	if source, ok, err := d.MountFor(ctx, "A", shows.ID); err != nil || !ok || source.Directory != shows || source.Provider != Provider115 {
		t.Fatalf("MountFor(Shows) = %+v ok=%t err=%v", source, ok, err)
	}
	if _, ok, err := d.MountFor(ctx, "A", "missing"); err != nil || ok {
		t.Fatalf("MountFor(missing) ok=%t err=%v", ok, err)
	}

	// Removing one directory keeps the other mounted.
	directories, err = d.SetMountsForAccount(ctx, "A", []string{movies.ID})
	if err != nil || len(directories) != 1 || directories[0] != movies {
		t.Fatalf("single directory = %+v err=%v", directories, err)
	}
	if _, ok, err := d.MountFor(ctx, "A", shows.ID); err != nil || ok {
		t.Fatalf("removed directory still mounted: ok=%t err=%v", ok, err)
	}
	if mounts, err := d.Mounts(ctx); err != nil || len(mounts) != 1 || mounts[0].Directory != movies {
		t.Fatalf("mounts after removal = %+v err=%v", mounts, err)
	}
	// Directories that stay mounted are not listed upstream again.
	client.list = func(context.Context, string, string, int, int) (pan.FilePage, error) {
		t.Fatal("existing mount was validated upstream again")
		return pan.FilePage{}, nil
	}
	if directories, err := d.SetMountsForAccount(ctx, "A", []string{movies.ID}); err != nil || len(directories) != 1 || directories[0] != movies {
		t.Fatalf("unchanged directory = %+v err=%v", directories, err)
	}
}

type resolverStub struct {
	*stubClient
	mu       sync.Mutex
	resolved []string
}

func (c *resolverStub) ResolveDirectory(_ context.Context, _, directoryID string) (pan.DirectoryInfo, error) {
	if directoryID == "10" {
		time.Sleep(20 * time.Millisecond)
	}
	c.mu.Lock()
	c.resolved = append(c.resolved, directoryID)
	c.mu.Unlock()
	name := "Resolved" + directoryID
	return pan.DirectoryInfo{Name: name, Path: []pan.Directory{{ID: directoryID, Name: name}}}, nil
}

func TestSetMountsForAccountResolvesDirectoriesWithoutListing(t *testing.T) {
	ctx := t.Context()
	base := &stubClient{}
	base.list = func(context.Context, string, string, int, int) (pan.FilePage, error) {
		t.Error("mount resolution listed directory contents")
		return pan.FilePage{}, nil
	}
	client := &resolverStub{stubClient: base}
	d := newTestDrive(t, client)
	if err := d.saveAccountTokens(ctx, "A", testTokens("account")); err != nil {
		t.Fatal(err)
	}
	directories, err := d.SetMountsForAccount(ctx, "A", []string{"20", "10"})
	if err != nil {
		t.Fatal(err)
	}
	if len(directories) != 2 || directories[0].ID != "20" || directories[1].ID != "10" {
		t.Fatalf("directories = %+v", directories)
	}
	if directories[0].Path != "/Resolved20" || directories[1].Name != "Resolved10" {
		t.Fatalf("resolved metadata = %+v", directories)
	}
	client.mu.Lock()
	defer client.mu.Unlock()
	if len(client.resolved) != 2 {
		t.Fatalf("resolved directory IDs = %v", client.resolved)
	}
}

func TestReplaceMountsRejectsRemovedAccount(t *testing.T) {
	ctx := t.Context()
	d := newTestDrive(t, &stubClient{})
	err := d.replaceAccountMounts(ctx, "A", Provider115, []mountRecord{{
		AccountID:        "A",
		Provider:         Provider115,
		LibraryDirectory: domain.LibraryDirectory{ID: "10", Name: "Movies", Path: "/Movies"},
	}})
	if !errors.Is(err, pan.ErrUnauthorized) {
		t.Fatalf("replace mounts for removed account: err = %v, want unauthorized", err)
	}
	if mounts, err := d.Mounts(ctx); err != nil || len(mounts) != 0 {
		t.Fatalf("orphan mounts = %+v err=%v", mounts, err)
	}
}

func TestSetMountsForAccountRejectsNestedDirectories(t *testing.T) {
	ctx := t.Context()
	client := &stubClient{}
	d := newTestDrive(t, client)
	if err := d.saveAccountTokens(ctx, "A", testTokens("account")); err != nil {
		t.Fatal(err)
	}
	parent := domain.LibraryDirectory{ID: "10", Name: "Movies", Path: "/Movies"}
	child := domain.LibraryDirectory{ID: "11", Name: "HD", Path: "/Movies/HD"}
	client.list = func(_ context.Context, _, id string, _, _ int) (pan.FilePage, error) {
		switch id {
		case parent.ID:
			return directoryPage(parent), nil
		case child.ID:
			return directoryPage(child), nil
		}
		return pan.FilePage{}, nil
	}
	if _, err := d.SetMountsForAccount(ctx, "A", []string{parent.ID, child.ID}); !domain.IsKind(err, domain.KindInvalid) {
		t.Fatalf("nested mounts error = %v, want invalid", err)
	}
	if mounts, err := d.Mounts(ctx); err != nil || len(mounts) != 0 {
		t.Fatalf("nested mounts persisted: %+v err=%v", mounts, err)
	}
}
