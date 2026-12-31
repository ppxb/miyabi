package actors

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ppxb/miyabi/internal/codeid"
	"github.com/ppxb/miyabi/internal/domain"
	"github.com/ppxb/miyabi/internal/ent"
	"github.com/ppxb/miyabi/internal/ent/actor"
	"github.com/ppxb/miyabi/internal/ent/actorfilm"
	"github.com/ppxb/miyabi/internal/ent/actorprofile"
	"github.com/ppxb/miyabi/internal/ent/movie"
	"github.com/ppxb/miyabi/internal/ent/predicate"
	"github.com/ppxb/miyabi/internal/netx"
	"golang.org/x/time/rate"
)

const (
	// ActorWorksPageSize is the page size the actor page requests for the
	// filmography.
	ActorWorksPageSize = 8
	actorWorksMaxLimit = 50
	actorWorksMaxPage  = 100_000_000

	actorWorksCacheTTL         = 10 * time.Minute
	actorWorksCacheMaxEntries  = 512
	filmographySyncTTL         = 24 * time.Hour
	filmographySyncTimeout     = 15 * time.Minute
	filmographyMaxSyncPages    = 1000
	filmographySyncRetryDelay  = 10 * time.Minute
	filmographySyncConcurrency = 2
)

// WorksFilter narrows a filmography page by library membership.
type WorksFilter string

const (
	WorksFilterAll          WorksFilter = ""
	WorksFilterInLibrary    WorksFilter = "in_library"
	WorksFilterNotInLibrary WorksFilter = "not_in_library"
)

// Works returns one page of the actor's filmography. External works are read
// from the persisted filmography, merged with visible library movies, and
// sorted with in-library works first. A missing or stale filmography starts a
// background sync while the current persisted or library fallback data is
// served immediately.
func (s *Service) Works(ctx context.Context, id, page, limit int) (WorksPage, error) {
	return s.WorksFiltered(ctx, id, page, limit, WorksFilterAll)
}

// WorksFiltered is Works narrowed by library membership while still reporting
// the unfiltered in-library and out-of-library counts.
func (s *Service) WorksFiltered(ctx context.Context, id, page, limit int, filter WorksFilter) (WorksPage, error) {
	if page < 1 {
		page = 1
	}
	if page > actorWorksMaxPage {
		page = actorWorksMaxPage
	}
	if limit < 1 {
		limit = ActorWorksPageSize
	}
	if limit > actorWorksMaxLimit {
		limit = actorWorksMaxLimit
	}
	if page > 1 && page-1 > int(^uint(0)>>1)/limit {
		return WorksPage{Works: []Work{}, Page: page, Limit: limit}, nil
	}
	scope, err := s.moviePredicate(ctx)
	if err != nil {
		return WorksPage{}, err
	}
	p, err := s.loadProfileInScope(ctx, id, scope)
	if err != nil {
		return WorksPage{}, err
	}
	return s.worksForProfile(ctx, p, scope, page, limit, filter, false)
}

