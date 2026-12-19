package actors

import (
	"context"
	"errors"
	"log/slog"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/ppxb/miyabi/internal/domain"
	"github.com/ppxb/miyabi/internal/ent"
	"github.com/ppxb/miyabi/internal/ent/actor"
	"github.com/ppxb/miyabi/internal/ent/actorprofile"
	"github.com/ppxb/miyabi/internal/ent/predicate"
)

const (
	// enrichTimeout bounds one actor's provider lookups.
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
// ActorProvider that knows the actor, merges the field sets in provider order
// and records which providers were consulted, so a later round only asks the
// ones still missing.
func (s *Service) enrichProfile(ctx context.Context, pid int, display string) error {
	p, err := s.db.ActorProfile.Get(ctx, pid)
	if err != nil {
		return err
	}
	return s.enrichLoadedProfile(ctx, pid, p, display)
}

// enrichLoadedProfile is enrichProfile for a profile the caller already
// loaded, so enrichPendingProfile does not read the same row twice.
func (s *Service) enrichLoadedProfile(ctx context.Context, pid int, p *ent.ActorProfile, display string) error {
	consulted := make(map[string]bool)
	for _, name := range strings.Split(p.EnrichedProviders, ",") {
		if name != "" {
			consulted[name] = true
		}
	}
	// A provider enabled after the last round still has to be consulted, even
	// though the profile already carries a completion mark.
	missing := false
	for _, provider := range s.providers {
		if s.sourceEnabled(ctx, provider.Name()) && !consulted[provider.Name()] {
			missing = true
			break
		}
	}
	if !missing && p.EnrichedAt != nil {
		return nil
	}
	var found []providerProfile
	var notFound []Provider
	var lookupErr error
	for _, provider := range s.providers {
		name := provider.Name()
		if !s.sourceEnabled(ctx, name) {
			continue
		}
		if consulted[name] {
			continue
		}
		profile, err := provider.Lookup(ctx, display)
		if errors.Is(err, ErrProviderNotFound) || (err == nil && profile == nil) {
			notFound = append(notFound, provider)
			continue
		}
		if err != nil {
			lookupErr = errors.Join(lookupErr, err)
			continue
		}
		consulted[name] = true
		found = append(found, providerProfile{name: name, profile: profile})
	}
	// Another source may know a current or former spelling that this provider's
	// search resolves; retry a miss with those aliases before calling it final.
	aliases := profileAliasNames(display, found)
	for _, provider := range notFound {
		name := provider.Name()
		resolved := false
		failed := false
		for _, alias := range aliases {
			profile, err := provider.Lookup(ctx, alias)
			if errors.Is(err, ErrProviderNotFound) || (err == nil && profile == nil) {
				continue
			}
			if err != nil {
				lookupErr = errors.Join(lookupErr, err)
				failed = true
				break
			}
			consulted[name] = true
			found = append(found, providerProfile{name: name, profile: profile})
			resolved = true
			break
		}
		if !resolved && !failed {
			// Every known spelling was a definitive miss, or there was no other
			// spelling to try.
			consulted[name] = true
		}
	}
	if err := s.applyFoundProfiles(ctx, pid, found); err != nil {
		return err
	}
	if err := s.storeEnrichment(ctx, pid, consulted); err != nil {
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
// done once every enabled provider has been consulted.
func (s *Service) storeEnrichment(ctx context.Context, pid int, consulted map[string]bool) error {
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
	if !remaining {
		return update.SetEnrichedAt(time.Now()).ClearEnrichRetryAt().Exec(ctx)
	}
	return update.Exec(ctx)
}

const (
	// enrichBatchSize bounds how many profiles one worker round attempts.
	enrichBatchSize = 20
	// enrichRunBudget bounds one worker round so a slow provider cannot hold
	// the worker for the whole interval.
	enrichRunBudget = 5 * time.Minute
	// enrichItemDelay spaces provider lookups so the worker stays low priority.
	enrichItemDelay = time.Second
)

// enrichQueue is the cyclic position of the enrichment queue, so draining one
// round never rewinds the cursor.
type enrichQueue struct {
	mu     sync.Mutex
	cursor int
	rest   bool
}

// EnrichPending enriches a bounded batch of profiles that were never enriched,
// followed actors first.
func (s *Service) EnrichPending(ctx context.Context) error {
	return s.enrichBatch(ctx, enrichRunBudget, enrichTimeout)
}

func (s *Service) enrichBatch(ctx context.Context, budget, timeout time.Duration) error {
	if !s.enrichmentAvailable(ctx) {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, budget)
	defer cancel()
	followed, err := s.followingActorIDs(ctx)
	if err != nil {
		return err
	}
	ids, err := s.pendingProfileIDs(ctx, followed)
	if err != nil {
		return err
	}
	for _, pid := range ids {
		err := s.enrichPendingProfile(ctx, pid, timeout)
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

// profileEnriching reports whether an enabled provider still has to be
// consulted for the profile, including one enabled after its last round.
func (s *Service) profileEnriching(ctx context.Context, p *ent.ActorProfile) bool {
	if !s.enrichmentAvailable(ctx) {
		return false
	}
	consulted := make(map[string]bool)
	for _, name := range strings.Split(p.EnrichedProviders, ",") {
		if name != "" {
			consulted[name] = true
		}
	}
	for _, provider := range s.providers {
		if s.sourceEnabled(ctx, provider.Name()) && !consulted[provider.Name()] {
			return true
		}
	}
	return p.EnrichedAt == nil
}

// pendingProfileIDs lists up to enrichBatchSize profiles that still miss an
// enabled provider, followed actors first. Filtering, ordering and the batch
// limit run in SQL; the queue's own position makes each round continue where
// the last one stopped and cycle around, so a permanently failing profile
// cannot starve the rest of the backlog.
func (s *Service) pendingProfileIDs(ctx context.Context, followed []int) ([]int, error) {
	active := s.activeProviders(ctx)
	if len(active) == 0 {
		return nil, nil
	}
	where := []predicate.ActorProfile{
		actorprofile.HasSourcesWith(actor.And(actor.GenderNEQ(actor.GenderMale), actor.HasMovies())),
		pendingProviders(active),
	}

	queue := &s.queue
	queue.mu.Lock()
	defer queue.mu.Unlock()

	// The queue is the cyclic order followed profiles, then the rest of the
	// pending set, both by id. A round serves three disjoint segments: the
	// current phase after the cursor, the other phase from the start, and the
	// current phase up to the cursor, which closes the cycle.
	page := func(rest bool, bounds predicate.ActorProfile, want int) ([]int, error) {
		preds := append([]predicate.ActorProfile{}, where...)
		switch {
		case !rest && len(followed) == 0:
			return nil, nil
		case !rest:
			preds = append(preds, actorprofile.IDIn(followed...))
		case len(followed) > 0:
			preds = append(preds, actorprofile.IDNotIn(followed...))
		}
		preds = append(preds, bounds)
		return s.db.ActorProfile.Query().
			Where(preds...).
			Order(ent.Asc(actorprofile.FieldID)).
			Limit(want).
			IDs(ctx)
	}
	type segment struct {
		rest   bool
		bounds predicate.ActorProfile
	}
	segments := []segment{
		{queue.rest, actorprofile.IDGT(queue.cursor)},
		{!queue.rest, actorprofile.IDGT(0)},
	}
	if start := queue.cursor; start > 0 {
		segments = append(segments, segment{queue.rest, actorprofile.IDLTE(start)})
	}
	ids := make([]int, 0, enrichBatchSize)
	for _, seg := range segments {
		want := enrichBatchSize - len(ids)
		if want == 0 {
			break
		}
		rows, err := page(seg.rest, seg.bounds, want)
		if err != nil {
			return nil, err
		}
		if len(rows) > 0 {
			ids = append(ids, rows...)
			queue.rest = seg.rest
			queue.cursor = rows[len(rows)-1]
		}
	}
	if len(ids) == 0 {
		queue.rest = false
		queue.cursor = 0
		return nil, nil
	}
	return ids, nil
}

// pendingProviders matches the profiles this worker may still enrich: one of
// the enabled providers was not consulted yet (including a newly registered
// provider on an already enriched profile), or every enabled provider was
// consulted and only the completion mark is missing.
func pendingProviders(active []string) predicate.ActorProfile {
	missing := make([]predicate.ActorProfile, 0, len(active))
	consulted := make([]predicate.ActorProfile, 0, len(active))
	for _, name := range active {
		missing = append(missing, actorprofile.Not(consultedProvider(name)))
		consulted = append(consulted, consultedProvider(name))
	}
	preds := append([]predicate.ActorProfile{}, missing...)
	preds = append(preds, actorprofile.And(
		actorprofile.EnrichedAtIsNil(),
		actorprofile.And(consulted...),
	))
	return actorprofile.Or(preds...)
}

// consultedProvider matches one provider inside the comma-joined
// enriched_providers record. The four positions are exact regardless of
// provider-name substrings, unlike a plain substring match.
func consultedProvider(name string) predicate.ActorProfile {
	return actorprofile.Or(
		actorprofile.EnrichedProvidersEQ(name),
		actorprofile.EnrichedProvidersHasPrefix(name+","),
		actorprofile.EnrichedProvidersContains(","+name+","),
		actorprofile.EnrichedProvidersHasSuffix(","+name),
	)
}

// activeProviders lists the enabled actor providers.
func (s *Service) activeProviders(ctx context.Context) []string {
	names := make([]string, 0, len(s.providers))
	for _, provider := range s.providers {
		if s.sourceEnabled(ctx, provider.Name()) {
			names = append(names, provider.Name())
		}
	}
	return names
}

// claimEnrichment marks pid as being enriched and returns its release function,
// or nil when another worker already owns that profile. The mutex protects only
// the in-flight set, never the provider lookups themselves, so a slow provider
// cannot block other profiles from being enriched.
func (s *Service) claimEnrichment(pid int) func() {
	s.enrichFlightMu.Lock()
	defer s.enrichFlightMu.Unlock()
	if _, busy := s.enrichInFlight[pid]; busy {
		return nil
	}
	s.enrichInFlight[pid] = struct{}{}
	return func() {
		s.enrichFlightMu.Lock()
		delete(s.enrichInFlight, pid)
		s.enrichFlightMu.Unlock()
	}
}

// enrichPendingProfile stores gfriends portraits (idempotent) before consulting
// the providers, so a provider gallery row can never block them.
func (s *Service) enrichPendingProfile(ctx context.Context, pid int, timeout time.Duration) error {
	release := s.claimEnrichment(pid)
	if release == nil {
		// The other worker is enriching this profile right now.
		return nil
	}
	defer release()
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
	return s.enrichLoadedProfile(lookupCtx, pid, p, providerDisplayName(p.Name, names))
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

// profileAliasNames lists spellings found by other sources that differ from
// the searched display name, so a provider can retry an alias-aware search.
func profileAliasNames(display string, found []providerProfile) []string {
	skip := actorNameSpellings(display)
	seen := make(map[string]bool)
	var aliases []string
	add := func(name string) {
		normalized := domain.NormalizeActorName(name)
		if normalized == "" || skip[normalized] || seen[normalized] {
			return
		}
		seen[normalized] = true
		aliases = append(aliases, strings.TrimSpace(name))
	}
	for _, item := range found {
		profile := item.profile
		if profile == nil {
			continue
		}
		add(profile.Name)
		for _, alias := range profile.Aliases {
			add(alias)
		}
	}
	return aliases
}
