// Package actors exposes the canonical actor read model: provider-scoped Actor
// rows are linked to one ActorProfile when they are written, and a background
// worker enriches profiles with provider biographies, avatars and galleries.
package actors

import (
	"context"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/ppxb/miyabi/internal/atomicfile"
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
	"github.com/ppxb/miyabi/internal/gfriends"
)

// ErrNotFound is returned when no actor matches the requested key.
var ErrNotFound = errors.New("actor not found")

// Source is one provider-scoped reference to the canonical actor.
type Source struct {
	Provider string `json:"provider"`
	SourceID string `json:"source_id"`
	Name     string `json:"name"`
	Avatar   string `json:"avatar,omitempty"`
}

// Summary is a catalog-row view of one canonical actor.
type Summary struct {
	Key        string   `json:"key"`
	Name       string   `json:"name"`
	Avatar     string   `json:"avatar,omitempty"`
	MovieCount int      `json:"movie_count"`
	Sources    []Source `json:"sources"`
}

// Detail adds aliases, biography fields and the image count for the actor page.
type Detail struct {
	Summary
	Aliases      []string `json:"aliases"`
	Names        []string `json:"names"`
	ImageCount   int      `json:"image_count"`
	SummaryText  string   `json:"summary,omitempty"`
	Birthday     string   `json:"birthday,omitempty"`
	Height       int      `json:"height,omitempty"`
	CupSize      string   `json:"cup_size,omitempty"`
	Measurements string   `json:"measurements,omitempty"`
	BloodType    string   `json:"blood_type,omitempty"`
	Nationality  string   `json:"nationality,omitempty"`
	Hobby        string   `json:"hobby,omitempty"`
	Skill        string   `json:"skill,omitempty"`
	DebutDate    string   `json:"debut_date,omitempty"`
	SourceURL    string   `json:"source_url,omitempty"`
	// Enriching reports that provider lookups were still running when the
	// request stopped waiting; the page can poll until they finish.
	Enriching bool `json:"enriching,omitempty"`
	// SourceLinks are the provider pages that supplied the profile.
	SourceLinks []SourceLink `json:"source_links,omitempty"`
}

// SourceLink is one provider page that supplied a profile.
type SourceLink struct {
	Provider string `json:"provider"`
	URL      string `json:"url"`
}

// Page is one page of the actor catalog.
type Page struct {
	Actors  []Summary `json:"actors"`
	Total   int       `json:"total"`
	Page    int       `json:"page"`
	HasMore bool      `json:"has_more"`
}

// Service builds canonical actor views from the ent actor rows and gfriends.
type Service struct {
	db        *ent.Client
	gfriends  *gfriends.Client
	dataDir   string
	imageHTTP *http.Client
	providers []Provider
	persistMu sync.Mutex
	// reconcileMu serializes profile identity merges, including the targeted
	// merge after enrichment and the cross-language merge after a scrape, so a
	// snapshot cannot be merged away mid-flight; mergeProfiles itself only
	// serializes one tx.
	reconcileMu sync.Mutex
	// enrichMu guards enrichCursor, which rotates the enrichment queue so a
	// permanently failing profile cannot block every other profile.
	enrichMu     sync.Mutex
	enrichCursor int
	// enrichLocks serialize the quick round and the paced provider queue on one
	// profile shard, so neither overwrites the other's per-provider progress. A
	// worker that finds the shard busy leaves the profile to the other worker.
	enrichLocks [enrichLockShards]sync.Mutex
	// settingsMu guards the cached actor source switches. They change only
	// through UpdateSettings in this process, so the cache refreshes there.
	settingsMu     sync.RWMutex
	settings       []domain.SourceToggle
	settingsLoaded bool
}

func New(db *ent.Client, g *gfriends.Client, dataDir string, imageHTTP *http.Client, providers ...Provider) *Service {
	return &Service{db: db, gfriends: g, dataDir: dataDir, imageHTTP: imageHTTP, providers: providers}
}

const (
	actorSourcesSetting       = "metadata.actor_sources"
	actorAliasBackfillSetting = "metadata.actor_alias_backfill"
)

var actorSourceIDs = map[string]bool{"av-league": true, "minnano-av": true, "gfriends": true}

func defaultActorSources() []domain.SourceToggle {
	return []domain.SourceToggle{
		{ID: "av-league", Enabled: true},
		{ID: "minnano-av", Enabled: true},
		{ID: "gfriends", Enabled: true},
	}
}

// Settings returns the actor data source switches (merged with defaults). The
// switches are read once and cached; avatar and enrichment hot paths call this
// for every profile, so they must not decode the setting on each call.
func (s *Service) Settings(ctx context.Context) ([]domain.SourceToggle, error) {
	s.settingsMu.RLock()
	if s.settingsLoaded {
		settings := slices.Clone(s.settings)
		s.settingsMu.RUnlock()
		return settings, nil
	}
	s.settingsMu.RUnlock()

	s.settingsMu.Lock()
	defer s.settingsMu.Unlock()
	if !s.settingsLoaded {
		stored, found, err := database.LoadSetting[[]domain.SourceToggle](ctx, s.db, actorSourcesSetting)
		if err != nil {
			return nil, err
		}
		if found {
			s.settings = domain.MergeSourceToggles(stored, defaultActorSources())
		} else {
			s.settings = defaultActorSources()
		}
		s.settingsLoaded = true
	}
	return slices.Clone(s.settings), nil
}

// UpdateSettings validates and persists the actor data source switches.
func (s *Service) UpdateSettings(ctx context.Context, settings []domain.SourceToggle) error {
	if err := domain.ValidateSourceToggles(settings, actorSourceIDs, "演员来源"); err != nil {
		return err
	}
	s.settingsMu.Lock()
	defer s.settingsMu.Unlock()
	if err := database.SaveSetting(ctx, s.db, actorSourcesSetting, settings); err != nil {
		return err
	}
	s.settings = domain.MergeSourceToggles(settings, defaultActorSources())
	s.settingsLoaded = true
	return nil
}

func (s *Service) sourceEnabled(ctx context.Context, id string) bool {
	settings, err := s.Settings(ctx)
	if err != nil {
		return true
	}
	for _, item := range settings {
		if item.ID == id {
			return item.Enabled
		}
	}
	return true
}

// translationOnlyProviders list actor sources whose names are third-party
// translations rather than identity. Their rows stay attached to the movie for
// display, join an existing profile only by an exact spelling, and never create
// a profile or add an alias.
var translationOnlyProviders = map[string]bool{"freejavbt": true}

// CatalogFilter controls the actor catalog query. Following is nil for all
// actors, true for followed actors, and false for actors without a follow.
type CatalogFilter struct {
	Query     string
	Following *bool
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
	where := []predicate.ActorProfile{actorprofile.HasSourcesWith(actor.HasMovies())}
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
			return Page{Actors: []Summary{}, Page: page}, nil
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
	profiles, err := s.db.ActorProfile.Query().Where(where...).
		Order(ent.Asc(actorprofile.FieldName), ent.Asc(actorprofile.FieldID)).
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
	counts, err := s.movieCounts(ctx, pids)
	if err != nil {
		return Page{}, err
	}
	items := make([]Summary, 0, len(profiles))
	for _, p := range profiles {
		items = append(items, summaryOf(p, counts[p.ID]))
	}
	return Page{Actors: items, Total: total, Page: page, HasMore: page*limit < total}, nil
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

	sourceIDs := make([]string, 0, len(records)*3)
	seenSource := make(map[string]bool, len(records)*3)
	profileCandidates := make([]int, 0, len(records))
	for _, record := range records {
		for _, sourceID := range []string{record.TargetID, record.FanzaID, record.JavdbID} {
			if sourceID == "" || seenSource[sourceID] {
				continue
			}
			seenSource[sourceID] = true
			sourceIDs = append(sourceIDs, sourceID)
		}
		if id, err := strconv.Atoi(record.TargetID); err == nil && id > 0 {
			profileCandidates = append(profileCandidates, id)
		}
	}

	actors, err := s.db.Actor.Query().
		Where(actor.SourceIDIn(sourceIDs...), actor.HasProfile()).
		Select(actor.FieldProvider, actor.FieldSourceID).
		WithProfile(func(q *ent.ActorProfileQuery) { q.Select(actorprofile.FieldID) }).
		All(ctx)
	if err != nil {
		return nil, err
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

func withOrderedSources(q *ent.ActorQuery) {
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
		summary.Sources = append(summary.Sources, Source{Provider: r.Provider, SourceID: r.SourceID, Name: r.Name, Avatar: deref(r.Avatar)})
	}
	return summary
}

// movieCounts returns how many distinct movies each profile's provider actors
// appear in, in one grouped query instead of preloading every movie id.
func (s *Service) movieCounts(ctx context.Context, pids []int) (map[int]int, error) {
	counts := make(map[int]int, len(pids))
	if len(pids) == 0 {
		return counts, nil
	}
	args := make([]any, len(pids))
	for i, pid := range pids {
		args[i] = pid
	}
	query := "SELECT actors.actor_profile, COUNT(DISTINCT movie_actors.movie_id)" +
		" FROM actors JOIN movie_actors ON movie_actors.actor_id = actors.id" +
		" WHERE actors.actor_profile IN (" + strings.TrimSuffix(strings.Repeat("?,", len(pids)), ",") + ")" +
		" GROUP BY actors.actor_profile"
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var pid, count int
		if err := rows.Scan(&pid, &count); err != nil {
			return nil, err
		}
		counts[pid] = count
	}
	return counts, rows.Err()
}

// sourceNames lists the distinct provider spellings of a loaded profile.
func sourceNames(p *ent.ActorProfile) []string {
	seen := make(map[string]bool, len(p.Edges.Sources))
	for _, r := range p.Edges.Sources {
		seen[r.Name] = true
	}
	return slices.Sorted(maps.Keys(seen))
}

// loadProfile loads a profile that still has provider actors. A profile without
// any would match every movie when its films are listed by name, so it is
// reported as not found.
func (s *Service) loadProfile(ctx context.Context, id int) (*ent.ActorProfile, error) {
	p, err := s.db.ActorProfile.Query().
		Where(actorprofile.ID(id), actorprofile.HasSources()).
		WithSources(withOrderedSources).
		WithAliases().
		Only(ctx)
	if ent.IsNotFound(err) {
		return nil, ErrNotFound
	}
	return p, err
}

// profileByNames finds the profile that now owns any of the given spellings.
// A detail view uses it when enrichment merged the requested profile into
// another one.
func (s *Service) profileByNames(ctx context.Context, primary string, names []string) (*ent.ActorProfile, error) {
	norms := make([]string, 0, len(names)+1)
	for _, name := range append([]string{primary}, names...) {
		if norm := domain.NormalizeActorName(name); norm != "" {
			norms = append(norms, norm)
		}
	}
	if len(norms) == 0 {
		return nil, ErrNotFound
	}
	ids, err := s.db.ActorProfile.Query().
		Where(actorprofile.Or(
			actorprofile.MatchKeyIn(norms...),
			actorprofile.HasAliasesWith(actoralias.NormalizedIn(norms...)),
		)).
		Order(ent.Asc(actorprofile.FieldID)).
		Limit(1).
		IDs(ctx)
	if err != nil {
		return nil, err
	}
	if len(ids) == 0 {
		return nil, ErrNotFound
	}
	return s.loadProfile(ctx, ids[0])
}

