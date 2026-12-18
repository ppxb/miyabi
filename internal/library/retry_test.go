package library

import (
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/ppxb/miyabi/internal/domain"
	"github.com/ppxb/miyabi/internal/ent"
	"github.com/ppxb/miyabi/internal/ent/movie"
	"github.com/ppxb/miyabi/internal/ent/task"
	"github.com/ppxb/miyabi/internal/library/scan"
	"github.com/ppxb/miyabi/internal/tasks"
)

func TestRetryScanPreservesCheckpointAndSource(t *testing.T) {
	lib, parent, _ := libraryFixture(t)
	ctx := t.Context()
	input := domain.ScanPayload{
		ScanID: "resume-marker",
		Source: domain.LibrarySource{AccountID: "100", Directory: domain.LibraryDirectory{ID: "10", Name: "Movies", Path: "/Movies"}},
		Scan:   domain.ScanProgress{Stage: "scanning", FilesScanned: 7},
	}
	checkpoint, err := tasks.EncodePayload(input)
	if err != nil {
		t.Fatal(err)
	}
	record := lib.database.Task.GetX(ctx, parent.ID)
	record.Update().SetPayload(checkpoint).SetStatus(task.StatusFailed).SetRetryCount(3).SetError("fixture failure").ExecX(ctx)
	if err := scan.SaveScanCheckpoint(ctx, lib.database, record.ID, input, []scan.Directory{{ID: "20", Path: "/Movies/20"}}); err != nil {
		t.Fatal(err)
	}
	info, err := lib.RetryTask(ctx, record.ID)
	if err != nil || info.ID != record.ID || info.Status != "queued" {
		t.Fatalf("retry = %+v, %v", info, err)
	}
	saved := lib.database.Task.GetX(ctx, record.ID)
	if string(saved.Payload) != string(checkpoint) || saved.Error != nil || saved.Progress != 0 || saved.RetryCount != 0 || saved.RetryAt != nil {
		t.Fatalf("checkpoint changed: %+v", saved)
	}
	remaining, err := scan.LoadScanCheckpoint(ctx, lib.database, record.ID)
	if err != nil || len(remaining) != 1 || remaining[0].ID != "20" {
		t.Fatalf("retry dropped the scan checkpoint: %+v, %v", remaining, err)
	}
	if _, err := lib.RetryTask(ctx, record.ID); !domain.IsKind(err, domain.KindConflict) {
		t.Fatalf("active scan was retried: %v", err)
	}
	record.Update().SetStatus(task.StatusFailed).ExecX(ctx)
	if err := lib.drive.ClearDirectoryForAccount(ctx, "100"); err != nil {
		t.Fatal(err)
	}
	if _, err := lib.RetryTask(ctx, record.ID); err == nil {
		t.Fatal("retried a scan on an unmounted source")
	}
	if lib.database.Task.GetX(ctx, record.ID).Status != task.StatusFailed {
		t.Fatal("source rejection changed task state")
	}
}

func TestWaitingRetriesRemainActiveWithoutCountingAsCompleted(t *testing.T) {
	lib, parent, _ := libraryFixture(t)
	ctx := t.Context()
	lib.database.Task.UpdateOneID(parent.ID).SetStatus(task.StatusDone).ExecX(ctx)
	body, _ := json.Marshal(map[string]any{"scan_task_id": parent.ID, "metadata_ready": true})
	lib.database.Task.Create().SetType("scrape").SetPayload(body).SetStatus(task.StatusDone).ExecX(ctx)
	lib.database.Task.Create().SetType("scrape").SetPayload(body).SetStatus(task.StatusFailed).SetError("invalid identity").ExecX(ctx)
	lib.database.Task.Create().SetType("scrape").SetPayload(body).SetStatus(task.StatusQueued).SetRetryCount(1).SetRetryAt(time.Now().Add(time.Minute)).ExecX(ctx)
	info, err := lib.ListTasks(ctx)
	if err != nil || len(info) != 1 {
		t.Fatalf("tasks=%+v %v", info, err)
	}
	got := info[0]
	if got.Status != "queued" || got.CanRetry || got.Scan.MetadataTotal != 3 || got.Scan.MetadataCompleted != 2 || got.Scan.MetadataRetrying != 1 || got.Scan.MetadataFailed != 1 {
		t.Fatalf("retry was counted as a terminal failure: %+v", got)
	}
}

