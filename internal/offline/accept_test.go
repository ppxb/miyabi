package offline

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ppxb/miyabi/internal/domain"
	"github.com/ppxb/miyabi/internal/ent/offlinedownload"
)

func TestAcceptForAccountReturnsSubmittingTaskBeforeRemoteCall(t *testing.T) {
	r := newRecoveryRig(t)
	accepted, err := r.s.AcceptForAccount(t.Context(), "100", "", "fixture-movie", offlineHashA)
	if err != nil {
		t.Fatal(err)
	}
	if len(r.events) != 0 {
		t.Fatalf("remote add ran before the response: %v", r.events)
	}
	if accepted.TaskID == 0 || accepted.Phase != "downloading" || accepted.DownloadState != "submitting" ||
		!accepted.CanCancel || accepted.CanSwitch || accepted.Progress != 0 {
		t.Fatalf("unexpected accepted submission: %+v", accepted)
	}
	record := r.s.database.OfflineDownload.GetX(t.Context(), accepted.TaskID)
	if record.Status != offlinedownload.StatusRunning || record.Recovery == nil ||
		record.Recovery.Action != actionSubmit || record.Recovery.SubmissionStarted ||
		len(record.Recovery.Attempts) != 1 {
		t.Fatalf("unexpected pending record: %+v recovery=%+v", record, record.Recovery)
	}
	awaitPending(t, r.s, "accept")
	r.poll(0)
	record = r.s.database.OfflineDownload.GetX(t.Context(), accepted.TaskID)
	if record.Recovery == nil || record.Recovery.Action != "" || record.InfoHash != offlineHashA ||
		record.Status != offlinedownload.StatusRunning {
		t.Fatalf("worker did not finish submission: %+v recovery=%+v", record, record.Recovery)
	}
	if len(r.events) != 1 || r.events[0] != "add:"+offlineHashA {
		t.Fatalf("remote add events = %v", r.events)
	}
}

func TestAcceptForAccountDeduplicatesPendingSubmission(t *testing.T) {
	r := newRecoveryRig(t)
	first, err := r.s.AcceptForAccount(t.Context(), "100", "", "fixture-movie", offlineHashA)
	if err != nil {
		t.Fatal(err)
	}
	second, err := r.s.AcceptForAccount(t.Context(), "100", "", "fixture-movie", strings.ToUpper(offlineHashA))
	if err != nil {
		t.Fatal(err)
	}
	if first.TaskID != second.TaskID || second.DownloadState != "submitting" {
		t.Fatalf("duplicate accepted different tasks: first=%+v second=%+v", first, second)
	}
	if count := r.s.database.OfflineDownload.Query().CountX(t.Context()); count != 1 {
		t.Fatalf("offline task count = %d", count)
	}
	if len(r.events) != 0 {
		t.Fatalf("duplicate accept submitted remotely: %v", r.events)
	}
}

func TestAcceptForAccountCancelBeforeSubmissionStaysLocal(t *testing.T) {
	r := newRecoveryRig(t)
	accepted, err := r.s.AcceptForAccount(t.Context(), "100", "", "fixture-movie", offlineHashA)
	if err != nil {
		t.Fatal(err)
	}
	cancelled, err := r.s.Cancel(t.Context(), accepted.TaskID)
	if err != nil {
		t.Fatal(err)
	}
	if cancelled.Status != "cancelled" {
		t.Fatalf("cancel result = %+v", cancelled)
	}
	record := r.s.database.OfflineDownload.GetX(t.Context(), accepted.TaskID)
	if record.Status != offlinedownload.StatusCancelled || record.Recovery == nil ||
		record.Recovery.Action != "" || record.Recovery.SubmissionStarted {
		t.Fatalf("cancel left recovery work behind: %+v recovery=%+v", record, record.Recovery)
	}
	r.poll(0)
	if len(r.events) != 0 {
		t.Fatalf("cancelled task still submitted remotely: %v", r.events)
	}
}

