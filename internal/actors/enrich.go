package actors

import (
	"context"
	"errors"
	"log/slog"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/ppxb/miyabi/internal/domain"
	"github.com/ppxb/miyabi/internal/ent"
	"github.com/ppxb/miyabi/internal/ent/actor"
	"github.com/ppxb/miyabi/internal/ent/actorprofile"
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