// Detail returns one canonical actor with aliases, images and biography from
// the database. Provider lookups happen in the background worker instead.
func (s *Service) Detail(ctx context.Context, id int) (Detail, error) {
	p, err := s.loadProfile(ctx, id)
	if err != nil {
		return Detail{}, err
	}
	names := sourceNames(p)

	// The enrichment worker can fold this profile into another one while the
	// request reads it. A missing row means a merge deleted it, so resolve the
	// surviving profile by the spellings already loaded.
	exists, err := s.db.ActorProfile.Query().Where(actorprofile.ID(id)).Exist(ctx)
	if err != nil {
		return Detail{}, err
	}
	if !exists {
		survivor, resolveErr := s.profileByNames(ctx, p.Name, names)
		if resolveErr != nil {
			return Detail{}, resolveErr
		}
		p = survivor
		names = sourceNames(p)
	}

	aliases := make(map[string]bool)
	for _, name := range names {
		aliases[name] = true
	}
	for _, alias := range p.Edges.Aliases {
		aliases[alias.Alias] = true
	}
	delete(aliases, p.Name)
	counts, err := s.movieCounts(ctx, []int{p.ID})
	if err != nil {
		return Detail{}, err
	}
	return Detail{
		Summary:      summaryOf(p, counts[p.ID]),
		Names:        names,
		Aliases:      slices.Sorted(maps.Keys(aliases)),
		ImageCount:   len(s.gallerySources(ctx, p.ID)),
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
		SourceURL:    deref(p.SourceURL),
		Enriching:    p.EnrichedAt == nil && s.enrichmentAvailable(ctx),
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
		if url := p.SourceUrls[name]; url != "" {
			links = append(links, SourceLink{Provider: name, URL: url})
			seen[name] = true
		}
	}
	rest := make([]string, 0, len(p.SourceUrls))
	for name, url := range p.SourceUrls {
		if !seen[name] && url != "" {
			rest = append(rest, name)
		}
	}
	sort.Strings(rest)
	for _, name := range rest {
		links = append(links, SourceLink{Provider: name, URL: p.SourceUrls[name]})
	}
	if len(links) == 0 && p.SourceURL != nil && *p.SourceURL != "" {
		links = append(links, SourceLink{Provider: inferSourceProvider(*p.SourceURL), URL: *p.SourceURL})
	}
	return links
}

