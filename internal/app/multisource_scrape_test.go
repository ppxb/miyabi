package app

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/ppxb/miyabi/internal/domain"
	"github.com/ppxb/miyabi/internal/ent"
	"github.com/ppxb/miyabi/internal/ent/movie"
	"github.com/ppxb/miyabi/internal/ent/task"
	"github.com/ppxb/miyabi/internal/export"
	"github.com/ppxb/miyabi/internal/library/scrape"
	"github.com/ppxb/miyabi/internal/metadata"
	"github.com/ppxb/miyabi/internal/nfo"
	"github.com/ppxb/miyabi/internal/tasks"
)

type workflowSource struct {
	id         string
	complete   bool
	body       []byte
	failImage  bool
	fetchError error
	imageError error
	queries    int
	images     int
}

func (s *workflowSource) ID() string {
	if s.id != "" {
		return s.id
	}
	return "fixture"
}
func (*workflowSource) Supports(string) bool { return true }
func (s *workflowSource) Policy() metadata.SourcePolicy {
	p := metadata.DefaultSourcePolicy()
	switch s.ID() {
	case "fanza":
		p.Order, p.Supplemental = -3, false
	case "avwho":
		p.Order, p.Timeout = -2, 12*time.Second
	case "javdb":
		p.Order, p.Timeout, p.Supplemental, p.PlotFallback = -1, 8*time.Second, false, true
	case "avmoo":
		p.Timeout = 12 * time.Second
	case "freejavbt":
		p.Order = 1
	}
	return p
}
func (s *workflowSource) Fetch(_ context.Context, ref domain.MovieRef) (domain.MovieMetadata, error) {
	code := ref.Code
	s.queries++
	if s.fetchError != nil {
		return domain.MovieMetadata{}, s.fetchError
	}
	provider := s.ID()
	m := domain.MovieMetadata{Detail: domain.MovieDetail{Movie: domain.Movie{
		Code: code, Title: "Independent metadata", Sources: []domain.SourceID{{Provider: provider, ID: code}},
		Actors: []domain.Actor{{Provider: provider, ID: "42", Name: "Actor"}}, Tags: []domain.Tag{{Provider: provider, ID: "7", Name: "Tag"}},
	}}, Images: []domain.ImageCandidate{{Provider: provider, URL: "https://" + provider + ".example/cover.jpg", Role: "cover"}}}
	if s.complete {
		m.Detail.ReleaseDate, m.Detail.Duration = "2026-01-01", 120
		m.Detail.Maker = &domain.Maker{Provider: provider, ID: "maker", Name: "Studio"}
		m.Images = append(m.Images, domain.ImageCandidate{Provider: provider, URL: "https://" + provider + ".example/preview.jpg", Role: "preview"})
	}
	return m, nil
}
func (s *workflowSource) Media(context.Context, string) (domain.Media, error) {
	s.images++
	if s.imageError != nil {
		return domain.Media{}, s.imageError
	}
	if s.failImage {
		return domain.Media{}, errors.New("image unavailable")
	}
	return domain.Media{Body: s.body, ContentType: "image/jpeg"}, nil
}

func TestTransientImageFailureAutomaticallyResumesSavedMetadata(t *testing.T) {
	f := newPipelineFixture(t)
	source := &workflowSource{body: f.catalogue.cover, imageError: context.DeadlineExceeded}
	meta, err := metadata.New(t.Context(), f.store.Client, source)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(meta.Close)
	f.scrape = scrape.New(f.store.Client, f.driveService, meta, f.images, f.tasks, scrape.Dependencies{ExportManager: export.NewManager(export.Config{EmbyDir: f.embyDir, PublicURL: "http://127.0.0.1:8080"})})
	f.tasks.Registry().Register(tasks.NewHandler(tasks.KindScrape, f.scrape.Scrape, f.scrape.Finished).WithRetry(domain.RetryDelay))
	f.drive.addFile("101", "10", "ABP-123.mp4", 2<<30, []byte("video"))
	if _, err := f.library.StartScan(t.Context()); err != nil {
		t.Fatal(err)
	}
	jobs := f.runQueue(t)
	job := f.store.Client.Task.GetX(t.Context(), jobs[1].ID)
	payload, err := tasks.DecodePayload[scrape.Payload](job.Payload)
	film := f.store.Client.Movie.Query().OnlyX(t.Context())
	if err != nil || job.Status != task.StatusQueued || job.RetryAt == nil || job.RetryCount != 1 || !payload.MetadataReady || film.ScrapeStatus == movie.ScrapeStatusFailed {
		t.Fatalf("transient failure became terminal: %+v %+v %v", job, film, err)
	}
	info, err := f.library.ListTasks(t.Context())
	if err != nil || len(info) != 1 || info[0].Scan.MetadataRetrying != 1 || info[0].Scan.MetadataCompleted != 0 || info[0].CanRetry {
		t.Fatalf("incorrect retry progress: %+v %v", info, err)
	}
	source.imageError = nil
	job.Update().SetRetryAt(time.Now().Add(-time.Second)).ExecX(t.Context())
	f.runQueue(t)
	job = f.store.Client.Task.GetX(t.Context(), job.ID)
	film = f.store.Client.Movie.GetX(t.Context(), film.ID)
	if job.Status != task.StatusDone || job.RetryAt != nil || film.ScrapeStatus != movie.ScrapeStatusDone || source.queries != 1 {
		t.Fatalf("automatic retry did not reuse metadata: %+v queries=%d", job, source.queries)
	}
	if _, err := os.Stat(filepath.Join(f.embyDir, "ABP", "ABP-123", "ABP-123.nfo")); err != nil {
		t.Fatal(err)
	}
}