// worksForProfile serves persisted external works merged with library works.
// If a concurrent profile merge removes p mid-request, it retries once with
// the surviving profile just like Detail does.
func (s *Service) worksForProfile(ctx context.Context, p *ent.ActorProfile, scope predicate.Movie, page, limit int, filter WorksFilter, retried bool) (WorksPage, error) {
	waitingForSlot := s.filmographyNeedsSync(p) && s.hasEnabledWorksProvider(ctx) &&
		!s.startFilmographySync(p.ID, worksRequestFor(p))
	syncing := waitingForSlot || s.filmographySyncing(p.ID)

	provider, external, err := s.persistedWorks(ctx, p.ID)
	if err != nil {
		return WorksPage{}, err
	}
	library, err := s.libraryWorks(ctx, p.ID, scope)
	if err != nil {
		return WorksPage{}, err
	}
	exists, err := s.db.ActorProfile.Query().Where(actorprofile.IDEQ(p.ID)).Exist(ctx)
	if err != nil {
		return WorksPage{}, err
	}
	if !exists {
		if retried {
			return WorksPage{}, ErrNotFound
		}
		survivor, err := s.loadProfileInScope(ctx, p.ID, scope)
		if err != nil {
			return WorksPage{}, err
		}
		return s.worksForProfile(ctx, survivor, scope, page, limit, filter, true)
	}
	if provider == "" && len(library) > 0 {
		provider = "library"
	}
	merged := mergeFilmography(external, library)
	inLibraryTotal := 0
	for _, work := range merged {
		if work.InLibrary {
			inLibraryTotal++
		}
	}
	notInLibraryTotal := len(merged) - inLibraryTotal
	if filter == WorksFilterInLibrary || filter == WorksFilterNotInLibrary {
		filtered := make([]Work, 0, len(merged))
		for _, work := range merged {
			if work.InLibrary == (filter == WorksFilterInLibrary) {
				filtered = append(filtered, work)
			}
		}
		merged = filtered
	}
	total := len(merged)
	start := (page - 1) * limit
	works := []Work{}
	if start < total {
		end := min(total, start+limit)
		works = append(works, merged[start:end]...)
	}
	return WorksPage{
		Works:             works,
		Total:             total,
		InLibraryTotal:    inLibraryTotal,
		NotInLibraryTotal: notInLibraryTotal,
		Page:              page,
		Limit:             limit,
		Provider:          provider,
		Syncing:           syncing,
	}, nil
}

func (s *Service) filmographyNeedsSync(p *ent.ActorProfile) bool {
	s.filmSyncMu.Lock()
	retryAt := s.filmSyncRetry[p.ID]
	s.filmSyncMu.Unlock()
	if time.Now().Before(retryAt) {
		return false
	}
	return p.FilmographySyncedAt == nil || time.Since(*p.FilmographySyncedAt) >= filmographySyncTTL
}

func (s *Service) hasEnabledWorksProvider(ctx context.Context) bool {
	for _, provider := range s.providers {
		if _, ok := provider.(WorksProvider); ok && s.sourceEnabled(ctx, provider.Name()) {
			return true
		}
	}
	return false
}

// filmographyJob tracks one per-profile filmography sync so concurrent callers
// can wait for its result instead of starting a duplicate run.
type filmographyJob struct {
	done chan struct{}
	err  error
}

func (s *Service) filmographySyncing(pid int) bool {
	s.filmSyncMu.Lock()
	defer s.filmSyncMu.Unlock()
	_, ok := s.filmSyncInFlight[pid]
	return ok
}

// startFilmographySync starts one background full-filmography sync for pid and
// returns whether a sync is running or was just started.
func (s *Service) startFilmographySync(pid int, req WorksRequest) bool {
	s.filmSyncMu.Lock()
	if s.filmSyncInFlight == nil {
		s.filmSyncInFlight = make(map[int]*filmographyJob)
	}
	if s.filmSyncRetry == nil {
		s.filmSyncRetry = make(map[int]time.Time)
	}
	if s.filmSyncSlots == nil {
		s.filmSyncSlots = make(chan struct{}, filmographySyncConcurrency)
	}
	if _, ok := s.filmSyncInFlight[pid]; ok {
		s.filmSyncMu.Unlock()
		return true
	}
	select {
	case s.filmSyncSlots <- struct{}{}:
	default:
		s.filmSyncMu.Unlock()
		return false
	}
	job := &filmographyJob{done: make(chan struct{})}
	s.filmSyncInFlight[pid] = job
	run := s.background
	s.filmSyncMu.Unlock()

	if run == nil {
		run = func(fn func()) { go fn() }
	}
	run(func() {
		ctx, cancel := context.WithTimeout(context.Background(), filmographySyncTimeout)
		defer cancel()
		err := s.syncFilmography(ctx, pid, req)
		if err != nil && !errors.Is(err, ErrProviderNotFound) {
			slog.WarnContext(ctx, "sync actor filmography failed", "profile", pid, "error", err)
		}
		s.finishFilmographyJob(pid, job, err)
	})
	return true
}