func TestAcceptForAccountRetriesFailedSubmission(t *testing.T) {
	r := newRecoveryRig(t)
	attempts := 0
	add := r.client.addOffline
	r.client.addOffline = func(ctx context.Context, token, uri, directory string) (string, error) {
		attempts++
		if attempts == 1 {
			return "", context.DeadlineExceeded
		}
		return add(ctx, token, uri, directory)
	}
	accepted, err := r.s.AcceptForAccount(t.Context(), "100", "", "fixture-movie", offlineHashA)
	if err != nil {
		t.Fatal(err)
	}
	if err := r.s.Sync(t.Context()); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("first submission error = %v", err)
	}
	record := r.s.database.OfflineDownload.GetX(t.Context(), accepted.TaskID)
	if record.Recovery == nil || record.Recovery.Action != actionSubmit || !record.Recovery.SubmissionStarted ||
		record.Recovery.Failures != 1 || record.Recovery.RetryAt.IsZero() {
		t.Fatalf("failed submission was not scheduled for retry: %+v recovery=%+v", record, record.Recovery)
	}
	r.now = record.Recovery.RetryAt
	if err := r.s.Sync(t.Context()); err != nil {
		t.Fatal(err)
	}
	record = r.s.database.OfflineDownload.GetX(t.Context(), accepted.TaskID)
	if record.Recovery == nil || record.Recovery.Action != "" || record.InfoHash != offlineHashA ||
		attempts != 2 {
		t.Fatalf("retry did not finish submission: attempts=%d record=%+v recovery=%+v", attempts, record, record.Recovery)
	}
}

type acceptWarmer chan string

func (w acceptWarmer) Resolve(_ context.Context, ref domain.MovieRef) (domain.MovieMetadata, error) {
	w <- ref.Code
	return domain.MovieMetadata{}, nil
}

