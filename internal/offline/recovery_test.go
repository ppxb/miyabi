package offline

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ppxb/miyabi/internal/database"
	"github.com/ppxb/miyabi/internal/domain"
	"github.com/ppxb/miyabi/internal/domain/download"
	"github.com/ppxb/miyabi/internal/ent"
	"github.com/ppxb/miyabi/internal/ent/offlinedownload"
	"github.com/ppxb/miyabi/internal/ent/task"
	"github.com/ppxb/miyabi/internal/magnet"
	"github.com/ppxb/miyabi/internal/pan"
)

type recoveryRig struct {
	t      *testing.T
	s      *Service
	client *panStub
	now    time.Time
	remote map[string]pan.OfflineTask
	events []string
	cfg    download.Config
}

func newRecoveryRig(t *testing.T) *recoveryRig {
	s, client := offlineAddFixture(t)
	r := &recoveryRig{t: t, s: s, client: client, now: time.Now(), remote: make(map[string]pan.OfflineTask), cfg: download.DefaultConfig()}
	s.policy.zeroProgressTimeout, s.policy.stalledTimeout, s.policy.completionGrace = time.Minute, time.Minute, 2*time.Minute
	s.now = func() time.Time { return r.now }
	r.saveConfig(magnet.DefaultPreferences())
	client.addOffline = func(_ context.Context, _, uri, directory string) (string, error) {
		hash := strings.TrimPrefix(uri, "magnet:?xt=urn:btih:")
		r.events = append(r.events, "add:"+hash)
		r.remote[hash] = pan.OfflineTask{Hash: hash, Status: 1, Progress: 21, RawProgress: 21.05, FileID: "download-" + hash, DirectoryID: directory}
		return hash, nil
	}
	client.offlineTasks = func(context.Context, string, int) (pan.OfflinePage, error) {
		page := pan.OfflinePage{PageCount: 1}
		for _, remote := range r.remote {
			page.Tasks = append(page.Tasks, remote)
		}
		return page, nil
	}
	client.removeOffline = func(_ context.Context, _, hash string) error {
		r.events = append(r.events, "remove:"+hash)
		delete(r.remote, hash)
		return nil
	}
	// Switches default to a confirmed-absent output; tests override this when
	// the output should be treated as present.
	client.info = func(context.Context, string, string) (pan.FileInfo, error) {
		return pan.FileInfo{}, pan.ErrNotFound
	}
	return r
}

func (r *recoveryRig) saveConfig(prefs magnet.Preferences) {
	r.t.Helper()
	if err := database.SaveSetting(r.t.Context(), r.s.database, "subscription.config", struct {
		Download    download.Config    `json:"download"`
		Preferences magnet.Preferences `json:"preferences"`
	}{r.cfg, prefs}); err != nil {
		r.t.Fatal(err)
	}
}

func (r *recoveryRig) add(hash string) *ent.OfflineDownload {
	r.t.Helper()
	result, err := r.s.AddForAccount(r.t.Context(), "100", "", "fixture-movie", hash)
	if err != nil {
		r.t.Fatal(err)
	}
	r.poll(0)
	return r.s.database.OfflineDownload.GetX(r.t.Context(), result.TaskID)
}

func (r *recoveryRig) poll(elapsed time.Duration) {
	r.t.Helper()
	r.now = r.now.Add(elapsed)
	if err := r.s.Sync(r.t.Context()); err != nil {
		r.t.Fatal(err)
	}
}

func TestRecoverySwitchesSeriallyAndPreservesTaskIdentity(t *testing.T) {
	r := newRecoveryRig(t)
	original := r.add(offlineHashA)
	add := r.client.addOffline
	sawCheckpoint := false
	failFirstReplacement := true
	r.client.addOffline = func(ctx context.Context, token, uri, dir string) (string, error) {
		hash := strings.TrimPrefix(uri, "magnet:?xt=urn:btih:")
		if hash == offlineHashB {
			pending := r.s.database.OfflineDownload.GetX(ctx, original.ID)
			if currentHash(pending) != offlineHashB || pending.Recovery.Action != actionSubmit || !pending.Recovery.SubmissionStarted || len(r.remote) != 0 {
				t.Fatalf("replacement was not checkpointed before submission: %+v, %+v", pending, r.remote)
			}
			sawCheckpoint = true
			if failFirstReplacement {
				failFirstReplacement = false
				return "", context.DeadlineExceeded
			}
		}
		return add(ctx, token, uri, dir)
	}
	r.poll(30 * time.Second)
	r.now = r.now.Add(30 * time.Second)
	if err := r.s.Sync(t.Context()); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected injected replacement failure, got %v", err)
	}
	if !sawCheckpoint {
		t.Fatal("replacement did not attempt submission in the same cycle")
	}
	pending := r.s.database.OfflineDownload.GetX(t.Context(), original.ID)
	if currentHash(pending) != offlineHashB || pending.Recovery.Action != actionSubmit || len(r.remote) != 0 {
		t.Fatalf("replacement checkpoint lost after failed submission: %+v, %+v", pending, r.remote)
	}
	if !slices.Equal(r.events, []string{"add:" + offlineHashA, "remove:" + offlineHashA}) {
		t.Fatal(r.events)
	}
	// Restart between cancellation checkpoint and replacement submission.
	r.s = New(r.s.database, r.s.catalogue, r.s.drive, r.s.tasks, r.s.library, r.s.metadata, r.s.submitTimeout)
	r.s.now = func() time.Time { return r.now }
	r.now = pending.Recovery.RetryAt
	r.poll(0)
	current := r.s.database.OfflineDownload.GetX(t.Context(), original.ID)
	if currentHash(current) != offlineHashB || current.Recovery.Action != "" || len(current.Recovery.Attempts) != 2 || len(r.remote) != 1 {
		t.Fatalf("restart failed to resume replacement: %+v", current)
	}
	if !slices.Equal(r.events, []string{"add:" + offlineHashA, "remove:" + offlineHashA, "add:" + offlineHashB}) {
		t.Fatal(r.events)
	}
	sess, err := r.s.drive.OpenSource(t.Context(), firstMountedSource(t, r.s.drive))
	if err != nil {
		t.Fatal(err)
	}
	if err := updateTestTask(r.s, t.Context(), sess, original, pan.OfflineTask{Status: 2, FileID: "old-output"}); err != nil {
		t.Fatal(err)
	}
	if got := r.s.database.OfflineDownload.GetX(t.Context(), original.ID); got.ScanTaskID != 0 || got.Status != offlinedownload.StatusRunning {
		t.Fatalf("stale completion changed replacement: %+v", got)
	}
}

func TestRecoveryDoesNotMistakeFractionalProgressForAStall(t *testing.T) {
	r := newRecoveryRig(t)
	record := r.add(offlineHashA)
	for range 5 {
		remote := r.remote[offlineHashA]
		remote.RawProgress += 0.01
		r.remote[offlineHashA] = remote
		r.poll(30 * time.Second)
	}
	current := r.s.database.OfflineDownload.GetX(t.Context(), record.ID)
	if current.Progress != 21 || current.Recovery.Stalled || len(r.events) != 1 {
		t.Fatalf("slow download was replaced: %+v, %v", current, r.events)
	}
}

func TestRecoveryObservationsExcludeOutagesAndMissingProgress(t *testing.T) {
	for _, missing := range []bool{false, true} {
		t.Run(map[bool]string{false: "outage", true: "missing progress"}[missing], func(t *testing.T) {
			r := newRecoveryRig(t)
			record := r.add(offlineHashA)
			r.poll(30 * time.Second)
			if missing {
				remote := r.remote[offlineHashA]
				remote.ProgressUnknown = true
				remote.Progress = 0
				remote.RawProgress = 0
				r.remote[offlineHashA] = remote
				r.poll(time.Minute)
			} else {
				listing := r.client.offlineTasks
				r.client.offlineTasks = func(context.Context, string, int) (pan.OfflinePage, error) {
					return pan.OfflinePage{}, context.DeadlineExceeded
				}
				r.now = r.now.Add(10 * time.Minute)
				if err := r.s.Sync(t.Context()); err == nil {
					t.Fatal("missing listing error")
				}
				r.client.offlineTasks = listing
				r.poll(0)
			}
			current := r.s.database.OfflineDownload.GetX(t.Context(), record.ID)
			if current.Progress != 21 || len(r.events) != 1 || current.Recovery.Stalled {
				t.Fatalf("observation gap caused replacement: %+v", current)
			}
		})
	}
}

func TestRecoveryHonorsQueueAndCompletionGrace(t *testing.T) {
	for _, queued := range []bool{true, false} {
		t.Run(map[bool]string{true: "queued", false: "near completion"}[queued], func(t *testing.T) {
			r := newRecoveryRig(t)
			record := r.add(offlineHashA)
			remote := r.remote[offlineHashA]
			if queued {
				remote.Status, remote.Progress, remote.RawProgress = 0, 0, 0
			} else {
				remote.Progress, remote.RawProgress = 99, 99.2
			}
			r.remote[offlineHashA] = remote
			r.poll(0)
			r.poll(30 * time.Second)
			r.poll(30 * time.Second)
			if got := r.s.database.OfflineDownload.GetX(t.Context(), record.ID); got.Hash != offlineHashA || len(r.events) != 1 {
				t.Fatalf("premature switch: %+v", got)
			}
			if !queued {
				r.poll(30 * time.Second)
				r.poll(30 * time.Second)
				if !slices.Equal(r.events, []string{"add:" + offlineHashA, "remove:" + offlineHashA, "add:" + offlineHashB}) {
					t.Fatal("completion grace never expired", r.events)
				}
			}
		})
	}
}