// finishFilmographyJob records the sync outcome for waiters, clears the
// in-flight entry and releases the concurrency slot the caller acquired.
func (s *Service) finishFilmographyJob(pid int, job *filmographyJob, err error) {
	s.filmSyncMu.Lock()
	if err != nil && !errors.Is(err, ErrProviderNotFound) {
		if s.filmSyncRetry == nil {
			s.filmSyncRetry = make(map[int]time.Time)
		}
		s.filmSyncRetry[pid] = time.Now().Add(filmographySyncRetryDelay)
	} else {
		delete(s.filmSyncRetry, pid)
	}
	job.err = err
	delete(s.filmSyncInFlight, pid)
	close(job.done)
	s.filmSyncMu.Unlock()
	<-s.filmSyncSlots
}

func waitFilmographyJob(ctx context.Context, job *filmographyJob) error {
	select {
	case <-job.done:
		return job.err
	case <-ctx.Done():
		return ctx.Err()
	}
}

// syncFilmographyNow refreshes one profile synchronously using a concurrency
// slot. An in-flight sync for the same profile is awaited instead of started
// twice.
func (s *Service) syncFilmographyNow(ctx context.Context, pid int, req WorksRequest) error {
	s.filmSyncMu.Lock()
	if s.filmSyncInFlight == nil {
		s.filmSyncInFlight = make(map[int]*filmographyJob)
	}
	if s.filmSyncSlots == nil {
		s.filmSyncSlots = make(chan struct{}, filmographySyncConcurrency)
	}
	if job, ok := s.filmSyncInFlight[pid]; ok {
		s.filmSyncMu.Unlock()
		return waitFilmographyJob(ctx, job)
	}
	s.filmSyncMu.Unlock()

	select {
	case s.filmSyncSlots <- struct{}{}:
	case <-ctx.Done():
		return ctx.Err()
	}

	s.filmSyncMu.Lock()
	if job, ok := s.filmSyncInFlight[pid]; ok {
		s.filmSyncMu.Unlock()
		<-s.filmSyncSlots
		return waitFilmographyJob(ctx, job)
	}
	job := &filmographyJob{done: make(chan struct{})}
	s.filmSyncInFlight[pid] = job
	s.filmSyncMu.Unlock()

	syncCtx, cancel := context.WithTimeout(ctx, filmographySyncTimeout)
	err := s.syncFilmography(syncCtx, pid, req)
	cancel()
	if err != nil && !errors.Is(err, ErrProviderNotFound) {
		slog.WarnContext(ctx, "sync actor filmography failed", "profile", pid, "error", err)
	}
	s.finishFilmographyJob(pid, job, err)
	return err
}

// FollowProfileID resolves an actor subscription's stored target to a canonical
// profile id. Current follows store the profile id; legacy rows may store a
// provider actor id with the FANZA id alongside. FANZA source ids are tried
// first so a legacy numeric provider id cannot be mistaken for a profile id,
// and the stored key is tried as a source id only after the profile id check
// fails.
func (s *Service) FollowProfileID(ctx context.Context, key, fanzaID string) (int, error) {
	findBySource := func(sourceID string, providers ...string) (int, error) {
		sources := []predicate.Actor{
			actor.GenderNEQ(actor.GenderMale),
			actor.SourceIDEQ(sourceID),
		}
		if len(providers) > 0 {
			sources = append(sources, actor.ProviderIn(providers...))
		}
		ids, err := s.db.ActorProfile.Query().
			Where(actorprofile.HasSourcesWith(actor.And(sources...))).
			Order(ent.Asc(actorprofile.FieldID)).
			Limit(1).
			IDs(ctx)
		if err != nil {
			return 0, err
		}
		if len(ids) == 0 {
			return 0, ErrNotFound
		}
		return ids[0], nil
	}
	if fanzaID != "" {
		id, err := findBySource(fanzaID, "fanza", "avactress", "r18dev")
		if err == nil {
			return id, nil
		}
		if !errors.Is(err, ErrNotFound) {
			return 0, err
		}
	}
	if id, err := strconv.Atoi(key); err == nil && id > 0 {
		exists, err := s.db.ActorProfile.Query().Where(actorprofile.IDEQ(id)).Exist(ctx)
		if err != nil {
			return 0, err
		}
		if exists {
			return id, nil
		}
	}
	if key != "" && key != fanzaID {
		id, err := findBySource(key)
		if err == nil {
			return id, nil
		}
		if !errors.Is(err, ErrNotFound) {
			return 0, err
		}
	}
	return 0, ErrNotFound
}

