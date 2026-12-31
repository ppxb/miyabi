package offline

import (
	"errors"
	"testing"

	"github.com/ppxb/miyabi/internal/domain"
	"github.com/ppxb/miyabi/internal/ent"
	"github.com/ppxb/miyabi/internal/ent/file"
	"github.com/ppxb/miyabi/internal/ent/movie"
	"github.com/ppxb/miyabi/internal/ent/offlinedownload"
	"github.com/ppxb/miyabi/internal/ent/task"
	"github.com/ppxb/miyabi/internal/library/scrape"
	"github.com/ppxb/miyabi/internal/pan"
	"github.com/ppxb/miyabi/internal/tasks"
)

func TestOfflineProjectionUsesMovieIdentityAndExposesLibraryID(t *testing.T) {
	for _, test := range []struct {
		name    string
		code    string
		javdbID string
		phase   string
	}{
		{"same code", "ABP-001", "", "in_library"},
		{"same code with legacy id", "ABP-001", "other-movie", "in_library"},
		{"different code", "ABP-002", "", "downloaded"},
	} {
		t.Run(test.name, func(t *testing.T) {
			service, record, input, source := offlineFixture(t)
			ctx := t.Context()
			builder := service.database.Movie.Create().SetCode(test.code)
			local := builder.SaveX(ctx)
			service.database.File.Create().SetFileID("video").SetName("video.mp4").SetSize(1).
				SetAccountID(source.AccountID).SetRootID(source.Directory.ID).SetMovie(local).SaveX(ctx)
			input.FileIds = []string{"video"}
			record = service.database.OfflineDownload.UpdateOneID(record.ID).SetFileIds(input.FileIds).SetStatus(offlinedownload.StatusDone).SaveX(ctx)
			result, err := service.submission(ctx, record, &source)
			if err != nil || result.Phase != test.phase {
				t.Fatalf("wrong offline identity: %#v, %v", result, err)
			}
			wantID := 0
			if test.phase == "in_library" {
				wantID = local.ID
			}
			if result.LibraryID != wantID {
				t.Fatalf("library ID = %d, want %d", result.LibraryID, wantID)
			}
		})
	}
}

func TestOfflineProjectionMatchesManualLinkByFileIndex(t *testing.T) {
	service, record, _, source := offlineFixture(t)
	ctx := t.Context()
	local := service.database.Movie.Create().SetCode("ABP-001").SaveX(ctx)
	service.database.File.Create().SetFileID("video").SetName("ABP-001.mp4").SetSize(1).
		SetAccountID(source.AccountID).SetRootID(source.Directory.ID).SetMovie(local).SaveX(ctx)
	record = service.database.OfflineDownload.UpdateOneID(record.ID).SetCode("").
		SetFileIds([]string{"video"}).SetStatus(offlinedownload.StatusDone).SaveX(ctx)
	result, err := service.submission(ctx, record, &source)
	if err != nil || result.Phase != "in_library" || result.LibraryID != local.ID || result.CanSwitch {
		t.Fatalf("manual offline projection = %#v, %v", result, err)
	}
}