func TestScrapeDoesNotExportFilesRemovedByConcurrentScan(t *testing.T) {
	f := newPipelineFixture(t)
	ctx := t.Context()
	f.drive.addFile("101", "10", "ABP-123.mp4", 2<<30, []byte("video"))
	f.addCatalogueMovie(fixtureDetail())
	if _, err := f.library.StartScan(ctx); err != nil {
		t.Fatal(err)
	}
	scan, err := f.tasks.Queue().Claim(ctx, []tasks.Kind{tasks.KindScan})
	if err != nil || scan == nil {
		t.Fatalf("claim scan: %+v %v", scan, err)
	}
	if err := f.library.Scan(ctx, *scan); err != nil {
		t.Fatal(err)
	}
	if err := f.tasks.Queue().Finish(ctx, scan.ID, nil); err != nil {
		t.Fatal(err)
	}
	job, err := f.tasks.Queue().Claim(ctx, []tasks.Kind{tasks.KindScrape})
	if err != nil || job == nil {
		t.Fatalf("claim scrape: %+v %v", job, err)
	}
	removed := false
	f.store.Client.Task.Use(func(next ent.Mutator) ent.Mutator {
		return ent.MutateFunc(func(ctx context.Context, mutation ent.Mutation) (ent.Value, error) {
			m := mutation.(*ent.TaskMutation)
			id, _ := m.ID()
			progress, hasProgress := m.Progress()
			if id == job.ID && hasProgress && progress == 100 && !removed {
				// Reconcile can remove the file after remote position checks but
				// before this worker acquires the export/source locks.
				removed = true
				if _, err := f.store.Client.File.Delete().Exec(ctx); err != nil {
					return nil, err
				}
			}
			return next.Mutate(ctx, mutation)
		})
	})
	err = f.scrape.Scrape(ctx, *job)
	if !removed || !domain.IsKind(err, domain.KindConflict) {
		t.Fatalf("stale export was accepted: %v removed=%v", err, removed)
	}
	if _, err := os.Stat(filepath.Join(f.embyDir, "ABP", "ABP-123")); !os.IsNotExist(err) {
		t.Fatalf("stale sidecars created: %v", err)
	}
}

