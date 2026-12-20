package actors

import (
	"context"
	"log/slog"
	"maps"
	"slices"
	"strings"
	"unicode"

	"github.com/ppxb/miyabi/internal/domain"
	"github.com/ppxb/miyabi/internal/ent"
	"github.com/ppxb/miyabi/internal/ent/actor"
	"github.com/ppxb/miyabi/internal/ent/actoralias"
	"github.com/ppxb/miyabi/internal/ent/actorprofile"
)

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
		for provider := range merged {
			if retiredActorSourceProviders[provider] {
				delete(merged, provider)
			}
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
		if item.profile.Avatar != "" && !isPlaceholderAvatarURL(item.profile.Avatar) {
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
// writes the actors. Male performers are skipped: the catalog lists actresses
// only.
func LinkProfiles(ctx context.Context, tx *ent.Tx, actorIDs []int) error {
	if len(actorIDs) == 0 {
		return nil
	}
	rows, err := tx.Actor.Query().
		Where(actor.IDIn(actorIDs...), actor.GenderNEQ(actor.GenderMale)).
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
			Where(actor.ProviderIn(domain.ActorIDProviders()...), actor.SourceIDIn(slices.Sorted(maps.Keys(idSet))...), actor.GenderNEQ(actor.GenderMale)).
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
			have[alias.Edges.Actor.ID][alias.Normalized] = true
		}
	}
	var aliases []*ent.ActorAliasCreate
	addAlias := func(pid int, spelling string) {
		spelling = strings.TrimSpace(spelling)
		norm := domain.NormalizeActorName(spelling)
		if pid == 0 || norm == "" || have[pid][norm] {
			return
		}
		have[pid][norm] = true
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

func nonEmpty(v *string) *string {
	if v == nil || *v == "" {
		return nil
	}
	return v
}

// sharedActorID returns the namespace-qualified id that links actor rows
// across providers; see domain.SharedActorID. r18.dev lists actresses only, so
// a numeric id match with a male performer is coincidental and never bridges.
func sharedActorID(provider, sourceID string, gender actor.Gender) string {
	if gender == actor.GenderMale {
		return ""
	}
	return domain.SharedActorID(provider, sourceID)
}
