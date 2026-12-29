package actors

import (
	"context"
	"maps"
	"slices"
	"sort"
	"strconv"
	"strings"

	"entgo.io/ent/dialect/sql"

	"github.com/ppxb/miyabi/internal/database"
	"github.com/ppxb/miyabi/internal/domain"
	"github.com/ppxb/miyabi/internal/ent"
	"github.com/ppxb/miyabi/internal/ent/actor"
	"github.com/ppxb/miyabi/internal/ent/actoralias"
	"github.com/ppxb/miyabi/internal/ent/actorimage"
	"github.com/ppxb/miyabi/internal/ent/actorprofile"
	"github.com/ppxb/miyabi/internal/ent/movie"
	"github.com/ppxb/miyabi/internal/ent/predicate"
	"github.com/ppxb/miyabi/internal/ent/subscription"
)

// moviePredicate returns the library visibility scope as a movie predicate, or
// nil when no scope is bound.
func (s *Service) moviePredicate(ctx context.Context) (predicate.Movie, error) {
	if s.fileScope == nil {
		return nil, nil
	}
	files, err := s.fileScope(ctx)
	if err != nil {
		return nil, err
	}
	if files == nil {
		return nil, nil
	}
	return movie.HasFilesWith(files), nil
}

// CatalogSortMovieCount orders the catalog by library work count, descending.
const CatalogSortMovieCount = "movie_count"

// CatalogFilter controls the actor catalog query. Following is nil for all
// actors, true for followed actors, and false for actors without a follow.
type CatalogFilter struct {
	Query     string
	Following *bool
	Sort      string
	Page      int
	Limit     int
}

// Catalog lists canonical actors that appear in at least one movie, optionally
// filtered by a normalized substring of any of their names and by follow state.
// Filtering, ordering and paging run in SQL on ActorProfile.
func (s *Service) Catalog(ctx context.Context, filter CatalogFilter) (Page, error) {
	page, limit := filter.Page, filter.Limit
	if page < 1 {
		page = 1
	}
	if limit < 1 {
		limit = 20
	}
	scope, err := s.moviePredicate(ctx)
	if err != nil {
		return Page{}, err
	}
	actorWithMovies := actor.And(actor.GenderNEQ(actor.GenderMale), actor.HasMovies())
	if scope != nil {
		actorWithMovies = actor.And(actor.GenderNEQ(actor.GenderMale), actor.HasMoviesWith(scope))
	}
	where := []predicate.ActorProfile{actorprofile.HasSourcesWith(actorWithMovies)}
	if q := domain.NormalizeActorName(filter.Query); q != "" {
		where = append(where, actorprofile.Or(
			actorprofile.MatchKeyContains(q),
			actorprofile.HasAliasesWith(actoralias.NormalizedContains(q)),
		))
	}
	if filter.Following != nil {
		ids, err := s.followingActorIDs(ctx)
		if err != nil {
			return Page{}, err
		}
		switch {
		case *filter.Following && len(ids) == 0:
			return Page{Actors: []Summary{}, Page: page, Limit: limit}, nil
		case *filter.Following:
			where = append(where, actorprofile.IDIn(ids...))
		case len(ids) > 0:
			where = append(where, actorprofile.IDNotIn(ids...))
		}
	}
	total, err := s.db.ActorProfile.Query().Where(where...).Count(ctx)
	if err != nil {
		return Page{}, err
	}
	var order []actorprofile.OrderOption
	if filter.Sort == CatalogSortMovieCount {
		order = append(order, orderByMovieCount(scope))
	} else {
		order = append(order, ent.Asc(actorprofile.FieldName), ent.Asc(actorprofile.FieldID))
	}
	profiles, err := s.db.ActorProfile.Query().Where(where...).
		Order(order...).
		Offset((page - 1) * limit).Limit(limit).
		WithSources(withOrderedSources).
		All(ctx)
	if err != nil {
		return Page{}, err
	}
	pids := make([]int, len(profiles))
	for i, p := range profiles {
		pids[i] = p.ID
	}
	counts, err := s.movieCounts(ctx, pids, scope)
	if err != nil {
		return Page{}, err
	}
	items := make([]Summary, 0, len(profiles))
	for _, p := range profiles {
		items = append(items, summaryOf(p, counts[p.ID]))
	}
	return Page{Actors: items, Total: total, Page: page, Limit: limit}, nil
}