func TestSharedRunningScrapeRecoversWhenRescanAddsAPart(t *testing.T) {
	f := newPipelineFixture(t)
	ctx := t.Context()
	f.tasks.Registry().Register(tasks.NewHandler(tasks.KindScrape, f.scrape.Scrape, f.scrape.Finished).WithRetry(domain.RetryDelay))
	f.drive.addFile("101", "10", "ABP-123-CD1.mp4", 2<<30, []byte("one"))
	f.addCatalogueMovie(fixtureDetail())
	runScan := func() {
		t.Helper()
		if _, err := f.library.StartScan(ctx); err != nil {
			t.Fatal(err)
		}
		job, err := f.tasks.Queue().Claim(ctx, []tasks.Kind{tasks.KindScan})
		if err != nil || job == nil {
			t.Fatalf("claim scan: %+v %v", job, err)
		}
		if err := f.library.Scan(ctx, *job); err != nil {
			t.Fatal(err)
		}
		if err := f.tasks.Queue().Finish(ctx, job.ID, nil); err != nil {
			t.Fatal(err)
		}
	}
	runScan()
	job, err := f.tasks.Queue().Claim(ctx, []tasks.Kind{tasks.KindScrape})
	if err != nil || job == nil {
		t.Fatalf("claim scrape: %+v %v", job, err)
	}
	added := false
	f.store.Client.Task.Use(func(next ent.Mutator) ent.Mutator {
		return ent.MutateFunc(func(ctx context.Context, mutation ent.Mutation) (ent.Value, error) {
			m := mutation.(*ent.TaskMutation)
			id, _ := m.ID()
			progress, ok := m.Progress()
			if id == job.ID && ok && progress == 100 && !added {
				added = true
				f.drive.addFile("102", "10", "ABP-123-CD2.mp4", 2<<30, []byte("two"))
				runScan()
			}
			return next.Mutate(ctx, mutation)
		})
	})
	err = f.scrape.Scrape(ctx, *job)
	if _, retry := domain.RetryDelay(err); !retry || !added {
		t.Fatalf("changed index cannot recover: %v", err)
	}
	if err := f.tasks.Queue().Finish(ctx, job.ID, err); err != nil {
		t.Fatal(err)
	}
	if len(f.tasksOfType(t, "scrape")) != 1 {
		t.Fatal("rescan duplicated running task")
	}
	f.store.Client.Task.UpdateOneID(job.ID).SetRetryAt(time.Now().Add(-time.Second)).ExecX(ctx)
	f.runQueue(t)
	if got := f.store.Client.Task.GetX(ctx, job.ID); got.Status != task.StatusDone {
		t.Fatalf("shared task did not recover: %+v", got)
	}
	for _, name := range []string{"ABP-123-cd1.strm", "ABP-123-cd2.strm"} {
		if _, err := os.Stat(filepath.Join(f.embyDir, "ABP", "ABP-123", name)); err != nil {
			t.Fatal(err)
		}
	}
	if f.catalogue.calls["detail"] != 1 || f.catalogue.calls["media"] != 1 {
		t.Fatalf("retry repeated metadata/artwork: %v", f.catalogue.calls)
	}
}

func TestJavDBMetadataAndArtworkCheckpointSurvivePublishFailure(t *testing.T) {
	f := newPipelineFixture(t)
	primary := &workflowSource{id: "fanza", complete: true, failImage: true}
	fallback := &workflowSource{id: "javdb", complete: true, body: f.catalogue.cover}
	meta, err := metadata.New(t.Context(), f.store.Client, primary, fallback)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(meta.Close)
	f.scrape = scrape.New(f.store.Client, f.driveService, meta, f.images, f.tasks, scrape.Dependencies{ExportManager: export.NewManager(export.Config{EmbyDir: f.embyDir, PublicURL: "http://127.0.0.1:8080"})})
	failPublish := true
	f.store.Client.Task.Use(func(next ent.Mutator) ent.Mutator {
		return ent.MutateFunc(func(ctx context.Context, m ent.Mutation) (ent.Value, error) {
			if raw, ok := m.(*ent.TaskMutation).Payload(); ok && failPublish {
				p, err := tasks.DecodePayload[scrape.Payload](raw)
				if err == nil && p.Completed {
					return nil, errors.New("publish failed")
				}
			}
			return next.Mutate(ctx, m)
		})
	})
	f.drive.addFile("101", "10", "ABP-123.mp4", 2<<30, []byte("video"))
	if _, err := f.library.StartScan(t.Context()); err != nil {
		t.Fatal(err)
	}
	jobs := f.runQueue(t)
	job := f.store.Client.Task.GetX(t.Context(), jobs[1].ID)
	p, err := tasks.DecodePayload[scrape.Payload](job.Payload)
	if err != nil || job.Status != task.StatusFailed || p.Artwork == nil || p.Completed || p.Document.SelectedImage.Provider != "javdb" || p.Document.Code != "ABP-123" {
		t.Fatalf("fallback checkpoint=%+v err=%v", p, err)
	}
	failed := f.store.Client.Movie.Query().OnlyX(t.Context())
	if failed.Code != "ABP-123" || failed.Metadata.Actors[0].Provider != "fanza" {
		t.Fatal("catalogue metadata was not checkpointed before artwork")
	}
	if failed.Poster != nil || failed.MetadataSnapshot != nil || failed.ScrapeStatus != movie.ScrapeStatusFailed {
		t.Fatal("artwork escaped failed publish transaction")
	}
	failPublish = false
	job.Update().SetStatus(task.StatusQueued).ExecX(t.Context())
	f.runQueue(t)
	record := f.store.Client.Movie.Query().WithActors().WithTags().OnlyX(t.Context())
	if record.ScrapeStatus != movie.ScrapeStatusDone || record.Code != "ABP-123" || record.Metadata.IDs[0].Type != "code" || record.Edges.Actors[0].Provider != "fanza" || record.Edges.Tags[0].Provider != "fanza" || record.Metadata.SelectedImage.Provider != "javdb" {
		t.Fatalf("catalogue metadata lost during publish: %+v", record)
	}
	detail, err := f.library.Movie(t.Context(), record.ID)
	if err != nil || len(detail.PreviewImages) != 2 || detail.Tags[0].Provider != "fanza" {
		t.Fatalf("saved detail lost previews or searchable tags: %+v %v", detail, err)
	}
	if primary.queries != 1 || fallback.queries != 1 || primary.images != 1 || fallback.images != 1 || len(f.catalogue.calls) != 0 {
		t.Fatalf("retry repeated work: primary=%+v fallback=%+v", primary, fallback)
	}
}

