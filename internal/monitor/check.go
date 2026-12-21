package monitor

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"time"

	"entgo.io/ent/dialect/sql"
	"github.com/ppxb/miyabi/internal/codeid"
	"github.com/ppxb/miyabi/internal/domain"
	"github.com/ppxb/miyabi/internal/ent"
	"github.com/ppxb/miyabi/internal/ent/subscription"
	"github.com/ppxb/miyabi/internal/settings"
)

const (
	retryInterval     = time.Hour
	actorBatchSize    = 5
	requestGap        = 2 * time.Second
	actorFeedPageSize = 40
)

// Check drains the actor subscriptions due at the start of this run in small
// pages, recording their new works. The scheduler runs checks serially, with
// paced requests.
func (service *Service) Check(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}

	// The scheduler serializes checks. Retry startup cleanup only on failure.
	if !service.cleanupDone.Load() {
		if err := service.dropUntracked(ctx); err != nil {
			return fmt.Errorf("drop untracked subscriptions: %w", err)
		}
		service.cleanupDone.Store(true)
	}
	requests := 0
	cutoff := time.Now()
	var after *ent.Subscription
	var checkErrors []error
	for {
		records, err := service.dueSubscriptions(ctx, subscription.KindActor, subscription.StatusActive, cutoff, after, actorBatchSize)
		if err != nil {
			return errors.Join(append(checkErrors, err)...)
		}
		for _, record := range records {
			if requests > 0 {
				select {
				case <-ctx.Done():
					return ctx.Err()
				case <-time.After(requestGap):
				}
			}
			requests++
			if err := service.checkActor(ctx, record); err != nil {
				if ctx.Err() != nil {
					return err
				}
				checkErrors = append(checkErrors, err)
			}
		}
		if len(records) < actorBatchSize {
			return errors.Join(checkErrors...)
		}
		after = records[len(records)-1]
	}
}

// dropUntracked deletes actor subscriptions no source can check, such as those
// recorded by JavDB actor id before following moved to library actors, and
// the works no followed actor owns any more. A subscription that still maps to
// a library actor is kept even before its source ids are resolved, so a fresh
// follow survives until the background check records them.
func (service *Service) dropUntracked(ctx context.Context) error {
	untracked, err := service.database.Subscription.Query().
		Where(subscription.KindEQ(subscription.KindActor), subscription.FanzaIDEQ(""), subscription.JavdbIDEQ("")).All(ctx)
	if err != nil {
		return fmt.Errorf("query untracked subscriptions: %w", err)
	}
	legacy := make([]int, 0, len(untracked))
	for _, record := range untracked {
		_, lookupErr := service.actors(ctx, record.TargetID)
		if lookupErr == nil {
			continue
		}
		// Only a definitive lookup answer means the row cannot be checked;
		// a transient failure must not drop a fresh follow.
		if domain.IsKind(lookupErr, domain.KindNotFound) || domain.IsKind(lookupErr, domain.KindInvalid) {
			legacy = append(legacy, record.ID)
		}
	}
	removed := 0
	err = ent.WithTx(ctx, service.database, func(tx *ent.Tx) error {
		for ids := range slices.Chunk(legacy, subscriptionBatchSize) {
			deleted, err := tx.Subscription.Delete().
				Where(subscription.KindEQ(subscription.KindActor), subscription.IDIn(ids...), subscription.FanzaIDEQ(""), subscription.JavdbIDEQ("")).Exec(ctx)
			if err != nil {
				return err
			}
			removed += deleted
		}
		owners := sql.Select(subscription.FieldID).From(sql.Table(subscription.Table)).
			Where(sql.EQ(subscription.FieldKind, subscription.KindActor))
		works, err := tx.Subscription.Delete().Where(subscription.KindEQ(subscription.KindMovie), func(q *sql.Selector) {
			origin := q.C(subscription.FieldOriginID)
			q.Where(sql.Or(sql.IsNull(origin), sql.NotIn(origin, owners)))
		}).Exec(ctx)
		removed += works
		return err
	})
	if err == nil && removed > 0 {
		service.tasks.NotifySubscriptionsChanged()
	}
	return err
}