func inferSourceProvider(rawURL string) string {
	switch {
	case strings.Contains(rawURL, "av-league.com"):
		return "av-league"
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
		Where(actorprofile.ID(id), actorprofile.HasSources()).
		WithSources().WithAliases().Only(ctx)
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

// scriptOf classifies a name as Japanese/CJK, Latin, or other.
func scriptOf(name string) string {
	for _, r := range name {
		if unicode.In(r, unicode.Han, unicode.Hiragana, unicode.Katakana) {
			return "ja"
		}
	}
	for _, r := range name {
		if unicode.IsLetter(r) {
			return "latin"
		}
	}
	return "other"
}

// japaneseNameRank scores how strongly a spelling is a native Japanese stage
// name: kana (2) outranks Han (1), which outranks romanized spellings (0).
func japaneseNameRank(name string) int {
	for _, r := range name {
		if unicode.In(r, unicode.Hiragana, unicode.Katakana) {
			return 2
		}
	}
	for _, r := range name {
		if unicode.In(r, unicode.Han) {
			return 1
		}
	}
	return 0
}

type actorSig struct {
	name      string
	script    string
	profileID int
}

// MergeMovieCrossLanguage merges the profiles of the single Japanese-named and
// single English-named actor of one movie when both exist. When femaleCast is
// supplied (avwho's confirmed actress list), only that actress is considered on
// the CJK side and known-male Latin rows are ignored, so male or extra cast
// members cannot make the merge ambiguous. Cheap, DB-only; called right after a
// movie is scraped so duplicates never surface.
func (s *Service) MergeMovieCrossLanguage(ctx context.Context, movieID int, femaleCast []string) (int, error) {
	// Share reconcileMu with reconcile/rebuild: the actor snapshot below must
	// stay valid until mergeProfiles runs.
	s.reconcileMu.Lock()
	defer s.reconcileMu.Unlock()
	verified := make(map[string]bool, len(femaleCast))
	for _, name := range femaleCast {
		if normalized := domain.NormalizeActorName(name); normalized != "" {
			verified[normalized] = true
		}
	}
	if len(verified) > 1 {
		return 0, nil // the confirmed cast has several actresses: no auto-merge
	}
	if len(verified) == 1 {
		for name := range verified {
			if scriptOf(name) != "ja" {
				return 0, nil // a Latin-only confirmed name (e.g. miru) is not a second profile
			}
		}
	}
	records, err := s.db.Actor.Query().
		Where(actor.HasMoviesWith(movie.IDEQ(movieID))).
		WithProfile(func(q *ent.ActorProfileQuery) { q.Select(actorprofile.FieldID) }).
		All(ctx)
	if err != nil {
		return 0, err
	}
	var ja, en *actorSig
	for _, r := range records {
		// A male performer is never the other-language profile of an actress, with
		// or without a confirmed cast; merging them is irreversible.
		if domain.NormalizeActorName(r.Name) == "" || r.Edges.Profile == nil || r.Gender == actor.GenderMale {
			continue
		}
		sig := actorSig{name: r.Name, script: scriptOf(r.Name), profileID: r.Edges.Profile.ID}
		switch sig.script {
		case "ja":
			if len(verified) > 0 && !verified[domain.NormalizeActorName(r.Name)] {
				continue
			}
			if ja == nil {
				ja = &sig
			} else if ja.profileID != sig.profileID {
				return 0, nil // ambiguous cast: more than one CJK profile
			}
		case "latin":
			if en == nil {
				en = &sig
			} else if en.profileID != sig.profileID {
				return 0, nil // ambiguous cast: more than one Latin profile
			}
		}
	}
	if ja == nil || en == nil || ja.profileID == en.profileID {
		return 0, nil
	}
	if err := s.mergeProfiles(ctx, ja.profileID, en.profileID); err != nil {
		return 0, err
	}
	return 1, nil
}

// mergeProfiles folds the merged profile into canonical: its actors, aliases
// and images move over, missing biography fields are copied, and the emptied
// profile is deleted so no stale actor page remains.
func (s *Service) mergeProfiles(ctx context.Context, canonical, merged int) error {
	// Serialize with the other actor-image writers. Lock order is persistMu -> db tx
	// everywhere, so taking the mutex before opening the transaction avoids a
	// lock-order inversion (SQLite's BEGIN IMMEDIATE grabs the write lock eagerly).
	s.persistMu.Lock()
	defer s.persistMu.Unlock()

	tx, err := s.db.Tx(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	from, err := tx.ActorProfile.Get(ctx, merged)
	if err != nil {
		return err
	}
	if err := tx.Actor.Update().Where(actor.HasProfileWith(actorprofile.ID(merged))).SetProfileID(canonical).Exec(ctx); err != nil {
		return err
	}
	if err := s.fillProfileFrom(ctx, tx, canonical, from); err != nil {
		return err
	}
	if err := s.copyProfileImages(ctx, tx, merged, canonical); err != nil {
		return err
	}
	have, err := tx.ActorAlias.Query().Where(actoralias.HasActorWith(actorprofile.ID(canonical))).Select(actoralias.FieldAlias).Strings(ctx)
	if err != nil {
		return err
	}
	aliases, err := tx.ActorAlias.Query().Where(actoralias.HasActorWith(actorprofile.ID(merged))).All(ctx)
	if err != nil {
		return err
	}
	var moved, duplicated []int
	for _, alias := range aliases {
		if slices.Contains(have, alias.Alias) {
			duplicated = append(duplicated, alias.ID)
		} else {
			moved = append(moved, alias.ID)
		}
	}
	if len(duplicated) > 0 {
		if _, err := tx.ActorAlias.Delete().Where(actoralias.IDIn(duplicated...)).Exec(ctx); err != nil {
			return err
		}
	}
	if len(moved) > 0 {
		if err := tx.ActorAlias.Update().Where(actoralias.IDIn(moved...)).SetActorID(canonical).Exec(ctx); err != nil {
			return err
		}
	}
	if _, err := tx.ActorImage.Delete().Where(actorimage.HasActorWith(actorprofile.ID(merged))).Exec(ctx); err != nil {
		return err
	}
	// Keep a follow on the merged profile attached to the surviving profile.
	// When both profiles were followed, fold the merged follow into the
	// canonical one instead of deleting it and leaving an orphan target.
	canonicalFollow, err := tx.Subscription.Query().
		Where(subscription.KindEQ(subscription.KindActor), subscription.TargetIDEQ(strconv.Itoa(canonical))).
		Only(ctx)
	if err != nil && !ent.IsNotFound(err) {
		return err
	}
	mergedFollow, err := tx.Subscription.Query().
		Where(subscription.KindEQ(subscription.KindActor), subscription.TargetIDEQ(strconv.Itoa(merged))).
		Only(ctx)
	if err != nil && !ent.IsNotFound(err) {
		return err
	}
	switch {
	case mergedFollow == nil:
		// Nothing to move.
	case canonicalFollow == nil:
		if err := tx.Subscription.UpdateOneID(mergedFollow.ID).
			SetTargetID(strconv.Itoa(canonical)).Exec(ctx); err != nil {
			return err
		}
	default:
		follow := tx.Subscription.UpdateOneID(canonicalFollow.ID)
		updateFollow := false
		if canonicalFollow.FanzaID == "" && mergedFollow.FanzaID != "" {
			follow.SetFanzaID(mergedFollow.FanzaID)
			updateFollow = true
		}
		if canonicalFollow.JavdbID == "" && mergedFollow.JavdbID != "" {
			follow.SetJavdbID(mergedFollow.JavdbID)
			updateFollow = true
		}
		if updateFollow {
			if err := follow.Exec(ctx); err != nil {
				return err
			}
		}
		// Movies discovered by the merged follow keep their origin row.
		if err := tx.Subscription.Update().
			Where(subscription.OriginIDEQ(mergedFollow.ID)).
			SetOriginID(canonicalFollow.ID).Exec(ctx); err != nil {
			return err
		}
		if err := tx.Subscription.DeleteOneID(mergedFollow.ID).Exec(ctx); err != nil {
			return err
		}
	}
	if err := tx.ActorProfile.DeleteOneID(merged).Exec(ctx); err != nil {
		return err
	}
	return tx.Commit()
}

// fillProfileFrom copies non-empty biography fields into pid where pid is empty.
func (s *Service) fillProfileFrom(ctx context.Context, tx *ent.Tx, pid int, from *ent.ActorProfile) error {
	cur, err := tx.ActorProfile.Query().Where(actorprofile.ID(pid)).Only(ctx)
	if err != nil {
		return err
	}
	update := tx.ActorProfile.UpdateOneID(pid)
	if empty(cur.Summary) && !empty(from.Summary) {
		update.SetSummary(*from.Summary)
	}
	if empty(cur.Birthday) && !empty(from.Birthday) {
		update.SetBirthday(*from.Birthday)
	}
	if cur.Height == nil && from.Height != nil {
		update.SetHeight(*from.Height)
	}
	if empty(cur.CupSize) && !empty(from.CupSize) {
		update.SetCupSize(*from.CupSize)
	}
	if empty(cur.Measurements) && !empty(from.Measurements) {
		update.SetMeasurements(*from.Measurements)
	}
	if empty(cur.BloodType) && !empty(from.BloodType) {
		update.SetBloodType(*from.BloodType)
	}
	if empty(cur.Nationality) && !empty(from.Nationality) {
		update.SetNationality(*from.Nationality)
	}
	if empty(cur.Hobby) && !empty(from.Hobby) {
		update.SetHobby(*from.Hobby)
	}
	if empty(cur.Skill) && !empty(from.Skill) {
		update.SetSkill(*from.Skill)
	}
	if empty(cur.DebutDate) && !empty(from.DebutDate) {
		update.SetDebutDate(*from.DebutDate)
	}
	if empty(cur.SourceURL) && !empty(from.SourceURL) {
		update.SetSourceURL(*from.SourceURL)
	}
	if len(from.SourceUrls) > 0 {
		urls := maps.Clone(cur.SourceUrls)
		if urls == nil {
			urls = make(map[string]string, len(from.SourceUrls))
		}
		changed := false
		for provider, url := range from.SourceUrls {
			if urls[provider] == "" {
				urls[provider] = url
				changed = true
			}
		}
		if changed {
			update.SetSourceUrls(urls)
		}
	}
	if empty(cur.Avatar) && !empty(from.Avatar) {
		update.SetAvatar(*from.Avatar)
	}
	return update.Exec(ctx)
}

// imageItem is one actor image to append to a profile gallery.
type imageItem struct {
	url      string
	provider string
	role     string
}

// appendImageRows inserts image items into a profile's images inside the
// caller's transaction, skipping duplicates by provider, URL and role, and
// continuing the position sequence. Inserts are batched. The caller must hold
// persistMu.
func (s *Service) appendImageRows(ctx context.Context, tx *ent.Tx, pid int, items []imageItem) error {
	if len(items) == 0 {
		return nil
	}
	key := func(provider, url, role string) string { return provider + "\x00" + url + "\x00" + role }
	existing, err := tx.ActorImage.Query().Where(actorimage.HasActorWith(actorprofile.ID(pid))).All(ctx)
	if err != nil {
		return err
	}
	seen := make(map[string]bool, len(existing))
	position := 0
	for _, im := range existing {
		seen[key(im.Provider, im.URL, im.Role)] = true
		if im.Position >= position {
			position = im.Position + 1
		}
	}
	builders := make([]*ent.ActorImageCreate, 0, len(items))
	for _, item := range items {
		itemKey := key(item.provider, item.url, item.role)
		if item.url == "" || seen[itemKey] {
			continue
		}
		seen[itemKey] = true
		builders = append(builders, tx.ActorImage.Create().
			SetActorID(pid).SetURL(item.url).SetProvider(item.provider).SetRole(item.role).SetPosition(position))
		position++
	}
	if len(builders) == 0 {
		return nil
	}
	return tx.ActorImage.CreateBulk(builders...).Exec(ctx)
}

// copyProfileImages copies images from one profile to another inside the caller's
// transaction. The caller must hold persistMu.
func (s *Service) copyProfileImages(ctx context.Context, tx *ent.Tx, fromPid, toPid int) error {
	images, err := tx.ActorImage.Query().Where(actorimage.HasActorWith(actorprofile.ID(fromPid))).All(ctx)
	if err != nil {
		return err
	}
	if len(images) == 0 {
		return nil
	}
	items := make([]imageItem, 0, len(images))
	for _, im := range images {
		items = append(items, imageItem{url: im.URL, provider: im.Provider, role: im.Role})
	}
	return s.appendImageRows(ctx, tx, toPid, items)
}

func empty(v *string) bool { return v == nil || *v == "" }

// imageRels merges gfriends image paths across the given names.
func (s *Service) imageRels(ctx context.Context, names []string) []string {
	if !s.sourceEnabled(ctx, "gfriends") {
		return nil
	}
	seen := make(map[string]bool)
	var rels []string
	for _, name := range names {
		images, err := s.gfriends.Images(ctx, name)
		if err != nil {
			continue
		}
		for _, rel := range images {
			if !seen[rel] {
				seen[rel] = true
				rels = append(rels, rel)
			}
		}
	}
	sort.Strings(rels)
	return rels
}

// profileNames lists the distinct provider spellings linked to a profile.
func (s *Service) profileNames(ctx context.Context, pid int) ([]string, error) {
	names, err := s.db.Actor.Query().
		Where(actor.HasProfileWith(actorprofile.ID(pid))).
		Unique(true).
		Select(actor.FieldName).
		Strings(ctx)
	if err != nil {
		return nil, err
	}
	if len(names) == 0 {
		return nil, ErrNotFound
	}
	sort.Strings(names)
	return names, nil
}

// FetchImage returns the actor's index-th image bytes (0-based), loaded from the
// local cache when present and otherwise fetched remotely then cached on disk.
func (s *Service) FetchImage(ctx context.Context, pid, index int) ([]byte, error) {
	if index < 0 {
		return nil, ErrNotFound
	}
	sources := s.gallerySources(ctx, pid)
	if index >= len(sources) {
		return nil, ErrNotFound
	}
	return s.loadImage(ctx, sources[index])
}

// placeholderAvatarHashes are known "no image" assets that sources serve as if
// they were photos: gfriends' "Now Printing" PNG and DMM's nowprinting.gif.
var placeholderAvatarHashes = map[string]bool{
	"bfbfca4ddd493082b2dec9919fac67ede1da8483b0c38d617ef3e828ed83bf12": true,
	"fda71b4588a369235dde57cdb4e34023fd30001e97e16f0f5ed6471e99f95811": true,
}

// isPlaceholderAvatar reports whether an avatar is a known "no image" asset,
// which must count as no avatar so the next source or the text fallback wins.
func isPlaceholderAvatar(src imageSource, data []byte) bool {
	if strings.Contains(strings.ToLower(src.ref), "nowprinting") {
		return true
	}
	if len(data) == 0 {
		return false
	}
	sum := sha256.Sum256(data)
	return placeholderAvatarHashes[hex.EncodeToString(sum[:])]
}

// FetchAvatar returns the round avatar: a usable gfriends portrait, else an
// explicit provider avatar, else ErrNotFound so the frontend falls back to the
// actor's initial. Gallery images are never used as an avatar. Placeholder
// images count as missing.
func (s *Service) FetchAvatar(ctx context.Context, pid int) ([]byte, error) {
	names, err := s.profileNames(ctx, pid)
	if err != nil {
		return nil, err
	}
	if s.sourceEnabled(ctx, "gfriends") {
		for _, src := range s.avatarSources(ctx, pid, names) {
			data, err := s.loadImage(ctx, src)
			if err == nil && !isPlaceholderAvatar(src, data) {
				return data, nil
			}
			if err != nil {
				slog.WarnContext(ctx, "load gfriends actor avatar failed", "profile", pid, "error", err)
			}
		}
	}
	// Only an explicit provider avatar may follow gfriends. Gallery pictures
	// and the avatar scraped with the movies are not avatars.
	for _, provider := range s.providers {
		name := provider.Name()
		if !s.sourceEnabled(ctx, name) {
			continue
		}
		photos, err := s.db.ActorImage.Query().
			Where(actorimage.HasActorWith(actorprofile.ID(pid)), actorimage.ProviderEQ(name), actorimage.RoleEQ("avatar")).
			Order(ent.Asc(actorimage.FieldPosition)).
			All(ctx)
		if err != nil {
			return nil, err
		}
		for _, photo := range photos {
			src := imageSource{provider: photo.Provider, ref: photo.URL}
			data, err := s.loadImage(ctx, src)
			if err == nil && !isPlaceholderAvatar(src, data) {
				return data, nil
			}
			if err != nil {
				slog.WarnContext(ctx, "load provider actor avatar failed", "profile", pid, "provider", name, "error", err)
			}
		}
	}
	return nil, ErrNotFound
}

// Avatar resolves the avatar the app shows for a profile, for callers such as
// the Emby sync that need the bytes instead of the HTTP endpoint.
func (s *Service) Avatar(ctx context.Context, pid int) (domain.Media, bool, error) {
	data, err := s.FetchAvatar(ctx, pid)
	if errors.Is(err, ErrNotFound) {
		return domain.Media{}, false, nil
	}
	if err != nil {
		return domain.Media{}, false, err
	}
	return domain.Media{ContentType: http.DetectContentType(data), Body: data}, true, nil
}

type imageSource struct {
	provider string
	ref      string
}

// gallerySources lists the persisted enrichment gallery. gfriends portraits and
// provider avatars are deliberately excluded: the gallery aggregates enrichment
// sources only.
func (s *Service) gallerySources(ctx context.Context, pid int) []imageSource {
	images, err := s.db.ActorImage.Query().
		Where(actorimage.HasActorWith(actorprofile.ID(pid)), actorimage.RoleEQ("gallery")).
		Order(ent.Asc(actorimage.FieldPosition)).
		All(ctx)
	if err != nil {
		return nil
	}
	out := make([]imageSource, 0, len(images))
	for _, im := range images {
		out = append(out, imageSource{provider: im.Provider, ref: im.URL})
	}
	return out
}

// avatarSources lists gfriends portraits: persisted rows first, or a live index
// lookup while the enrichment worker has not stored them yet.
func (s *Service) avatarSources(ctx context.Context, pid int, names []string) []imageSource {
	images, err := s.db.ActorImage.Query().
		Where(actorimage.HasActorWith(actorprofile.ID(pid)), actorimage.ProviderEQ("gfriends")).
		Order(ent.Asc(actorimage.FieldPosition)).
		All(ctx)
	if err == nil && len(images) > 0 {
		out := make([]imageSource, 0, len(images))
		for _, im := range images {
			out = append(out, imageSource{provider: im.Provider, ref: im.URL})
		}
		return out
	}
	rels := s.imageRels(ctx, names)
	out := make([]imageSource, 0, len(rels))
	for _, rel := range rels {
		out = append(out, imageSource{provider: "gfriends", ref: rel})
	}
	return out
}

func (s *Service) loadImage(ctx context.Context, src imageSource) ([]byte, error) {
	if s.dataDir == "" {
		return s.fetchImageBytes(ctx, src)
	}
	sum := sha1.Sum([]byte(src.provider + "|" + src.ref))
	path := filepath.Join(s.dataDir, "actors", hex.EncodeToString(sum[:]))
	if data, err := os.ReadFile(path); err == nil && len(data) > 0 {
		return data, nil
	}
	data, err := s.fetchImageBytes(ctx, src)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err == nil {
		_ = atomicfile.WriteFile(path, data, 0o644)
	}
	return data, nil
}

func (s *Service) fetchImageBytes(ctx context.Context, src imageSource) ([]byte, error) {
	if src.provider == "gfriends" {
		return s.gfriends.FetchRel(ctx, src.ref)
	}
	if s.imageHTTP == nil {
		return nil, errors.New("actor image http client not configured")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, src.ref, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 Chrome/120.0.0.0 Safari/537.36")
	resp, err := s.imageHTTP.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, errors.New("actor image status " + resp.Status)
	}
	if ct := resp.Header.Get("Content-Type"); ct != "" && !strings.HasPrefix(strings.ToLower(ct), "image/") {
		return nil, errors.New("actor image content-type " + ct)
	}
	return io.ReadAll(io.LimitReader(resp.Body, 10<<20))
}

const (
	// enrichTimeout bounds one actor's provider lookups; av-league spaces its
	// requests a minute apart, so one lookup can take several minutes and its
	// retries are best-effort within this budget.
	enrichTimeout = 4 * time.Minute
)

// enrichmentAvailable reports whether at least one actor provider is enabled.
// A provider without a stored setting defaults to enabled, matching
// sourceEnabled.
func (s *Service) enrichmentAvailable(ctx context.Context) bool {
	if len(s.providers) == 0 {
		return false
	}
	settings, err := s.Settings(ctx)
	if err != nil {
		return true
	}
	enabled := make(map[string]bool, len(settings))
	for _, item := range settings {
		enabled[item.ID] = item.Enabled
	}
	for _, provider := range s.providers {
		if value, ok := enabled[provider.Name()]; !ok || value {
			return true
		}
	}
	return false
}

// enrichProfile fills biography fields (and extra images) from every enabled
// ActorProvider this worker owns that knows the actor, merges the field sets in
// provider order and records which providers were consulted, so a later round
// only asks the ones still missing. A cooling provider defers the profile
// instead of leaving the answered providers to be queried again every round.
func (s *Service) enrichProfile(ctx context.Context, pid int, display string, owned func(string) bool) error {
	p, err := s.db.ActorProfile.Get(ctx, pid)
	if err != nil {
		return err
	}
	return s.enrichLoadedProfile(ctx, pid, p, display, owned)
}

// enrichLoadedProfile is enrichProfile for a profile the caller already
// loaded, so enrichPendingProfile does not read the same row twice.
func (s *Service) enrichLoadedProfile(ctx context.Context, pid int, p *ent.ActorProfile, display string, owned func(string) bool) error {
	if p.EnrichedAt != nil {
		return nil
	}
	consulted := make(map[string]bool)
	for _, name := range strings.Split(p.EnrichedProviders, ",") {
		if name != "" {
			consulted[name] = true
		}
	}
	cooling := false
	var found []providerProfile
	var lookupErr error
	for _, provider := range s.providers {
		name := provider.Name()
		if !owned(name) || !s.sourceEnabled(ctx, name) {
			continue
		}
		if consulted[name] {
			continue
		}
		profile, err := provider.Lookup(ctx, display)
		if errors.Is(err, errProviderCoolingDown) {
			// Skip quietly, but keep the profile pending so this provider is
			// retried after its cooldown even when other providers answer.
			cooling = true
			continue
		}
		if errors.Is(err, errProviderCooldownStarted) {
			// The breaker just opened: store what this round already found, keep
			// the progress, then let the caller pause the batch.
			if applyErr := s.applyFoundProfiles(ctx, pid, found); applyErr != nil {
				return applyErr
			}
			if storeErr := s.storeEnrichment(ctx, pid, consulted, true); storeErr != nil {
				return storeErr
			}
			return err
		}
		// Only a definitive answer (found or not) counts as consulted; a failed
		// provider is asked again next round.
		if errors.Is(err, ErrProviderNotFound) || (err == nil && profile == nil) {
			consulted[name] = true
			continue
		}
		if err != nil {
			lookupErr = errors.Join(lookupErr, err)
			continue
		}
		consulted[name] = true
		found = append(found, providerProfile{name: name, profile: profile})
	}
	if err := s.applyFoundProfiles(ctx, pid, found); err != nil {
		return err
	}
	if err := s.storeEnrichment(ctx, pid, consulted, cooling); err != nil {
		if ent.IsNotFound(err) {
			// A concurrent reconcile merged this profile into another one.
			return nil
		}
		return err
	}
	return lookupErr
}

// applyFoundProfiles merges and stores the provider results collected so far.
func (s *Service) applyFoundProfiles(ctx context.Context, pid int, found []providerProfile) error {
	if len(found) == 0 {
		return nil
	}
	added, renameBlocked, err := s.applyProfiles(ctx, pid, found)
	if err != nil {
		return err
	}
	// A new provider alias can name another existing profile; fold it in
	// now, keeping this profile's id so the open detail view survives. A
	// blocked rename needs the merge even when the alias already existed.
	if added > 0 || renameBlocked {
		return s.mergeAliasCollisions(ctx, pid)
	}
	return nil
}

// storeEnrichment records the providers consulted so far. The profile counts as
// done once every enabled provider has been consulted; while a provider cools
// down, the whole profile waits so the other providers are not asked again on
// every round.
func (s *Service) storeEnrichment(ctx context.Context, pid int, consulted map[string]bool, cooling bool) error {
	update := s.db.ActorProfile.UpdateOneID(pid).
		SetEnrichedProviders(strings.Join(slices.Sorted(maps.Keys(consulted)), ","))
	enabled := false
	remaining := false
	for _, provider := range s.providers {
		if !s.sourceEnabled(ctx, provider.Name()) {
			continue
		}
		enabled = true
		if !consulted[provider.Name()] {
			remaining = true
			break
		}
	}
	// With every provider switched off nothing was tried; a provider enabled
	// later still gets its first attempt.
	if !enabled {
		return nil
	}
	switch {
	case !remaining:
		return update.SetEnrichedAt(time.Now()).ClearEnrichRetryAt().Exec(ctx)
	case cooling:
		return update.SetEnrichRetryAt(time.Now().Add(enrichRetryDelay)).Exec(ctx)
	default:
		return update.Exec(ctx)
	}
}

const (
	// enrichBatchSize bounds how many profiles one worker round attempts.
	enrichBatchSize = 20
	// enrichRunBudget bounds one worker round so a slow provider cannot hold
	// the worker for the whole interval.
	enrichRunBudget = 5 * time.Minute
	// enrichItemDelay spaces provider lookups so the worker stays low priority.
	enrichItemDelay = time.Second
	// enrichRetryDelay defers a profile whose remaining provider is cooling down;
	// the provider's own breaker decides when lookups resume.
	enrichRetryDelay = 10 * time.Minute
	// slowEnrichRunBudget bounds one paced-provider round. Its lookups take
	// minutes each, so the budget is generous: a cancelled lookup wastes the
	// provider's rate-limit quota.
	slowEnrichRunBudget = 20 * time.Minute
	// slowEnrichTimeout bounds one paced lookup (search plus profile page).
	slowEnrichTimeout = 8 * time.Minute
	// enrichLockShards spreads the enrichment locks; a shard collision only makes
	// one worker skip one profile for a round.
	enrichLockShards = 64
)

// pacedProvider reports whether the provider throttles its own requests hard
// enough to run as its own queue: av-league allows one request per minute, so a
// round budget would cancel its lookups halfway and waste the quota.
func pacedProvider(name string) bool { return name == "av-league" }

// EnrichPending enriches a bounded batch of profiles that were never enriched,
// followed actors first, using the providers that answer within seconds. The
// paced providers run in their own queue; see EnrichSlowProviders.
func (s *Service) EnrichPending(ctx context.Context) error {
	return s.enrichBatch(ctx, enrichRunBudget, enrichTimeout, func(name string) bool { return !pacedProvider(name) }, false)
}

// EnrichSlowProviders runs the self-paced providers as a continuous queue, so a
// lookup takes as long as the provider needs instead of being cancelled by a
// round budget.
func (s *Service) EnrichSlowProviders(ctx context.Context) error {
	return s.enrichBatch(ctx, slowEnrichRunBudget, slowEnrichTimeout, pacedProvider, true)
}

// respectRetry makes a queue honour the cooldown deferral. The quick round does
// not: a deferral set by the paced queue must not delay the providers it does
// not own.
func (s *Service) enrichBatch(ctx context.Context, budget, timeout time.Duration, owned func(string) bool, respectRetry bool) error {
	if !s.enrichmentAvailable(ctx) {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, budget)
	defer cancel()
	followed, err := s.followingActorIDs(ctx)
	if err != nil {
		return err
	}
	ids, err := s.pendingProfileIDs(ctx, followed, owned, respectRetry)
	if err != nil {
		return err
	}
	for _, pid := range ids {
		err := s.enrichPendingProfile(ctx, pid, timeout, owned)
		if errors.Is(err, errProviderCooldownStarted) {
			slog.WarnContext(ctx, "actor enrichment paused", "error", err)
			return nil
		}
		if err != nil && ctx.Err() == nil {
			slog.WarnContext(ctx, "enrich actor profile failed", "profile", pid, "error", err)
		}
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(enrichItemDelay):
		}
	}
	return nil
}

// pendingProfileIDs lists up to enrichBatchSize profiles that still miss a
// provider this worker owns, followed actors first. The queue rotates between
// rounds so a permanently failing profile cannot starve the rest of the backlog.
func (s *Service) pendingProfileIDs(ctx context.Context, followed []int, owned func(string) bool, respectRetry bool) ([]int, error) {
	active := s.activeProviders(ctx, owned)
	if len(active) == 0 {
		return nil, nil
	}
	enabled := s.activeProviders(ctx, func(string) bool { return true })
	query := s.db.ActorProfile.Query().Where(
		actorprofile.EnrichedAtIsNil(),
		actorprofile.HasSourcesWith(actor.HasMovies()),
	)
	if respectRetry {
		now := time.Now()
		query = query.Where(actorprofile.Or(actorprofile.EnrichRetryAtIsNil(), actorprofile.EnrichRetryAtLTE(now)))
	}
	profiles, err := query.
		Select(actorprofile.FieldID, actorprofile.FieldEnrichedProviders).
		Order(ent.Asc(actorprofile.FieldID)).
		All(ctx)
	if err != nil {
		return nil, err
	}
	rows := make([]int, 0, len(profiles))
	for _, profile := range profiles {
		// Include profiles that still miss a provider this worker owns, and the
		// ones whose remaining providers were switched off: the latter only need
		// the completion mark.
		if !consultedAll(profile.EnrichedProviders, active) || consultedAll(profile.EnrichedProviders, enabled) {
			rows = append(rows, profile.ID)
		}
	}
	ordered := rows
	if len(followed) > 0 {
		priority := make(map[int]bool, len(followed))
		for _, id := range followed {
			priority[id] = true
		}
		ordered = make([]int, 0, len(rows))
		for _, id := range rows {
			if priority[id] {
				ordered = append(ordered, id)
			}
		}
		for _, id := range rows {
			if !priority[id] {
				ordered = append(ordered, id)
			}
		}
	}
	s.enrichMu.Lock()
	defer s.enrichMu.Unlock()
	if len(ordered) == 0 {
		s.enrichCursor = 0
		return nil, nil
	}
	start := s.enrichCursor % len(ordered)
	count := min(enrichBatchSize, len(ordered))
	ids := make([]int, 0, count)
	for i := range count {
		ids = append(ids, ordered[(start+i)%len(ordered)])
	}
	s.enrichCursor = (start + count) % len(ordered)
	return ids, nil
}

// activeProviders lists the enabled providers this worker owns.
func (s *Service) activeProviders(ctx context.Context, owned func(string) bool) []string {
	names := make([]string, 0, len(s.providers))
	for _, provider := range s.providers {
		if owned(provider.Name()) && s.sourceEnabled(ctx, provider.Name()) {
			names = append(names, provider.Name())
		}
	}
	return names
}

// consultedAll reports whether every listed provider is already recorded.
func consultedAll(record string, providers []string) bool {
	consulted := make(map[string]bool)
	for _, name := range strings.Split(record, ",") {
		if name != "" {
			consulted[name] = true
		}
	}
	for _, name := range providers {
		if !consulted[name] {
			return false
		}
	}
	return true
}

// lockEnrichment takes the shard that serializes enrichment of this profile and
// returns its unlock function, or nil when another worker is already enriching a
// profile in that shard.
func (s *Service) lockEnrichment(pid int) func() {
	lock := &s.enrichLocks[pid%len(s.enrichLocks)]
	if !lock.TryLock() {
		return nil
	}
	return lock.Unlock
}

// enrichPendingProfile stores gfriends portraits (idempotent) before consulting
// the providers, so a provider gallery row can never block them.
func (s *Service) enrichPendingProfile(ctx context.Context, pid int, timeout time.Duration, owned func(string) bool) error {
	unlock := s.lockEnrichment(pid)
	if unlock == nil {
		// The other worker is enriching this profile right now.
		return nil
	}
	defer unlock()
	p, err := s.db.ActorProfile.Get(ctx, pid)
	if err != nil {
		if ent.IsNotFound(err) {
			// A rebuild removed it; the next round picks up the new profiles.
			return nil
		}
		return err
	}
	names, err := s.profileNames(ctx, pid)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return nil
		}
		return err
	}
	if err := s.seedGfriendsImages(ctx, pid, names); err != nil {
		return err
	}
	lookupCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	return s.enrichLoadedProfile(lookupCtx, pid, p, providerDisplayName(p.Name, names), owned)
}