func TestOfflineCompletionAndTargetedScanCommitTogether(t *testing.T) {
	service, record, _, source := offlineFixture(t)
	ctx := t.Context()
	sess, err := service.drive.OpenSource(ctx, source)
	if err != nil {
		t.Fatal(err)
	}
	rollback := errors.New("fixture rollback")
	err = ent.WithTx(ctx, service.database, func(tx *ent.Tx) error {
		if err := service.completeTask(ctx, tx, record, "download-folder", &source); err != nil {
			return err
		}
		return rollback
	})
	if !errors.Is(err, rollback) {
		t.Fatalf("rollback: %v", err)
	}
	unchanged, err := service.database.OfflineDownload.Get(ctx, record.ID)
	if err != nil {
		t.Fatal(err)
	}
	if unchanged.Status != offlinedownload.StatusRunning {
		t.Fatal("completion escaped rollback")
	}
	if count, err := service.database.Task.Query().Where(task.TypeEQ("scan")).Count(ctx); err != nil || count != 1 {
		t.Fatalf("scan escaped rollback: count=%d err=%v", count, err)
	}
	if err := updateTestTask(service, ctx, sess, record, pan.OfflineTask{Status: 2, FileID: "download-folder"}); err != nil {
		t.Fatal(err)
	}
	done, err := service.database.OfflineDownload.Get(ctx, record.ID)
	if err != nil {
		t.Fatal(err)
	}
	saved := *done

	if done.Status != offlinedownload.StatusDone || saved.ScanTaskID == 0 {
		t.Fatalf("completion: %#v %#v", done, saved)
	}
	scanTask, err := service.database.Task.Get(ctx, saved.ScanTaskID)
	if err != nil {
		t.Fatal(err)
	}
	target, err := tasks.DecodePayload[domain.ScanPayload](scanTask.Payload)
	if err != nil {
		t.Fatal(err)
	}
	if target.TargetID != "download-folder" || target.OfflineTaskID != record.ID || target.Source.AccountID != source.AccountID || target.Source.Directory.ID != source.Directory.ID ||
		target.Code != saved.Code {
		t.Fatalf("scan scope: %#v", target)
	}
	if count, err := service.database.Task.Query().Where(task.TypeEQ("scan")).Count(ctx); err != nil || count != 2 {
		t.Fatalf("targeted scan count=%d err=%v", count, err)
	}
	if err := updateTestTask(service, ctx, sess, done, pan.OfflineTask{Status: 2, FileID: "download-folder"}); err != nil {
		t.Fatal(err)
	}
	if count, err := service.database.Task.Query().Where(task.TypeEQ("scan")).Count(ctx); err != nil || count != 2 {
		t.Fatalf("completion duplicated scan: count=%d err=%v", count, err)
	}
}