func TestReusedTasksContributeProgressAndCanBeRetried(t *testing.T) {
	lib, parent, input := libraryFixture(t)
	ctx := t.Context()
	body, _ := tasks.EncodePayload(map[string]any{"scan_task_id": 999, "source": input.Source, "metadata_ready": true})
	shared := lib.database.Task.Create().SetType("scrape").SetPayload(body).SetRetryCount(2).SetRetryAt(time.Now().Add(time.Minute)).SaveX(ctx)
	input.ReusedTasks = []int{shared.ID}
	input.Scan.Stage = "done"
	encoded, _ := tasks.EncodePayload(input)
	lib.database.Task.UpdateOneID(parent.ID).SetPayload(encoded).SetStatus(task.StatusDone).ExecX(ctx)
	// Keep this dependent scan visible even when its ID is outside the history page.
	for range 21 {
		lib.database.Task.Create().SetType("scan").SetPayload(encoded).SetStatus(task.StatusDone).ExecX(ctx)
	}
	infos, err := lib.ListTasks(ctx)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, info := range infos {
		if info.ID == parent.ID {
			found = true
			if info.Scan.MetadataTotal != 1 || info.Scan.MetadataRetrying != 1 || info.Scan.MetadataCompleted != 0 || info.Status != "queued" {
				t.Fatalf("shared progress lost: %+v", info)
			}
		}
	}
	if !found {
		t.Fatal("active dependent scan fell out of history")
	}
	shared.Update().SetStatus(task.StatusFailed).ClearRetryAt().SetError("timeout").ExecX(ctx)
	info, err := lib.RetryTask(ctx, parent.ID)
	if err != nil || info.Status != "queued" || info.Scan.MetadataTotal != 1 {
		t.Fatalf("retry shared work: %+v %v", info, err)
	}
	got := lib.database.Task.GetX(ctx, shared.ID)
	if got.Status != task.StatusQueued || got.RetryCount != 0 || string(got.Payload) != string(body) {
		t.Fatalf("retry changed ownership or checkpoint: %+v", got)
	}
}

func TestLargeSharedWorkflowAvoidsSQLiteParameterLimit(t *testing.T) {
	lib, parent, input := libraryFixture(t)
	ctx := t.Context()
	body, _ := tasks.EncodePayload(map[string]any{"scan_task_id": 999, "source": input.Source})
	shared := lib.database.Task.Create().SetType("scrape").SetStatus(task.StatusFailed).SetPayload(body).SaveX(ctx)
	// Repeated references also verify that a dependency is counted only once.
	input.ReusedTasks = make([]int, 40_000)
	for i := range input.ReusedTasks {
		input.ReusedTasks[i] = shared.ID
	}
	encoded, _ := tasks.EncodePayload(input)
	lib.database.Task.UpdateOneID(parent.ID).SetStatus(task.StatusDone).SetPayload(encoded).ExecX(ctx)
	info, err := lib.RetryTask(ctx, parent.ID)
	if err != nil || info.Scan.MetadataTotal != 1 || info.Status != "queued" {
		t.Fatalf("large shared workflow: %+v %v", info, err)
	}
}

func TestRetryTaskResetsFailedMovieStatusForRetriedChildren(t *testing.T) {
	lib, parent, _ := libraryFixture(t)
	ctx := t.Context()
	lib.database.Task.UpdateOneID(parent.ID).SetStatus(task.StatusDone).ExecX(ctx)
	failedFilm := lib.database.Movie.Create().SetCode("ABP-001").SetScrapeStatus(movie.ScrapeStatusFailed).SaveX(ctx)
	doneFilm := lib.database.Movie.Create().SetCode("ABP-002").SetScrapeStatus(movie.ScrapeStatusDone).SaveX(ctx)
	for _, movieID := range []int{failedFilm.ID, doneFilm.ID} {
		body, err := tasks.EncodePayload(map[string]any{"scan_task_id": parent.ID, "movie_id": movieID})
		if err != nil {
			t.Fatal(err)
		}
		lib.database.Task.Create().SetType("scrape").SetStatus(task.StatusFailed).SetPayload(body).SaveX(ctx)
	}
	if _, err := lib.RetryTask(ctx, parent.ID); err != nil {
		t.Fatal(err)
	}
	if got := lib.database.Movie.GetX(ctx, failedFilm.ID).ScrapeStatus; got != movie.ScrapeStatusPending {
		t.Fatalf("failed movie status = %s, want pending", got)
	}
	if got := lib.database.Movie.GetX(ctx, doneFilm.ID).ScrapeStatus; got != movie.ScrapeStatusDone {
		t.Fatalf("completed movie status = %s, want done", got)
	}
}

func TestRetryTaskBatchesManyFailedChildren(t *testing.T) {
	lib, parent, _ := libraryFixture(t)
	ctx := t.Context()
	lib.database.Task.UpdateOneID(parent.ID).SetStatus(task.StatusDone).ExecX(ctx)
	const total = retryUpdateBatch + 50
	builders := make([]*ent.TaskCreate, 0, total)
	for i := range total {
		film := lib.database.Movie.Create().
			SetCode(fmt.Sprintf("BATCH-%04d", i)).
			SetScrapeStatus(movie.ScrapeStatusFailed).
			SaveX(ctx)
		body, err := tasks.EncodePayload(map[string]any{"scan_task_id": parent.ID, "movie_id": film.ID})
		if err != nil {
			t.Fatal(err)
		}
		builders = append(builders, lib.database.Task.Create().
			SetType("scrape").SetStatus(task.StatusFailed).SetPayload(body))
	}
	if err := lib.database.Task.CreateBulk(builders...).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := lib.RetryTask(ctx, parent.ID); err != nil {
		t.Fatal(err)
	}
	if queued := lib.database.Task.Query().Where(task.TypeEQ("scrape"), task.StatusEQ(task.StatusQueued)).CountX(ctx); queued != total {
		t.Fatalf("queued children = %d, want %d", queued, total)
	}
	if pending := lib.database.Movie.Query().Where(movie.ScrapeStatusEQ(movie.ScrapeStatusPending)).CountX(ctx); pending != total {
		t.Fatalf("pending movies = %d, want %d", pending, total)
	}
}