// Filmography returns the actor's persisted external filmography without
// merging library movies. When it has never synced, or was last synced at or
// before since, it is refreshed first; a zero since refreshes once the regular
// TTL expires or when no works are persisted, so a settled definitive miss is
// retried instead of treated as an empty listing. fanzaID is a fallback source
// id for profiles that do not carry one. Followed-actor checks and backfill use
// this shared filmography instead of fetching the FANZA works list a second
// time.
func (s *Service) Filmography(ctx context.Context, id int, fanzaID string, since time.Time) ([]Work, error) {
	p, err := s.db.ActorProfile.Query().
		Where(actorprofile.ID(id), actorprofile.HasSourcesWith(actor.GenderNEQ(actor.GenderMale))).
		WithSources(withOrderedSources).
		WithAliases().
		Only(ctx)
	if ent.IsNotFound(err) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	needsSync := false
	switch {
	case p.FilmographySyncedAt == nil:
		needsSync = true
	case !since.IsZero():
		needsSync = !p.FilmographySyncedAt.After(since)
	default:
		needsSync = time.Since(*p.FilmographySyncedAt) >= filmographySyncTTL
	}
	if !needsSync && since.IsZero() {
		_, existing, err := s.persistedWorks(ctx, p.ID)
		if err != nil {
			return nil, err
		}
		needsSync = len(existing) == 0
	}
	if needsSync {
		if !s.hasEnabledWorksProvider(ctx) {
			return nil, fmt.Errorf("no enabled actor works provider")
		}
		req := worksRequestFor(p)
		if req.FanzaID == "" && isNumericID(fanzaID) {
			req.FanzaID = fanzaID
		}
		if err := s.syncFilmographyNow(ctx, p.ID, req); err != nil {
			return nil, err
		}
		if exists, err := s.db.ActorProfile.Query().Where(actorprofile.IDEQ(p.ID)).Exist(ctx); err != nil {
			return nil, err
		} else if !exists {
			return nil, ErrNotFound
		}
	}
	_, works, err := s.persistedWorks(ctx, p.ID)
	if err != nil {
		return nil, err
	}
	return works, nil
}

// syncFilmography fetches the complete external filmography from the first
// provider that knows the actor and replaces the persisted rows atomically. A
// definitive miss persists an empty filmography so library-only actors still
// settle without refetching every page; callers that need upstream data (the
// follow checks and backfill) still see ErrProviderNotFound.
func (s *Service) syncFilmography(ctx context.Context, pid int, req WorksRequest) error {
	var lastErr error
	for _, provider := range s.providers {
		source, ok := provider.(WorksProvider)
		if !ok || !s.sourceEnabled(ctx, provider.Name()) {
			continue
		}
		works, err := fetchAllWorks(ctx, source, req)
		if errors.Is(err, ErrProviderNotFound) {
			continue
		}
		if err != nil {
			lastErr = errors.Join(lastErr, err)
			continue
		}
		return s.replaceActorFilms(ctx, pid, provider.Name(), works)
	}
	if lastErr != nil {
		return lastErr
	}
	_, existing, err := s.persistedWorks(ctx, pid)
	if err != nil {
		return err
	}
	if len(existing) > 0 {
		// A transient empty/challenge page must not erase persisted works.
		return fmt.Errorf("filmography providers returned not found for profile %d with %d persisted works", pid, len(existing))
	}
	if err := s.replaceActorFilms(ctx, pid, "", nil); err != nil {
		return err
	}
	return ErrProviderNotFound
}