func TestRecoveryExhaustionPreservesCurrentDownloadAndPreferences(t *testing.T) {
	for _, limit := range []bool{false, true} {
		t.Run(map[bool]string{false: "required subtitle", true: "attempt limit"}[limit], func(t *testing.T) {
			r := newRecoveryRig(t)
			prefs := magnet.DefaultPreferences()
			if limit {
				r.s.policy.maxAttempts = 1
			} else {
				prefs.Subtitle = magnet.PreferenceRequired
			}
			r.saveConfig(prefs)
			record := r.add(offlineHashA)
			// Changing preferences later must not silently weaken this task.
			r.saveConfig(magnet.DefaultPreferences())
			r.poll(30 * time.Second)
			r.poll(30 * time.Second)
			current := r.s.database.OfflineDownload.GetX(t.Context(), record.ID)
			if !current.Recovery.Exhausted || len(r.events) != 1 || current.Status != offlinedownload.StatusRunning {
				t.Fatalf("exhaustion removed the remaining download: %+v", current)
			}
			r.poll(time.Minute)
			if len(r.events) != 1 {
				t.Fatal(r.events)
			}
		})
	}
}

func TestCancelOnlyAffectsSelectedTaskAndIsIdempotent(t *testing.T) {
	r := newRecoveryRig(t)
	first := r.add(offlineHashA)
	other := r.add(offlineHashB)
	for range 2 {
		result, err := r.s.Cancel(t.Context(), first.ID)
		if err != nil || result.Status != "cancelled" || result.CanCancel {
			t.Fatalf("cancel: %+v, %v", result, err)
		}
	}
	r.poll(30 * time.Second)
	if len(r.remote) != 1 || r.remote[offlineHashB].Hash == "" || r.s.database.OfflineDownload.GetX(t.Context(), other.ID).Status != offlinedownload.StatusRunning {
		t.Fatal("cancel affected another task")
	}
	if !slices.Equal(r.events, []string{"add:" + offlineHashA, "add:" + offlineHashB, "remove:" + offlineHashA}) {
		t.Fatal(r.events)
	}
}

func TestCompletionWinsOverCancelAndSwitch(t *testing.T) {
	for _, cancel := range []bool{true, false} {
		t.Run(map[bool]string{true: "cancel", false: "switch"}[cancel], func(t *testing.T) {
			r := newRecoveryRig(t)
			record := r.add(offlineHashA)
			remote := r.remote[offlineHashA]
			remote.Status = 2
			remote.FileID = "download-folder"
			r.remote[offlineHashA] = remote
			var result domain.OfflineSubmission
			var err error
			if cancel {
				result, err = r.s.Cancel(t.Context(), record.ID)
			} else {
				result, err = r.s.TryNext(t.Context(), record.ID)
			}
			if err != nil || result.Status != "done" || result.ScanTaskID == 0 || len(r.events) != 1 {
				t.Fatalf("completion lost: %+v, %v, %v", result, err, r.events)
			}
			r.poll(30 * time.Second)
			if n := r.s.database.Task.Query().Where(task.TypeEQ("scan")).CountX(t.Context()); n != 2 {
				t.Fatalf("duplicate scans: %d", n)
			}
		})
	}
}

// A switch must not discard a task whose video already landed just because the
// provider still reports a failed/running status.
func TestSwitchCompletesWhenUnfinishedTaskAlreadyHasVideo(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status int
	}{
		{"failed", pan.OfflineStatusFailed},
		{"running", pan.OfflineStatusRunning},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newRecoveryRig(t)
			record := r.add(offlineHashA)
			remote := r.remote[offlineHashA]
			remote.Status = tc.status
			remote.FileID = "download-folder"
			r.remote[offlineHashA] = remote
			r.client.info = func(context.Context, string, string) (pan.FileInfo, error) {
				return pan.FileInfo{
					File: pan.File{ID: "download-folder", Name: "video.mp4", Size: domain.MinVideoSize},
					Path: []pan.Directory{{ID: "10", Name: "Movies"}},
				}, nil
			}

			result, err := r.s.TryNext(t.Context(), record.ID)
			if err != nil || result.Status != "done" || result.ScanTaskID == 0 {
				t.Fatalf("switch should complete task: %+v, %v", result, err)
			}
			if !slices.Equal(r.events, []string{"add:" + offlineHashA}) {
				t.Fatalf("completed task was removed or replaced: %v", r.events)
			}
		})
	}
}

// When the reported output is confirmed absent, the switch still removes the
// stale task and submits the next candidate.
func TestSwitchReplacesTaskWhenRemoteVideoMissing(t *testing.T) {
	for _, tc := range []struct {
		name string
		info func(context.Context, string, string) (pan.FileInfo, error)
	}{
		{"not found", func(context.Context, string, string) (pan.FileInfo, error) {
			return pan.FileInfo{}, pan.ErrNotFound
		}},
		{"undersized video", func(context.Context, string, string) (pan.FileInfo, error) {
			return pan.FileInfo{
				File: pan.File{ID: "gone-video", Name: "preview.mp4", Size: domain.MinVideoSize - 1},
				Path: []pan.Directory{{ID: "10", Name: "Movies"}},
			}, nil
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newRecoveryRig(t)
			record := r.add(offlineHashA)
			remote := r.remote[offlineHashA]
			remote.Status = pan.OfflineStatusFailed
			remote.FileID = "gone-video"
			r.remote[offlineHashA] = remote
			r.client.info = tc.info

			result, err := r.s.TryNext(t.Context(), record.ID)
			if err != nil {
				t.Fatal(err)
			}
			if result.Hash != offlineHashB {
				t.Fatalf("switch did not submit next candidate: %+v", result)
			}
			if !slices.Equal(r.events, []string{"add:" + offlineHashA, "remove:" + offlineHashA, "add:" + offlineHashB}) {
				t.Fatalf("unexpected events: %v", r.events)
			}
		})
	}
}

func TestSwitchWithoutOutputLocation(t *testing.T) {
	for _, tc := range []struct {
		name string
		task pan.OfflineTask
	}{
		{"stalled at zero", pan.OfflineTask{Status: pan.OfflineStatusRunning}},
		{"queued at zero", pan.OfflineTask{Status: pan.OfflineStatusWaiting}},
		{"queued with unknown progress", pan.OfflineTask{Status: pan.OfflineStatusWaiting, ProgressUnknown: true}},
		{"failed after partial progress", pan.OfflineTask{Status: pan.OfflineStatusFailed, Progress: 21, RawProgress: 21.05}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newRecoveryRig(t)
			record := r.add(offlineHashA)
			remote := tc.task
			remote.Hash, remote.DirectoryID = offlineHashA, record.DirectoryID
			r.remote[offlineHashA] = remote
			r.client.info = func(context.Context, string, string) (pan.FileInfo, error) {
				t.Fatal("unexpected output lookup without a file ID")
				return pan.FileInfo{}, nil
			}
			if remote.Status == pan.OfflineStatusRunning {
				r.poll(0)
				r.poll(r.s.policy.zeroProgressTimeout)
			} else if _, err := r.s.TryNext(t.Context(), record.ID); err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(r.events, []string{"add:" + offlineHashA, "remove:" + offlineHashA, "add:" + offlineHashB}) {
				t.Fatalf("unexpected switch events: %v", r.events)
			}
		})
	}
}

func TestAutoSwitchConfirmsFailureWithUnknownProgress(t *testing.T) {
	for _, tc := range []struct {
		name       string
		fresh      pan.OfflineTask
		wantHash   string
		wantStatus offlinedownload.Status
	}{
		{"still failed", pan.OfflineTask{Status: pan.OfflineStatusFailed, ProgressUnknown: true}, offlineHashB, offlinedownload.StatusRunning},
		{"running again", pan.OfflineTask{Status: pan.OfflineStatusRunning}, offlineHashA, offlinedownload.StatusRunning},
		{"completed", pan.OfflineTask{Status: pan.OfflineStatusDone}, offlineHashA, offlinedownload.StatusDone},
		{"video appeared", pan.OfflineTask{Status: pan.OfflineStatusFailed, FileID: "video"}, offlineHashA, offlinedownload.StatusDone},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newRecoveryRig(t)
			record := r.add(offlineHashA)
			calls := 0
			r.client.offlineTasks = func(context.Context, string, int) (pan.OfflinePage, error) {
				calls++
				remote := pan.OfflineTask{Status: pan.OfflineStatusFailed, ProgressUnknown: true}
				if calls > 1 {
					remote = tc.fresh
				}
				remote.Hash, remote.DirectoryID = offlineHashA, record.DirectoryID
				return pan.OfflinePage{PageCount: 1, Tasks: []pan.OfflineTask{remote}}, nil
			}
			r.client.info = func(_ context.Context, _, id string) (pan.FileInfo, error) {
				return pan.FileInfo{
					File: pan.File{ID: id, Name: "video.mp4", Size: domain.MinVideoSize},
					Path: []pan.Directory{{ID: record.DirectoryID, Name: "Movies"}},
				}, nil
			}
			r.poll(0)
			current := r.s.database.OfflineDownload.GetX(t.Context(), record.ID)
			if calls != 2 || current.Recovery.Action != "" {
				t.Fatalf("expected one fresh lookup and no pending action: calls=%d recovery=%+v", calls, current.Recovery)
			}
			if currentHash(current) != tc.wantHash || current.Status != tc.wantStatus || tc.wantHash == offlineHashA && len(r.events) != 1 {
				t.Fatalf("unexpected result: hash=%s status=%s events=%v", currentHash(current), current.Status, r.events)
			}
		})
	}
}

func TestAutoSwitchRetriesAfterFailedRemoval(t *testing.T) {
	for _, tc := range []struct {
		name     string
		wantHash string
	}{
		{"running again", offlineHashA},
		{"gone on second lookup", offlineHashB},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newRecoveryRig(t)
			record := r.add(offlineHashA)
			remote := pan.OfflineTask{Hash: offlineHashA, DirectoryID: record.DirectoryID, Status: pan.OfflineStatusFailed}
			r.remote[offlineHashA] = remote
			r.client.removeOffline = func(context.Context, string, string) error { return context.DeadlineExceeded }
			if err := r.s.Sync(t.Context()); !errors.Is(err, context.DeadlineExceeded) {
				t.Fatalf("expected removal failure, got %v", err)
			}
			pending := r.s.database.OfflineDownload.GetX(t.Context(), record.ID)
			r.now = pending.Recovery.RetryAt
			if tc.wantHash == offlineHashA {
				remote.Status = pan.OfflineStatusRunning
				r.remote[offlineHashA] = remote
			} else {
				remote.ProgressUnknown = true
				page := pan.OfflinePage{PageCount: 1, Tasks: []pan.OfflineTask{remote}}
				r.client.offlineTasks = func(context.Context, string, int) (pan.OfflinePage, error) {
					current := page
					page.Tasks = nil
					return current, nil
				}
			}
			r.poll(0)
			current := r.s.database.OfflineDownload.GetX(t.Context(), record.ID)
			if currentHash(current) != tc.wantHash || current.Recovery.Action != "" || current.Recovery.RemovalStarted {
				t.Fatalf("unexpected retry result: %+v", current.Recovery)
			}
		})
	}
}

