package offline

import (
	"bytes"
	"context"
	"fmt"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/ppxb/miyabi/internal/domain"
	"github.com/ppxb/miyabi/internal/domain/download"
	"github.com/ppxb/miyabi/internal/drive"
	"github.com/ppxb/miyabi/internal/ent"
	"github.com/ppxb/miyabi/internal/ent/offlinedownload"
)

func TestOfflineHistoryLoadsOnlyLatestTasksAndRetainsOldDownloads(t *testing.T) {
	service, pending, input, _ := offlineFixture(t)
	ctx := t.Context()
	service.database.OfflineDownload.UpdateOne(pending).SetProgress(17).ExecX(ctx)
	var latestID int
	for version := range 4 {
		var jobs []*ent.OfflineDownloadCreate
		for number := range 50 {
			payload := input
			payload.Hash, payload.InfoHash = fmt.Sprintf("history-%d", number), fmt.Sprintf("history-%d", number)
			jobs = append(jobs, createDownload(service.database, payload).SetStatus(offlinedownload.StatusDone).
				SetProgress(100))
		}
		records := service.database.OfflineDownload.CreateBulk(jobs...).SaveX(ctx)
		if version == 3 {
			latestID = records[len(records)-1].ID
		}
	}
	rowsRead := 0
	service.database.OfflineDownload.Intercept(ent.InterceptFunc(func(next ent.Querier) ent.Querier {
		return ent.QuerierFunc(func(ctx context.Context, query ent.Query) (ent.Value, error) {
			value, err := next.Query(ctx, query)
			if records, ok := value.([]*ent.OfflineDownload); ok {
				rowsRead += len(records)
			}
			return value, err
		})
	}))
	activity, err := service.Activity(ctx)
	records := activity.Tasks
	if err != nil || len(records) != 51 || rowsRead != 51 || records[0].TaskID != latestID {
		t.Fatalf("history was hydrated or limited before grouping: %d records, %d rows, %v", len(records), rowsRead, err)
	}
	old := records[len(records)-1]
	if old.TaskID != pending.ID || old.Status != string(offlinedownload.StatusRunning) || old.Progress != 17 || old.Phase != "downloading" {
		t.Fatalf("old download disappeared behind completed history: %#v", old)
	}
}

func TestOfflineHistoryScopesDirectoryAndAccountBeforeGrouping(t *testing.T) {
	service, original, input, _ := offlineFixture(t)
	for _, change := range []func(*ent.OfflineDownload){
		func(payload *ent.OfflineDownload) { payload.DirectoryID = "other-directory" },
		func(payload *ent.OfflineDownload) { payload.AccountID = "other-account" },
	} {
		payload := input
		change(&payload)
		createDownload(service.database, payload).SetStatus(offlinedownload.StatusDone).ExecX(t.Context())
	}
	activity, err := service.Activity(t.Context())
	records := activity.Tasks
	if err != nil || len(records) != 1 || records[0].TaskID != original.ID {
		t.Fatalf("newer foreign task hid the movie's download: %#v, %v", records, err)
	}
}

