package monitor

import (
	"context"
	"fmt"

	"github.com/ppxb/miyabi/internal/ent/actorwork"
)

// recordActorWork adds one work to a followed actor's catalogue. The work key
// is the normalized catalogue number, so both sources share one entry. The
// pair is unique, so checks and the backfill can record the same work
// repeatedly.
func (service *Service) recordActorWork(ctx context.Context, actorID int, workKey string) error {
	if workKey == "" {
		return nil
	}
	err := service.database.ActorWork.Create().
		SetActorSubscriptionID(actorID).SetMovieTargetID(workKey).
		OnConflictColumns(actorwork.FieldActorSubscriptionID, actorwork.FieldMovieTargetID).
		UpdateNewValues().
		Exec(ctx)
	if err != nil {
		return fmt.Errorf("record actor work %s: %w", workKey, err)
	}
	return nil
}
