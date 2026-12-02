package drive

import (
	"context"
	"sync/atomic"
	"testing"

	"github.com/ppxb/miyabi/internal/domain"
	"github.com/ppxb/miyabi/internal/ent"
)

func TestMountsCacheFollowsMountVersion(t *testing.T) {
	ctx := t.Context()
	d := newTestDrive(t, &stubClient{})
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
	var queries atomic.Int64
	d.database.PanAccount.Intercept(ent.InterceptFunc(func(next ent.Querier) ent.Querier {
		return ent.QuerierFunc(func(ctx context.Context, query ent.Query) (ent.Value, error) {
			queries.Add(1)
			return next.Query(ctx, query)
		})
	}))
	first, err := d.Mounts(ctx)
	if err != nil || len(first) != 1 || first[0].Directory.ID != "10" {
		t.Fatalf("first mounts = %#v, %v", first, err)
	}
	second, err := d.Mounts(ctx)
	if err != nil || len(second) != 1 {
		t.Fatalf("cached mounts = %#v, %v", second, err)
	}
	if queries.Load() != 1 {
		t.Fatalf("mount list was queried %d times, want 1", queries.Load())
	}
	mount.LibraryDirectory = domain.LibraryDirectory{ID: "20", Name: "New", Path: "/New"}
	if err := d.saveAccountMount(ctx, "A", mount); err != nil {
		t.Fatal(err)
	}
	changed, err := d.Mounts(ctx)
	if err != nil || len(changed) != 1 || changed[0].Directory.ID != "20" {
		t.Fatalf("changed mounts = %#v, %v", changed, err)
	}
	if queries.Load() != 2 {
		t.Fatalf("mount list was queried %d times after the change, want 2", queries.Load())
	}
	if err := d.removeAccount(ctx, "A"); err != nil {
		t.Fatal(err)
	}
	removed, err := d.Mounts(ctx)
	if err != nil || len(removed) != 0 {
		t.Fatalf("mounts after disconnect = %#v, %v", removed, err)
	}
	if queries.Load() != 3 {
		t.Fatalf("mount list was queried %d times after disconnect, want 3", queries.Load())
	}
}
