package offline

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/ppxb/miyabi/internal/domain"
	"github.com/ppxb/miyabi/internal/ent"
	"github.com/ppxb/miyabi/internal/ent/offlinedownload"
	"github.com/ppxb/miyabi/internal/ent/subscription"
	"github.com/ppxb/miyabi/internal/settings"
)

func saveAutoDownloadSettings(t *testing.T, db *ent.Client, mode settings.AutoDownloadMode, accountID string) {
	t.Helper()
	cfg := settings.DefaultSubscription()
	cfg.AutoDownload = settings.AutoDownload{Mode: mode, AccountID: accountID}
	if _, err := settings.NewStore(db).UpdateSubscription(t.Context(), cfg); err != nil {
		t.Fatal(err)
	}
}

func createQueuedMovie(t *testing.T, db *ent.Client, code string, origin subscription.AutoDownloadOrigin, next time.Time) *ent.Subscription {
	t.Helper()
	record, err := db.Subscription.Create().
		SetKind(subscription.KindMovie).SetTargetID(fmt.Sprintf("%s-queued-%d", code, time.Now().UnixNano())).SetCode(code).
		SetAutoDownloadState(subscription.AutoDownloadStatePending).
		SetAutoDownloadOrigin(origin).
		SetAutoDownloadNextAt(next).
		Save(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return record
}

func TestAutoDownloadSubmitsQueuedNewWork(t *testing.T) {
	service, _, db, source := libraryBaseFixture(t)
	ctx := t.Context()
	saveAutoDownloadSettings(t, db, settings.AutoDownloadNew, source.AccountID)
	record := createQueuedMovie(t, db, "ABP-001", subscription.AutoDownloadOriginNew, time.Now().Add(-time.Minute))

	if err := service.AutoDownload(ctx); err != nil {
		t.Fatal(err)
	}
	updated := db.Subscription.GetX(ctx, record.ID)
	if updated.AutoDownloadState != subscription.AutoDownloadStateSubmitted || updated.AutoDownloadAttempts != 1 ||
		updated.AutoDownloadNextAt != nil || updated.AutoDownloadError != nil {
		t.Fatalf("new work queue state = %+v", updated)
	}
	tasks, err := db.OfflineDownload.Query().All(ctx)
	if err != nil || len(tasks) != 1 || tasks[0].Code != "ABP-001" || tasks[0].Hash != offlineHashA {
		t.Fatalf("offline tasks = %#v, %v", tasks, err)
	}
}

func TestAutoDownloadModesManagePendingAndCatalogueQueue(t *testing.T) {
	service, _, db, source := libraryBaseFixture(t)
	ctx := t.Context()
	actor, err := db.Subscription.Create().SetKind(subscription.KindActor).SetTargetID("actor-1").
		SetStatus(subscription.StatusActive).Save(ctx)
	if err != nil {
		t.Fatal(err)
	}
	pendingNew := createQueuedMovie(t, db, "NEW-001", subscription.AutoDownloadOriginNew, time.Now().Add(-time.Minute))
	pendingCatalogue := createQueuedMovie(t, db, "OLD-001", subscription.AutoDownloadOriginCatalogue, time.Now().Add(-time.Minute))
	existing := db.Subscription.Create().SetKind(subscription.KindMovie).SetTargetID("EXISTING-001").
		SetCode("EXISTING-001").SetOriginID(actor.ID).SaveX(ctx)

	saveAutoDownloadSettings(t, db, settings.AutoDownloadOff, "")
	if err := service.AutoDownload(ctx); err != nil {
		t.Fatal(err)
	}
	for _, id := range []int{pendingNew.ID, pendingCatalogue.ID} {
		row := db.Subscription.GetX(ctx, id)
		if row.AutoDownloadState != subscription.AutoDownloadStateNone || row.AutoDownloadOrigin != subscription.AutoDownloadOriginNone ||
			row.AutoDownloadNextAt != nil || row.AutoDownloadAttempts != 0 || row.AutoDownloadError != nil {
			t.Fatalf("off mode did not reset pending row: %+v", row)
		}
	}

	if _, err := db.Subscription.UpdateOneID(pendingNew.ID).
		SetAutoDownloadState(subscription.AutoDownloadStatePending).
		SetAutoDownloadOrigin(subscription.AutoDownloadOriginNew).
		SetAutoDownloadNextAt(time.Now().Add(-time.Minute)).Save(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Subscription.UpdateOneID(pendingCatalogue.ID).
		SetAutoDownloadState(subscription.AutoDownloadStatePending).
		SetAutoDownloadOrigin(subscription.AutoDownloadOriginCatalogue).
		SetAutoDownloadNextAt(time.Now().Add(-time.Minute)).Save(ctx); err != nil {
		t.Fatal(err)
	}
	saveAutoDownloadSettings(t, db, settings.AutoDownloadNew, source.AccountID)
	if err := service.AutoDownload(ctx); err != nil {
		t.Fatal(err)
	}
	dropped := db.Subscription.GetX(ctx, pendingCatalogue.ID)
	if dropped.AutoDownloadState != subscription.AutoDownloadStateNone || dropped.AutoDownloadOrigin != subscription.AutoDownloadOriginNone {
		t.Fatalf("new mode kept catalogue queue: %+v", dropped)
	}
	retried := db.Subscription.GetX(ctx, pendingNew.ID)
	if retried.AutoDownloadState != subscription.AutoDownloadStatePending || retried.AutoDownloadOrigin != subscription.AutoDownloadOriginNew ||
		retried.AutoDownloadAttempts != 1 || retried.AutoDownloadNextAt == nil || !retried.AutoDownloadNextAt.After(time.Now()) ||
		retried.AutoDownloadError == nil {
		t.Fatalf("new work was not retried: %+v", retried)
	}
	untouched := db.Subscription.GetX(ctx, existing.ID)
	if untouched.AutoDownloadState != subscription.AutoDownloadStateNone || untouched.AutoDownloadOrigin != subscription.AutoDownloadOriginNone {
		t.Fatalf("new mode touched an existing work: %+v", untouched)
	}
}

func TestAutoDownloadFullModeSweepsExistingAndSkipsExistingOffline(t *testing.T) {
	service, _, db, source := libraryBaseFixture(t)
	ctx := t.Context()
	saveAutoDownloadSettings(t, db, settings.AutoDownloadAll, source.AccountID)
	actor, err := db.Subscription.Create().SetKind(subscription.KindActor).SetTargetID("actor-1").
		SetStatus(subscription.StatusActive).Save(ctx)
	if err != nil {
		t.Fatal(err)
	}
	work := db.Subscription.Create().SetKind(subscription.KindMovie).SetTargetID("ABP-001").
		SetCode("ABP-001").SetReleaseDate("2020-01-01").SetOriginID(actor.ID).SaveX(ctx)

	if err := service.AutoDownload(ctx); err != nil {
		t.Fatal(err)
	}
	updated := db.Subscription.GetX(ctx, work.ID)
	if updated.AutoDownloadState != subscription.AutoDownloadStateSubmitted ||
		updated.AutoDownloadOrigin != subscription.AutoDownloadOriginCatalogue {
		t.Fatalf("full mode did not submit existing work: %+v", updated)
	}
	tasks, err := db.OfflineDownload.Query().All(ctx)
	if err != nil || len(tasks) != 1 {
		t.Fatalf("full mode offline tasks = %#v, %v", tasks, err)
	}

	// A work that already has an offline task is skipped rather than duplicated.
	queued := createQueuedMovie(t, db, "ABP-001", subscription.AutoDownloadOriginCatalogue, time.Now().Add(-time.Minute))
	if err := service.AutoDownload(ctx); err != nil {
		t.Fatal(err)
	}
	skipped := db.Subscription.GetX(ctx, queued.ID)
	if skipped.AutoDownloadState != subscription.AutoDownloadStateSkipped {
		t.Fatalf("existing offline task was not skipped: %+v", skipped)
	}
	count, err := db.OfflineDownload.Query().Where(offlinedownload.CodeEQ("ABP-001")).Count(ctx)
	if err != nil || count != 1 {
		t.Fatalf("offline task count = %d, %v", count, err)
	}
}

func TestAutoDownloadRetriesMissingMagnet(t *testing.T) {
	service, _, db, source := libraryBaseFixture(t)
	ctx := t.Context()
	saveAutoDownloadSettings(t, db, settings.AutoDownloadNew, source.AccountID)
	record := createQueuedMovie(t, db, "NONE-001", subscription.AutoDownloadOriginNew, time.Now().Add(-time.Minute))

	if err := service.AutoDownload(ctx); err != nil {
		t.Fatal(err)
	}
	updated := db.Subscription.GetX(ctx, record.ID)
	if updated.AutoDownloadState != subscription.AutoDownloadStatePending || updated.AutoDownloadAttempts != 1 ||
		updated.AutoDownloadNextAt == nil || !updated.AutoDownloadNextAt.After(time.Now()) ||
		updated.AutoDownloadError == nil || *updated.AutoDownloadError != "暂未找到可用磁力" {
		t.Fatalf("retry state = %+v", updated)
	}
	// New works keep retrying until the configured attempt budget is exhausted.
	if _, err := db.Subscription.UpdateOneID(record.ID).
		SetAutoDownloadAttempts(autoDownloadNewMaxAttempts - 1).Save(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Subscription.UpdateOneID(record.ID).
		SetAutoDownloadNextAt(time.Now().Add(-time.Minute)).Save(ctx); err != nil {
		t.Fatal(err)
	}
	if err := service.AutoDownload(ctx); err != nil {
		t.Fatal(err)
	}
	failed := db.Subscription.GetX(ctx, record.ID)
	if failed.AutoDownloadState != subscription.AutoDownloadStateFailed || failed.AutoDownloadAttempts != autoDownloadNewMaxAttempts ||
		failed.AutoDownloadNextAt != nil || failed.AutoDownloadError == nil {
		t.Fatalf("exhausted state = %+v", failed)
	}
}

func TestAutoDownloadCatalogueRetryUsesShorterBudget(t *testing.T) {
	service, _, db, source := libraryBaseFixture(t)
	ctx := t.Context()
	saveAutoDownloadSettings(t, db, settings.AutoDownloadAll, source.AccountID)
	record := createQueuedMovie(t, db, "NONE-002", subscription.AutoDownloadOriginCatalogue, time.Now().Add(-time.Minute))
	if _, err := db.Subscription.UpdateOneID(record.ID).SetAutoDownloadAttempts(autoDownloadCatalogueAttempts - 1).Save(ctx); err != nil {
		t.Fatal(err)
	}
	if err := service.AutoDownload(ctx); err != nil {
		t.Fatal(err)
	}
	updated := db.Subscription.GetX(ctx, record.ID)
	if updated.AutoDownloadState != subscription.AutoDownloadStateFailed || updated.AutoDownloadAttempts != autoDownloadCatalogueAttempts {
		t.Fatalf("catalogue retry state = %+v", updated)
	}
}

func TestAutoDownloadWaitsForTargetAccountMount(t *testing.T) {
	service, _, db, source := libraryBaseFixture(t)
	ctx := t.Context()
	saveAutoDownloadSettings(t, db, settings.AutoDownloadNew, source.AccountID)
	record := createQueuedMovie(t, db, "ABP-001", subscription.AutoDownloadOriginNew, time.Now().Add(-time.Minute))
	if _, err := db.PanMount.Delete().Exec(ctx); err != nil {
		t.Fatal(err)
	}
	if err := service.AutoDownload(ctx); err != nil {
		t.Fatal(err)
	}
	waiting := db.Subscription.GetX(ctx, record.ID)
	if waiting.AutoDownloadState != subscription.AutoDownloadStatePending || waiting.AutoDownloadAttempts != 0 ||
		waiting.AutoDownloadError != nil || waiting.AutoDownloadNextAt == nil || waiting.AutoDownloadNextAt.After(time.Now()) {
		t.Fatalf("unmounted account changed queue state: %+v", waiting)
	}
	if count, err := db.OfflineDownload.Query().Count(ctx); err != nil || count != 0 {
		t.Fatalf("unmounted account created offline tasks: %d %v", count, err)
	}

	if _, err := db.PanMount.Create().
		SetAccountID(source.AccountID).
		SetProvider(source.Provider).
		SetDirectoryID(source.Directory.ID).
		SetDirectoryName(source.Directory.Name).
		SetDirectoryPath(source.Directory.Path).
		Save(ctx); err != nil {
		t.Fatal(err)
	}
	if err := service.AutoDownload(ctx); err != nil {
		t.Fatal(err)
	}
	submitted := db.Subscription.GetX(ctx, record.ID)
	if submitted.AutoDownloadState != subscription.AutoDownloadStateSubmitted {
		t.Fatalf("mounted account did not resume queued work: %+v", submitted)
	}
}

func TestAutoDownloadRecordsSubmissionRejection(t *testing.T) {
	service, driveSvc, db, source := libraryBaseFixture(t)
	ctx := t.Context()
	saveAutoDownloadSettings(t, db, settings.AutoDownloadNew, source.AccountID)
	record := createQueuedMovie(t, db, "ABP-001", subscription.AutoDownloadOriginNew, time.Now().Add(-time.Minute))
	stubOf(t, driveSvc).addOffline = func(context.Context, string, string, string) (string, error) {
		return "", domain.E(domain.KindInvalid, "无效磁力", nil)
	}
	if err := service.AutoDownload(ctx); err != nil {
		t.Fatal(err)
	}
	updated := db.Subscription.GetX(ctx, record.ID)
	if updated.AutoDownloadState != subscription.AutoDownloadStateFailed || updated.AutoDownloadError == nil ||
		*updated.AutoDownloadError != "无效磁力" || updated.AutoDownloadNextAt != nil {
		t.Fatalf("rejection incorrectly handed off: %+v", updated)
	}
}

func TestAutoDownloadSubmitFailureHandsOffToOfflineRecovery(t *testing.T) {
	service, driveSvc, db, source := libraryBaseFixture(t)
	ctx := t.Context()
	saveAutoDownloadSettings(t, db, settings.AutoDownloadNew, source.AccountID)
	record := createQueuedMovie(t, db, "ABP-001", subscription.AutoDownloadOriginNew, time.Now().Add(-time.Minute))
	client := stubOf(t, driveSvc)
	client.addOffline = func(context.Context, string, string, string) (string, error) {
		return "", errors.New("temporary submit failure")
	}
	if err := service.AutoDownload(ctx); err != nil {
		t.Fatal(err)
	}
	updated := db.Subscription.GetX(ctx, record.ID)
	if updated.AutoDownloadState != subscription.AutoDownloadStateSubmitted || updated.AutoDownloadAttempts != 1 ||
		updated.AutoDownloadError != nil {
		t.Fatalf("failed submit left queue state: %+v", updated)
	}
	tasks, err := db.OfflineDownload.Query().Where(offlinedownload.CodeEQ("ABP-001")).All(ctx)
	if err != nil || len(tasks) != 1 || tasks[0].Status != offlinedownload.StatusRunning || tasks[0].Recovery == nil {
		t.Fatalf("offline recovery handoff = %#v, %v", tasks, err)
	}
}