func TestDirectoryMatchesTreatsMissingRemoteDirectoryAsUnknown(t *testing.T) {
	if !directoryMatches("", "0") || !directoryMatches("0", "0") ||
		!directoryMatches("folder-1", "folder-1") || directoryMatches("other", "0") {
		t.Fatal("directory ownership comparison lost the unknown-directory rule")
	}
}

func TestDuplicateActiveTaskDirectoryValidation(t *testing.T) {
	for _, tc := range []struct {
		name      string
		directory string
		rejected  bool
	}{
		{"unknown directory", "", false},
		{"other directory", "other", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newRecoveryRig(t)
			sess, err := r.s.drive.OpenSource(t.Context(), firstMountedSource(t, r.s.drive))
			if err != nil {
				t.Fatal(err)
			}
			r.remote[offlineHashA] = pan.OfflineTask{
				Hash: offlineHashA, Status: pan.OfflineStatusRunning, Progress: 10,
				DirectoryID: tc.directory,
			}
			r.client.addOffline = func(context.Context, string, string, string) (string, error) {
				return "", pan.ErrOfflineExists
			}
			got, err := r.s.submit(t.Context(), sess, offlineHashA, &remoteTaskCache{})
			if tc.rejected {
				if !permanentSubmissionRejection(err) {
					t.Fatalf("mismatched directory error = %v", err)
				}
				return
			}
			if err != nil || got.Status != pan.OfflineStatusRunning || len(r.events) != 0 {
				t.Fatalf("unknown directory task was not reused: task=%+v err=%v events=%v",
					got, err, r.events)
			}
		})
	}
}

func TestDuplicateTaskRemoval(t *testing.T) {
	for _, tc := range []struct {
		name     string
		task     pan.OfflineTask
		wantList int
		rejected bool
	}{
		{"failed", pan.OfflineTask{Status: pan.OfflineStatusFailed, Progress: 21}, 0, false},
		{"unknown failure", pan.OfflineTask{Status: pan.OfflineStatusFailed, ProgressUnknown: true}, 1, false},
		{"running again", pan.OfflineTask{Status: pan.OfflineStatusRunning}, 1, false},
		{"done", pan.OfflineTask{Status: pan.OfflineStatusDone}, 0, true},
		{"other directory", pan.OfflineTask{Status: pan.OfflineStatusFailed, DirectoryID: "other"}, 0, true},
		{"other directory with missing output", pan.OfflineTask{Status: pan.OfflineStatusFailed, DirectoryID: "other", FileID: "gone"}, 0, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newRecoveryRig(t)
			sess, err := r.s.drive.OpenSource(t.Context(), firstMountedSource(t, r.s.drive))
			if err != nil {
				t.Fatal(err)
			}
			remote := tc.task
			remote.Hash = offlineHashA
			if remote.DirectoryID == "" {
				remote.DirectoryID = sess.Source().Directory.ID
			}
			r.remote[offlineHashA] = remote
			cache := &remoteTaskCache{complete: true}
			cached := remote
			if tc.wantList == 1 {
				cached.Status, cached.ProgressUnknown = pan.OfflineStatusFailed, true
			}
			cache.record(cached)
			add, list := r.client.addOffline, r.client.offlineTasks
			r.client.addOffline = func(ctx context.Context, account, uri, directory string) (string, error) {
				if len(r.remote) != 0 {
					return "", pan.ErrOfflineExists
				}
				return add(ctx, account, uri, directory)
			}
			calls := 0
			r.client.offlineTasks = func(ctx context.Context, account string, page int) (pan.OfflinePage, error) {
				calls++
				return list(ctx, account, page)
			}
			got, err := r.s.submit(t.Context(), sess, offlineHashA, cache)
			if calls != tc.wantList {
				t.Fatalf("unexpected listing count: %d", calls)
			}
			if remote.Status == pan.OfflineStatusRunning {
				if err != nil || got.Status != pan.OfflineStatusRunning || len(r.events) != 0 {
					t.Fatalf("active task was not reused: err=%v events=%v", err, r.events)
				}
			} else if tc.rejected {
				if !permanentSubmissionRejection(err) || len(r.events) != 0 {
					t.Fatalf("expected protected history: err=%v events=%v", err, r.events)
				}
			} else if err != nil || !slices.Equal(r.events, []string{"remove:" + offlineHashA, "add:" + offlineHashA}) {
				t.Fatalf("expected clean resubmission: err=%v events=%v", err, r.events)
			}
		})
	}
}

// Keep an active download with uncertain output, or any task whose output lookup failed.
func TestSwitchKeepsTaskWhenRemoteOutputUnconfirmed(t *testing.T) {
	infoFailure := errors.New("fixture info failure")
	for _, tc := range []struct {
		name string
		task pan.OfflineTask
		info func(context.Context, string, string) (pan.FileInfo, error)
		want func(error) bool
	}{
		{"fractional progress", pan.OfflineTask{Status: pan.OfflineStatusRunning, RawProgress: 0.8}, nil, func(err error) bool { return domain.IsKind(err, domain.KindConflict) }},
		{"unknown progress", pan.OfflineTask{Status: pan.OfflineStatusRunning, ProgressUnknown: true}, nil, func(err error) bool { return domain.IsKind(err, domain.KindConflict) }},
		{"info error", pan.OfflineTask{Status: pan.OfflineStatusFailed, FileID: "download-folder"}, func(context.Context, string, string) (pan.FileInfo, error) {
			return pan.FileInfo{}, infoFailure
		}, func(err error) bool { return errors.Is(err, infoFailure) }},
		{"unclassified not found", pan.OfflineTask{Status: pan.OfflineStatusFailed, FileID: "download-folder"}, func(context.Context, string, string) (pan.FileInfo, error) {
			return pan.FileInfo{}, domain.E(domain.KindNotFound, "parent directory missing", nil)
		}, func(err error) bool { return domain.IsKind(err, domain.KindNotFound) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newRecoveryRig(t)
			record := r.add(offlineHashA)
			remote := tc.task
			remote.Hash, remote.DirectoryID = offlineHashA, record.DirectoryID
			r.remote[offlineHashA] = remote
			if tc.info != nil {
				r.client.info = tc.info
			}

			if _, err := r.s.TryNext(t.Context(), record.ID); err == nil {
				t.Fatal("expected the switch to abort")
			} else if !tc.want(err) {
				t.Fatalf("unexpected error: %v", err)
			}
			if len(r.remote) != 1 || len(r.events) != 1 {
				t.Fatalf("task removed without confirming output: remote=%v events=%v", r.remote, r.events)
			}
			current := r.s.database.OfflineDownload.GetX(t.Context(), record.ID)
			if current.Recovery.Action != actionSwitch || current.Recovery.RetryAt.IsZero() {
				t.Fatalf("switch was not deferred: %+v", current.Recovery)
			}
		})
	}
}

// A retry after a failed removal must still confirm the output before deleting.
func TestSwitchRetryCompletesWhenVideoLandedAfterFailedRemoval(t *testing.T) {
	r := newRecoveryRig(t)
	record := r.add(offlineHashA)
	remote := r.remote[offlineHashA]
	remote.Status = pan.OfflineStatusFailed
	remote.FileID = "download-folder"
	r.remote[offlineHashA] = remote
	remove := r.client.removeOffline
	r.client.removeOffline = func(context.Context, string, string) error {
		return errors.New("fixture removal failed")
	}
	if _, err := r.s.TryNext(t.Context(), record.ID); err == nil {
		t.Fatal("expected removal failure")
	}
	if pending := r.s.database.OfflineDownload.GetX(t.Context(), record.ID); !pending.Recovery.RemovalStarted {
		t.Fatalf("removal checkpoint missing: %+v", pending.Recovery)
	}

	r.client.removeOffline = remove
	r.client.info = func(context.Context, string, string) (pan.FileInfo, error) {
		return pan.FileInfo{
			File: pan.File{ID: "download-folder", Name: "video.mp4", Size: domain.MinVideoSize},
			Path: []pan.Directory{{ID: "10", Name: "Movies"}},
		}, nil
	}
	result, err := r.s.TryNext(t.Context(), record.ID)
	if err != nil || result.Status != "done" || result.ScanTaskID == 0 {
		t.Fatalf("switch retry should complete task: %+v, %v", result, err)
	}
	if !slices.Equal(r.events, []string{"add:" + offlineHashA}) {
		t.Fatalf("retry removed a task with video: %v", r.events)
	}
}