func TestAcceptForAccountWarmsMetadataAfterRemoteSuccess(t *testing.T) {
	r := newRecoveryRig(t)
	codes := make(acceptWarmer, 1)
	r.s.metadata = codes
	if _, err := r.s.AcceptForAccount(t.Context(), "100", "", "fixture-movie", offlineHashA); err != nil {
		t.Fatal(err)
	}
	select {
	case code := <-codes:
		t.Fatalf("metadata warmed before submission succeeded: %s", code)
	default:
	}
	r.poll(0)
	select {
	case code := <-codes:
		if code != "FIXTURE-MOVIE" {
			t.Fatalf("warmed code = %q", code)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("metadata was not warmed after successful submission")
	}
	r.s.Close()
}

func TestAcceptForAccountRejectsUnknownMagnet(t *testing.T) {
	service, client := offlineAddFixture(t)
	adds := 0
	client.addOffline = func(context.Context, string, string, string) (string, error) {
		adds++
		return "", nil
	}
	_, err := service.AcceptForAccount(t.Context(), "100", "", "fixture-movie", strings.Repeat("c", 40))
	if !errors.Is(err, ErrMagnetNotFound) || adds != 0 || service.database.OfflineDownload.Query().CountX(t.Context()) != 0 {
		t.Fatalf("unknown magnet was accepted: adds=%d error=%v", adds, err)
	}
}

func TestAcceptForAccountPermanentRejectionFailsTask(t *testing.T) {
	r := newRecoveryRig(t)
	adds := 0
	r.client.addOffline = func(context.Context, string, string, string) (string, error) {
		adds++
		return "", domain.E(domain.KindInvalid, "磁力链无效", nil)
	}
	accepted, err := r.s.AcceptForAccount(t.Context(), "100", "", "fixture-movie", offlineHashA)
	if err != nil {
		t.Fatal(err)
	}
	if err := r.s.Sync(t.Context()); !domain.IsKind(err, domain.KindInvalid) {
		t.Fatalf("rejection error = %v", err)
	}
	record := r.s.database.OfflineDownload.GetX(t.Context(), accepted.TaskID)
	if record.Status != offlinedownload.StatusFailed || record.Recovery == nil ||
		record.Recovery.Action != "" || !record.Recovery.SubmissionRejected ||
		record.Recovery.SubmissionStarted || record.Error == nil {
		t.Fatalf("permanent rejection state: %+v recovery=%+v", record, record.Recovery)
	}
	r.poll(0)
	if adds != 1 {
		t.Fatalf("rejected submission retried automatically: adds=%d", adds)
	}
}

func TestAcceptForAccountWarmsMetadataWhenRecoveringRemoteTask(t *testing.T) {
	r := newRecoveryRig(t)
	codes := make(acceptWarmer, 1)
	r.s.metadata = codes
	add := r.client.addOffline
	r.client.addOffline = func(ctx context.Context, token, uri, directory string) (string, error) {
		if _, err := add(ctx, token, uri, directory); err != nil {
			return "", err
		}
		return "", context.DeadlineExceeded
	}
	accepted, err := r.s.AcceptForAccount(t.Context(), "100", "", "fixture-movie", offlineHashA)
	if err != nil {
		t.Fatal(err)
	}
	if err := r.s.Sync(t.Context()); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("timeout error = %v", err)
	}
	record := r.s.database.OfflineDownload.GetX(t.Context(), accepted.TaskID)
	if record.Recovery == nil || record.Recovery.Action != actionSubmit || !record.Recovery.SubmissionStarted {
		t.Fatalf("timed-out submission state: %+v recovery=%+v", record, record.Recovery)
	}
	select {
	case code := <-codes:
		t.Fatalf("metadata warmed before confirmation: %s", code)
	default:
	}
	r.client.addOffline = func(context.Context, string, string, string) (string, error) {
		return "", errors.New("retry should reuse the accepted remote task")
	}
	r.now = record.Recovery.RetryAt
	if err := r.s.Sync(t.Context()); err != nil {
		t.Fatal(err)
	}
	record = r.s.database.OfflineDownload.GetX(t.Context(), accepted.TaskID)
	if record.Recovery == nil || record.Recovery.Action != "" || record.InfoHash != offlineHashA {
		t.Fatalf("recovered remote task was not recorded: %+v recovery=%+v", record, record.Recovery)
	}
	select {
	case code := <-codes:
		if code != "FIXTURE-MOVIE" {
			t.Fatalf("warmed code = %q", code)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("metadata was not warmed after recovering the accepted remote task")
	}
	r.s.Close()
}

func TestRecoverSubmissionsRunConcurrently(t *testing.T) {
	r := newRecoveryRig(t)
	hold, release := panTestGate(t)
	secondStarted := make(chan struct{}, 1)
	var adds atomic.Int32
	r.client.addOffline = func(_ context.Context, _, uri, _ string) (string, error) {
		hash := strings.TrimPrefix(uri, magnetPrefix)
		adds.Add(1)
		if hash == offlineHashA {
			<-hold
		}
		if hash == offlineHashB {
			secondStarted <- struct{}{}
		}
		return hash, nil
	}
	if _, err := r.s.AcceptForAccount(t.Context(), "100", "", "fixture-movie", offlineHashA); err != nil {
		t.Fatal(err)
	}
	if _, err := r.s.AcceptForAccount(t.Context(), "100", "", "fixture-movie", offlineHashB); err != nil {
		t.Fatal(err)
	}
	finished := make(chan error, 1)
	go func() { finished <- r.s.Sync(t.Context()) }()
	select {
	case <-secondStarted:
	case <-time.After(3 * time.Second):
		t.Fatal("second submission was blocked by the first")
	}
	release()
	if err := <-finished; err != nil {
		t.Fatal(err)
	}
	if adds.Load() != 2 {
		t.Fatalf("submission count = %d", adds.Load())
	}
	records := r.s.database.OfflineDownload.Query().AllX(t.Context())
	for _, record := range records {
		if record.Recovery == nil || record.Recovery.Action != "" {
			t.Fatalf("submission not finished: %+v recovery=%+v", record, record.Recovery)
		}
	}
}