func fetchAllWorks(ctx context.Context, source WorksProvider, req WorksRequest) ([]Work, error) {
	var works []Work
	seen := make(map[string]bool)
	total := 0
	for page := 1; ; page++ {
		result, err := source.Works(ctx, req, page, actorWorksMaxLimit)
		if err != nil {
			if page > 1 && errors.Is(err, ErrProviderNotFound) {
				return nil, fmt.Errorf("missing filmography page %d of %d works", page, total)
			}
			return nil, err
		}
		if page == 1 {
			if result == nil || (result.Total == 0 && len(result.Works) == 0) {
				return nil, ErrProviderNotFound
			}
			total = result.Total
			if total < 1 || total > filmographyMaxSyncPages*actorWorksMaxLimit {
				return nil, fmt.Errorf("invalid filmography total %d", total)
			}
			works = make([]Work, 0, total)
		}
		remaining := total - (page-1)*actorWorksMaxLimit
		if result == nil || result.Total != total || len(result.Works) != min(remaining, actorWorksMaxLimit) {
			return nil, fmt.Errorf("incomplete filmography page %d of %d works", page, total)
		}
		for _, work := range result.Works {
			key := filmCodeKey(work.Code)
			if key == "" {
				return nil, fmt.Errorf("missing work code on filmography page %d", page)
			}
			if seen[key] {
				continue
			}
			seen[key] = true
			works = append(works, work)
		}
		if remaining <= actorWorksMaxLimit {
			return works, nil
		}
	}
}

