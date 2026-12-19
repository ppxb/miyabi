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
)

// enrichQueue is the cyclic position of one enrichment queue. The quick round
// and the paced provider queue each own an instance, so draining one queue
// never resets the other's cursor.
type enrichQueue struct {
	mu     sync.Mutex
	cursor int
	rest   bool
}

// pacedProvider reports whether the provider throttles its own requests hard
// enough to run as its own queue: av-league allows one request per minute, so a
// round budget would cancel its lookups halfway and waste the quota.
func pacedProvider(name string) bool { return name == "av-league" }

// EnrichPending enriches a bounded batch of profiles that were never enriched,
// followed actors first, using the providers that answer within seconds. The
// paced providers run in their own queue; see EnrichSlowProviders.
func (s *Service) EnrichPending(ctx context.Context) error {
	return s.enrichBatch(ctx, &s.quickQueue, enrichRunBudget, enrichTimeout, func(name string) bool { return !pacedProvider(name) }, false)
}

// EnrichSlowProviders runs the self-paced providers as a continuous queue, so a
// lookup takes as long as the provider needs instead of being cancelled by a
// round budget.
func (s *Service) EnrichSlowProviders(ctx context.Context) error {
	return s.enrichBatch(ctx, &s.slowQueue, slowEnrichRunBudget, slowEnrichTimeout, pacedProvider, true)
}

// respectRetry makes a queue honour the cooldown deferral. The quick round does
// not: a deferral set by the paced queue must not delay the providers it does
// not own.
func (s *Service) enrichBatch(ctx context.Context, queue *enrichQueue, budget, timeout time.Duration, owned func(string) bool, respectRetry bool) error {
	if !s.enrichmentAvailable(ctx) {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, budget)
	defer cancel()
	followed, err := s.followingActorIDs(ctx)
	if err != nil {
		return err
	}
	ids, err := s.pendingProfileIDs(ctx, queue, followed, owned, respectRetry)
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
// provider this worker owns, followed actors first. Filtering, ordering and the
// batch limit run in SQL; the queue's own position makes each round continue
// where the last one stopped and cycle around, so a permanently failing profile
// cannot starve the rest of the backlog.
func (s *Service) pendingProfileIDs(ctx context.Context, queue *enrichQueue, followed []int, owned func(string) bool, respectRetry bool) ([]int, error) {
	active := s.activeProviders(ctx, owned)
	if len(active) == 0 {
		return nil, nil
	}
	enabled := s.activeProviders(ctx, func(string) bool { return true })
	where := []predicate.ActorProfile{
		actorprofile.EnrichedAtIsNil(),
		actorprofile.HasSourcesWith(actor.And(actor.GenderNEQ(actor.GenderMale), actor.HasMovies())),
		pendingProviders(active, enabled),
	}
	if respectRetry {
		now := time.Now()
		where = append(where, actorprofile.Or(actorprofile.EnrichRetryAtIsNil(), actorprofile.EnrichRetryAtLTE(now)))
	}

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
// its providers was not consulted yet, or every enabled provider was consulted
// and only the completion mark is missing.
func pendingProviders(active, enabled []string) predicate.ActorProfile {
	missing := make([]predicate.ActorProfile, 0, len(active))
	for _, name := range active {
		missing = append(missing, actorprofile.Not(consultedProvider(name)))
	}
	consulted := make([]predicate.ActorProfile, 0, len(enabled))
	for _, name := range enabled {
		consulted = append(consulted, consultedProvider(name))
	}
	return actorprofile.Or(actorprofile.Or(missing...), actorprofile.And(consulted...))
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
func (s *Service) enrichPendingProfile(ctx context.Context, pid int, timeout time.Duration, owned func(string) bool) error {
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