func TestOfflineActivityLimitsFinishedHistory(t *testing.T) {
	service, pending, input, _ := offlineFixture(t)
	ctx := t.Context()
	awaitingPayload := input
	awaitingPayload.Hash, awaitingPayload.InfoHash = "awaiting-location", "awaiting-location"
	awaiting, err := createDownload(service.database, awaitingPayload).SetStatus(offlinedownload.StatusDone).
		SetAwaitingLocation(true).Save(ctx)
	if err != nil {
		t.Fatal(err)
	}
	dropped := make(map[int]bool)
	var latest int
	for number := range activityHistoryLimit + 5 {
		payload := input
		payload.Hash, payload.InfoHash = fmt.Sprintf("finished-%d", number), fmt.Sprintf("finished-%d", number)
		record, err := createDownload(service.database, payload).SetStatus(offlinedownload.StatusDone).
			SetProgress(100).Save(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if number < 5 {
			dropped[record.ID] = true
		}
		latest = record.ID
	}
	activity, err := service.Activity(ctx)
	if err != nil {
		t.Fatal(err)
	}
	records := activity.Tasks
	if len(records) != activityHistoryLimit+2 {
		t.Fatalf("finished history was not bounded: %d tasks", len(records))
	}
	if records[0].TaskID != latest {
		t.Fatalf("latest finished task was not first: %#v", records[0])
	}
	foundPending, foundAwaiting, foundDropped := false, false, false
	for _, record := range records {
		if record.TaskID == pending.ID && record.Phase == "downloading" {
			foundPending = true
		}
		if record.TaskID == awaiting.ID && record.Processing {
			foundAwaiting = true
		}
		if dropped[record.TaskID] {
			foundDropped = true
		}
	}
	if !foundPending {
		t.Fatal("old running download was dropped with the finished history")
	}
	if !foundAwaiting {
		t.Fatal("download awaiting its location was dropped with the finished history")
	}
	if foundDropped {
		t.Fatal("oldest finished downloads were not trimmed")
	}
}

func TestOfflineActivityWindowFollowsLastUpdate(t *testing.T) {
	service, pending, input, _ := offlineFixture(t)
	ctx := t.Context()
	for number := range activityHistoryLimit + 5 {
		payload := input
		payload.Hash, payload.InfoHash = fmt.Sprintf("window-%d", number), fmt.Sprintf("window-%d", number)
		createDownload(service.database, payload).SetStatus(offlinedownload.StatusDone).
			SetProgress(100).ExecX(ctx)
	}
	// The fixture's running task has the lowest ID but finishes last.
	service.database.OfflineDownload.UpdateOne(pending).SetStatus(offlinedownload.StatusDone).
		SetProgress(100).SetUpdatedAt(time.Now().Add(time.Minute)).ExecX(ctx)
	activity, err := service.Activity(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(activity.Tasks) != activityHistoryLimit {
		t.Fatalf("notification window was not bounded: %d tasks", len(activity.Tasks))
	}
	for _, task := range activity.Tasks {
		if task.TaskID == pending.ID {
			return
		}
	}
	t.Fatal("download that finished last was trimmed by submission order")
}

func TestOfflineActivityKeepsNewestRecordPerHash(t *testing.T) {
	service, _, input, _ := offlineFixture(t)
	ctx := t.Context()
	done, err := createDownload(service.database, input).SetStatus(offlinedownload.StatusDone).
		SetProgress(100).Save(ctx)
	if err != nil {
		t.Fatal(err)
	}
	activity, err := service.Activity(ctx)
	if err != nil {
		t.Fatal(err)
	}
	records := activity.Tasks
	if len(records) != 1 || records[0].TaskID != done.ID {
		t.Fatalf("hash history leaked into activity: %#v", records)
	}
}

func TestOfflineActivityLimitAppliesAfterGrouping(t *testing.T) {
	service, _, input, _ := offlineFixture(t)
	ctx := t.Context()
	var jobs []*ent.OfflineDownloadCreate
	for number := range 50 {
		for version := range 6 {
			payload := input
			payload.Hash, payload.InfoHash = fmt.Sprintf("grouped-%d", number), fmt.Sprintf("grouped-%d", number)
			jobs = append(jobs, createDownload(service.database, payload).SetStatus(offlinedownload.StatusDone).
				SetProgress(version))
		}
	}
	if _, err := service.database.OfflineDownload.CreateBulk(jobs...).Save(ctx); err != nil {
		t.Fatal(err)
	}
	activity, err := service.Activity(ctx)
	if err != nil {
		t.Fatal(err)
	}
	// 300 finished rows collapse to 50 magnets before the notification window;
	// the fixture's running download is always kept.
	if len(activity.Tasks) != 51 {
		t.Fatalf("limit was applied before grouping: %d tasks", len(activity.Tasks))
	}
}

func TestOfflineActivityForCodeIsIndependentOfHistoryLimit(t *testing.T) {
	service, pending, input, _ := offlineFixture(t)
	ctx := t.Context()
	var latest int
	for number := range activityHistoryLimit + 5 {
		payload := input
		payload.Hash, payload.InfoHash = fmt.Sprintf("code-%d", number), fmt.Sprintf("code-%d", number)
		record, err := createDownload(service.database, payload).SetStatus(offlinedownload.StatusDone).
			SetProgress(100).Save(ctx)
		if err != nil {
			t.Fatal(err)
		}
		latest = record.ID
	}
	byCode, err := service.ActivityForCode(ctx, input.Code)
	if err != nil {
		t.Fatal(err)
	}
	if len(byCode.Tasks) != activityHistoryLimit+6 {
		t.Fatalf("code query was bounded by the notification window: %d tasks", len(byCode.Tasks))
	}
	if byCode.Tasks[0].TaskID != latest {
		t.Fatalf("latest code task was not first: %#v", byCode.Tasks[0])
	}
	foundPending := false
	for _, task := range byCode.Tasks {
		if task.TaskID == pending.ID {
			foundPending = true
		}
	}
	if !foundPending {
		t.Fatal("running task was dropped from the code query")
	}
	activity, err := service.Activity(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(activity.Tasks) != activityHistoryLimit+1 {
		t.Fatalf("notification history was not bounded: %d tasks", len(activity.Tasks))
	}
}

func TestOfflineDownloadRejectsEmptyHash(t *testing.T) {
	service, _, input, _ := offlineFixture(t)
	input.Hash = ""
	if err := createDownload(service.database, input).Exec(t.Context()); err == nil {
		t.Fatal("empty download identity accepted")
	}
}

func TestOfflineActivityDeduplicatesSwitchedCandidate(t *testing.T) {
	service, active, input, _ := offlineFixture(t)
	ctx := t.Context()
	service.database.OfflineDownload.UpdateOneID(active.ID).
		SetInfoHash(offlineHashB).
		SetRecovery(&download.Recovery{CurrentHash: offlineHashB}).ExecX(ctx)
	payload := input
	payload.Hash, payload.InfoHash = offlineHashB, offlineHashB
	history := createDownload(service.database, payload).SetStatus(offlinedownload.StatusDone).
		SetProgress(100).SaveX(ctx)
	if history.ID <= active.ID {
		t.Fatalf("fixture history row must be newer: %d <= %d", history.ID, active.ID)
	}

	for name, load := range map[string]func() (Activity, error){
		"activity":    func() (Activity, error) { return service.Activity(ctx) },
		"code lookup": func() (Activity, error) { return service.ActivityForCode(ctx, input.Code) },
	} {
		activity, err := load()
		if err != nil || len(activity.Tasks) != 1 {
			t.Fatalf("%s duplicated the switched candidate: %+v, %v", name, activity, err)
		}
		task := activity.Tasks[0]
		if task.TaskID != active.ID || task.Hash != offlineHashB || !task.CanCancel || task.Phase != "downloading" {
			t.Fatalf("%s shadowed the active switched task: %+v", name, task)
		}
	}
}

func TestOfflineActivityWarnsWhenScanTaskIsMissing(t *testing.T) {
	service, _, input, _ := offlineFixture(t)
	ctx := t.Context()
	payload := input
	payload.Hash, payload.InfoHash = "orphan-scan", "orphan-scan"
	createDownload(service.database, payload).SetStatus(offlinedownload.StatusDone).
		SetScanTaskID(999).SaveX(ctx)
	var logs bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })
	if _, err := service.Activity(ctx); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(logs.String(), "offline download scan tasks are missing") || !strings.Contains(logs.String(), "999") {
		t.Fatalf("missing scan task was not reported: %q", logs.String())
	}
}

func TestOfflineActivityBatchesMountedSources(t *testing.T) {
	service, first, input, source := offlineFixture(t)
	ctx := t.Context()
	second := domain.LibrarySource{
		AccountID: "200", Provider: drive.Provider115,
		Directory: domain.LibraryDirectory{ID: "20", Name: "Other", Path: "/Other"},
	}
	mountSource(t, service.drive, stubOf(t, service.drive), second)
	film := service.database.Movie.Create().SetCode(input.Code).SaveX(ctx)
	service.database.OfflineDownload.UpdateOneID(first.ID).SetStatus(offlinedownload.StatusDone).
		SetFileIds([]string{"shared-video"}).ExecX(ctx)
	service.database.File.Create().SetFileID("shared-video").SetName("shared.mp4").SetSize(1).
		SetAccountID(source.AccountID).SetRootID(source.Directory.ID).SaveX(ctx)
	payload := input
	payload.AccountID, payload.DirectoryID = second.AccountID, second.Directory.ID
	payload.Hash, payload.InfoHash = "second-hash", "second-hash"
	secondRecord := createDownload(service.database, payload).SetStatus(offlinedownload.StatusDone).
		SetFileIds([]string{"shared-video"}).SaveX(ctx)
	service.database.File.Create().SetFileID("shared-video").SetName("shared.mp4").SetSize(1).
		SetAccountID(second.AccountID).SetRootID(second.Directory.ID).SetMovieID(film.ID).SaveX(ctx)

	offlineQueries, fileQueries := 0, 0
	service.database.OfflineDownload.Intercept(ent.InterceptFunc(func(next ent.Querier) ent.Querier {
		return ent.QuerierFunc(func(ctx context.Context, query ent.Query) (ent.Value, error) {
			offlineQueries++
			return next.Query(ctx, query)
		})
	}))
	service.database.File.Intercept(ent.InterceptFunc(func(next ent.Querier) ent.Querier {
		return ent.QuerierFunc(func(ctx context.Context, query ent.Query) (ent.Value, error) {
			fileQueries++
			return next.Query(ctx, query)
		})
	}))

	byCode, err := service.ActivityForCode(ctx, input.Code)
	if err != nil || len(byCode.Tasks) != 2 || offlineQueries != 1 || fileQueries != 1 {
		t.Fatalf("code activity queried per mount: %+v, offline=%d files=%d, %v", byCode, offlineQueries, fileQueries, err)
	}
	phases := make(map[int]domain.OfflineSubmission, len(byCode.Tasks))
	for _, task := range byCode.Tasks {
		phases[task.TaskID] = task
	}
	if got := phases[first.ID]; got.Phase != "downloaded" {
		t.Fatalf("first mount used another account's file index: %+v", got)
	}
	if got := phases[secondRecord.ID]; got.Phase != "in_library" || got.LibraryID != film.ID {
		t.Fatalf("second mount file index lost: %+v", got)
	}

	offlineQueries, fileQueries = 0, 0
	activity, err := service.Activity(ctx)
	if err != nil || len(activity.Tasks) != 2 || offlineQueries != 1 || fileQueries != 1 {
		t.Fatalf("activity queried per mount: %+v, offline=%d files=%d, %v", activity, offlineQueries, fileQueries, err)
	}
}