func (s *Service) replaceActorFilms(ctx context.Context, pid int, provider string, works []Work) error {
	s.persistMu.Lock()
	defer s.persistMu.Unlock()
	tx, err := s.db.Tx(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	exists, err := tx.ActorProfile.Query().Where(actorprofile.IDEQ(pid)).Exist(ctx)
	if err != nil {
		return err
	}
	if !exists {
		// A concurrent profile merge removed this id; the survivor syncs on its
		// own next request.
		return nil
	}
	if _, err := tx.ActorFilm.Delete().Where(actorfilm.HasActorWith(actorprofile.IDEQ(pid))).Exec(ctx); err != nil {
		return err
	}
	if len(works) > 0 {
		builders := make([]*ent.ActorFilmCreate, 0, len(works))
		for position, work := range works {
			builders = append(builders, tx.ActorFilm.Create().
				SetActorID(pid).
				SetProvider(provider).
				SetCode(work.Code).
				SetTitle(work.Title).
				SetCover(work.Cover).
				SetReleaseDate(work.ReleaseDate).
				SetSourceURL(work.SourceURL).
				SetPosition(position))
		}
		if err := tx.ActorFilm.CreateBulk(builders...).Exec(ctx); err != nil {
			return err
		}
	}
	if err := tx.ActorProfile.UpdateOneID(pid).SetFilmographySyncedAt(time.Now()).Exec(ctx); err != nil {
		if ent.IsNotFound(err) {
			// A concurrent profile merge removed this id; the survivor syncs on
			// its own next request.
			return nil
		}
		return err
	}
	return tx.Commit()
}

func (s *Service) persistedWorks(ctx context.Context, pid int) (string, []Work, error) {
	records, err := s.db.ActorFilm.Query().
		Where(actorfilm.HasActorWith(actorprofile.IDEQ(pid))).
		Order(ent.Asc(actorfilm.FieldPosition), ent.Asc(actorfilm.FieldID)).
		All(ctx)
	if err != nil {
		return "", nil, err
	}
	provider := ""
	works := make([]Work, 0, len(records))
	for _, record := range records {
		if provider == "" {
			provider = record.Provider
		}
		cover := record.Cover
		if record.Provider == "avactress" && cover != "" {
			// Legacy rows stored the portrait ps.jpg thumbnail before covers were
			// upgraded to DMM's landscape pl.jpg.
			cover = avActressLandscapeCover(cover)
		}
		works = append(works, Work{
			Code:        record.Code,
			Title:       record.Title,
			Cover:       cover,
			ReleaseDate: record.ReleaseDate,
			SourceURL:   record.SourceURL,
		})
	}
	return provider, works, nil
}

func (s *Service) libraryWorks(ctx context.Context, pid int, scope predicate.Movie) ([]Work, error) {
	preds := []predicate.Movie{
		movie.HasActorsWith(actor.And(actor.HasProfileWith(actorprofile.IDEQ(pid)), actor.GenderNEQ(actor.GenderMale))),
	}
	if scope != nil {
		preds = append(preds, scope)
	}
	records, err := s.db.Movie.Query().
		Where(preds...).
		Select(movie.FieldID, movie.FieldCode, movie.FieldTitle, movie.FieldCover, movie.FieldReleaseDate, movie.FieldFavorite).
		All(ctx)
	if err != nil {
		return nil, err
	}
	works := make([]Work, 0, len(records))
	for _, record := range records {
		work := Work{Code: record.Code, Title: record.Title, InLibrary: true, LibraryID: record.ID, Favorite: record.Favorite}
		if record.Cover != nil {
			work.Cover = *record.Cover
		}
		if record.ReleaseDate != nil {
			work.ReleaseDate = record.ReleaseDate.Format(time.DateOnly)
		}
		works = append(works, work)
	}
	return works, nil
}

func filmCodeKey(code string) string {
	if key := codeid.MatchKey(code); key != "" {
		return key
	}
	return codeid.Normalize(code)
}

// mergeFilmography folds visible library movies into the external filmography.
// In-library works come first (newest release first), followed by external
// works in source order; duplicate codes keep the external entry and gain the
// library flag.
func mergeFilmography(external, library []Work) []Work {
	libByKey := make(map[string]Work, len(library))
	for _, work := range library {
		key := filmCodeKey(work.Code)
		if key == "" {
			continue
		}
		work.InLibrary = true
		libByKey[key] = work
	}
	seen := make(map[string]bool, len(external)+len(library))
	inLibrary := make([]Work, 0, len(library))
	outside := make([]Work, 0, len(external))
	for _, work := range external {
		key := filmCodeKey(work.Code)
		if key == "" || seen[key] {
			continue
		}
		seen[key] = true
		if lib, ok := libByKey[key]; ok {
			work.InLibrary = true
			work.LibraryID = lib.LibraryID
			work.Favorite = lib.Favorite
			if work.Title == "" {
				work.Title = lib.Title
			}
			if work.Cover == "" {
				work.Cover = lib.Cover
			}
			if work.ReleaseDate == "" {
				work.ReleaseDate = lib.ReleaseDate
			}
			inLibrary = append(inLibrary, work)
			delete(libByKey, key)
		} else {
			outside = append(outside, work)
		}
	}
	for _, work := range libByKey {
		work.InLibrary = true
		inLibrary = append(inLibrary, work)
	}
	sort.SliceStable(inLibrary, func(i, j int) bool {
		if inLibrary[i].ReleaseDate != inLibrary[j].ReleaseDate {
			if inLibrary[i].ReleaseDate == "" {
				return false
			}
			if inLibrary[j].ReleaseDate == "" {
				return true
			}
			return inLibrary[i].ReleaseDate > inLibrary[j].ReleaseDate
		}
		return inLibrary[i].Code < inLibrary[j].Code
	})
	return append(inLibrary, outside...)
}

func filmRowKey(provider, code string) string {
	return provider + "\x00" + filmCodeKey(code)
}

// mergeProfileFilms moves non-duplicate persisted filmography rows from a
// merged-away profile to the surviving profile inside the caller's transaction.
func mergeProfileFilms(ctx context.Context, tx *ent.Tx, canonical, merged int) error {
	mergedFilms, err := tx.ActorFilm.Query().
		Where(actorfilm.HasActorWith(actorprofile.IDEQ(merged))).
		Order(ent.Asc(actorfilm.FieldPosition), ent.Asc(actorfilm.FieldID)).
		All(ctx)
	if err != nil || len(mergedFilms) == 0 {
		return err
	}
	canonicalFilms, err := tx.ActorFilm.Query().
		Where(actorfilm.HasActorWith(actorprofile.IDEQ(canonical))).
		Order(ent.Asc(actorfilm.FieldPosition), ent.Asc(actorfilm.FieldID)).
		All(ctx)
	if err != nil {
		return err
	}
	seen := make(map[string]bool, len(canonicalFilms))
	nextPosition := 0
	for _, film := range canonicalFilms {
		seen[filmRowKey(film.Provider, film.Code)] = true
		if film.Position >= nextPosition {
			nextPosition = film.Position + 1
		}
	}
	builders := make([]*ent.ActorFilmCreate, 0, len(mergedFilms))
	for _, film := range mergedFilms {
		key := filmRowKey(film.Provider, film.Code)
		if seen[key] {
			continue
		}
		seen[key] = true
		builders = append(builders, tx.ActorFilm.Create().
			SetActorID(canonical).
			SetProvider(film.Provider).
			SetCode(film.Code).
			SetTitle(film.Title).
			SetCover(film.Cover).
			SetReleaseDate(film.ReleaseDate).
			SetSourceURL(film.SourceURL).
			SetPosition(nextPosition))
		nextPosition++
	}
	if _, err := tx.ActorFilm.Delete().
		Where(actorfilm.HasActorWith(actorprofile.IDEQ(merged))).Exec(ctx); err != nil {
		return err
	}
	if len(builders) > 0 {
		return tx.ActorFilm.CreateBulk(builders...).Exec(ctx)
	}
	return nil
}

// worksRequestFor builds the lookup key for a profile: its shared FANZA
// actress id when a linked provider has one, plus every known spelling for
// sources that resolve actors by search.
func worksRequestFor(p *ent.ActorProfile) WorksRequest {
	req := WorksRequest{}
	seen := make(map[string]bool)
	addName := func(name string) {
		key := domain.NormalizeActorName(name)
		if key == "" || seen[key] {
			return
		}
		seen[key] = true
		req.Names = append(req.Names, strings.TrimSpace(name))
	}
	addName(p.Name)
	for _, source := range p.Edges.Sources {
		addName(source.Name)
		if req.FanzaID == "" && (source.Provider == "fanza" || source.Provider == "r18dev") && isNumericID(source.SourceID) {
			req.FanzaID = source.SourceID
		}
	}
	for _, alias := range p.Edges.Aliases {
		addName(alias.Alias)
	}
	if req.FanzaID == "" {
		if id := actorIDFromURL(p.SourceUrls["avactress"]); id != "" {
			req.FanzaID = id
		}
	}
	return req
}

func isNumericID(id string) bool {
	if id == "" {
		return false
	}
	for _, r := range id {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

var actorSourceIDPattern = regexp.MustCompile(`/(?:actor|actress)/(\d+)/?`)

func actorIDFromURL(raw string) string {
	if m := actorSourceIDPattern.FindStringSubmatch(raw); m != nil {
		return m[1]
	}
	return ""
}

// actorNameMatches reports whether a provider label and the requested name
// share a spelling, comparing the main name and any parenthetical aliases.
func actorNameMatches(label, query string) bool {
	labelNames := actorNameSpellings(label)
	for wanted := range actorNameSpellings(query) {
		if labelNames[wanted] {
			return true
		}
	}
	return false
}

func actorNameSpellings(name string) map[string]bool {
	primary, aliases := domain.SplitActorName(name)
	names := make(map[string]bool, len(aliases)+1)
	add := func(value string) {
		if normalized := domain.NormalizeActorName(value); normalized != "" {
			names[normalized] = true
		}
	}
	add(primary)
	for _, alias := range aliases {
		add(alias)
	}
	return names
}

func newActorSourceClient(proxy *netx.ProxyManager, source string) *netx.Client {
	return netx.NewStd(proxy, 25*time.Second, netx.Config{
		Source:  source,
		Limiter: rate.NewLimiter(2, 2),
		MaxBody: 8 << 20,
		Status: func(response *netx.Response) error {
			if response.StatusCode == http.StatusNotFound {
				return ErrProviderNotFound
			}
			return netx.StatusError(source, response.StatusCode, response.Header)
		},
	})
}

func fetchActorSourceHTML(ctx context.Context, client *netx.Client, target string) ([]byte, error) {
	response, err := client.Do(ctx, netx.Request{
		Method: http.MethodGet,
		URL:    target,
		Header: http.Header{"Accept-Language": {"ja,en;q=0.8"}},
	}, netx.Call{MaxBody: 8 << 20})
	if err != nil {
		return nil, err
	}
	return response.Body, nil
}

// sourceWorkPage is one parsed upstream filmography page before slicing.
type sourceWorkPage struct {
	works []Work
	total int
}

type sourceWorkCacheEntry struct {
	page    sourceWorkPage
	expires time.Time
}

// sourceWorkCache keeps parsed upstream pages briefly so nearby 10-item pages
// inside the same 30/40-item upstream page do not refetch it.
type sourceWorkCache struct {
	mu      sync.Mutex
	entries map[string]sourceWorkCacheEntry
}

func (c *sourceWorkCache) get(key string) (sourceWorkPage, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	entry, ok := c.entries[key]
	if !ok || time.Now().After(entry.expires) {
		if ok {
			delete(c.entries, key)
		}
		return sourceWorkPage{}, false
	}
	return entry.page, true
}

func (c *sourceWorkCache) put(key string, page sourceWorkPage) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.entries == nil {
		c.entries = make(map[string]sourceWorkCacheEntry)
	}
	if len(c.entries) >= actorWorksCacheMaxEntries {
		clear(c.entries)
	}
	c.entries[key] = sourceWorkCacheEntry{page: page, expires: time.Now().Add(actorWorksCacheTTL)}
}

// sliceWorksPage maps one requested (offset, limit) window onto upstream pages
// of sourcePageSize entries, fetching only the pages the window touches.
func sliceWorksPage(offset, limit, sourcePageSize int, fetch func(page int) (sourceWorkPage, error)) ([]Work, int, error) {
	works := make([]Work, 0, limit)
	total := 0
	firstStart := 0
	for fetched := 0; len(works) < limit; fetched++ {
		sourcePage := offset/sourcePageSize + 1 + fetched
		if total > 0 && (sourcePage-1)*sourcePageSize >= total {
			break
		}
		page, err := fetch(sourcePage)
		if err != nil {
			if errors.Is(err, ErrProviderNotFound) && sourcePage > 1 && total == 0 {
				first, firstErr := fetch(1)
				if firstErr == nil {
					total = first.total
					if offset >= total {
						return []Work{}, total, nil
					}
				}
			}
			return nil, 0, err
		}
		if fetched == 0 {
			total = page.total
			firstStart = offset - (sourcePage-1)*sourcePageSize
		}
		expected := min(sourcePageSize, max(0, total-(sourcePage-1)*sourcePageSize))
		if page.total != total || len(page.works) != expected {
			return nil, 0, fmt.Errorf("incomplete source page %d: got %d works, expected %d of %d", sourcePage, len(page.works), expected, total)
		}
		start := 0
		if fetched == 0 {
			start = firstStart
		}
		if start >= len(page.works) {
			break
		}
		end := min(len(page.works), start+limit-len(works))
		works = append(works, page.works[start:end]...)
		if total > 0 && sourcePage*sourcePageSize >= total {
			break
		}
	}
	return works, total, nil
}