// providerDisplayName prefers the strongest Japanese spelling among the linked
// actor names so providers are searched with the native name even when the
// canonical name is still Romanized.
func providerDisplayName(fallback string, names []string) string {
	best, bestRank := fallback, japaneseNameRank(fallback)
	for _, name := range names {
		primary, _ := domain.SplitActorName(name)
		if rank := japaneseNameRank(primary); rank > bestRank {
			best, bestRank = primary, rank
		}
	}
	return best
}

// providerProfile is one provider's successful lookup for an actor.
type providerProfile struct {
	name    string
	profile *Profile
}

// applyProfiles writes the merged provider biography and each provider's
// images atomically, and reports how many aliases were new and whether a
// Japanese rename was blocked by an existing match key. It takes persistMu
// before the transaction to keep the global lock order (persistMu -> db tx)
// consistent with the other image writers.
func (s *Service) applyProfiles(ctx context.Context, pid int, found []providerProfile) (int, bool, error) {
	s.persistMu.Lock()
	defer s.persistMu.Unlock()

	tx, err := s.db.Tx(ctx)
	if err != nil {
		return 0, false, err
	}
	defer func() { _ = tx.Rollback() }()

	p := mergeProviderProfiles(found)
	cur, err := tx.ActorProfile.Get(ctx, pid)
	if err != nil {
		return 0, false, err
	}
	update := tx.ActorProfile.UpdateOneID(pid)
	if p.Summary != "" {
		update.SetSummary(p.Summary)
	}
	if p.Birthday != "" {
		update.SetBirthday(p.Birthday)
	}
	if p.Height > 0 {
		update.SetHeight(p.Height)
	}
	if p.CupSize != "" {
		update.SetCupSize(p.CupSize)
	}
	if p.Measurements != "" {
		update.SetMeasurements(p.Measurements)
	}
	if p.BloodType != "" {
		update.SetBloodType(p.BloodType)
	}
	if p.Nationality != "" {
		update.SetNationality(p.Nationality)
	}
	if p.Hobby != "" {
		update.SetHobby(p.Hobby)
	}
	if p.Skill != "" {
		update.SetSkill(p.Skill)
	}
	if p.DebutDate != "" {
		update.SetDebutDate(p.DebutDate)
	}
	if p.SourceURL != "" {
		update.SetSourceURL(p.SourceURL)
	}
	if urls := profileSourceURLs(found); len(urls) > 0 {
		// Keep links from providers that were disabled or failed this run; the
		// providers reached now replace their own entry.
		merged := maps.Clone(cur.SourceUrls)
		if merged == nil {
			merged = make(map[string]string, len(urls))
		}
		for provider, url := range urls {
			merged[provider] = url
		}
		update.SetSourceUrls(merged)
	}
	// A Romanized profile name must not survive a provider lookup that knows
	// the Japanese name. The old name stays searchable as an alias; a match_key
	// collision is left to mergeAliasCollisions.
	renamed := ""
	renameBlocked := false
	if p.Name != "" && p.Name != cur.Name && japaneseNameRank(p.Name) > japaneseNameRank(cur.Name) {
		norm := domain.NormalizeActorName(p.Name)
		conflict, err := tx.ActorProfile.Query().
			Where(actorprofile.MatchKeyEQ(norm), actorprofile.IDNEQ(pid)).
			Exist(ctx)
		if err != nil {
			return 0, false, err
		}
		if conflict {
			renameBlocked = true
			slog.WarnContext(ctx, "actor rename target already exists", "profile", pid, "name", p.Name)
		} else {
			renamed = p.Name
			update.SetName(renamed).SetMatchKey(norm)
		}
	}
	if err := update.Exec(ctx); err != nil {
		return 0, false, err
	}
	aliases := append([]string{}, p.Aliases...)
	if p.Name != "" {
		aliases = append(aliases, p.Name)
	}
	if renamed != "" && cur.Name != "" {
		aliases = append(aliases, cur.Name)
	}
	added, err := appendProfileAliases(ctx, tx, pid, aliases)
	if err != nil {
		return 0, false, err
	}
	var images []imageItem
	for _, item := range found {
		if item.profile.Avatar != "" {
			images = append(images, imageItem{url: item.profile.Avatar, provider: item.name, role: "avatar"})
		}
		for _, url := range item.profile.Images {
			images = append(images, imageItem{url: url, provider: item.name, role: "gallery"})
		}
	}
	if err := s.appendImageRows(ctx, tx, pid, images); err != nil {
		return 0, false, err
	}
	if err := tx.Commit(); err != nil {
		return 0, false, err
	}
	return added, renameBlocked, nil
}