func TestMultiSourceScrapeWithoutJavDBResumesAfterImageFailure(t *testing.T) {
	f := newPipelineFixture(t)
	source := &workflowSource{body: f.catalogue.cover, failImage: true}
	meta, err := metadata.New(t.Context(), f.store.Client, source)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(meta.Close)
	service := scrape.New(f.store.Client, f.driveService, meta, f.images, f.tasks, scrape.Dependencies{ExportManager: export.NewManager(export.Config{EmbyDir: f.embyDir, PublicURL: "http://127.0.0.1:8080"})})
	f.scrape = service
	f.drive.addFile("101", "10", "ABP-123.mp4", 2<<30, []byte("video"))
	if _, err := f.library.StartScan(t.Context()); err != nil {
		t.Fatal(err)
	}
	jobs := f.runQueue(t)
	if len(jobs) != 2 {
		t.Fatalf("workflow has %d jobs", len(jobs))
	}
	record := f.store.Client.Movie.Query().OnlyX(t.Context())
	job := f.store.Client.Task.GetX(t.Context(), jobs[1].ID)
	payload, err := tasks.DecodePayload[scrape.Payload](job.Payload)
	if err != nil || !payload.MetadataReady || payload.Completed || job.Status != task.StatusFailed {
		t.Fatalf("metadata was not checkpointed: %+v %+v %v", job, payload, err)
	}
	source.failImage = false
	job.Update().SetStatus(task.StatusQueued).ExecX(t.Context())
	f.runQueue(t)
	record = f.store.Client.Movie.Query().WithActors().WithTags().OnlyX(t.Context())
	if record.ScrapeStatus != movie.ScrapeStatusDone || record.Title != "Independent metadata" || record.Edges.Actors[0].Provider != "fixture" || record.Edges.Tags[0].Provider != "fixture" {
		t.Fatalf("source identity lost: %+v", record)
	}
	if source.queries != 1 || len(f.catalogue.calls) != 0 {
		t.Fatalf("retry re-queried metadata or JavDB: %d %v", source.queries, f.catalogue.calls)
	}
	body, err := os.ReadFile(filepath.Join(f.embyDir, "ABP", "ABP-123", "ABP-123.nfo"))
	if err != nil {
		t.Fatal(err)
	}
	doc, err := nfo.Decode(body)
	if err != nil || doc.IDs[0].Type != "code" || doc.IDs[0].Value != "ABP-123" || doc.Actors[0].Provider != "fixture" {
		t.Fatalf("invalid NFO identities: %+v %v", doc, err)
	}
}

func TestMetadataCheckpointFailureRollsBackMovieAndTask(t *testing.T) {
	f := newPipelineFixture(t)
	f.drive.addFile("101", "10", "ABP-123.mp4", 2<<30, []byte("video"))
	f.addCatalogueMovie(fixtureDetail())
	if _, err := f.library.StartScan(t.Context()); err != nil {
		t.Fatal(err)
	}
	failure := errors.New("metadata checkpoint rollback")
	f.store.Client.Task.Use(func(next ent.Mutator) ent.Mutator {
		return ent.MutateFunc(func(ctx context.Context, m ent.Mutation) (ent.Value, error) {
			if raw, ok := m.(*ent.TaskMutation).Payload(); ok {
				p, err := tasks.DecodePayload[scrape.Payload](raw)
				if err == nil && p.MetadataReady {
					return nil, failure
				}
			}
			return next.Mutate(ctx, m)
		})
	})
	jobs := f.runQueue(t)
	record := f.store.Client.Movie.Query().OnlyX(t.Context())
	checkpoint, err := tasks.DecodePayload[scrape.Payload](f.store.Client.Task.GetX(t.Context(), jobs[1].ID).Payload)
	if err != nil || checkpoint.MetadataReady || record.Title != "" || record.Metadata != nil || f.store.Client.Actor.Query().CountX(t.Context()) != 0 {
		t.Fatalf("metadata escaped rollback: %+v %+v %v", record, checkpoint, err)
	}
}