// The directory branch uses the same size threshold as a direct file.
func TestSwitchChecksVideoSizeInsideRemoteDirectory(t *testing.T) {
	for _, tc := range []struct {
		name string
		size int64
		done bool
	}{
		{"video present", domain.MinVideoSize, true},
		{"undersized video", domain.MinVideoSize - 1, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newRecoveryRig(t)
			record := r.add(offlineHashA)
			remote := r.remote[offlineHashA]
			remote.Status = pan.OfflineStatusFailed
			remote.FileID = "download-folder"
			r.remote[offlineHashA] = remote
			r.client.info = func(context.Context, string, string) (pan.FileInfo, error) {
				return pan.FileInfo{
					File: pan.File{ID: "download-folder", Name: "folder", IsDirectory: true},
					Path: []pan.Directory{{ID: "10", Name: "Movies"}},
				}, nil
			}
			r.client.list = func(context.Context, string, string, int, int) (pan.FilePage, error) {
				return pan.FilePage{
					Path:  []pan.Directory{{ID: "10", Name: "Movies"}},
					Files: []pan.File{{ID: "video", Name: "video.mp4", Size: tc.size}},
					Total: 1,
				}, nil
			}

			result, err := r.s.TryNext(t.Context(), record.ID)
			if err != nil {
				t.Fatal(err)
			}
			if tc.done {
				if result.Status != "done" || result.ScanTaskID == 0 || !slices.Equal(r.events, []string{"add:" + offlineHashA}) {
					t.Fatalf("directory video should complete task: %+v, %v", result, r.events)
				}
				return
			}
			if result.Hash != offlineHashB || !slices.Equal(r.events, []string{"add:" + offlineHashA, "remove:" + offlineHashA, "add:" + offlineHashB}) {
				t.Fatalf("undersized directory video should switch: %+v, %v", result, r.events)
			}
		})
	}
}

func TestFailedCancellationNeverSubmitsReplacement(t *testing.T) {
	r := newRecoveryRig(t)
	record := r.add(offlineHashA)
	failure := errors.New("fixture removal failed")
	r.client.removeOffline = func(context.Context, string, string) error { return failure }
	if _, err := r.s.TryNext(t.Context(), record.ID); !errors.Is(err, failure) {
		t.Fatal(err)
	}
	current := r.s.database.OfflineDownload.GetX(t.Context(), record.ID)
	if current.Hash != offlineHashA || current.Recovery.Action != actionSwitch || len(r.events) != 1 {
		t.Fatalf("failed removal advanced candidate: %+v", current)
	}
	r.poll(30 * time.Second)
	if len(r.events) != 1 {
		t.Fatal(r.events)
	}
	// Cancellation may succeed remotely while its response is lost. A later
	// complete listing resolves the checkpoint before submitting the replacement.
	delete(r.remote, offlineHashA)
	add := r.client.addOffline
	r.client.addOffline = func(ctx context.Context, token, uri, dir string) (string, error) {
		pending := r.s.database.OfflineDownload.GetX(ctx, record.ID)
		if currentHash(pending) != offlineHashB || pending.Recovery.Action != actionSubmit || len(r.remote) != 0 {
			t.Fatalf("replacement submitted before cancellation checkpoint: %+v, %+v", pending, r.remote)
		}
		return add(ctx, token, uri, dir)
	}
	r.now = current.Recovery.RetryAt
	r.poll(0)
	if !slices.Equal(r.events, []string{"add:" + offlineHashA, "add:" + offlineHashB}) {
		t.Fatal(r.events)
	}
}

func TestInvalidMagnetNeverCreatesSubmission(t *testing.T) {
	r := newRecoveryRig(t)
	ctx := t.Context()
	hash := strings.Repeat("x", 40)
	r.s.catalogue.(*stubCatalogue).magnets["ABP-002"] = []domain.Magnet{{Hash: hash}}
	_, err := r.s.AddForAccount(ctx, "100", "", "ABP-002", hash)
	if !domain.IsKind(err, domain.KindInvalid) || len(r.events) != 0 || r.s.database.OfflineDownload.Query().ExistX(ctx) {
		t.Fatalf("invalid hash reached submission: %v, events=%v", err, r.events)
	}
}

func TestRejectedSubmissionStopsAndCancelsLocally(t *testing.T) {
	for _, cause := range []error{
		domain.E(domain.KindInvalid, "无效磁力", nil),
		domain.E(domain.KindConflict, "空间不足", nil),
		pan.ErrNotFound,
		pan.ErrOfflineExists,
	} {
		t.Run(cause.Error(), func(t *testing.T) {
			r := newRecoveryRig(t)
			ctx := t.Context()
			adds := 0
			r.client.addOffline = func(context.Context, string, string, string) (string, error) {
				adds++
				return "", cause
			}
			// A task owned by another directory must survive local controls.
			r.remote[offlineHashA] = pan.OfflineTask{Hash: offlineHashA, Status: pan.OfflineStatusRunning, DirectoryID: "other"}
			if _, err := r.s.AddForAccount(ctx, "100", "", "fixture-movie", offlineHashA); err == nil {
				t.Fatal("expected rejection")
			}
			record := r.s.database.OfflineDownload.Query().OnlyX(ctx)
			state := record.Recovery
			if record.Status != offlinedownload.StatusFailed || record.Error == nil || state.Action != "" ||
				state.SubmissionStarted || state.SwitchPending || !state.RetryAt.IsZero() {
				t.Fatalf("rejected submission still active: %s, %+v", record.Status, state)
			}
			r.poll(24 * time.Hour)
			activity, err := r.s.Activity(ctx)
			if err != nil || len(activity.Tasks) != 1 || activity.Tasks[0].DownloadState != "" || activity.Tasks[0].CanSwitch {
				t.Fatalf("rejected submission projection: %+v, %v", activity.Tasks, err)
			}
			if _, err := r.s.TryNext(ctx, record.ID); err == nil {
				t.Fatal("rejected submission unexpectedly switched")
			}
			result, err := r.s.Cancel(ctx, record.ID)
			if err != nil || result.Status != "cancelled" || adds != 1 || len(r.events) != 0 || len(r.remote) != 1 {
				t.Fatalf("cancel = %+v, %v, adds=%d, events=%v", result, err, adds, r.events)
			}
		})
	}
}

func TestSubmissionRetryBudgetSurvivesRestart(t *testing.T) {
	r := newRecoveryRig(t)
	ctx := t.Context()
	adds := 0
	r.client.addOffline = func(context.Context, string, string, string) (string, error) {
		adds++
		return "", context.DeadlineExceeded
	}
	if _, err := r.s.AddForAccount(ctx, "100", "", "fixture-movie", offlineHashA); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal(err)
	}
	for i, minutes := range []time.Duration{1, 2, 4, 8, 16} {
		record := r.s.database.OfflineDownload.Query().OnlyX(ctx)
		if !record.Recovery.RetryAt.Equal(r.now.Add(minutes * time.Minute)) {
			t.Fatalf("retry %d due at %v", i+1, record.Recovery.RetryAt)
		}
		if i == 2 {
			r.s = New(r.s.database, r.s.catalogue, r.s.drive, r.s.tasks, r.s.library, r.s.metadata, r.s.submitTimeout)
			r.s.now = func() time.Time { return r.now }
		}
		r.now = record.Recovery.RetryAt
		if err := r.s.Sync(ctx); !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("retry %d: %v", i+1, err)
		}
	}
	r.poll(24 * time.Hour)
	record := r.s.database.OfflineDownload.Query().OnlyX(ctx)
	if adds != 6 || record.Status != offlinedownload.StatusFailed || record.Recovery.Action != "" ||
		!record.Recovery.RetryAt.IsZero() || !record.Recovery.SubmissionStarted || record.Error == nil {
		t.Fatalf("budget failed: adds=%d, status=%s, recovery=%+v", adds, record.Status, record.Recovery)
	}
	if _, err := r.s.AddForAccount(ctx, "100", "", "fixture-movie", offlineHashA); !domain.IsKind(err, domain.KindConflict) || adds != 6 {
		t.Fatalf("duplicated unconfirmed submission: %v, adds=%d", err, adds)
	}
	r.remote[offlineHashA] = pan.OfflineTask{Hash: offlineHashA, Status: pan.OfflineStatusRunning, DirectoryID: "other"}
	if _, err := r.s.Cancel(ctx, record.ID); !domain.IsKind(err, domain.KindConflict) {
		t.Fatalf("timeout lost cancellation guard: %v", err)
	}
	r.now = r.now.Add(cancelForceAfter)
	if result, err := r.s.Cancel(ctx, record.ID); err != nil || result.Status != "cancelled" || len(r.remote) != 1 {
		t.Fatalf("forced cancel after exhaustion: %+v, %v", result, err)
	}
}

func TestLegacySubmissionOverBudgetOnlyChecksRemote(t *testing.T) {
	r := newRecoveryRig(t)
	ctx := t.Context()
	r.client.addOffline = func(context.Context, string, string, string) (string, error) {
		return "", context.DeadlineExceeded
	}
	if _, err := r.s.AddForAccount(ctx, "100", "", "fixture-movie", offlineHashA); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal(err)
	}
	record := r.s.database.OfflineDownload.Query().OnlyX(ctx)
	record.Recovery.Failures = 20
	r.s.database.OfflineDownload.UpdateOneID(record.ID).SetRecovery(record.Recovery).ExecX(ctx)
	r.client.addOffline = func(context.Context, string, string, string) (string, error) {
		t.Fatal("resubmitted an exhausted checkpoint")
		return "", nil
	}
	r.now = record.Recovery.RetryAt
	if err := r.s.Sync(ctx); !domain.IsKind(err, domain.KindBusy) {
		t.Fatal(err)
	}
	if got := r.s.database.OfflineDownload.GetX(ctx, record.ID); got.Status != offlinedownload.StatusFailed || got.Recovery.Action != "" {
		t.Fatalf("legacy checkpoint still scheduled: %+v", got.Recovery)
	}
}

func TestReplacementRejectionAfterRateLimit(t *testing.T) {
	r := newRecoveryRig(t)
	ctx := t.Context()
	original := r.add(offlineHashA)
	adds := 0
	r.client.addOffline = func(context.Context, string, string, string) (string, error) {
		adds++
		if adds == 1 {
			return "", pan.NewRateLimitError("")
		}
		return "", domain.E(domain.KindInvalid, "无效磁力", nil)
	}
	if _, err := r.s.TryNext(ctx, original.ID); !domain.IsKind(err, domain.KindRateLimited) {
		t.Fatal(err)
	}
	r.poll(pan.RateLimitCooldown - time.Second)
	if adds != 1 {
		t.Fatal("ignored provider cooldown")
	}
	r.now = r.now.Add(time.Second)
	if err := r.s.Sync(ctx); !domain.IsKind(err, domain.KindInvalid) {
		t.Fatal(err)
	}
	r.poll(24 * time.Hour)
	current := r.s.database.OfflineDownload.GetX(ctx, original.ID)
	if current.Status != offlinedownload.StatusFailed || currentHash(current) != offlineHashB ||
		current.Recovery.SubmissionStarted || len(current.Recovery.Attempts) != 2 || adds != 2 {
		t.Fatalf("rejected replacement retried: adds=%d, %+v", adds, current.Recovery)
	}
}

