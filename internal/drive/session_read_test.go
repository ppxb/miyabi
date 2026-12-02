package drive

import (
	"context"
	"errors"
	"testing"

	"github.com/ppxb/miyabi/internal/ent"
	"github.com/ppxb/miyabi/internal/pan"
)

func TestOpenSourceReads(t *testing.T) {
	d, client := mountedTestDrive(t)
	client.info = func(_ context.Context, _, id string) (pan.FileInfo, error) {
		return pan.FileInfo{File: pan.File{ID: id, Name: "video.mp4"}}, nil
	}
	sess, err := d.OpenSource(t.Context(), testSource)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := sess.List(t.Context(), testSource.Directory.ID, 0); err != nil {
		t.Fatal(err)
	}
	info, err := sess.Info(t.Context(), "f1")
	if err != nil || info.ID != "f1" {
		t.Fatalf("info = %+v err=%v", info, err)
	}
}

func TestReadUsesSingleAccountQuery(t *testing.T) {
	d, client := mountedTestDrive(t)
	client.info = func(_ context.Context, _, id string) (pan.FileInfo, error) {
		return pan.FileInfo{File: pan.File{ID: id, Name: "video.mp4"}}, nil
	}
	sess, err := d.OpenSource(t.Context(), testSource)
	if err != nil {
		t.Fatal(err)
	}
	queries := 0
	d.database.PanAccount.Intercept(ent.InterceptFunc(func(next ent.Querier) ent.Querier {
		return ent.QuerierFunc(func(ctx context.Context, query ent.Query) (ent.Value, error) {
			queries++
			return next.Query(ctx, query)
		})
	}))
	if _, err := sess.Info(t.Context(), "f1"); err != nil {
		t.Fatal(err)
	}
	if queries != 1 {
		t.Fatalf("read queried the account %d times, want 1", queries)
	}
}

func TestReadRejectsMountChangedDuringRequest(t *testing.T) {
	d, client := mountedTestDrive(t)
	client.list = func(ctx context.Context, _, _ string, _, _ int) (pan.FilePage, error) {
		if err := d.ClearDirectoryForAccount(ctx, testSource.AccountID); err != nil {
			t.Fatal(err)
		}
		return pan.FilePage{Files: []pan.File{{ID: "f1"}}}, nil
	}
	sess, err := d.OpenSource(t.Context(), testSource)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := sess.List(t.Context(), testSource.Directory.ID, 0); !errors.Is(err, ErrSourceChanged) {
		t.Fatalf("mount changed during read = %v, want ErrSourceChanged", err)
	}
}

func TestCommitRejectsChangedMount(t *testing.T) {
	d, _ := mountedTestDrive(t)
	sess, err := d.OpenSource(t.Context(), testSource)
	if err != nil {
		t.Fatal(err)
	}
	if err := d.ClearDirectoryForAccount(t.Context(), testSource.AccountID); err != nil {
		t.Fatal(err)
	}
	if err := sess.WithSource(t.Context(), func() error { return nil }); !errors.Is(err, ErrSourceChanged) {
		t.Fatalf("commit after unmount = %v, want ErrSourceChanged", err)
	}
}

func TestOpenSourceRejectsChangedMount(t *testing.T) {
	d, _ := mountedTestDrive(t)
	sess, err := d.OpenSource(t.Context(), testSource)
	if err != nil {
		t.Fatal(err)
	}
	if err := d.ClearDirectoryForAccount(t.Context(), testSource.AccountID); err != nil {
		t.Fatal(err)
	}
	if _, err := sess.List(t.Context(), testSource.Directory.ID, 0); !errors.Is(err, ErrSourceChanged) {
		t.Fatalf("read after unmount = %v, want ErrSourceChanged", err)
	}
}