func (service *Service) dueSubscriptions(ctx context.Context, kind subscription.Kind, status subscription.Status, cutoff time.Time, after *ent.Subscription, limit int) ([]*ent.Subscription, error) {
	query := service.database.Subscription.Query().
		Where(subscription.KindEQ(kind), subscription.StatusEQ(status), subscription.NextCheckAtLTE(cutoff))
	if after != nil {
		// Updates remove rows from the due set. A time/ID cursor avoids skipping
		// rows like offset pagination, or rechecking rows whose update failed.
		query.Where(subscription.Or(
			subscription.NextCheckAtGT(*after.NextCheckAt),
			subscription.And(subscription.NextCheckAtEQ(*after.NextCheckAt), subscription.IDGT(after.ID)),
		))
	}
	records, err := query.Order(ent.Asc(subscription.FieldNextCheckAt), ent.Asc(subscription.FieldID)).Limit(limit).All(ctx)
	if err != nil {
		return nil, fmt.Errorf("load due %s subscriptions: %w", kind, err)
	}
	return records, nil
}

func (service *Service) checkActor(ctx context.Context, record *ent.Subscription) error {
	now := time.Now()
	cursor, err := decodeCursor(record.Cursor)
	if err != nil {
		return service.deferCheck(ctx, record, now, err)
	}
	// JavDB is an optional supplement and is skipped entirely when the account
	// is not logged in. Its id lookup is independent of the cursor and only a
	// confirmed non-empty id is cached.
	resolvedJavdbID, javdbResolved, javdbErr := service.resolveJavdbSource(ctx, record, record.JavdbID)
	if javdbErr != nil {
		slog.WarnContext(ctx, "resolve JavDB actor id failed; checking without JavDB", "actor", record.Title, "error", javdbErr)
	}
	// Source resolution is independent of the cursor. A missing FANZA id is
	// retried on later checks; a resolved JavDB id is reused.
	fanzaID, javdbID, err := service.resolveActorSources(ctx, record, resolvedJavdbID)
	if err != nil {
		// Keep the one-time JavDB lookup result even when another source fails,
		// so an hourly retry does not repeat the authenticated search.
		if resolvedJavdbID != record.JavdbID || javdbResolved != record.JavdbResolved {
			if updateErr := record.Update().SetJavdbID(resolvedJavdbID).SetJavdbResolved(javdbResolved).Exec(ctx); updateErr != nil && !ent.IsNotFound(updateErr) {
				slog.WarnContext(ctx, "persist JavDB actor id after source resolution failure", "subscription", record.ID, "error", updateErr)
			}
		}
		return service.deferCheck(ctx, record, now, err)
	}
	if fanzaID != record.FanzaID || javdbID != record.JavdbID || javdbResolved != record.JavdbResolved {
		update := record.Update().SetFanzaID(fanzaID).SetJavdbID(javdbID).SetJavdbResolved(javdbResolved)
		if record.FanzaID == "" && fanzaID != "" {
			// backfill_page belonged to the old JavDB-only worker. When FANZA
			// becomes available its catalogue starts at page zero, whether or
			// not the old JavDB backfill had finished.
			update = update.SetBackfillDone(false).SetBackfillPage(0)
		}
		if err := update.Exec(ctx); err != nil && !ent.IsNotFound(err) {
			// The resolved ids are still usable for this check; the next check
			// retries persisting the cache flag.
			slog.WarnContext(ctx, "update actor subscription sources failed", "subscription", record.ID, "error", err)
		}
	}
	// The first check may reuse a filmography the actor page synced within the
	// regular TTL. Later checks require a refresh synced after now so works
	// announced since the previous check are observed.
	var since time.Time
	if cursor.Initialized {
		since = time.Now()
	}
	movies, err := service.actorWorks(ctx, record, fanzaID, javdbID, since)
	if err != nil {
		return service.deferCheck(ctx, record, now, domain.E(domain.KindUpstream, "查询演员新作失败："+domain.PublicMessage(err), err))
	}
	today := now.Format(dateLayout)
	var spawnErrors []error
	var spawnList []domain.Movie
	if !cursor.Initialized {
		// First check: take the page as the baseline and track works released
		// since the follow right away, without replaying the back catalogue.
		// The follow date matters when this first check is delayed.
		since := record.CreatedAt.Format(dateLayout)
		cursor = snapshotCursor(movies, today)
		for _, movie := range movies {
			if movie.ReleaseDate == "" || movie.ReleaseDate >= since {
				spawnList = append(spawnList, movie)
			}
		}
	} else {
		spawnList = cursor.newWorks(movies)
		cursor = cursor.advance(movies, today)
	}
	// Read the settings right before spawning so a mode change during a long
	// check applies to works found later in the same run.
	cfg, err := settings.LoadSubscription(ctx, service.database)
	if err != nil {
		return fmt.Errorf("load subscription settings: %w", err)
	}
	autoDownload := cfg.AutoDownload.Mode == settings.AutoDownloadNew || cfg.AutoDownload.Mode == settings.AutoDownloadAll
	spawned := make(map[string]bool, len(spawnList))
	if len(spawnList) > 0 {
		// Remove may have committed during the remote lookup. Hold the same
		// write transaction across the ownership check and catalogue writes.
		err := ent.WithTx(ctx, service.database, func(tx *ent.Tx) error {
			active, err := tx.Subscription.Query().Where(subscription.IDEQ(record.ID), subscription.StatusEQ(subscription.StatusActive)).Exist(ctx)
			if err != nil || !active {
				return err
			}
			writer := Service{database: tx.Client()}
			for _, movie := range spawnList {
				spawned[cursorMovieKey(movie)] = true
				if err := writer.spawnMovie(ctx, record, movie, movieSource(movie), autoDownload); err != nil {
					spawnErrors = append(spawnErrors, err)
				}
			}
			return nil
		})
		if err != nil || len(spawned) == 0 {
			return err
		}
	}
	// Works already seen under a JavDB listing still need FANZA's fields when
	// FANZA now lists them; promotion only updates an existing row.
	if err := service.promoteSeenFanza(ctx, movies, spawned); err != nil {
		spawnErrors = append(spawnErrors, err)
	}
	if len(spawnErrors) > 0 {
		// Persist the cursor only when every new work was recorded: a failed
		// spawn must stay new, otherwise the work would never be retried.
		// Retry within the hour instead of consuming the daily slot, and keep
		// Checks unchanged so a first check that recorded no baseline cannot
		// unlock backfill.
		cause := fmt.Errorf("record new works: %w", errors.Join(spawnErrors...))
		return service.deferCheck(ctx, record, now, cause)
	}
	if err := record.Update().SetLastCheckedAt(now).SetNextCheckAt(nextDaily(now, cfg.CheckTime)).
		AddChecks(1).ClearError().SetCursor(cursor.encode()).Exec(ctx); err != nil && !ent.IsNotFound(err) {
		return fmt.Errorf("update actor subscription %d: %w", record.ID, err)
	}
	service.tasks.NotifyMonitorChanged()
	return nil
}