func TestRejectionAfterTimeoutKeepsEarlierSubmissionGuard(t *testing.T) {
	r := newRecoveryRig(t)
	ctx := t.Context()
	r.client.addOffline = func(context.Context, string, string, string) (string, error) {
		return "", context.DeadlineExceeded
	}
	if _, err := r.s.AddForAccount(ctx, "100", "", "fixture-movie", offlineHashA); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal(err)
	}
	r.client.addOffline = func(context.Context, string, string, string) (string, error) {
		return "", domain.E(domain.KindConflict, "空间不足", nil)
	}
	r.now = r.now.Add(time.Minute)
	if err := r.s.Sync(ctx); !domain.IsKind(err, domain.KindConflict) {
		t.Fatal(err)
	}
	record := r.s.database.OfflineDownload.Query().OnlyX(ctx)
	if record.Status != offlinedownload.StatusFailed || !record.Recovery.SubmissionStarted || record.Recovery.Action != "" {
		t.Fatalf("lost earlier submission: %+v", record.Recovery)
	}
	if _, err := r.s.Cancel(ctx, record.ID); !domain.IsKind(err, domain.KindConflict) {
		t.Fatalf("cancel did not wait for late task: %v", err)
	}
	r.remote[offlineHashA] = pan.OfflineTask{Hash: offlineHashA, Status: pan.OfflineStatusRunning, DirectoryID: "10"}
	r.poll(time.Minute)
	if len(r.remote) != 0 || r.s.database.OfflineDownload.GetX(ctx, record.ID).Status != offlinedownload.StatusCancelled {
		t.Fatal("late task was left running")
	}
}

func TestRateLimitedSubmissionCanCancelLocally(t *testing.T) {
	r := newRecoveryRig(t)
	ctx := t.Context()
	r.client.addOffline = func(context.Context, string, string, string) (string, error) {
		return "", pan.NewRateLimitError("")
	}
	if _, err := r.s.AddForAccount(ctx, "100", "", "fixture-movie", offlineHashA); !domain.IsKind(err, domain.KindRateLimited) {
		t.Fatal(err)
	}
	record := r.s.database.OfflineDownload.Query().OnlyX(ctx)
	r.client.offlineTasks = func(context.Context, string, int) (pan.OfflinePage, error) {
		t.Fatal("unexpected remote lookup")
		return pan.OfflinePage{}, nil
	}
	if result, err := r.s.Cancel(ctx, record.ID); err != nil || result.Status != "cancelled" {
		t.Fatalf("cancel: %+v, %v", result, err)
	}
}

func TestReceiptSurvivesFailedSubmissionWrite(t *testing.T) {
	r := newRecoveryRig(t)
	ctx := t.Context()
	adds := 0
	r.client.addOffline = func(context.Context, string, string, string) (string, error) {
		adds++
		return offlineHashB, nil
	}
	// Fail just the first write following the provider response.
	interrupted := false
	r.s.database.OfflineDownload.Use(func(next ent.Mutator) ent.Mutator {
		return ent.MutateFunc(func(ctx context.Context, m ent.Mutation) (ent.Value, error) {
			if m.Op().Is(ent.OpUpdateOne) && !interrupted {
				interrupted = true
				return nil, errors.New("receipt write interrupted")
			}
			return next.Mutate(ctx, m)
		})
	})
	if _, err := r.s.AddForAccount(ctx, "100", "", "fixture-movie", offlineHashA); err == nil {
		t.Fatal("expected local write failure")
	}
	record := r.s.database.OfflineDownload.Query().OnlyX(ctx)
	r.now = record.Recovery.RetryAt
	if err := r.s.Sync(ctx); !domain.IsKind(err, domain.KindBusy) || adds != 1 {
		t.Fatalf("missing receipt triggered another submission: %v, adds=%d", err, adds)
	}
	r.remote[offlineHashB] = pan.OfflineTask{Hash: offlineHashB, Status: pan.OfflineStatusRunning, DirectoryID: "10"}
	if result, err := r.s.Cancel(ctx, record.ID); err != nil || result.Status != "cancelled" || len(r.remote) != 0 {
		t.Fatalf("receipt not used for cancellation: %+v, %v", result, err)
	}
}

func TestSubmissionTimeoutRecoversWithoutAnotherAdd(t *testing.T) {
	r := newRecoveryRig(t)
	add := r.client.addOffline
	r.client.addOffline = func(ctx context.Context, token, uri, dir string) (string, error) {
		_, _ = add(ctx, token, uri, dir)
		return "", context.DeadlineExceeded
	}
	if _, err := r.s.AddForAccount(t.Context(), "100", "", "fixture-movie", offlineHashA); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal(err)
	}
	record := r.s.database.OfflineDownload.Query().OnlyX(t.Context())
	if record.Recovery.Action != actionSubmit || !record.Recovery.SubmissionStarted {
		t.Fatalf("submission intent lost: %+v", record)
	}
	r.s = New(r.s.database, r.s.catalogue, r.s.drive, r.s.tasks, r.s.library, r.s.metadata, r.s.submitTimeout)
	r.s.now = func() time.Time { return r.now }
	r.now = record.Recovery.RetryAt
	r.poll(0)
	current := r.s.database.OfflineDownload.GetX(t.Context(), record.ID)
	if current.Recovery.Action != "" || current.InfoHash != offlineHashA || len(r.events) != 1 || len(current.Recovery.Attempts) != 1 {
		t.Fatalf("timeout duplicated submission: %+v, %v", current, r.events)
	}
}

func TestCancelBetweenSwitchAndSubmissionDoesNotStartNext(t *testing.T) {
	r := newRecoveryRig(t)
	record := r.add(offlineHashA)
	add := r.client.addOffline
	r.client.addOffline = func(ctx context.Context, token, uri, dir string) (string, error) {
		if strings.TrimPrefix(uri, "magnet:?xt=urn:btih:") == offlineHashB {
			return "", context.DeadlineExceeded
		}
		return add(ctx, token, uri, dir)
	}
	if _, err := r.s.TryNext(t.Context(), record.ID); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected submission failure, got %v", err)
	}
	r.client.addOffline = add
	// The replacement submission outcome is unknown, so cancellation waits
	// instead of assuming the remote task is absent.
	if _, err := r.s.Cancel(t.Context(), record.ID); err == nil || !domain.IsKind(err, domain.KindConflict) {
		t.Fatalf("cancel must wait for unconfirmed replacement: %v", err)
	}
	r.now = r.now.Add(cancelForceAfter)
	if _, err := r.s.Cancel(t.Context(), record.ID); err != nil {
		t.Fatal(err)
	}
	r.poll(time.Minute)
	if len(r.remote) != 0 || !slices.Equal(r.events, []string{"add:" + offlineHashA, "remove:" + offlineHashA}) || r.s.database.OfflineDownload.GetX(t.Context(), record.ID).Status != offlinedownload.StatusCancelled {
		t.Fatal("cancel started next candidate", r.events)
	}
}

// A cancel must not abandon a submission whose remote outcome is still
// unknown just because the task list has not caught up yet.
func TestCancelWaitsForUnconfirmedSubmission(t *testing.T) {
	r := newRecoveryRig(t)
	r.client.addOffline = func(context.Context, string, string, string) (string, error) {
		return "", context.DeadlineExceeded
	}
	if _, err := r.s.AddForAccount(t.Context(), "100", "", "fixture-movie", offlineHashA); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal(err)
	}
	record := r.s.database.OfflineDownload.Query().OnlyX(t.Context())
	if !record.Recovery.SubmissionStarted {
		t.Fatalf("submission intent lost: %+v", record)
	}
	if _, err := r.s.Cancel(t.Context(), record.ID); err == nil || !domain.IsKind(err, domain.KindConflict) {
		t.Fatalf("cancel without remote confirmation: %v", err)
	}
	pending := r.s.database.OfflineDownload.GetX(t.Context(), record.ID)
	if pending.Status != offlinedownload.StatusRunning || pending.Recovery.Action != actionCancel || !pending.Recovery.CancellingAt.Equal(r.now) {
		t.Fatalf("unconfirmed cancel changed state: %+v", pending)
	}
	// The next scheduled observation sees the task and removes it before
	// marking the record cancelled.
	r.remote[offlineHashA] = pan.OfflineTask{Hash: offlineHashA, Status: pan.OfflineStatusRunning, FileID: "download-a", DirectoryID: "10"}
	r.now = pending.Recovery.RetryAt
	r.poll(0)
	current := r.s.database.OfflineDownload.GetX(t.Context(), record.ID)
	if current.Status != offlinedownload.StatusCancelled || len(r.remote) != 0 {
		t.Fatalf("confirmed task was not cancelled: %+v, %v", current, r.remote)
	}
}

func TestExplicitCancelForcesAfterGracePeriod(t *testing.T) {
	r := newRecoveryRig(t)
	r.client.addOffline = func(context.Context, string, string, string) (string, error) {
		return "", context.DeadlineExceeded
	}
	if _, err := r.s.AddForAccount(t.Context(), "100", "", "fixture-movie", offlineHashA); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal(err)
	}
	record := r.s.database.OfflineDownload.Query().OnlyX(t.Context())
	if _, err := r.s.Cancel(t.Context(), record.ID); err == nil || !domain.IsKind(err, domain.KindConflict) {
		t.Fatalf("first cancel unexpectedly bypassed confirmation: %v", err)
	}
	r.now = r.now.Add(cancelForceAfter)
	result, err := r.s.Cancel(t.Context(), record.ID)
	if err != nil || result.Status != "cancelled" {
		t.Fatalf("forced cancel: %+v, %v", result, err)
	}
	current := r.s.database.OfflineDownload.GetX(t.Context(), record.ID)
	if len(r.remote) != 0 || len(r.events) != 0 || !current.Recovery.CancellingAt.IsZero() || !current.Recovery.RetryAt.IsZero() {
		t.Fatalf("forced cancel left state behind: %+v, %v, %v", current.Recovery, r.remote, r.events)
	}
}