// followingActorIDs resolves actor subscriptions to ActorProfile ids. Actor
// subscriptions store the canonical profile key in target_id, but rows created
// before that format exist: their target_id can be a JavDB/FANZA actor id, and
// fanza_id/javdb_id may carry the provider spelling. Resolve those through the
// actor rows so legacy follows do not disappear from the filter.
func (s *Service) followingActorIDs(ctx context.Context) ([]int, error) {
	records, err := s.db.Subscription.Query().
		Where(subscription.KindEQ(subscription.KindActor)).
		Select(subscription.FieldTargetID, subscription.FieldFanzaID, subscription.FieldJavdbID).
		All(ctx)
	if err != nil {
		return nil, err
	}
	if len(records) == 0 {
		return nil, nil
	}

	legacyIDs := make([]string, 0, len(records))
	fanzaIDs := make([]string, 0, len(records))
	javdbIDs := make([]string, 0, len(records))
	profileCandidates := make([]int, 0, len(records))
	seenPair := make(map[string]bool, len(records)*2)
	for _, record := range records {
		if record.FanzaID != "" && !seenPair["fanza\x00"+record.FanzaID] {
			seenPair["fanza\x00"+record.FanzaID] = true
			fanzaIDs = append(fanzaIDs, record.FanzaID)
		}
		if record.JavdbID != "" && !seenPair["javdb\x00"+record.JavdbID] {
			seenPair["javdb\x00"+record.JavdbID] = true
			javdbIDs = append(javdbIDs, record.JavdbID)
		}
		if id, err := strconv.Atoi(record.TargetID); err == nil && id > 0 {
			profileCandidates = append(profileCandidates, id)
		}
	}

	profileIDs := make(map[int]bool, len(profileCandidates))
	if len(profileCandidates) > 0 {
		existing, err := s.db.ActorProfile.Query().
			Where(actorprofile.IDIn(profileCandidates...)).
			Select(actorprofile.FieldID).
			Ints(ctx)
		if err != nil {
			return nil, err
		}
		for _, id := range existing {
			profileIDs[id] = true
		}
	}

	// A target id that does not name a profile is a legacy follow: resolve it
	// by provider source id under any provider.
	seenSource := make(map[string]bool, len(records))
	for _, record := range records {
		if record.TargetID == "" || seenSource[record.TargetID] {
			continue
		}
		seenSource[record.TargetID] = true
		if id, err := strconv.Atoi(record.TargetID); err == nil && profileIDs[id] {
			continue
		}
		legacyIDs = append(legacyIDs, record.TargetID)
	}

	fetch := func(preds ...predicate.Actor) ([]*ent.Actor, error) {
		return s.db.Actor.Query().
			Where(append([]predicate.Actor{actor.HasProfile()}, preds...)...).
			Select(actor.FieldProvider, actor.FieldSourceID).
			WithProfile(func(q *ent.ActorProfileQuery) { q.Select(actorprofile.FieldID) }).
			All(ctx)
	}
	// Pair each provider id with its provider so the (provider, source_id)
	// unique index answers the lookup instead of a bare source_id scan.
	pairs := make([]predicate.Actor, 0, 2)
	if len(fanzaIDs) > 0 {
		pairs = append(pairs, actor.And(actor.ProviderEQ("fanza"), actor.SourceIDIn(fanzaIDs...)))
	}
	if len(javdbIDs) > 0 {
		pairs = append(pairs, actor.And(actor.ProviderEQ("javdb"), actor.SourceIDIn(javdbIDs...)))
	}
	var actors []*ent.Actor
	if len(pairs) > 0 {
		rows, err := fetch(actor.Or(pairs...))
		if err != nil {
			return nil, err
		}
		actors = append(actors, rows...)
	}
	if len(legacyIDs) > 0 {
		rows, err := fetch(actor.SourceIDIn(legacyIDs...))
		if err != nil {
			return nil, err
		}
		actors = append(actors, rows...)
	}
	byProviderSource := make(map[string]int, len(actors))
	bySource := make(map[string][]int, len(actors))
	for _, record := range actors {
		if record.Edges.Profile == nil {
			continue
		}
		profileID := record.Edges.Profile.ID
		byProviderSource[record.Provider+"\x00"+record.SourceID] = profileID
		bySource[record.SourceID] = append(bySource[record.SourceID], profileID)
	}

	ids := make(map[int]bool, len(records))
	add := func(id int) {
		if id > 0 {
			ids[id] = true
		}
	}
	for _, record := range records {
		resolved := false
		if record.FanzaID != "" {
			if id, ok := byProviderSource["fanza\x00"+record.FanzaID]; ok {
				add(id)
				resolved = true
			}
		}
		if !resolved && record.JavdbID != "" {
			if id, ok := byProviderSource["javdb\x00"+record.JavdbID]; ok {
				add(id)
				resolved = true
			}
		}
		// Current follows store the profile id in target_id. Check that before
		// the legacy source-id fallback: a provider actor id can coincidentally
		// equal a profile id and must not hijack the current follow.
		if !resolved {
			if id, err := strconv.Atoi(record.TargetID); err == nil && profileIDs[id] {
				add(id)
				resolved = true
			}
		}
		if !resolved {
			for _, id := range bySource[record.TargetID] {
				add(id)
				resolved = true
			}
		}
	}
	result := make([]int, 0, len(ids))
	for id := range ids {
		result = append(result, id)
	}
	return result, nil
}

