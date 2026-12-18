package scan

import (
	"testing"

	"github.com/ppxb/miyabi/internal/database"
	"github.com/ppxb/miyabi/internal/domain"
	"github.com/ppxb/miyabi/internal/ent"
	"github.com/ppxb/miyabi/internal/pan"
	"github.com/ppxb/miyabi/internal/tasks"
)

func TestNotifyAfterCommitPublishesEveryChangeBit(t *testing.T) {
	store, err := database.Open(t.Context(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	svc := tasks.NewService(store.Client, tasks.NewRegistry())
	run := scanRun{scanner: &Scanner{tasksSvc: svc}}
	before := svc.Revisions()
	if err := ent.WithTx(t.Context(), store.Client, func(tx *ent.Tx) error {
		run.notifyAfterCommit(tx, tasks.ChangeLibrary|tasks.ChangeOffline, false)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	after := svc.Revisions()
	if after.Library != before.Library+1 || after.Offline != before.Offline+1 ||
		after.Monitor != before.Monitor || after.Subscriptions != before.Subscriptions {
		t.Fatalf("combined change revisions = %+v, before %+v", after, before)
	}
}

func TestProcessScanPagePublishesCombinedLibraryAndOfflineChanges(t *testing.T) {
	store, err := database.Open(t.Context(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	svc := tasks.NewService(store.Client, tasks.NewRegistry())
	ctx := t.Context()
	source := domain.LibrarySource{AccountID: "100", Directory: domain.LibraryDirectory{ID: "10", Name: "Movies", Path: "/Movies"}}
	offline := store.Client.OfflineDownload.Create().SetCode("ABC-001").
		SetHash("fixture-hash").SetInfoHash("fixture-hash").
		SetAccountID(source.AccountID).SetDirectoryID(source.Directory.ID).
		SetFileID("").SetFileIds(nil).SetScanTaskID(0).SetAwaitingLocation(false).SaveX(ctx)
	job := store.Client.Task.Create().SetType(tasks.KindScan.String()).SaveX(ctx)
	payload := domain.ScanPayload{Source: source, ScanID: "scan-1", OfflineTaskID: offline.ID}
	video := IdentifyVideo(pan.File{ID: "video-1", ParentID: "10", Name: "ABC-001.mp4", Size: domain.MinVideoSize})
	before := svc.Revisions()
	if err := ProcessScanPage(ctx, store.Client, job.ID, "/Movies", []Video{video}, &payload, nil, svc); err != nil {
		t.Fatal(err)
	}
	after := svc.Revisions()
	if after.Library != before.Library+1 || after.Offline != before.Offline+1 {
		t.Fatalf("scan page revisions = %+v, before %+v", after, before)
	}
}