// Automatic recovery must keep an unconfirmed cancellation pending forever;
// only an explicit user request may force it.
func TestAutomaticRecoveryNeverForcesCancel(t *testing.T) {
	r := newRecoveryRig(t)
	r.client.addOffline = func(context.Context, string, string, string) (string, error) {
		return "", context.DeadlineExceeded
	}
	if _, err := r.s.AddForAccount(t.Context(), "100", "", "fixture-movie", offlineHashA); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal(err)
	}
	record := r.s.database.OfflineDownload.Query().OnlyX(t.Context())
	if _, err := r.s.Cancel(t.Context(), record.ID); err == nil {
		t.Fatal("cancel unexpectedly bypassed confirmation")
	}
	pending := r.s.database.OfflineDownload.GetX(t.Context(), record.ID)
	r.now = pending.Recovery.CancellingAt.Add(cancelForceAfter + time.Minute)
	if err := r.s.Sync(t.Context()); err == nil {
		t.Fatal("automatic recovery resolved an unconfirmed cancellation")
	}
	current := r.s.database.OfflineDownload.GetX(t.Context(), record.ID)
	if current.Status != offlinedownload.StatusRunning || current.Recovery.Action != actionCancel {
		t.Fatalf("automatic recovery forced cancellation: %+v", current)
	}
}