// orderByMovieCount orders profiles by how many distinct visible movies their
// non-male provider actors appear in, most first, then by name and id.
func orderByMovieCount(scope predicate.Movie) actorprofile.OrderOption {
	return func(s *sql.Selector) {
		builder := sql.Dialect(s.Dialect())
		movies := builder.Table(movie.Table)
		links := builder.Table(actor.MoviesTable)
		actors := builder.Table(actor.Table)
		counts := builder.Select().From(movies).
			Join(links).On(links.C("movie_id"), movies.C(movie.FieldID)).
			Join(actors).On(actors.C(actor.FieldID), links.C("actor_id"))
		counts.SelectExpr(
			sql.Expr(actors.C(actor.ProfileColumn)+" AS profile_id"),
			sql.Expr("COUNT(DISTINCT "+links.C("movie_id")+") AS movie_count"),
		).
			Where(sql.And(
				sql.NEQ(actors.C(actor.FieldGender), string(actor.GenderMale)),
				sql.NotNull(actors.C(actor.ProfileColumn)),
			)).
			GroupBy(actors.C(actor.ProfileColumn))
		if scope != nil {
			scope(counts)
		}
		counts.As("movie_counts")
		s.Join(counts).On(counts.C("profile_id"), s.C(actorprofile.FieldID))
		s.OrderExpr(sql.Expr(counts.C("movie_count") + " DESC"))
		s.OrderBy(sql.Asc(s.C(actorprofile.FieldName)), sql.Asc(s.C(actorprofile.FieldID)))
	}
}

func withOrderedSources(q *ent.ActorQuery) {
	q.Where(actor.GenderNEQ(actor.GenderMale))
	q.Order(ent.Asc(actor.FieldProvider), ent.Asc(actor.FieldSourceID))
}

// summaryOf builds the catalog view of a profile loaded via withOrderedSources.
func summaryOf(p *ent.ActorProfile, movieCount int) Summary {
	key := strconv.Itoa(p.ID)
	summary := Summary{
		Key:        key,
		Name:       p.Name,
		Avatar:     "/api/actors/" + key + "/avatar",
		MovieCount: movieCount,
		Sources:    make([]Source, 0, len(p.Edges.Sources)),
	}
	for _, r := range p.Edges.Sources {
		if retiredActorSourceProviders[r.Provider] {
			continue
		}
		summary.Sources = append(summary.Sources, Source{Provider: r.Provider, SourceID: r.SourceID, Name: r.Name, Avatar: deref(r.Avatar)})
	}
	return summary
}

// movieCounts returns how many distinct visible movies each profile's provider
// actors appear in. scope limits the count to the current library sources.
func (s *Service) movieCounts(ctx context.Context, pids []int, scope predicate.Movie) (map[int]int, error) {
	counts := make(map[int]int, len(pids))
	if len(pids) == 0 {
		return counts, nil
	}
	preds := []predicate.Actor{actor.HasProfileWith(actorprofile.IDIn(pids...)), actor.GenderNEQ(actor.GenderMale)}
	if scope != nil {
		preds = append(preds, actor.HasMoviesWith(scope))
	}
	records, err := s.db.Actor.Query().
		Where(preds...).
		Select(actor.FieldID).
		WithProfile(func(query *ent.ActorProfileQuery) {
			query.Select(actorprofile.FieldID)
		}).
		WithMovies(func(query *ent.MovieQuery) {
			query.Select(movie.FieldID)
			if scope != nil {
				query.Where(scope)
			}
		}).
		All(ctx)
	if err != nil {
		return nil, err
	}
	seen := make(map[int]map[int]struct{}, len(pids))
	for _, record := range records {
		if record.Edges.Profile == nil {
			continue
		}
		pid := record.Edges.Profile.ID
		if seen[pid] == nil {
			seen[pid] = make(map[int]struct{})
		}
		for _, film := range record.Edges.Movies {
			if _, ok := seen[pid][film.ID]; ok {
				continue
			}
			seen[pid][film.ID] = struct{}{}
			counts[pid]++
		}
	}
	return counts, nil
}