func (service *Service) promoteSeenFanza(ctx context.Context, movies []domain.Movie, spawned map[string]bool) error {
	var keys, targets []string
	var candidates []domain.Movie
	for _, movie := range movies {
		key := codeid.Normalize(movie.Code)
		if key == "" || movieSource(movie) != "fanza" || spawned[key] {
			continue
		}
		keys = append(keys, key)
		targets = append(targets, movie.ID)
		candidates = append(candidates, movie)
	}
	if len(keys) == 0 {
		return nil
	}
	byKey, byTarget, err := loadMovieRows(ctx, service.database.Subscription, keys, targets)
	if err != nil {
		return fmt.Errorf("load seen FANZA works: %w", err)
	}
	for index, movie := range candidates {
		target := byTarget[movie.ID]
		existing := byKey[keys[index]]
		if existing == nil {
			existing = target
		}
		if existing == nil || existing.Source == "fanza" {
			continue
		}
		summary := domain.MovieSummary{ID: movie.ID, Code: movie.Code, Title: movie.Title, Cover: movie.Cover, ReleaseDate: movie.ReleaseDate}
		update := updateFanzaFields(existing, summary, target != nil && target.ID != existing.ID)
		if err := update.Where(subscription.SourceNEQ("fanza")).Exec(ctx); err != nil && !ent.IsNotFound(err) {
			return fmt.Errorf("promote FANZA work %s: %w", keys[index], err)
		}
	}
	return nil
}