func BenchmarkListTasksHistory(b *testing.B) {
	lib, parent, input := libraryFixture(b)
	ctx := b.Context()
	body, err := tasks.EncodePayload(map[string]int{"scan_task_id": parent.ID})
	if err != nil {
		b.Fatal(err)
	}
	child := lib.database.Task.Create().SetType("scrape").SetStatus(task.StatusDone).SetPayload(body).SaveX(ctx)
	lib.database.Task.UpdateOneID(parent.ID).SetStatus(task.StatusDone).ExecX(ctx)
	input.ReusedTasks = []int{child.ID}
	shared, err := tasks.EncodePayload(input)
	if err != nil {
		b.Fatal(err)
	}
	lib.database.Task.Create().SetType("scan").SetStatus(task.StatusDone).SetPayload(shared).ExecX(ctx)
	input.ReusedTasks = nil
	history, err := tasks.EncodePayload(input)
	if err != nil {
		b.Fatal(err)
	}
	for range 100 {
		batch := make([]*ent.TaskCreate, 100)
		for i := range batch {
			batch[i] = lib.database.Task.Create().SetType("scan").SetStatus(task.StatusDone).SetPayload(history)
		}
		lib.database.Task.CreateBulk(batch...).ExecX(ctx)
	}
	for _, tc := range []struct {
		status task.Status
		want   int
	}{{task.StatusDone, 20}, {task.StatusRunning, 22}} {
		b.Run(string(tc.status), func(b *testing.B) {
			child.Update().SetStatus(tc.status).ExecX(ctx)
			for b.Loop() {
				infos, err := lib.ListTasks(ctx)
				if err != nil || len(infos) != tc.want {
					b.Fatalf("tasks=%d want=%d err=%v", len(infos), tc.want, err)
				}
			}
		})
	}
}

func TestRetryMetadataOnlyRequeuesFailedChildrenOnce(t *testing.T) {
	lib, parent, _ := libraryFixture(t)
	ctx := t.Context()
	lib.database.Task.UpdateOneID(parent.ID).SetStatus(task.StatusDone).ExecX(ctx)
	var children []*ent.Task
	for _, state := range []struct {
		kind   string
		status task.Status
	}{
		{"scrape", task.StatusDone}, {"scrape", task.StatusDone},
		{"scrape", task.StatusFailed}, {"scrape", task.StatusDone}, {"scrape", task.StatusFailed},
	} {
		body, err := json.Marshal(map[string]any{"scan_task_id": parent.ID, "document": map[string]string{"title": "saved document"}, "artwork": map[string]string{"poster": "cached"}})
		if err != nil {
			t.Fatal(err)
		}
		children = append(children, lib.database.Task.Create().SetType(state.kind).SetStatus(state.status).SetPayload(body).SaveX(ctx))
	}
	unrelated := lib.database.Task.Create().SetType("scrape").SetStatus(task.StatusFailed).SetPayload(json.RawMessage(`{"scan_task_id":999}`)).SaveX(ctx)
	finished := make(chan error, 2)
	for range 2 {
		go func() { _, err := lib.RetryTask(ctx, parent.ID); finished <- err }()
	}
	succeeded, rejected := 0, 0
	for range 2 {
		err := awaitPan(t, finished)
		if err == nil {
			succeeded++
		} else if domain.IsKind(err, domain.KindConflict) {
			rejected++
		} else {
			t.Fatal(err)
		}
	}
	if succeeded != 1 || rejected != 1 {
		t.Fatalf("duplicate retry: success=%d rejected=%d", succeeded, rejected)
	}
	for _, original := range children {
		got := lib.database.Task.GetX(ctx, original.ID)
		want := original.Status
		if want == task.StatusFailed {
			want = task.StatusQueued
		}
		if got.Status != want || string(got.Payload) != string(original.Payload) {
			t.Fatalf("retry changed unrelated work or payload: %+v", got)
		}
	}
	if lib.database.Task.GetX(ctx, unrelated.ID).Status != task.StatusFailed || lib.database.Task.GetX(ctx, parent.ID).Status != task.StatusDone {
		t.Fatal("retry restarted the scan or another workflow")
	}
	infos, err := lib.ListTasks(ctx)
	if err != nil || len(infos) != 1 || infos[0].CanRetry || infos[0].Scan.MetadataTotal != 5 || infos[0].Scan.MetadataCompleted != 3 {
		t.Fatalf("retry projection = %+v, %v", infos, err)
	}
}