// sourceNames lists the distinct provider spellings of a loaded profile.
func sourceNames(p *ent.ActorProfile) []string {
	seen := make(map[string]bool, len(p.Edges.Sources))
	for _, r := range p.Edges.Sources {
		seen[r.Name] = true
	}
	return slices.Sorted(maps.Keys(seen))
}

// loadProfile loads a profile that still has provider actors. When a library
// scope is bound it must also have an actor with a movie inside that scope.
func (s *Service) loadProfile(ctx context.Context, id int) (*ent.ActorProfile, error) {
	scope, err := s.moviePredicate(ctx)
	if err != nil {
		return nil, err
	}
	return s.loadProfileInScope(ctx, id, scope)
}

func (s *Service) loadProfileInScope(ctx context.Context, id int, scope predicate.Movie) (*ent.ActorProfile, error) {
	visible := actor.GenderNEQ(actor.GenderMale)
	if scope != nil {
		visible = actor.And(visible, actor.HasMoviesWith(scope))
	}
	for {
		profile, err := s.db.ActorProfile.Query().
			Where(actorprofile.ID(id), actorprofile.HasSourcesWith(visible)).
			WithSources(withOrderedSources).
			WithAliases().
			Only(ctx)
		if !ent.IsNotFound(err) {
			return profile, err
		}
		next, found, err := database.LoadSetting[int](ctx, s.db, profileRedirectPrefix+strconv.Itoa(id))
		if err != nil {
			return nil, err
		}
		if !found {
			return nil, ErrNotFound
		}
		id = next
	}
}

// Read both counts against the same profile row. A missing row signals a
// concurrent merge, even when a surviving profile would have zero movies.
func (s *Service) detailCounts(ctx context.Context, id int, scope predicate.Movie) (movies, images int, err error) {
	exists, err := s.db.ActorProfile.Query().Where(actorprofile.IDEQ(id)).Exist(ctx)
	if err != nil {
		return 0, 0, err
	}
	if !exists {
		return 0, 0, ErrNotFound
	}
	preds := []predicate.Movie{movie.HasActorsWith(actor.And(actor.HasProfileWith(actorprofile.IDEQ(id)), actor.GenderNEQ(actor.GenderMale)))}
	if scope != nil {
		preds = append(preds, scope)
	}
	movies, err = s.db.Movie.Query().Where(preds...).Count(ctx)
	if err != nil {
		return 0, 0, err
	}
	images, err = s.db.ActorImage.Query().
		Where(
			actorimage.HasActorWith(actorprofile.IDEQ(id)),
			actorimage.RoleEQ("gallery"),
			actorimage.ProviderNotIn("av-league", "avwikidb"),
		).
		Count(ctx)
	if err != nil {
		return 0, 0, err
	}
	return movies, images, nil
}

// retiredActorSourceProviders lists removed sources whose legacy data must not
// surface on the actor page.
var retiredActorSourceProviders = map[string]bool{
	"av-league": true,
	"avwikidb":  true,
}

func isRetiredActorSource(provider, rawURL string) bool {
	return retiredActorSourceProviders[provider] ||
		strings.Contains(rawURL, "av-league.com") ||
		strings.Contains(rawURL, "avwikidb.com")
}