// appendProfileAliases adds provider aliases to a profile, skipping spellings
// it already knows, and reports how many were new. The caller must hold
// persistMu.
func appendProfileAliases(ctx context.Context, tx *ent.Tx, pid int, aliases []string) (int, error) {
	if len(aliases) == 0 {
		return 0, nil
	}
	existing, err := tx.ActorAlias.Query().Where(actoralias.HasActorWith(actorprofile.ID(pid))).All(ctx)
	if err != nil {
		return 0, err
	}
	seen := make(map[string]bool, len(existing))
	for _, alias := range existing {
		seen[alias.Normalized] = true
	}
	builders := make([]*ent.ActorAliasCreate, 0, len(aliases))
	for _, alias := range aliases {
		normalized := domain.NormalizeActorName(alias)
		if normalized == "" || seen[normalized] {
			continue
		}
		seen[normalized] = true
		builders = append(builders, tx.ActorAlias.Create().SetActorID(pid).SetAlias(alias).SetNormalized(normalized))
	}
	if len(builders) == 0 {
		return 0, nil
	}
	if err := tx.ActorAlias.CreateBulk(builders...).Exec(ctx); err != nil {
		return 0, err
	}
	return len(builders), nil
}

// profileSourceURLs maps each provider to the page its profile came from.
func profileSourceURLs(found []providerProfile) map[string]string {
	urls := make(map[string]string, len(found))
	for _, item := range found {
		if item.profile.SourceURL != "" {
			urls[item.name] = item.profile.SourceURL
		}
	}
	return urls
}