// Checkpoints written before CancellingAt existed must still get a grace
// clock, even when only automatic recovery observes them.
func TestLegacyPendingCancelStartsGraceClock(t *testing.T) {
	r := newRecoveryRig(t)
	record := r.add(offlineHashA)
	delete(r.remote, offlineHashA)
	state := *record.Recovery
	state.Action, state.NextHash, state.SubmissionStarted = actionCancel, "", true
	state.CancellingAt, state.RetryAt = time.Time{}, time.Time{}
	if err := r.s.database.OfflineDownload.UpdateOneID(record.ID).SetRecovery(&state).Exec(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := r.s.Sync(t.Context()); err == nil {
		t.Fatal("unconfirmed legacy cancellation was resolved")
	}
	current := r.s.database.OfflineDownload.GetX(t.Context(), record.ID)
	if current.Status != offlinedownload.StatusRunning || current.Recovery.Action != actionCancel || !current.Recovery.CancellingAt.Equal(r.now) {
		t.Fatalf("legacy cancel clock not started: %+v", current.Recovery)
	}
	r.now = current.Recovery.CancellingAt.Add(cancelForceAfter)
	result, err := r.s.Cancel(t.Context(), record.ID)
	if err != nil || result.Status != "cancelled" {
		t.Fatalf("forced legacy cancel: %+v, %v", result, err)
	}
}

// A submission confirmed earlier is safe to cancel even when its task has
// already disappeared from the provider list.
func TestCancelTreatsMissingConfirmedTaskAsRemoved(t *testing.T) {
	r := newRecoveryRig(t)
	record := r.add(offlineHashA)
	if record.Recovery.SubmissionStarted {
		t.Fatalf("confirmed submission still pending: %+v", record)
	}
	delete(r.remote, offlineHashA)
	result, err := r.s.Cancel(t.Context(), record.ID)
	if err != nil || result.Status != "cancelled" || len(r.events) != 1 {
		t.Fatalf("cancel confirmed task: %+v, %v, %v", result, err, r.events)
	}
}

func TestDisablingAutoSwitchKeepsDownloadAndAllowsManualNext(t *testing.T) {
	r := newRecoveryRig(t)
	r.cfg.AutoSwitch = false
	r.saveConfig(magnet.DefaultPreferences())
	record := r.add(offlineHashA)
	r.poll(30 * time.Second)
	r.poll(30 * time.Second)
	if len(r.events) != 1 || !r.s.database.OfflineDownload.GetX(t.Context(), record.ID).Recovery.Stalled {
		t.Fatal("disabled automation changed download")
	}
	if _, err := r.s.TryNext(t.Context(), record.ID); err != nil {
		t.Fatal(err)
	}
	r.poll(30 * time.Second)
	if len(r.events) != 3 {
		t.Fatal("manual next did not run", r.events)
	}
}

func TestSwitchKeepsHistoryVisibleAndDeduplicatesCurrentCandidate(t *testing.T) {
	r := newRecoveryRig(t)
	record := r.add(offlineHashA)
	// A newer historical row must not shadow the older task after it switches.
	r.s.database.OfflineDownload.Create().SetHash(offlineHashB).SetInfoHash(offlineHashB).
		SetCode(record.Code).SetAccountID(record.AccountID).SetDirectoryID(record.DirectoryID).
		SetStatus(offlinedownload.StatusDone).SaveX(t.Context())
	if _, err := r.s.TryNext(t.Context(), record.ID); err != nil {
		t.Fatal(err)
	}
	r.poll(30 * time.Second)
	activity, err := r.s.Activity(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(activity.Tasks, func(task domain.OfflineSubmission) bool {
		return task.TaskID == record.ID && task.Hash == offlineHashB && task.CanCancel
	}) {
		t.Fatal("switched task vanished", activity)
	}
	for _, hash := range []string{offlineHashA, offlineHashB} {
		result, err := r.s.AddForAccount(t.Context(), "100", "", record.Code, hash)
		if err != nil || result.TaskID != record.ID {
			t.Fatalf("candidate created duplicate: %+v, %v", result, err)
		}
	}
	if len(r.events) != 3 {
		t.Fatal(r.events)
	}
}

func TestRecoveryUsesRemoteHashToExcludeDuplicateCandidates(t *testing.T) {
	r := newRecoveryRig(t)
	add := r.client.addOffline
	r.client.addOffline = func(ctx context.Context, token, uri, dir string) (string, error) {
		_, err := add(ctx, token, uri, dir)
		remote := r.remote[offlineHashA]
		delete(r.remote, offlineHashA)
		remote.Hash = strings.ToUpper(offlineHashB)
		r.remote[offlineHashB] = remote
		return remote.Hash, err
	}
	record := r.add(offlineHashA)
	r.poll(30 * time.Second)
	r.poll(30 * time.Second)
	current := r.s.database.OfflineDownload.GetX(t.Context(), record.ID)
	if !current.Recovery.Exhausted || len(r.events) != 1 {
		t.Fatalf("same info hash counted as a replacement: %+v, %v", current, r.events)
	}
}

func TestRecoveryStopsSwitchingWhenMovieWasIndexed(t *testing.T) {
	r := newRecoveryRig(t)
	record := r.add(offlineHashA)
	film := r.s.database.Movie.Create().SetCode(record.Code).SaveX(t.Context())
	r.s.database.File.Create().SetFileID("existing-video").SetName("existing.mp4").SetSize(1).
		SetAccountID(record.AccountID).SetRootID(record.DirectoryID).SetMovie(film).SaveX(t.Context())
	r.poll(30 * time.Second)
	r.poll(30 * time.Second)
	if got := r.s.database.OfflineDownload.GetX(t.Context(), record.ID); !got.Recovery.Exhausted || len(r.events) != 1 {
		t.Fatalf("indexed movie triggered replacement: %+v", got)
	}
}

func TestManualSwitchResumesAfterErrorWithAutomationDisabled(t *testing.T) {
	r := newRecoveryRig(t)
	r.cfg.AutoSwitch = false
	r.saveConfig(magnet.DefaultPreferences())
	record := r.add(offlineHashA)
	remove := r.client.removeOffline
	r.client.removeOffline = func(context.Context, string, string) error { return errors.New("fixture temporary error") }
	if _, err := r.s.TryNext(t.Context(), record.ID); err == nil {
		t.Fatal("expected removal error")
	}
	current := r.s.database.OfflineDownload.GetX(t.Context(), record.ID)
	r.client.removeOffline = remove
	r.now = current.Recovery.RetryAt
	r.poll(0)
	r.poll(30 * time.Second)
	if currentHash(r.s.database.OfflineDownload.GetX(t.Context(), record.ID)) != offlineHashB || len(r.events) != 3 {
		t.Fatal("manual recovery was disabled", r.events)
	}
}

func TestEnablingAutoSwitchDoesNotReplayFailedHistory(t *testing.T) {
	r := newRecoveryRig(t)
	r.cfg.AutoSwitch = false
	r.saveConfig(magnet.DefaultPreferences())
	record := r.add(offlineHashA)
	remote := r.remote[offlineHashA]
	remote.Status = pan.OfflineStatusFailed
	r.remote[offlineHashA] = remote
	r.poll(30 * time.Second)
	r.cfg.AutoSwitch = true
	r.saveConfig(magnet.DefaultPreferences())
	r.poll(90 * 24 * time.Hour)
	got := r.s.database.OfflineDownload.GetX(t.Context(), record.ID)
	if got.Status != offlinedownload.StatusFailed || got.Recovery.SwitchPending || len(r.events) != 1 {
		t.Fatalf("historical failure restarted: status=%s events=%v", got.Status, r.events)
	}
	if _, err := r.s.TryNext(t.Context(), record.ID); err != nil {
		t.Fatal(err)
	}
	if len(r.events) != 3 || currentHash(r.s.database.OfflineDownload.GetX(t.Context(), record.ID)) != offlineHashB {
		t.Fatalf("manual switch failed: %v", r.events)
	}
}

func TestRecoveryReplacesExplicitFailureButDefersListingErrors(t *testing.T) {
	r := newRecoveryRig(t)
	record := r.add(offlineHashA)
	remote := r.remote[offlineHashA]
	remote.Status = -1
	r.remote[offlineHashA] = remote
	r.poll(30 * time.Second)
	if currentHash(r.s.database.OfflineDownload.GetX(t.Context(), record.ID)) != offlineHashB || len(r.events) != 3 {
		t.Fatal("failed task was not replaced in a single sync cycle", r.events)
	}
}

func TestSyncReusesObservedPagesAcrossRecoveryAndDuplicateHistory(t *testing.T) {
	const (
		hashC = "cccccccccccccccccccccccccccccccccccccccc"
		hashD = "dddddddddddddddddddddddddddddddddddddddd"
	)
	r := newRecoveryRig(t)
	cat := r.s.catalogue.(*stubCatalogue)
	cat.magnets["ABP-002"] = []domain.Magnet{{Hash: hashC}, {Hash: hashD}}

	first := r.add(offlineHashA)
	secondRes, err := r.s.AddForAccount(t.Context(), "100", "", "ABP-002", hashC)
	if err != nil {
		t.Fatal(err)
	}
	r.poll(0)
	second := r.s.database.OfflineDownload.GetX(t.Context(), secondRes.TaskID)

	// Pre-populate stale remote history for hashD on page 2 (its video is gone).
	r.remote[hashD] = pan.OfflineTask{Hash: hashD, Status: pan.OfflineStatusDone, FileID: "gone-video", DirectoryID: "10"}
	r.client.info = func(context.Context, string, string) (pan.FileInfo, error) {
		return pan.FileInfo{}, pan.ErrNotFound
	}
	add := r.client.addOffline
	existedOnce := false
	r.client.addOffline = func(ctx context.Context, token, uri, dir string) (string, error) {
		hash := strings.TrimPrefix(uri, "magnet:?xt=urn:btih:")
		if hash == hashD && !existedOnce {
			existedOnce = true
			return "", pan.ErrOfflineExists
		}
		return add(ctx, token, uri, dir)
	}

	pageCalls := 0
	r.client.offlineTasks = func(_ context.Context, _ string, page int) (pan.OfflinePage, error) {
		pageCalls++
		if page == 1 {
			var tasks []pan.OfflineTask
			if task, ok := r.remote[offlineHashA]; ok {
				tasks = append(tasks, task)
			}
			return pan.OfflinePage{PageCount: 2, Tasks: tasks}, nil
		}
		var tasks []pan.OfflineTask
		for _, h := range []string{hashC, hashD, offlineHashB} {
			if task, ok := r.remote[h]; ok {
				tasks = append(tasks, task)
			}
		}
		return pan.OfflinePage{PageCount: 2, Tasks: tasks}, nil
	}

	r.poll(30 * time.Second)
	pageCalls = 0
	r.poll(30 * time.Second)

	if pageCalls != 2 {
		t.Fatalf("expected 1 full 2-page pass across sync + recovery + duplicate history, got %d page fetches", pageCalls)
	}
	gotFirst := r.s.database.OfflineDownload.GetX(t.Context(), first.ID)
	gotSecond := r.s.database.OfflineDownload.GetX(t.Context(), second.ID)
	if currentHash(gotFirst) != offlineHashB || gotFirst.Recovery.Action != "" {
		t.Fatalf("first task did not switch in one cycle: %+v", gotFirst)
	}
	if currentHash(gotSecond) != hashD || gotSecond.Recovery.Action != "" {
		t.Fatalf("second task did not switch in one cycle: %+v", gotSecond)
	}
}

func TestSyncFallsBackWhenPartialListingMissesPendingSubmission(t *testing.T) {
	const hashC = "cccccccccccccccccccccccccccccccccccccccc"
	r := newRecoveryRig(t)
	cat := r.s.catalogue.(*stubCatalogue)
	cat.magnets["ABP-002"] = []domain.Magnet{{Hash: hashC}}

	// Task 1 is running on page 1 so syncSource stops after page 1.
	_ = r.add(offlineHashA)

	// Task 2 timed out during submission and actually exists on page 2.
	add := r.client.addOffline
	r.client.addOffline = func(ctx context.Context, token, uri, dir string) (string, error) {
		_, _ = add(ctx, token, uri, dir)
		return "", context.DeadlineExceeded
	}
	if _, err := r.s.AddForAccount(t.Context(), "100", "", "ABP-002", hashC); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected timeout, got %v", err)
	}
	r.client.addOffline = add
	pending := r.s.database.OfflineDownload.Query().Where(offlinedownload.HashEQ(hashC)).OnlyX(t.Context())

	pageCalls := 0
	r.client.offlineTasks = func(_ context.Context, _ string, page int) (pan.OfflinePage, error) {
		pageCalls++
		if page == 1 {
			return pan.OfflinePage{PageCount: 2, Tasks: []pan.OfflineTask{r.remote[offlineHashA]}}, nil
		}
		return pan.OfflinePage{PageCount: 2, Tasks: []pan.OfflineTask{r.remote[hashC]}}, nil
	}

	r.now = pending.Recovery.RetryAt
	r.poll(0)

	got := r.s.database.OfflineDownload.GetX(t.Context(), pending.ID)
	if got.Recovery.Action != "" || got.InfoHash != hashC {
		t.Fatalf("pending submission on page 2 was not recovered: %+v", got)
	}
	// Page 1 during sync + pages 1..2 during lookup fallback = 3 page fetches (not skipped as missing).
	if pageCalls != 3 {
		t.Fatalf("expected 3 page fetches with fallback from partial listing, got %d", pageCalls)
	}
}

// A record with an unknown provider status must not freeze the account's
// recovery decisions: other tasks still get their stall detection in the same
// poll, and the record itself stays untouched.
func TestSyncRunsRecoveryDespiteIndividualSyncErrors(t *testing.T) {
	r := newRecoveryRig(t)
	record := r.add(offlineHashA)
	r.cfg.AutoSwitch = false
	r.saveConfig(magnet.DefaultPreferences())
	ctx := t.Context()

	unknown := createDownload(r.s.database, ent.OfflineDownload{
		AccountID: record.AccountID, DirectoryID: record.DirectoryID,
		Code: record.Code, Hash: "unknown-status", InfoHash: "unknown-status",
	}).SetStatus(offlinedownload.StatusRunning).SaveX(ctx)

	r.client.offlineTasks = func(context.Context, string, int) (pan.OfflinePage, error) {
		return pan.OfflinePage{PageCount: 1, Tasks: []pan.OfflineTask{
			r.remote[offlineHashA],
			{Hash: unknown.Hash, Status: 99},
		}}, nil
	}
	r.now = r.now.Add(70 * time.Second)
	if err := r.s.Sync(ctx); err == nil || !strings.Contains(err.Error(), "未知的离线任务状态 99") {
		t.Fatalf("sync error = %v", err)
	}
	if current := r.s.database.OfflineDownload.GetX(ctx, record.ID); !current.Recovery.Stalled {
		t.Fatalf("stalled task was not reported despite the sync error: %+v", current.Recovery)
	}
	if len(r.events) != 1 {
		t.Fatalf("recovery took an action despite AutoSwitch=false: %v", r.events)
	}
	if kept := r.s.database.OfflineDownload.GetX(ctx, unknown.ID); kept.Status != offlinedownload.StatusRunning || kept.Recovery != nil {
		t.Fatalf("unknown status leaked into its record: %+v", kept)
	}
}

// Recovery now runs despite a record's sync error, but a failed update must
// never let it act on stale state: the provider's unknown status is re-checked
// before anything is removed.
func TestSyncRecoveryDefersDestructiveActionOnUnknownStatus(t *testing.T) {
	r := newRecoveryRig(t)
	record := r.add(offlineHashA)
	ctx := t.Context()
	sess, err := r.s.drive.OpenSource(ctx, firstMountedSource(t, r.s.drive))
	if err != nil {
		t.Fatal(err)
	}
	if err := updateTestTask(r.s, ctx, sess, record, pan.OfflineTask{Hash: offlineHashA, Status: pan.OfflineStatusFailed}); err != nil {
		t.Fatal(err)
	}

	unknown := r.remote[offlineHashA]
	unknown.Status = 99
	r.client.offlineTasks = func(context.Context, string, int) (pan.OfflinePage, error) {
		return pan.OfflinePage{PageCount: 1, Tasks: []pan.OfflineTask{unknown}}, nil
	}
	if err := r.s.Sync(ctx); err == nil || !strings.Contains(err.Error(), "未知的离线任务状态 99") {
		t.Fatalf("sync error = %v", err)
	}
	if !slices.Equal(r.events, []string{"add:" + offlineHashA}) || len(r.remote) != 1 {
		t.Fatalf("unknown status reached a destructive action: events=%v remote=%v", r.events, r.remote)
	}
	current := r.s.database.OfflineDownload.GetX(ctx, record.ID)
	if current.Hash != offlineHashA || current.Recovery.Action != actionSwitch || current.Recovery.RetryAt.IsZero() {
		t.Fatalf("switch was not deferred: %+v", current.Recovery)
	}
}

// An incomplete listing must keep suppressing recovery: a page error cannot
// drive stall decisions from the previous observation.
func TestSyncListingErrorDoesNotDriveRecovery(t *testing.T) {
	r := newRecoveryRig(t)
	record := r.add(offlineHashA)
	r.cfg.AutoSwitch = false
	r.saveConfig(magnet.DefaultPreferences())
	ctx := t.Context()

	listingError := errors.New("fixture listing unavailable")
	r.now = r.now.Add(70 * time.Second)
	r.client.offlineTasks = func(context.Context, string, int) (pan.OfflinePage, error) {
		return pan.OfflinePage{}, listingError
	}
	if err := r.s.Sync(ctx); !errors.Is(err, listingError) {
		t.Fatalf("sync error = %v", err)
	}
	current := r.s.database.OfflineDownload.GetX(ctx, record.ID)
	if current.Recovery.Stalled || current.Status != offlinedownload.StatusRunning || len(r.events) != 1 {
		t.Fatalf("listing error drove recovery: %+v events=%v", current.Recovery, r.events)
	}
}

func TestRecoveryDoesNotHeadOfLineBlockAcrossMultipleStalledTasks(t *testing.T) {
	const (
		hashC = "cccccccccccccccccccccccccccccccccccccccc"
		hashD = "dddddddddddddddddddddddddddddddddddddddd"
		hashE = "eeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeee"
		hashF = "ffffffffffffffffffffffffffffffffffffffff"
	)
	r := newRecoveryRig(t)
	cat := r.s.catalogue.(*stubCatalogue)
	cat.magnets["ABP-002"] = []domain.Magnet{{Hash: hashC}, {Hash: hashD}}
	cat.magnets["ABP-003"] = []domain.Magnet{{Hash: hashE}, {Hash: hashF}}

	first := r.add(offlineHashA)
	res2, err := r.s.AddForAccount(t.Context(), "100", "", "ABP-002", hashC)
	if err != nil {
		t.Fatal(err)
	}
	res3, err := r.s.AddForAccount(t.Context(), "100", "", "ABP-003", hashE)
	if err != nil {
		t.Fatal(err)
	}
	r.poll(0)

	// Make the first task fail removal; tasks 2 and 3 must still switch in the same cycle.
	remove := r.client.removeOffline
	removeFailure := errors.New("fixture temporary remove failure")
	r.client.removeOffline = func(ctx context.Context, token, hash string) error {
		if hash == offlineHashA {
			return removeFailure
		}
		return remove(ctx, token, hash)
	}

	r.poll(30 * time.Second)
	r.now = r.now.Add(30 * time.Second)
	if err := r.s.Sync(t.Context()); !errors.Is(err, removeFailure) {
		t.Fatalf("expected first task error to surface, got %v", err)
	}

	got1 := r.s.database.OfflineDownload.GetX(t.Context(), first.ID)
	got2 := r.s.database.OfflineDownload.GetX(t.Context(), res2.TaskID)
	got3 := r.s.database.OfflineDownload.GetX(t.Context(), res3.TaskID)
	if currentHash(got1) != offlineHashA || got1.Recovery.Action != actionSwitch {
		t.Fatalf("first task should remain pending switch retry: %+v", got1)
	}
	if currentHash(got2) != hashD || got2.Recovery.Action != "" {
		t.Fatalf("second task was blocked by first task: %+v", got2)
	}
	if currentHash(got3) != hashF || got3.Recovery.Action != "" {
		t.Fatalf("third task was blocked by first task: %+v", got3)
	}
}

func TestSyncRefreshesCompleteCacheWhenAddReportsOfflineExists(t *testing.T) {
	r := newRecoveryRig(t)
	record := r.add(offlineHashA)

	// Remote listing initially only has offlineHashA (complete 1-page snapshot).
	// When replacement hashB is submitted, 115 reports ErrOfflineExists because
	// an external task appeared after the initial listing.
	r.client.info = func(context.Context, string, string) (pan.FileInfo, error) {
		return pan.FileInfo{}, pan.ErrNotFound
	}
	add := r.client.addOffline
	existedOnce := false
	r.client.addOffline = func(ctx context.Context, token, uri, dir string) (string, error) {
		hash := strings.TrimPrefix(uri, "magnet:?xt=urn:btih:")
		if hash == offlineHashB && !existedOnce {
			existedOnce = true
			r.remote[offlineHashB] = pan.OfflineTask{Hash: strings.ToUpper(offlineHashB), Status: pan.OfflineStatusDone, FileID: "stale-video", DirectoryID: "10"}
			return "", pan.ErrOfflineExists
		}
		return add(ctx, token, uri, dir)
	}

	pageCalls := 0
	list := r.client.offlineTasks
	r.client.offlineTasks = func(ctx context.Context, token string, page int) (pan.OfflinePage, error) {
		pageCalls++
		return list(ctx, token, page)
	}

	r.poll(30 * time.Second)
	pageCalls = 0
	r.poll(30 * time.Second)

	if pageCalls != 2 {
		t.Fatalf("expected 1 initial pass + 1 forced refresh on ErrOfflineExists, got %d page fetches", pageCalls)
	}
	got := r.s.database.OfflineDownload.GetX(t.Context(), record.ID)
	if currentHash(got) != offlineHashB || got.Recovery.Action != "" {
		t.Fatalf("replacement did not recover after ErrOfflineExists cache miss: %+v", got)
	}
}

func TestRecoveryStopsSourceOnAccountAuthError(t *testing.T) {
	const (
		hashC = "cccccccccccccccccccccccccccccccccccccccc"
		hashD = "dddddddddddddddddddddddddddddddddddddddd"
	)
	r := newRecoveryRig(t)
	cat := r.s.catalogue.(*stubCatalogue)
	cat.magnets["ABP-002"] = []domain.Magnet{{Hash: hashC}, {Hash: hashD}}

	_ = r.add(offlineHashA)
	res2, err := r.s.AddForAccount(t.Context(), "100", "", "ABP-002", hashC)
	if err != nil {
		t.Fatal(err)
	}
	r.poll(0)

	removeCalls := 0
	r.client.refreshToken = func(context.Context, string) (pan.Tokens, error) {
		return pan.Tokens{}, pan.ErrUnauthorized
	}
	r.client.removeOffline = func(_ context.Context, _, hash string) error {
		removeCalls++
		if hash != offlineHashA {
			t.Fatalf("unexpected remove for later task %s after auth error", hash)
		}
		return pan.ErrUnauthorized
	}

	r.poll(30 * time.Second)
	r.poll(30 * time.Second)

	if removeCalls != 1 {
		t.Fatalf("expected recovery to abort source on ErrUnauthorized, got %d remove calls", removeCalls)
	}
	got2 := r.s.database.OfflineDownload.GetX(t.Context(), res2.TaskID)
	if currentHash(got2) != hashC || got2.Recovery.Action != "" {
		t.Fatalf("second task should not have started after account auth failure: %+v", got2)
	}
}

func TestCancelFailedTaskErrorDoesNotRegressStatusToRunning(t *testing.T) {
	r := newRecoveryRig(t)
	record := r.add(offlineHashA)
	r.s.database.OfflineDownload.UpdateOneID(record.ID).SetStatus(offlinedownload.StatusFailed).ExecX(t.Context())
	r.remote[offlineHashA] = pan.OfflineTask{Hash: offlineHashA, Status: pan.OfflineStatusFailed, FileID: "download-a", DirectoryID: "10"}

	failure := errors.New("remove failed")
	r.client.removeOffline = func(context.Context, string, string) error {
		return failure
	}
	if _, err := r.s.Cancel(t.Context(), record.ID); !errors.Is(err, failure) {
		t.Fatalf("cancel error = %v, want %v", err, failure)
	}
	got := r.s.database.OfflineDownload.GetX(t.Context(), record.ID)
	if got.Status != offlinedownload.StatusFailed {
		t.Fatalf("failed task regressed to status %q on cancel error", got.Status)
	}
	if got.Recovery == nil || got.Recovery.Action != actionCancel {
		t.Fatalf("cancel action not persisted: %+v", got.Recovery)
	}
}

func TestAdvanceRespectsRetryAtUpdatedWhileWaitingForOperationLock(t *testing.T) {
	r := newRecoveryRig(t)
	record := r.add(offlineHashA)
	state := recovery(record, r.s.database.OfflineDownload.GetX(t.Context(), record.ID).Recovery.Preferences)
	state.Action = actionSwitch
	state.NextHash = offlineHashB
	r.s.database.OfflineDownload.UpdateOneID(record.ID).SetRecovery(state).ExecX(t.Context())

	unlockHash, err := r.s.operations.Lock(t.Context(), record.AccountID, offlineHashB)
	if err != nil {
		t.Fatal(err)
	}
	remoteCalls := 0
	r.client.removeOffline = func(context.Context, string, string) error {
		remoteCalls++
		return nil
	}

	done := make(chan error, 1)
	go func() {
		_, advanceErr := r.s.advance(t.Context(), record.ID, "", nil)
		done <- advanceErr
	}()

	// Wait briefly so advance acquires lockTask and blocks on operations.Lock(offlineHashB).
	time.Sleep(30 * time.Millisecond)
	retryAt := r.now.Add(5 * time.Minute)
	updated := recovery(r.s.database.OfflineDownload.GetX(t.Context(), record.ID), state.Preferences)
	updated.RetryAt = retryAt
	updated.Failures = 3
	r.s.database.OfflineDownload.UpdateOneID(record.ID).SetRecovery(updated).ExecX(t.Context())
	unlockHash()

	if err := <-done; err != nil {
		t.Fatalf("advance returned error: %v", err)
	}
	if remoteCalls != 0 {
		t.Fatalf("advance ignored fresh RetryAt and made %d remote calls", remoteCalls)
	}
	got := r.s.database.OfflineDownload.GetX(t.Context(), record.ID)
	if got.Recovery == nil || !got.Recovery.RetryAt.Equal(retryAt) || got.Recovery.Failures != 3 {
		t.Fatalf("advance overwrote fresh backoff state: %+v", got.Recovery)
	}
}

func TestRecordSubmissionPersistsCompletionWithoutScanAfterMountChange(t *testing.T) {
	r := newRecoveryRig(t)
	record := r.add(offlineHashA)

	// Simulate mount directory change after remote submission succeeded.
	r.client.list = func(context.Context, string, string, int, int) (pan.FilePage, error) {
		return pan.FilePage{Path: []pan.Directory{{ID: "0", Name: "root"}, {ID: "20", Name: "NewDir"}}}, nil
	}
	if _, err := r.s.drive.SelectDirectoryForAccount(t.Context(), record.AccountID, "20"); err != nil {
		t.Fatal(err)
	}

	state := recovery(record, r.s.database.OfflineDownload.GetX(t.Context(), record.ID).Recovery.Preferences)
	err := r.s.recordSubmission(t.Context(), record, state, pan.OfflineTask{
		Hash:   offlineHashB,
		Status: pan.OfflineStatusDone,
		FileID: "download-b",
	})
	if err != nil {
		t.Fatalf("recordSubmission error = %v", err)
	}
	got := r.s.database.OfflineDownload.GetX(t.Context(), record.ID)
	if got.Status != offlinedownload.StatusDone || got.FileID != "download-b" || got.ScanTaskID != 0 {
		t.Fatalf("expected completion persisted without targeted scan after mount change: %+v", got)
	}
}