// Detail returns one canonical actor with aliases, images and biography from
// the database. Provider lookups happen in the background worker instead.
func (s *Service) Detail(ctx context.Context, id int) (Detail, error) {
	scope, err := s.moviePredicate(ctx)
	if err != nil {
		return Detail{}, err
	}
	p, err := s.loadProfileInScope(ctx, id, scope)
	if err != nil {
		return Detail{}, err
	}
	movies, images, err := s.detailCounts(ctx, p.ID, scope)
	if err == ErrNotFound {
		p, err = s.loadProfileInScope(ctx, p.ID, scope)
		if err != nil {
			return Detail{}, err
		}
		movies, images, err = s.detailCounts(ctx, p.ID, scope)
	}
	if err != nil {
		return Detail{}, err
	}

	names := sourceNames(p)
	aliases := make(map[string]bool)
	for _, name := range names {
		aliases[name] = true
	}
	for _, alias := range p.Edges.Aliases {
		aliases[alias.Alias] = true
	}
	delete(aliases, p.Name)
	aliasNames := slices.Sorted(maps.Keys(aliases))
	if aliasNames == nil {
		// JSON must carry an array even when the only alias was the display name.
		aliasNames = []string{}
	}
	sourceURL := deref(p.SourceURL)
	if isRetiredActorSource("", sourceURL) {
		sourceURL = ""
	}
	enriching := s.profileEnriching(ctx, p)
	return Detail{
		Summary:      summaryOf(p, movies),
		Names:        names,
		Aliases:      aliasNames,
		ImageCount:   images,
		SummaryText:  deref(p.Summary),
		Birthday:     deref(p.Birthday),
		Height:       derefInt(p.Height),
		CupSize:      deref(p.CupSize),
		Measurements: deref(p.Measurements),
		BloodType:    deref(p.BloodType),
		Nationality:  deref(p.Nationality),
		Hobby:        deref(p.Hobby),
		Skill:        deref(p.Skill),
		DebutDate:    deref(p.DebutDate),
		SourceURL:    sourceURL,
		Enriching:    enriching,
		Enriched:     !enriching && p.EnrichedAt != nil,
		SourceLinks:  s.sourceLinks(p),
	}, nil
}

// sourceLinks lists the provider pages that supplied a profile, in provider
// registration order. Rows enriched before per-provider URLs were stored fall
// back to the single stored URL.
func (s *Service) sourceLinks(p *ent.ActorProfile) []SourceLink {
	var links []SourceLink
	seen := make(map[string]bool, len(p.SourceUrls))
	for _, provider := range s.providers {
		name := provider.Name()
		if url := p.SourceUrls[name]; url != "" && !isRetiredActorSource(name, url) {
			links = append(links, SourceLink{Provider: name, URL: url})
			seen[name] = true
		}
	}
	rest := make([]string, 0, len(p.SourceUrls))
	for name, url := range p.SourceUrls {
		if !seen[name] && url != "" && !isRetiredActorSource(name, url) {
			rest = append(rest, name)
		}
	}
	sort.Strings(rest)
	for _, name := range rest {
		links = append(links, SourceLink{Provider: name, URL: p.SourceUrls[name]})
	}
	if len(links) == 0 && p.SourceURL != nil && *p.SourceURL != "" && !isRetiredActorSource("", *p.SourceURL) {
		links = append(links, SourceLink{Provider: inferSourceProvider(*p.SourceURL), URL: *p.SourceURL})
	}
	return links
}

func inferSourceProvider(rawURL string) string {
	switch {
	case strings.Contains(rawURL, "avactress.net"):
		return "avactress"
	case strings.Contains(rawURL, "minnano-av.com"):
		return "minnano-av"
	}
	return ""
}

// Identity is what following an actor needs, read from the database only.
type Identity struct {
	Name   string
	Avatar string
	// Names holds every known spelling, the canonical name first.
	Names []string
	// SourceIDs maps each provider to the actor's id there.
	SourceIDs map[string]string
}

// Identity returns the spellings and provider ids of one canonical actor from
// the database only.
func (s *Service) Identity(ctx context.Context, id int) (Identity, error) {
	p, err := s.db.ActorProfile.Query().
		Where(actorprofile.ID(id), actorprofile.HasSourcesWith(actor.GenderNEQ(actor.GenderMale))).
		WithSources(withOrderedSources).WithAliases().Only(ctx)
	if ent.IsNotFound(err) {
		return Identity{}, ErrNotFound
	}
	if err != nil {
		return Identity{}, err
	}
	identity := Identity{
		Name:      p.Name,
		Avatar:    "/api/actors/" + strconv.Itoa(p.ID) + "/avatar",
		Names:     []string{p.Name},
		SourceIDs: make(map[string]string, len(p.Edges.Sources)),
	}
	for _, source := range p.Edges.Sources {
		if !slices.Contains(identity.Names, source.Name) {
			identity.Names = append(identity.Names, source.Name)
		}
		if identity.SourceIDs[source.Provider] == "" {
			identity.SourceIDs[source.Provider] = source.SourceID
		}
	}
	for _, alias := range p.Edges.Aliases {
		if !slices.Contains(identity.Names, alias.Alias) {
			identity.Names = append(identity.Names, alias.Alias)
		}
	}
	return identity, nil
}

func deref(v *string) string {
	if v == nil {
		return ""
	}
	return *v
}

func derefInt(v *int) int {
	if v == nil {
		return 0
	}
	return *v
}
