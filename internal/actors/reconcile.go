package actors

import (
	"context"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/ppxb/miyabi/internal/database"
	"github.com/ppxb/miyabi/internal/domain"
	"github.com/ppxb/miyabi/internal/ent"
	"github.com/ppxb/miyabi/internal/ent/actor"
	"github.com/ppxb/miyabi/internal/ent/actoralias"
	"github.com/ppxb/miyabi/internal/ent/actorimage"
	"github.com/ppxb/miyabi/internal/ent/actorprofile"
	"github.com/ppxb/miyabi/internal/ent/actorwork"
	"github.com/ppxb/miyabi/internal/ent/movie"
	"github.com/ppxb/miyabi/internal/ent/setting"
	"github.com/ppxb/miyabi/internal/ent/subscription"
)

type actorSig struct {
	name      string
	script    string
	profileID int
}

// MergeMovieCrossLanguage merges the profiles of the single Japanese-named and
// single English-named actor of one movie when both exist. When femaleCast is
// supplied (avwho's confirmed actress list), only that actress is considered on
// the CJK side and known-male profiles are ignored, so male or extra cast
// members cannot make the merge ambiguous. Without that confirmed list, only
// two profiles explicitly marked female may merge: unknown genders can belong to
// unrelated performers and merging them is irreversible. Cheap, DB-only; called
// right after a movie is scraped so duplicates never surface.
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
	// A profile may carry several provider rows for this movie; aggregate the
	// explicit gender evidence per profile before selecting candidates.
	explicitFemale := make(map[int]bool)
	knownMale := make(map[int]bool)
	for _, r := range records {
		if r.Edges.Profile == nil {
			continue
		}
		switch r.Gender {
		case actor.GenderFemale:
			explicitFemale[r.Edges.Profile.ID] = true
		case actor.GenderMale:
			knownMale[r.Edges.Profile.ID] = true
		}
	}
	var ja, en *actorSig
	for _, r := range records {
		// A male performer is never the other-language profile of an actress, with
		// or without a confirmed cast; merging them is irreversible.
		if domain.NormalizeActorName(r.Name) == "" || r.Edges.Profile == nil || knownMale[r.Edges.Profile.ID] {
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
	// Without a confirmed actress list only two explicitly female profiles are
	// safe to merge automatically; unknown genders may be unrelated performers.
	if len(verified) == 0 && (!explicitFemale[ja.profileID] || !explicitFemale[en.profileID]) {
		return 0, nil
	}
	if err := s.mergeProfiles(ctx, ja.profileID, en.profileID); err != nil {
		return 0, err
	}
	return 1, nil
}

const profileRedirectPrefix = "metadata.actor.redirect."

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
	if err := mergeProfileFilms(ctx, tx, canonical, merged); err != nil {
		return err
	}
	have, err := tx.ActorAlias.Query().Where(actoralias.HasActorWith(actorprofile.ID(canonical))).Select(actoralias.FieldNormalized).Strings(ctx)
	if err != nil {
		return err
	}
	aliases, err := tx.ActorAlias.Query().Where(actoralias.HasActorWith(actorprofile.ID(merged))).
		Select(actoralias.FieldID, actoralias.FieldNormalized).All(ctx)
	if err != nil {
		return err
	}
	known := make(map[string]bool, len(have))
	for _, normalized := range have {
		known[normalized] = true
	}
	var moved, duplicated []int
	for _, alias := range aliases {
		if known[alias.Normalized] {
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
		if canonicalFollow.FanzaID == "" && mergedFollow.FanzaID != "" && canonicalFollow.Checks == 0 {
			// A follow that already checked through its existing source keeps
			// it: FANZA and JavDB page offsets and movie ids are not
			// interchangeable, so injecting FANZA mid-import would skip pages
			// and duplicate works.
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
		// Move the merged follow's catalogue to the surviving follow, dropping
		// pairs the canonical follow already lists.
		canonicalWorks, err := tx.ActorWork.Query().
			Where(actorwork.ActorSubscriptionID(canonicalFollow.ID)).
			Select(actorwork.FieldMovieTargetID).All(ctx)
		if err != nil {
			return err
		}
		known := make(map[string]bool, len(canonicalWorks))
		for _, row := range canonicalWorks {
			known[row.MovieTargetID] = true
		}
		mergedWorks, err := tx.ActorWork.Query().
			Where(actorwork.ActorSubscriptionID(mergedFollow.ID)).All(ctx)
		if err != nil {
			return err
		}
		var duplicates []string
		for _, row := range mergedWorks {
			if known[row.MovieTargetID] {
				duplicates = append(duplicates, row.MovieTargetID)
			}
		}
		if len(duplicates) > 0 {
			if _, err := tx.ActorWork.Delete().Where(
				actorwork.ActorSubscriptionID(mergedFollow.ID),
				actorwork.MovieTargetIDIn(duplicates...),
			).Exec(ctx); err != nil {
				return err
			}
		}
		if err := tx.ActorWork.Update().
			Where(actorwork.ActorSubscriptionID(mergedFollow.ID)).
			SetActorSubscriptionID(canonicalFollow.ID).Exec(ctx); err != nil {
			return err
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
	if err := database.SaveSetting(ctx, tx.Client(), profileRedirectPrefix+strconv.Itoa(merged), canonical); err != nil {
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
	if cur.FilmographySyncedAt == nil && from.FilmographySyncedAt != nil {
		update.SetFilmographySyncedAt(*from.FilmographySyncedAt)
	}
	return update.Exec(ctx)
}

func empty(v *string) bool { return v == nil || *v == "" }

// profileIdentity is one stored profile with every spelling it knows. index
// holds the spellings that prove identity; spellings additionally holds names
// that are only aliases to record; ids holds shared provider id keys, kept
// separate from name matching.
type profileIdentity struct {
	profile   *ent.ActorProfile
	primary   string
	former    []string
	spellings []string
	index     []string
	ids       []string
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
		for _, key := range entry.ids {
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
					actor.ProviderIn(domain.ActorIDProviders()...),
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
		Where(actor.ProviderIn(domain.ActorIDProviders()...), actor.HasProfileWith(actorprofile.IDIn(pids...))).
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
// are the shared provider ids linked to it, kept out of the name index.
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
	entry.ids = slices.Sorted(maps.Keys(idKeys))
	return entry
}

// reconcileIdentitiesLocked merges the group holding survivor when survivor is
// nonzero, and every overlapping group otherwise. The caller holds reconcileMu.
func (s *Service) reconcileIdentitiesLocked(ctx context.Context, survivor int) (int, error) {
	if survivor != 0 {
		return s.reconcileIdentityGroup(ctx, survivor)
	}
	// Only the identity index spans batches. Keep eager-load IN lists bounded
	// and leave biography and image data out of the reconciliation pass.
	var entries []*profileIdentity
	set := newDisjointSet(0)
	owner := make(map[string]int)
	idOwner := make(map[string]int)
	for after := 0; ; {
		profiles, err := s.db.ActorProfile.Query().Where(actorprofile.IDGT(after)).
			Order(ent.Asc(actorprofile.FieldID)).Limit(rebuildBatchSize).
			Select(actorprofile.FieldID, actorprofile.FieldName, actorprofile.FieldMatchKey).
			WithAliases(func(q *ent.ActorAliasQuery) {
				q.Select(actoralias.FieldAlias, actoralias.FieldNormalized)
			}).
			WithSources(func(q *ent.ActorQuery) {
				q.Where(actor.ProviderIn(domain.ActorIDProviders()...)).Select(actor.FieldProvider, actor.FieldSourceID, actor.FieldGender)
			}).All(ctx)
		if err != nil {
			return 0, err
		}
		for _, p := range profiles {
			keys := make(map[string]bool)
			for _, row := range p.Edges.Sources {
				if key := sharedActorID(row.Provider, row.SourceID, row.Gender); key != "" {
					keys[key] = true
				}
			}
			p.Edges.Sources = nil
			entry := newProfileIdentity(p, keys)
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
			for _, key := range entry.ids {
				if other, ok := idOwner[key]; ok {
					set.union(index, other)
				} else {
					idOwner[key] = index
				}
			}
			entry.index, entry.ids = nil, nil
			after = p.ID
		}
		if len(profiles) < rebuildBatchSize {
			break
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
	updated, err := s.db.ActorProfile.Update().
		Where(actorprofile.EnrichedAtNotNil()).
		ClearEnrichedAt().SetEnrichedProviders("").Save(ctx)
	if err != nil {
		return 0, err
	}
	if err := database.SaveSetting(ctx, s.db, actorAliasBackfillSetting, true); err != nil {
		return 0, err
	}
	return updated, nil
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
		return 0, err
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
	if _, err := tx.ActorWork.Delete().Exec(ctx); err != nil {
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
	if _, err := tx.Setting.Delete().Where(setting.KeyHasPrefix(profileRedirectPrefix)).Exec(ctx); err != nil {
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
		Where(actor.ProviderIn(providers...), actor.GenderNEQ(actor.GenderMale)).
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