func TestOfflineActionDependsOnCurrentFilesRatherThanDownloadHistory(t *testing.T) {
	service, record, _, source := offlineFixture(t)
	ctx := t.Context()
	sess, err := service.drive.OpenSource(ctx, source)
	if err != nil {
		t.Fatal(err)
	}
	if err := updateTestTask(service, ctx, sess, record, pan.OfflineTask{Status: 2, FileID: "video-1"}); err != nil {
		t.Fatal(err)
	}
	record, err = service.database.OfflineDownload.Get(ctx, record.ID)
	if err != nil {
		t.Fatal(err)
	}
	input := *record

	state, err := service.submission(ctx, record, &source)
	if err != nil || state.Phase != "processing" {
		t.Fatalf("processing: %#v %v", state, err)
	}
	if err := service.tasks.Queue().Finish(ctx, input.ScanTaskID, nil); err != nil {
		t.Fatal(err)
	}
	record.FileIds = []string{"video-1"}
	state, err = service.submission(ctx, record, &source)
	if err != nil || state.Phase != "available" {
		t.Fatalf("history without file: %#v %v", state, err)
	}
	movieRecord, err := service.database.Movie.Create().SetCode(input.Code).Save(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := service.database.File.Create().SetFileID("video-1").SetName("ABP-001.mp4").SetSize(1).
		SetAccountID(source.AccountID).SetRootID(source.Directory.ID).SetMovieID(movieRecord.ID).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	state, err = service.submission(ctx, record, &source)
	if err != nil || state.Phase != "in_library" {
		t.Fatalf("indexed file: %#v %v", state, err)
	}
	other := source
	other.Directory.ID = "another-root"
	state, err = service.submission(ctx, record, &other)
	if err != nil || state.Phase != "available" {
		t.Fatalf("other root: %#v %v", state, err)
	}
	if _, err := service.database.File.Delete().Where(file.FileIDEQ("video-1")).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	state, err = service.submission(ctx, record, &source)
	if err != nil || state.Phase != "available" {
		t.Fatalf("deleted file: %#v %v", state, err)
	}
}

func TestOfflineActivityUsesFileIndexWhenScanIsMissing(t *testing.T) {
	service, running, input, source := offlineFixture(t)
	ctx := t.Context()
	input.Hash, input.InfoHash = offlineHashA, offlineHashA
	history := createDownload(service.database, input).SetStatus(offlinedownload.StatusDone).
		SetFileID("folder").SetFileIds([]string{"video"}).SetScanTaskID(999).SaveX(ctx)

	assertPhase := func(phase string, libraryID int) {
		t.Helper()
		activity, err := service.Activity(ctx)
		if err != nil || len(activity.Tasks) != 2 {
			t.Fatalf("mixed activity: %+v, %v", activity, err)
		}
		got, active := activity.Tasks[0], activity.Tasks[1]
		if active.TaskID != running.ID || active.Phase != "downloading" {
			t.Fatalf("running download changed: %+v", active)
		}
		if got.TaskID != history.ID || got.ScanTaskID != history.ScanTaskID || got.Processing ||
			got.Phase != phase || got.LibraryID != libraryID {
			t.Fatalf("want %s with library ID %d, got %+v", phase, libraryID, got)
		}
	}
	assertPhase("available", 0)
	video := service.database.File.Create().SetFileID("video").SetName("video.mp4").SetSize(1).
		SetAccountID(source.AccountID).SetRootID(source.Directory.ID).SaveX(ctx)
	assertPhase("downloaded", 0)
	film := service.database.Movie.Create().SetCode(input.Code).SaveX(ctx)
	video.Update().SetMovieID(film.ID).ExecX(ctx)
	assertPhase("in_library", film.ID)
}

func TestOfflineAddDistinguishesPendingAndMissingScan(t *testing.T) {
	r := newRecoveryRig(t)
	ctx := t.Context()
	original := r.add(offlineHashA)
	r.s.database.OfflineDownload.UpdateOneID(original.ID).SetStatus(offlinedownload.StatusDone).
		SetProgress(100).SetFileID("folder").ExecX(ctx)

	pending, err := r.s.AddForAccount(ctx, original.AccountID, "", original.Code, offlineHashA)
	if err != nil || pending.TaskID != original.ID || !pending.Processing || len(r.events) != 1 {
		t.Fatalf("expected pending scan to block resubmission: %+v, %v", pending, err)
	}
	const missingScanID = 999
	r.s.database.OfflineDownload.UpdateOneID(original.ID).SetScanTaskID(missingScanID).ExecX(ctx)
	added, err := r.s.AddForAccount(ctx, original.AccountID, "", original.Code, offlineHashA)
	if err != nil || added.TaskID == 0 || added.TaskID == original.ID || len(r.events) != 2 {
		t.Fatalf("expected new submission after missing scan: %+v, %v", added, err)
	}
	if saved := r.s.database.OfflineDownload.GetX(ctx, original.ID); saved.ScanTaskID != missingScanID {
		t.Fatalf("historical scan reference changed to %d", saved.ScanTaskID)
	}
}

func TestCompletedOfflineTaskDefersScanForAnotherMount(t *testing.T) {
	service, record, input, source := offlineFixture(t)
	sess, err := service.drive.OpenSource(t.Context(), source)
	if err != nil {
		t.Fatal(err)
	}
	mountSource(t, service.drive, stubOf(t, service.drive), domain.LibrarySource{
		AccountID: source.AccountID, Directory: domain.LibraryDirectory{ID: "another-root", Name: "Another", Path: "/Another"},
	})
	if err := updateTestTask(service, t.Context(), sess, record, pan.OfflineTask{Status: 2, FileID: "download-folder"}); err != nil {
		t.Fatal(err)
	}
	record, err = service.database.OfflineDownload.Get(t.Context(), record.ID)
	if err != nil {
		t.Fatal(err)
	}
	saved := *record

	if saved.ScanTaskID != 0 || saved.DirectoryID != input.DirectoryID || saved.FileID != "download-folder" {
		t.Fatalf("unexpected scan or changed source: %#v", saved)
	}
}

func TestOfflineActivityKeepsLatestTasksInCurrentSource(t *testing.T) {
	service, original, input, source := offlineFixture(t)
	ctx := t.Context()
	var latest int
	for _, change := range []func(*ent.OfflineDownload){
		func(payload *ent.OfflineDownload) { payload.Code = "ABP-002" },
		func(payload *ent.OfflineDownload) { payload.DirectoryID = "another-root" },
		func(payload *ent.OfflineDownload) { payload.AccountID = "another-account" },
	} {
		payload := input
		change(&payload)

		record, err := createDownload(service.database, payload).SetStatus(offlinedownload.StatusRunning).Save(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if payload.Code == "ABP-002" {
			latest = record.ID
		}
	}
	activity, err := service.Activity(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if activity.Source == nil || *activity.Source != source || len(activity.Tasks) != 1 {
		t.Fatalf("activity scope: %+v", activity)
	}
	current := activity.Tasks[0]
	if current.TaskID != latest || current.TaskID == original.ID || current.Code != "ABP-002" ||
		current.AccountID != source.AccountID ||
		current.DirectoryID != source.Directory.ID || current.Phase != "downloading" {
		t.Fatalf("latest task: %+v", current)
	}
	mountSource(t, service.drive, stubOf(t, service.drive), domain.LibrarySource{
		AccountID: source.AccountID, Directory: domain.LibraryDirectory{ID: "empty-root", Name: "Empty", Path: "/Empty"},
	})
	activity, err = service.Activity(ctx)
	if err != nil || activity.Source == nil || activity.Source.Directory.ID != "empty-root" || len(activity.Tasks) != 0 {
		t.Fatalf("changed source: %+v err=%v", activity, err)
	}
}

func TestOfflineActivitySeparatesLibraryEntryFromArtworkAndRechecksFiles(t *testing.T) {
	service, download, input, source := offlineFixture(t)
	ctx := t.Context()
	sess, err := service.drive.OpenSource(ctx, source)
	if err != nil {
		t.Fatal(err)
	}
	if err := updateTestTask(service, ctx, sess, download, pan.OfflineTask{Status: 2, FileID: "download-folder"}); err != nil {
		t.Fatal(err)
	}
	download, err = service.database.OfflineDownload.Get(ctx, download.ID)
	if err != nil {
		t.Fatal(err)
	}
	input = *download

	infos, err := service.library.Workflows(ctx, []*ent.Task{service.database.Task.GetX(ctx, input.ScanTaskID)})
	if err != nil {
		t.Fatal(err)
	}
	scanInfo := infos[0]
	if err != nil || scanInfo.OfflineTaskID != download.ID {
		t.Fatalf("download scan identity: %+v err=%v", scanInfo, err)
	}
	film, err := service.database.Movie.Create().SetCode(input.Code).SetScrapeStatus(movie.ScrapeStatusDone).Save(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"unmatched-video", "matched-video"} {
		create := service.database.File.Create().SetFileID(id).SetName(id + ".mp4").SetSize(1).
			SetAccountID(source.AccountID).SetRootID(source.Directory.ID)
		if id == "matched-video" {
			create.SetMovieID(film.ID)
		}
		if err := create.Exec(ctx); err != nil {
			t.Fatal(err)
		}
	}
	input.FileIds = []string{"unmatched-video", "matched-video"}
	if err := service.database.OfflineDownload.UpdateOneID(download.ID).SetFileIds(input.FileIds).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	metadata, err := tasks.EncodePayload(scrape.MetadataPayload{Source: source, ScanTaskID: input.ScanTaskID, MovieID: film.ID})
	if err != nil {
		t.Fatal(err)
	}
	scrapeTask, err := service.database.Task.Create().SetType("scrape").SetStatus(task.StatusRunning).SetPayload(metadata).Save(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := service.tasks.Queue().Finish(ctx, input.ScanTaskID, nil); err != nil {
		t.Fatal(err)
	}
	assertPhase := func(want string, processing bool) {
		t.Helper()
		activity, err := service.Activity(ctx)
		if err != nil || len(activity.Tasks) != 1 || activity.Tasks[0].Phase != want ||
			activity.Tasks[0].Processing != processing || activity.Tasks[0].ScanTaskID != input.ScanTaskID {
			t.Fatalf("want %s, activity=%+v err=%v", want, activity, err)
		}
	}
	assertPhase("in_library", true)
	if err := service.tasks.Queue().Finish(ctx, scrapeTask.ID, nil); err != nil {
		t.Fatal(err)
	}
	assertPhase("in_library", false)
	if _, err := service.database.File.Delete().Where(file.FileIDEQ("matched-video")).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	assertPhase("downloaded", false)
	if _, err := service.database.File.Delete().Where(file.FileIDEQ("unmatched-video")).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	assertPhase("available", false)
}