// resolveJavdbSource resolves an actor's JavDB id, only while the optional
// account is logged in. Only a non-empty id is cached; an unmatched lookup is
// retried on a later check so a delayed JavDB index does not disable the
// supplement permanently.
func (service *Service) resolveJavdbSource(ctx context.Context, record *ent.Subscription, javdbID string) (string, bool, error) {
	if javdbID != "" {
		return javdbID, true, nil
	}
	if service.actorIDResolver == nil || !service.actorIDResolver.JavdbAvailable(ctx) {
		return "", false, nil
	}
	identity, err := service.actors(ctx, record.TargetID)
	if err != nil {
		return "", false, err
	}
	if identity.JavdbID != "" {
		return identity.JavdbID, true, nil
	}
	resolved, available, err := service.actorIDResolver.ResolveActorID(ctx, identity.Names)
	if err != nil {
		return "", false, err
	}
	if !available {
		return "", false, nil
	}
	return resolved, true, nil
}

// resolveActorSources resolves the ids an actor's works are listed by. The
// library actor supplies the source ids known locally; a missing FANZA id is
// retried by name on later checks, and a resolved JavDB id is reused. Work-key
// deduplication makes it safe to add the second source later.
func (service *Service) resolveActorSources(ctx context.Context, record *ent.Subscription, currentJavdbID string) (fanzaID, javdbID string, err error) {
	fanzaID, javdbID = record.FanzaID, currentJavdbID
	if fanzaID != "" {
		return fanzaID, javdbID, nil
	}
	identity, lookupErr := service.actors(ctx, record.TargetID)
	if lookupErr != nil {
		if javdbID == "" {
			return "", "", lookupErr
		}
		// The stored JavDB id still works when the library actor is gone.
		slog.WarnContext(ctx, "library actor lookup failed; checking on JavDB", "subscription", record.ID, "error", lookupErr)
		return "", javdbID, nil
	}
	if javdbID == "" {
		javdbID = identity.JavdbID
	}
	if identity.FanzaID != "" {
		return identity.FanzaID, javdbID, nil
	}
	resolved, resolveErr := service.fanza.ResolveActress(ctx, identity.Names)
	if resolveErr != nil {
		if javdbID == "" {
			return "", "", domain.E(domain.KindUpstream, "查询演员新作失败："+domain.PublicMessage(resolveErr), resolveErr)
		}
		slog.WarnContext(ctx, "FANZA lookup failed; checking on JavDB", "actor", identity.Name, "error", resolveErr)
		return "", javdbID, nil
	}
	if resolved == "" && javdbID == "" {
		return "", "", domain.E(domain.KindInvalid, "FANZA 和 JavDB 都找不到这位演员（JavDB 可能需要登录），无法追踪新作", nil)
	}
	return resolved, javdbID, nil
}

// deferCheck records a transient failure and retries within the hour rather
// than consuming the daily slot. The row stores the public message only; the
// returned error keeps the cause for logs.
func (service *Service) deferCheck(ctx context.Context, record *ent.Subscription, now time.Time, cause error) error {
	if err := record.Update().SetLastCheckedAt(now).SetNextCheckAt(now.Add(retryInterval)).
		SetError(domain.PublicMessage(cause)).Exec(ctx); err != nil && !ent.IsNotFound(err) {
		return fmt.Errorf("defer subscription %d: %w", record.ID, err)
	}
	service.tasks.NotifyMonitorChanged()
	return fmt.Errorf("subscription %s: %w", subscriptionLabel(record), cause)
}

// subscriptionLabel identifies a subscription in logs and error messages.
// Actor subscriptions have no catalogue code, so prefer the title.
func subscriptionLabel(record *ent.Subscription) string {
	if record.Title != "" {
		return record.Title
	}
	if record.Code != "" {
		return record.Code
	}
	return record.TargetID
}