// mergeProviderProfiles folds the providers' profiles into one record. Providers
// are consulted in registration order and the first non-empty value wins; aliases
// are combined in order.
func mergeProviderProfiles(found []providerProfile) *Profile {
	merged := &Profile{}
	for _, item := range found {
		p := item.profile
		if merged.Name == "" {
			merged.Name = p.Name
		}
		if merged.Summary == "" {
			merged.Summary = p.Summary
		}
		if merged.Birthday == "" {
			merged.Birthday = p.Birthday
		}
		if merged.Height == 0 {
			merged.Height = p.Height
		}
		if merged.CupSize == "" {
			merged.CupSize = p.CupSize
		}
		if merged.Measurements == "" {
			merged.Measurements = p.Measurements
		}
		if merged.BloodType == "" {
			merged.BloodType = p.BloodType
		}
		if merged.Nationality == "" {
			merged.Nationality = p.Nationality
		}
		if merged.Hobby == "" {
			merged.Hobby = p.Hobby
		}
		if merged.Skill == "" {
			merged.Skill = p.Skill
		}
		if merged.DebutDate == "" {
			merged.DebutDate = p.DebutDate
		}
		if merged.SourceURL == "" {
			merged.SourceURL = p.SourceURL
		}
		if merged.SourceID == "" {
			merged.SourceID = p.SourceID
		}
		for _, alias := range p.Aliases {
			if alias != "" && !slices.Contains(merged.Aliases, alias) {
				merged.Aliases = append(merged.Aliases, alias)
			}
		}
	}
	return merged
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

// actorNameEntry is one actor row split into its current name and spellings.
type actorNameEntry struct {
	actor     *ent.Actor
	primary   string
	former    []string
	spellings []string
	idKey     string
}

// actorNameGroup is one identity among newly written actors: rows whose
// spellings or shared provider ids overlap, resolved to the current (primary)
// spelling.
type actorNameGroup struct {
	actors    []*ent.Actor
	primary   string
	former    map[string]bool
	spellings []string
	idKeys    map[string]bool
}

// groupActorNames folds actor rows that share a spelling into one identity. A
// compound provider spelling "X（Y）" contributes its current name X and former
// name Y, so it joins an actor listed as Y alone. The group's primary is the
// most current spelling: a name that never appears as a former name wins, then
// a compound name (which carries former names), then a CJK spelling, then the
// row with the most evidence and the earliest id.
func groupActorNames(rows []*ent.Actor) []*actorNameGroup {
	entries := make([]*actorNameEntry, 0, len(rows))
	set := newDisjointSet(len(rows))
	owner := make(map[string]int)
	idOwner := make(map[string]int)
	for _, row := range rows {
		primary, former := domain.SplitActorName(row.Name)
		if domain.NormalizeActorName(primary) == "" {
			continue
		}
		entry := &actorNameEntry{
			actor:   row,
			primary: primary,
			former:  former,
			idKey:   sharedActorID(row.Provider, row.SourceID, row.Gender),
		}
		entry.spellings = append(entry.spellings, row.Name, primary)
		entry.spellings = append(entry.spellings, former...)
		index := set.add()
		entries = append(entries, entry)
		for _, spelling := range entry.spellings {
			norm := domain.NormalizeActorName(spelling)
			if norm == "" {
				continue
			}
			if other, ok := owner[norm]; ok {
				set.union(index, other)
			} else {
				owner[norm] = index
			}
		}
		if entry.idKey != "" {
			if other, ok := idOwner[entry.idKey]; ok {
				set.union(index, other)
			} else {
				idOwner[entry.idKey] = index
			}
		}
	}

	members := make(map[int][]*actorNameEntry, len(entries))
	byRoot := make(map[int]*actorNameGroup, len(entries))
	groups := make([]*actorNameGroup, 0, len(entries))
	for i, entry := range entries {
		root := set.find(i)
		group, ok := byRoot[root]
		if !ok {
			group = &actorNameGroup{}
			byRoot[root] = group
			groups = append(groups, group)
		}
		group.actors = append(group.actors, entry.actor)
		members[root] = append(members[root], entry)
	}
	for root, group := range byRoot {
		group.primary = chooseActorPrimary(members[root])
		group.former = make(map[string]bool)
		group.idKeys = make(map[string]bool)
		seen := make(map[string]bool)
		for _, entry := range members[root] {
			if entry.idKey != "" {
				group.idKeys[entry.idKey] = true
			}
			for _, alias := range entry.former {
				group.former[domain.NormalizeActorName(alias)] = true
			}
			for _, spelling := range entry.spellings {
				if spelling == "" || seen[spelling] {
					continue
				}
				seen[spelling] = true
				group.spellings = append(group.spellings, spelling)
			}
		}
	}
	return groups
}

// nameCandidate is one simple spelling offered for an identity's canonical name.
type nameCandidate struct {
	name     string
	evidence int
	id       int
}

// candidatesFromSpellings expands compound spellings into their simple names,
// so "Roman（日文名）" offers both spellings and the Japanese one can win. Each
// candidate records the row's spelling count as evidence and its id as the
// final tie-break.
func candidatesFromSpellings(spellings []string, id int) []nameCandidate {
	seen := make(map[string]bool)
	candidates := make([]nameCandidate, 0, len(spellings))
	for _, spelling := range spellings {
		primary, former := domain.SplitActorName(spelling)
		for _, name := range append([]string{primary}, former...) {
			name = strings.TrimSpace(name)
			norm := domain.NormalizeActorName(name)
			if norm == "" || seen[norm] {
				continue
			}
			seen[norm] = true
			candidates = append(candidates, nameCandidate{name: name, evidence: len(spellings), id: id})
		}
	}
	return candidates
}

// preferNameCandidate reports whether a should be the canonical spelling over b.
// A Japanese name always beats a Romanized one, even when the source lists it
// as a former name. Among Japanese names a current name beats a former one,
// then kana beats Han, then the row with more spellings and the earliest row.
func preferNameCandidate(a, b nameCandidate, former map[string]bool) bool {
	jaA, jaB := japaneseNameRank(a.name) > 0, japaneseNameRank(b.name) > 0
	if jaA != jaB {
		return jaA
	}
	if ac, bc := !former[domain.NormalizeActorName(a.name)], !former[domain.NormalizeActorName(b.name)]; ac != bc {
		return ac
	}
	if ra, rb := japaneseNameRank(a.name), japaneseNameRank(b.name); ra != rb {
		return ra > rb
	}
	if a.evidence != b.evidence {
		return a.evidence > b.evidence
	}
	return a.id < b.id
}

func chooseName(candidates []nameCandidate, former map[string]bool) string {
	best := candidates[0]
	for _, candidate := range candidates[1:] {
		if preferNameCandidate(candidate, best, former) {
			best = candidate
		}
	}
	return best.name
}

// chooseActorPrimary picks the canonical spelling among overlapping names.
func chooseActorPrimary(entries []*actorNameEntry) string {
	former := make(map[string]bool)
	var candidates []nameCandidate
	for _, entry := range entries {
		for _, alias := range entry.former {
			former[domain.NormalizeActorName(alias)] = true
		}
		candidates = append(candidates, candidatesFromSpellings(entry.spellings, entry.actor.ID)...)
	}
	return chooseName(candidates, former)
}

// newerGroupName returns the group's current spelling when it is newer than the
// matched profile's name, i.e. the profile is still named by one of the former
// names the group spelling lists in parentheses. It returns "" when the profile
// name is already current or the two names are former names of each other.
func newerGroupName(group *actorNameGroup, profileName string) string {
	profilePrimary, profileFormer := domain.SplitActorName(profileName)
	if !group.former[domain.NormalizeActorName(profilePrimary)] {
		return ""
	}
	for _, alias := range profileFormer {
		if domain.NormalizeActorName(alias) == domain.NormalizeActorName(group.primary) {
			return ""
		}
	}
	if domain.NormalizeActorName(group.primary) == domain.NormalizeActorName(profilePrimary) {
		return ""
	}
	return group.primary
}

// LinkProfiles attaches the given actors that have no profile yet to the
// canonical ActorProfile of their current name, found by match_key or by an
// alias (so a Latin name merged into a CJK profile keeps joining it), and
// creates the profile when none claims the name. Provider spellings that append
// former names in parentheses are split, so "X（Y）" joins the profile of X or Y
// and every spelling becomes an alias for catalog search. Translation-only
// providers may join an existing profile by an exact spelling but stay unlinked
// otherwise. It only touches the database, so it runs in the transaction that
// writes the actors.
func LinkProfiles(ctx context.Context, tx *ent.Tx, actorIDs []int) error {
	if len(actorIDs) == 0 {
		return nil
	}
	rows, err := tx.Actor.Query().
		Where(actor.IDIn(actorIDs...)).
		WithProfile(func(q *ent.ActorProfileQuery) { q.Select(actorprofile.FieldID) }).
		Order(ent.Asc(actor.FieldID)).
		All(ctx)
	if err != nil {
		return err
	}
	// Already linked actors keep their profile; a rename by the upsert only
	// adds the new spellings as aliases so they stay searchable.
	var linked, unlinked, castOnly []*ent.Actor
	for _, row := range rows {
		switch {
		case row.Edges.Profile != nil:
			linked = append(linked, row)
		case translationOnlyProviders[row.Provider]:
			castOnly = append(castOnly, row)
		default:
			unlinked = append(unlinked, row)
		}
	}
	groups := groupActorNames(unlinked)

	// Rows from providers that share an id space (FANZA and r18.dev) are the
	// same person even when their names are in different scripts.
	pidByIDKey := make(map[string]int)
	for _, row := range linked {
		if key := sharedActorID(row.Provider, row.SourceID, row.Gender); key != "" {
			pidByIDKey[key] = row.Edges.Profile.ID
		}
	}
	idSet := make(map[string]bool)
	for _, group := range groups {
		for key := range group.idKeys {
			if _, id, ok := strings.Cut(key, ":"); ok && id != "" {
				idSet[id] = true
			}
		}
	}
	if len(idSet) > 0 {
		rows, err := tx.Actor.Query().
			Where(actor.ProviderIn(actorIDProviders()...), actor.SourceIDIn(slices.Sorted(maps.Keys(idSet))...)).
			WithProfile(func(q *ent.ActorProfileQuery) { q.Select(actorprofile.FieldID) }).
			All(ctx)
		if err != nil {
			return err
		}
		for _, row := range rows {
			if row.Edges.Profile == nil {
				continue
			}
			key := sharedActorID(row.Provider, row.SourceID, row.Gender)
			if key == "" {
				continue
			}
			if current := pidByIDKey[key]; current == 0 || row.Edges.Profile.ID < current {
				pidByIDKey[key] = row.Edges.Profile.ID
			}
		}
	}

	normSet := make(map[string]bool)
	for _, group := range groups {
		for _, spelling := range group.spellings {
			if norm := domain.NormalizeActorName(spelling); norm != "" {
				normSet[norm] = true
			}
		}
	}
	norms := slices.Sorted(maps.Keys(normSet))
	pidBySpelling := make(map[string]int, len(norms))
	profileNames := make(map[int]string)
	if len(norms) > 0 {
		profiles, err := tx.ActorProfile.Query().
			Where(actorprofile.MatchKeyIn(norms...)).
			Select(actorprofile.FieldID, actorprofile.FieldMatchKey, actorprofile.FieldName).
			All(ctx)
		if err != nil {
			return err
		}
		for _, p := range profiles {
			profileNames[p.ID] = p.Name
			if current := pidBySpelling[p.MatchKey]; current == 0 || p.ID < current {
				pidBySpelling[p.MatchKey] = p.ID
			}
		}
		var unmatched []string
		for _, norm := range norms {
			if pidBySpelling[norm] == 0 {
				unmatched = append(unmatched, norm)
			}
		}
		if len(unmatched) > 0 {
			aliases, err := tx.ActorAlias.Query().
				Where(actoralias.NormalizedIn(unmatched...)).
				WithActor(func(q *ent.ActorProfileQuery) { q.Select(actorprofile.FieldID) }).
				All(ctx)
			if err != nil {
				return err
			}
			for _, alias := range aliases {
				if alias.Edges.Actor == nil {
					continue
				}
				if current := pidBySpelling[alias.Normalized]; current == 0 || alias.Edges.Actor.ID < current {
					pidBySpelling[alias.Normalized] = alias.Edges.Actor.ID
				}
			}
		}
	}
	var unnamed []int
	seenName := make(map[int]bool, len(pidBySpelling))
	for _, pid := range pidBySpelling {
		if _, ok := profileNames[pid]; ok || seenName[pid] {
			continue
		}
		seenName[pid] = true
		unnamed = append(unnamed, pid)
	}
	if len(unnamed) > 0 {
		named, err := tx.ActorProfile.Query().
			Where(actorprofile.IDIn(unnamed...)).
			Select(actorprofile.FieldID, actorprofile.FieldName).
			All(ctx)
		if err != nil {
			return err
		}
		for _, p := range named {
			profileNames[p.ID] = p.Name
		}
	}

	groupPID := make([]int, len(groups))
	conflicts := make(map[int]bool)
	var creates []*ent.ActorProfileCreate
	var created []int
	for i, group := range groups {
		namePID := pidBySpelling[domain.NormalizeActorName(group.primary)]
		idPID := 0
		idCandidates := make(map[int]bool, len(group.idKeys))
		for key := range group.idKeys {
			if candidate := pidByIDKey[key]; candidate != 0 {
				idCandidates[candidate] = true
				if idPID == 0 || candidate < idPID {
					idPID = candidate
				}
			}
		}
		if len(idCandidates) > 1 {
			slog.WarnContext(ctx, "actor group has conflicting shared ids",
				"name", group.primary, "profiles", slices.Sorted(maps.Keys(idCandidates)))
		}
		if idPID != 0 && namePID != 0 && idPID != namePID {
			// The name and the hard id disagree; trust the id, and do not
			// record the name as an alias below or reconcile would treat the
			// two profiles as one person.
			slog.WarnContext(ctx, "actor name and shared id point at different profiles",
				"name", group.primary, "name_profile", namePID, "id_profile", idPID)
			conflicts[i] = true
		}
		pid := idPID
		if pid == 0 {
			pid = namePID
		}
		if pid == 0 {
			counts := make(map[int]int, len(group.spellings))
			for _, spelling := range group.spellings {
				if candidate := pidBySpelling[domain.NormalizeActorName(spelling)]; candidate != 0 {
					counts[candidate]++
				}
			}
			best, bestCount := 0, 0
			for candidate, count := range counts {
				if count > bestCount || (count == bestCount && (best == 0 || candidate < best)) {
					best, bestCount = candidate, count
				}
			}
			pid = best
		}
		if pid == 0 {
			first := group.actors[0]
			creates = append(creates, tx.ActorProfile.Create().
				SetMatchKey(domain.NormalizeActorName(group.primary)).
				SetName(group.primary).
				SetNillableAvatar(nonEmpty(first.Avatar)))
			created = append(created, i)
			continue
		}
		groupPID[i] = pid
	}
	if len(creates) > 0 {
		saved, err := tx.ActorProfile.CreateBulk(creates...).Save(ctx)
		if err != nil {
			return err
		}
		for i, p := range saved {
			groupPID[created[i]] = p.ID
		}
	}

	// A compound spelling can reach a profile still named by its former name.
	// Rename it when the group is the only claim on that profile and no other
	// profile owns the new spelling; ambiguous claims keep the stored name.
	pidCount := make(map[int]int, len(groupPID))
	for _, pid := range groupPID {
		if pid != 0 {
			pidCount[pid]++
		}
	}
	renamedFrom := make(map[int]string)
	for i, group := range groups {
		pid := groupPID[i]
		if pid == 0 || pidCount[pid] != 1 || conflicts[i] {
			continue
		}
		name := newerGroupName(group, profileNames[pid])
		if name == "" {
			continue
		}
		if owner := pidBySpelling[domain.NormalizeActorName(name)]; owner != 0 && owner != pid {
			continue
		}
		if err := tx.ActorProfile.UpdateOneID(pid).SetName(name).SetMatchKey(domain.NormalizeActorName(name)).Exec(ctx); err != nil {
			return err
		}
		renamedFrom[pid] = profileNames[pid]
	}

	pids := make([]int, 0, len(groupPID)+len(linked))
	for _, pid := range groupPID {
		if pid != 0 {
			pids = append(pids, pid)
		}
	}
	for _, row := range linked {
		pids = append(pids, row.Edges.Profile.ID)
	}
	if len(pids) == 0 {
		return linkCastOnly(ctx, tx, castOnly)
	}
	existing, err := tx.ActorAlias.Query().
		Where(actoralias.HasActorWith(actorprofile.IDIn(pids...))).
		WithActor(func(q *ent.ActorProfileQuery) { q.Select(actorprofile.FieldID) }).
		All(ctx)
	if err != nil {
		return err
	}
	have := make(map[int]map[string]bool, len(pids))
	for _, pid := range pids {
		have[pid] = make(map[string]bool)
	}
	for _, alias := range existing {
		if alias.Edges.Actor != nil {
			have[alias.Edges.Actor.ID][alias.Alias] = true
		}
	}
	var aliases []*ent.ActorAliasCreate
	addAlias := func(pid int, spelling string) {
		spelling = strings.TrimSpace(spelling)
		norm := domain.NormalizeActorName(spelling)
		if pid == 0 || norm == "" || have[pid][spelling] {
			return
		}
		have[pid][spelling] = true
		aliases = append(aliases, tx.ActorAlias.Create().SetActorID(pid).SetAlias(spelling).SetNormalized(norm))
	}
	for _, row := range linked {
		if translationOnlyProviders[row.Provider] {
			continue
		}
		pid := row.Edges.Profile.ID
		primary, former := domain.SplitActorName(row.Name)
		addAlias(pid, row.Name)
		addAlias(pid, primary)
		for _, alias := range former {
			addAlias(pid, alias)
		}
	}
	for i, group := range groups {
		if !conflicts[i] {
			for _, spelling := range group.spellings {
				addAlias(groupPID[i], spelling)
			}
		}
		if old := renamedFrom[groupPID[i]]; old != "" {
			addAlias(groupPID[i], old)
		}
	}
	if len(aliases) > 0 {
		if err := tx.ActorAlias.CreateBulk(aliases...).Exec(ctx); err != nil {
			return err
		}
	}
	for i, group := range groups {
		ids := make([]int, 0, len(group.actors))
		for _, row := range group.actors {
			ids = append(ids, row.ID)
		}
		if err := tx.Actor.Update().Where(actor.IDIn(ids...)).SetProfileID(groupPID[i]).Exec(ctx); err != nil {
			return err
		}
	}
	return linkCastOnly(ctx, tx, castOnly)
}

// linkCastOnly attaches translation-only rows to an existing profile by an
// exact spelling. It runs after aliases and renames are written, so a row can
// join a profile created or renamed in the same transaction. Unmatched rows
// stay unlinked and remain part of the movie cast.
func linkCastOnly(ctx context.Context, tx *ent.Tx, rows []*ent.Actor) error {
	if len(rows) == 0 {
		return nil
	}
	normSet := make(map[string]bool)
	spellings := make(map[*ent.Actor][]string, len(rows))
	for _, row := range rows {
		primary, former := domain.SplitActorName(row.Name)
		names := append([]string{primary, row.Name}, former...)
		spellings[row] = names
		for _, name := range names {
			if norm := domain.NormalizeActorName(name); norm != "" {
				normSet[norm] = true
			}
		}
	}
	normList := slices.Sorted(maps.Keys(normSet))
	pidByNorm := make(map[string]int, len(normList))
	if len(normList) > 0 {
		profiles, err := tx.ActorProfile.Query().
			Where(actorprofile.MatchKeyIn(normList...)).
			Select(actorprofile.FieldID, actorprofile.FieldMatchKey).
			All(ctx)
		if err != nil {
			return err
		}
		for _, p := range profiles {
			if current := pidByNorm[p.MatchKey]; current == 0 || p.ID < current {
				pidByNorm[p.MatchKey] = p.ID
			}
		}
		aliases, err := tx.ActorAlias.Query().
			Where(actoralias.NormalizedIn(normList...)).
			WithActor(func(q *ent.ActorProfileQuery) { q.Select(actorprofile.FieldID) }).
			All(ctx)
		if err != nil {
			return err
		}
		for _, alias := range aliases {
			if alias.Edges.Actor == nil {
				continue
			}
			if current := pidByNorm[alias.Normalized]; current == 0 || alias.Edges.Actor.ID < current {
				pidByNorm[alias.Normalized] = alias.Edges.Actor.ID
			}
		}
	}
	for row, names := range spellings {
		pid := 0
		for _, name := range names {
			if candidate := pidByNorm[domain.NormalizeActorName(name)]; candidate != 0 && (pid == 0 || candidate < pid) {
				pid = candidate
			}
		}
		if pid == 0 {
			continue
		}
		if err := tx.Actor.UpdateOneID(row.ID).SetProfileID(pid).Exec(ctx); err != nil {
			return err
		}
	}
	return nil
}

// profileIdentity is one stored profile with every spelling it knows. index
// holds the spellings that prove identity; spellings additionally holds names
// that are only aliases to record.
type profileIdentity struct {
	profile   *ent.ActorProfile
	primary   string
	former    []string
	spellings []string
	index     []string
}

// ReconcileIdentities repairs profiles written before compound names were
// split and merges profiles whose spellings overlap. Each surviving profile is
// renamed to its current spelling and keeps the other spellings as aliases. It
// is idempotent, DB-only, and returns how many profiles were merged away.
func (s *Service) ReconcileIdentities(ctx context.Context) (int, error) {
	s.reconcileMu.Lock()
	defer s.reconcileMu.Unlock()
	return s.reconcileIdentitiesLocked(ctx, 0)
}

// mergeAliasCollisions folds every profile that shares a spelling with pid
// into pid. Keeping pid alive means the detail view that triggered the
// enrichment never loses its id.
func (s *Service) mergeAliasCollisions(ctx context.Context, pid int) error {
	s.reconcileMu.Lock()
	defer s.reconcileMu.Unlock()
	_, err := s.reconcileIdentitiesLocked(ctx, pid)
	return err
}

// reconcileIdentityGroup merges the identity group holding survivor. The group
// is found by walking shared spellings and provider ids outward from survivor,
// so an enrichment-triggered merge does not load the whole catalog. The full
// pass at startup also repairs spellings only derivable at runtime.
func (s *Service) reconcileIdentityGroup(ctx context.Context, survivor int) (int, error) {
	seed, err := s.db.ActorProfile.Query().Where(actorprofile.ID(survivor)).WithAliases().Only(ctx)
	if ent.IsNotFound(err) {
		// A concurrent reconcile already merged this profile away.
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	idKeys := make(map[int]map[string]bool)
	entries := make(map[int]*profileIdentity)
	queuedSpellings := make(map[string]bool)
	queuedIDs := make(map[string]bool)
	var spellings, sharedIDs []string
	addProfile := func(p *ent.ActorProfile) {
		entry := newProfileIdentity(p, idKeys[p.ID])
		entries[p.ID] = entry
		for _, spelling := range entry.index {
			norm := domain.NormalizeActorName(spelling)
			if norm != "" && !queuedSpellings[norm] {
				queuedSpellings[norm] = true
				spellings = append(spellings, norm)
			}
		}
		for key := range idKeys[p.ID] {
			if !queuedIDs[key] {
				queuedIDs[key] = true
				sharedIDs = append(sharedIDs, key)
			}
		}
	}
	if err := s.loadSharedActorIDs(ctx, []int{survivor}, idKeys); err != nil {
		return 0, err
	}
	addProfile(seed)
	for len(spellings) > 0 || len(sharedIDs) > 0 {
		neighbors, err := s.identityNeighbors(ctx, spellings, sharedIDs)
		if err != nil {
			return 0, err
		}
		spellings, sharedIDs = nil, nil
		pending := make([]int, 0, len(neighbors))
		for _, pid := range neighbors {
			if _, ok := entries[pid]; !ok {
				pending = append(pending, pid)
			}
		}
		if len(pending) == 0 {
			continue
		}
		profiles, err := s.db.ActorProfile.Query().
			Where(actorprofile.IDIn(pending...)).
			WithAliases().
			All(ctx)
		if err != nil {
			return 0, err
		}
		pids := make([]int, 0, len(profiles))
		for _, p := range profiles {
			pids = append(pids, p.ID)
		}
		if err := s.loadSharedActorIDs(ctx, pids, idKeys); err != nil {
			return 0, err
		}
		for _, p := range profiles {
			addProfile(p)
		}
	}

	group := make([]*profileIdentity, 0, len(entries))
	for _, entry := range entries {
		group = append(group, entry)
	}
	slices.SortFunc(group, func(a, b *profileIdentity) int { return a.profile.ID - b.profile.ID })
	// The survivor keeps its row so the open detail view survives; the
	// canonical spelling still follows the shared rule.
	canonical := entries[survivor]
	_, canonicalName := chooseProfilePrimary(group)
	merged := 0
	for _, other := range group {
		if other.profile.ID == canonical.profile.ID {
			continue
		}
		if err := s.mergeProfiles(ctx, canonical.profile.ID, other.profile.ID); err != nil {
			if ent.IsNotFound(err) {
				// The snapshot row was merged away before we got to it.
				continue
			}
			return merged, err
		}
		merged++
	}
	if err := s.normalizeProfileIdentity(ctx, canonical, canonicalName, group); err != nil {
		return merged, err
	}
	return merged, nil
}

// identityNeighbors returns the profiles that share one of the normalized
// spellings or shared provider ids.
func (s *Service) identityNeighbors(ctx context.Context, spellings, sharedIDs []string) ([]int, error) {
	found := make(map[int]bool)
	if len(spellings) > 0 {
		ids, err := s.db.ActorProfile.Query().
			Where(actorprofile.Or(
				actorprofile.MatchKeyIn(spellings...),
				actorprofile.HasAliasesWith(actoralias.NormalizedIn(spellings...)),
			)).
			IDs(ctx)
		if err != nil {
			return nil, err
		}
		for _, id := range ids {
			found[id] = true
		}
	}
	if len(sharedIDs) > 0 {
		want := make(map[string]bool, len(sharedIDs))
		sourceIDs := make([]string, 0, len(sharedIDs))
		for _, key := range sharedIDs {
			want[key] = true
			if _, id, ok := strings.Cut(key, ":"); ok && id != "" {
				sourceIDs = append(sourceIDs, id)
			}
		}
		if len(sourceIDs) > 0 {
			rows, err := s.db.Actor.Query().
				Where(
					actor.ProviderIn(actorIDProviders()...),
					actor.SourceIDIn(sourceIDs...),
					actor.HasProfile(),
				).
				WithProfile(func(q *ent.ActorProfileQuery) { q.Select(actorprofile.FieldID) }).
				All(ctx)
			if err != nil {
				return nil, err
			}
			for _, row := range rows {
				if row.Edges.Profile == nil {
					continue
				}
				if key := sharedActorID(row.Provider, row.SourceID, row.Gender); key != "" && want[key] {
					found[row.Edges.Profile.ID] = true
				}
			}
		}
	}
	return slices.Sorted(maps.Keys(found)), nil
}

// loadSharedActorIDs records the shared provider ids linked to pids into out.
func (s *Service) loadSharedActorIDs(ctx context.Context, pids []int, out map[int]map[string]bool) error {
	if len(pids) == 0 {
		return nil
	}
	rows, err := s.db.Actor.Query().
		Where(actor.ProviderIn(actorIDProviders()...), actor.HasProfileWith(actorprofile.IDIn(pids...))).
		WithProfile(func(q *ent.ActorProfileQuery) { q.Select(actorprofile.FieldID) }).
		All(ctx)
	if err != nil {
		return err
	}
	for _, row := range rows {
		if row.Edges.Profile == nil {
			continue
		}
		key := sharedActorID(row.Provider, row.SourceID, row.Gender)
		if key == "" {
			continue
		}
		if out[row.Edges.Profile.ID] == nil {
			out[row.Edges.Profile.ID] = make(map[string]bool)
		}
		out[row.Edges.Profile.ID][key] = true
	}
	return nil
}

// newProfileIdentity collects the spellings that identify one profile. idKeys
// are the shared provider ids linked to it.
func newProfileIdentity(p *ent.ActorProfile, idKeys map[string]bool) *profileIdentity {
	primary, former := domain.SplitActorName(p.Name)
	entry := &profileIdentity{profile: p, primary: primary, former: former}
	entry.spellings = append(entry.spellings, p.Name, primary)
	entry.index = append(entry.index, p.Name, primary)
	entry.spellings = append(entry.spellings, former...)
	entry.index = append(entry.index, former...)
	known := map[string]bool{
		domain.NormalizeActorName(p.Name):  true,
		domain.NormalizeActorName(primary): true,
	}
	if p.MatchKey != "" {
		known[p.MatchKey] = true
		entry.index = append(entry.index, p.MatchKey)
	}
	for _, alias := range p.Edges.Aliases {
		entry.spellings = append(entry.spellings, alias.Alias)
		entry.index = append(entry.index, alias.Alias)
		// Aliases learned before the split were stored whole, as in
		// "X（Y）" added when a linked actor was renamed. Split them when
		// their outer name is one this profile already answers to.
		aliasPrimary, aliasFormer := domain.SplitActorName(alias.Alias)
		if len(aliasFormer) == 0 || !known[domain.NormalizeActorName(aliasPrimary)] {
			continue
		}
		entry.former = append(entry.former, aliasFormer...)
		entry.spellings = append(entry.spellings, aliasPrimary)
		entry.spellings = append(entry.spellings, aliasFormer...)
		entry.index = append(entry.index, aliasPrimary)
		entry.index = append(entry.index, aliasFormer...)
	}
	for key := range idKeys {
		entry.index = append(entry.index, key)
	}
	return entry
}

// reconcileIdentitiesLocked merges the group holding survivor when survivor is
// nonzero, and every overlapping group otherwise. The caller holds reconcileMu.
func (s *Service) reconcileIdentitiesLocked(ctx context.Context, survivor int) (int, error) {
	if survivor != 0 {
		return s.reconcileIdentityGroup(ctx, survivor)
	}
	profiles, err := s.db.ActorProfile.Query().WithAliases().All(ctx)
	if err != nil {
		return 0, err
	}
	// Actors from providers that share an id space identify the same person
	// even when every spelling differs.
	idRows, err := s.db.Actor.Query().
		Where(actor.ProviderIn(actorIDProviders()...), actor.HasProfile()).
		WithProfile(func(q *ent.ActorProfileQuery) { q.Select(actorprofile.FieldID) }).
		All(ctx)
	if err != nil {
		return 0, err
	}
	idKeysByProfile := make(map[int]map[string]bool)
	for _, row := range idRows {
		if row.Edges.Profile == nil {
			continue
		}
		key := sharedActorID(row.Provider, row.SourceID, row.Gender)
		if key == "" {
			continue
		}
		if idKeysByProfile[row.Edges.Profile.ID] == nil {
			idKeysByProfile[row.Edges.Profile.ID] = make(map[string]bool)
		}
		idKeysByProfile[row.Edges.Profile.ID][key] = true
	}
	entries := make([]*profileIdentity, 0, len(profiles))
	set := newDisjointSet(len(profiles))
	owner := make(map[string]int)
	for _, p := range profiles {
		entry := newProfileIdentity(p, idKeysByProfile[p.ID])
		index := set.add()
		entries = append(entries, entry)
		for _, spelling := range entry.index {
			norm := domain.NormalizeActorName(spelling)
			if norm == "" {
				continue
			}
			if other, ok := owner[norm]; ok {
				set.union(index, other)
			} else {
				owner[norm] = index
			}
		}
	}

	byRoot := make(map[int][]*profileIdentity, len(entries))
	var roots []int
	for i, entry := range entries {
		root := set.find(i)
		if _, ok := byRoot[root]; !ok {
			roots = append(roots, root)
		}
		byRoot[root] = append(byRoot[root], entry)
	}
	merged := 0
	for _, root := range roots {
		group := byRoot[root]
		canonical, canonicalName := chooseProfilePrimary(group)
		if survivor != 0 {
			// A targeted merge keeps the enriched profile's row so the open
			// detail view survives; the canonical spelling still follows the
			// shared rule.
			canonical = nil
			for _, entry := range group {
				if entry.profile.ID == survivor {
					canonical = entry
					break
				}
			}
			if canonical == nil {
				continue
			}
		}
		for _, other := range group {
			if other.profile.ID == canonical.profile.ID {
				continue
			}
			if err := s.mergeProfiles(ctx, canonical.profile.ID, other.profile.ID); err != nil {
				if ent.IsNotFound(err) {
					// The snapshot row was merged away before we got to it.
					continue
				}
				return merged, err
			}
			merged++
		}
		if err := s.normalizeProfileIdentity(ctx, canonical, canonicalName, group); err != nil {
			return merged, err
		}
	}
	return merged, nil
}

// BackfillActorAliases clears enriched_at once for every profile enriched
// before provider aliases were captured, so its next detail view learns them.
// A settings marker keeps the pass one-shot even when a provider has no
// aliases to add.
func (s *Service) BackfillActorAliases(ctx context.Context) (int, error) {
	done, found, err := database.LoadSetting[bool](ctx, s.db, actorAliasBackfillSetting)
	if err != nil {
		return 0, err
	}
	if found && done {
		return 0, nil
	}
	ids, err := s.db.ActorProfile.Query().
		Where(actorprofile.EnrichedAtNotNil()).
		IDs(ctx)
	if err != nil {
		return 0, err
	}
	if len(ids) > 0 {
		if err := s.db.ActorProfile.Update().
			Where(actorprofile.IDIn(ids...)).
			ClearEnrichedAt().SetEnrichedProviders("").Exec(ctx); err != nil {
			return 0, err
		}
	}
	if err := database.SaveSetting(ctx, s.db, actorAliasBackfillSetting, true); err != nil {
		return 0, err
	}
	return len(ids), nil
}

const rebuildBatchSize = 500

// RebuildIdentities clears every actor profile, alias, image and actor follow,
// then recreates profiles from the existing actor rows. It never re-scrapes
// movies: provider spellings already stored on actor rows are the only input,
// so a later scrape is still what refreshes a changed source name.
func (s *Service) RebuildIdentities(ctx context.Context) (int, error) {
	return s.rebuildIdentities(ctx, rebuildBatchSize)
}

func (s *Service) rebuildIdentities(ctx context.Context, batchSize int) (int, error) {
	if batchSize < 1 {
		batchSize = 1
	}
	s.reconcileMu.Lock()
	defer s.reconcileMu.Unlock()

	// Keep the clear and every relink batch in one transaction: a failure or a
	// cancelled request rolls the whole rebuild back instead of leaving a
	// half-populated catalog.
	if err := s.clearAndRelinkActors(ctx, batchSize); err != nil {
		return 0, err
	}
	// LinkProfiles groups one batch at a time; a final reconcile folds
	// identities that only meet across batch boundaries.
	if _, err := s.reconcileIdentitiesLocked(ctx, 0); err != nil {
		slog.WarnContext(ctx, "reconcile rebuilt actor identities failed", "error", err)
	}
	return s.db.ActorProfile.Query().Count(ctx)
}

func (s *Service) clearAndRelinkActors(ctx context.Context, batchSize int) error {
	s.persistMu.Lock()
	defer s.persistMu.Unlock()

	tx, err := s.db.Tx(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ActorAlias.Delete().Exec(ctx); err != nil {
		return err
	}
	if _, err := tx.ActorImage.Delete().Exec(ctx); err != nil {
		return err
	}
	if _, err := tx.Subscription.Delete().
		Where(subscription.KindEQ(subscription.KindActor)).Exec(ctx); err != nil {
		return err
	}
	if err := tx.Actor.Update().ClearProfile().Exec(ctx); err != nil {
		return err
	}
	if _, err := tx.ActorProfile.Delete().Exec(ctx); err != nil {
		return err
	}

	ids, err := tx.Actor.Query().Order(ent.Asc(actor.FieldID)).IDs(ctx)
	if err != nil {
		return err
	}
	for start := 0; start < len(ids); start += batchSize {
		end := min(start+batchSize, len(ids))
		if err := LinkProfiles(ctx, tx, ids[start:end]); err != nil {
			return err
		}
	}

	// A cast-only row can precede the trusted profile it belongs to; retry
	// those rows now that every trusted group has written its aliases.
	providers := slices.Sorted(maps.Keys(translationOnlyProviders))
	castRows, err := tx.Actor.Query().
		Where(actor.ProviderIn(providers...)).
		WithProfile(func(q *ent.ActorProfileQuery) { q.Select(actorprofile.FieldID) }).
		All(ctx)
	if err != nil {
		return err
	}
	unlinked := make([]*ent.Actor, 0, len(castRows))
	for _, row := range castRows {
		if row.Edges.Profile == nil {
			unlinked = append(unlinked, row)
		}
	}
	if err := linkCastOnly(ctx, tx, unlinked); err != nil {
		return err
	}
	return tx.Commit()
}

// chooseProfilePrimary picks the surviving profile and the canonical spelling
// among overlapping profiles.
func chooseProfilePrimary(group []*profileIdentity) (*profileIdentity, string) {
	former := make(map[string]bool)
	var candidates []nameCandidate
	for _, entry := range group {
		for _, alias := range entry.former {
			former[domain.NormalizeActorName(alias)] = true
		}
		// Only spellings of the stored name compete for canonical; aliases are
		// for search and must not replace a current Japanese stage name.
		names := append([]string{entry.profile.Name, entry.primary}, entry.former...)
		candidates = append(candidates, candidatesFromSpellings(names, entry.profile.ID)...)
	}
	name := chooseName(candidates, former)
	// Keep a profile that already carries the canonical spelling, then the
	// earliest id, so the merge target stays stable.
	best := group[0]
	bestHasName := slices.Contains(best.spellings, name)
	for _, entry := range group[1:] {
		hasName := slices.Contains(entry.spellings, name)
		if (hasName && !bestHasName) || (hasName == bestHasName && entry.profile.ID < best.profile.ID) {
			best, bestHasName = entry, hasName
		}
	}
	return best, name
}

// normalizeProfileIdentity renames a profile to its canonical spelling and adds
// every other known spelling as an alias. It skips the write when nothing
// changed.
func (s *Service) normalizeProfileIdentity(ctx context.Context, canonical *profileIdentity, name string, group []*profileIdentity) error {
	primaryNorm := domain.NormalizeActorName(name)
	aliases := make([]string, 0, len(canonical.spellings))
	seen := make(map[string]bool)
	for _, entry := range group {
		for _, spelling := range entry.spellings {
			spelling = strings.TrimSpace(spelling)
			if spelling == "" || domain.NormalizeActorName(spelling) == primaryNorm || seen[spelling] {
				continue
			}
			seen[spelling] = true
			aliases = append(aliases, spelling)
		}
	}
	rename := canonical.profile.Name != name || canonical.profile.MatchKey != primaryNorm
	if !rename && len(group) == 1 {
		have := make(map[string]bool, len(canonical.profile.Edges.Aliases))
		for _, alias := range canonical.profile.Edges.Aliases {
			have[alias.Normalized] = true
		}
		missing := false
		for _, alias := range aliases {
			if !have[domain.NormalizeActorName(alias)] {
				missing = true
				break
			}
		}
		if !missing {
			return nil
		}
	}

	s.persistMu.Lock()
	defer s.persistMu.Unlock()
	tx, err := s.db.Tx(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if rename {
		update := tx.ActorProfile.UpdateOneID(canonical.profile.ID)
		if canonical.profile.Name != name {
			update.SetName(name)
		}
		if canonical.profile.MatchKey != primaryNorm {
			update.SetMatchKey(primaryNorm)
		}
		if err := update.Exec(ctx); err != nil {
			return err
		}
	}
	if _, err := appendProfileAliases(ctx, tx, canonical.profile.ID, aliases); err != nil {
		return err
	}
	return tx.Commit()
}

func nonEmpty(v *string) *string {
	if v == nil || *v == "" {
		return nil
	}
	return v
}

// seedGfriendsImages stores the actor's gfriends portraits once. The cheap row
// count runs before the per-name gfriends index lookups, so a profile that
// already has portraits skips them; persistImages repeats the count under
// persistMu to keep the check atomic with the insert.
func (s *Service) seedGfriendsImages(ctx context.Context, pid int, names []string) error {
	count, err := s.db.ActorImage.Query().
		Where(actorimage.HasActorWith(actorprofile.ID(pid)), actorimage.ProviderEQ("gfriends")).
		Count(ctx)
	if err != nil || count > 0 {
		return err
	}
	return s.persistImages(ctx, pid, s.imageRels(ctx, names))
}

// persistImages seeds the actor's gfriends portraits once, only while the
// profile has no gfriends rows. Existing provider gallery images must not block
// the portrait from being stored. rels is already deduplicated by imageRels,
// and a single bulk insert is atomic.
func (s *Service) persistImages(ctx context.Context, pid int, rels []string) error {
	if len(rels) == 0 {
		return nil
	}
	s.persistMu.Lock()
	defer s.persistMu.Unlock()

	count, err := s.db.ActorImage.Query().
		Where(actorimage.HasActorWith(actorprofile.ID(pid)), actorimage.ProviderEQ("gfriends")).
		Count(ctx)
	if err != nil {
		return err
	}
	if count > 0 {
		return nil
	}
	builders := make([]*ent.ActorImageCreate, 0, len(rels))
	for position, rel := range rels {
		builders = append(builders, s.db.ActorImage.Create().
			SetActorID(pid).SetURL(rel).SetProvider("gfriends").SetRole("portrait").SetPosition(position))
	}
	return s.db.ActorImage.CreateBulk(builders...).Exec(ctx)
}
