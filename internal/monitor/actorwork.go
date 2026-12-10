package monitor

import (
	"context"
	"fmt"

	"github.com/ppxb/miyabi/internal/ent/actorwork"
)

// recordActorWork adds one work to a followed actor's catalogue. The pair is
// unique, so checks and the backfill can record the same work repeatedly.
func (service *Service) recordActorWork(ctx context.Context, actorID int, movieTargetID string) error {
	if movieTargetID == "" {
		return nil
	}
	err := service.database.ActorWork.Create().
		SetActorSubscriptionID(actorID).SetMovieTargetID(movieTargetID).
		OnConflictColumns(actorwork.FieldActorSubscriptionID, actorwork.FieldMovieTargetID).
		UpdateNewValues().
		Exec(ctx)
	if err != nil {
		return fmt.Errorf("record actor work %s: %w", movieTargetID, err)
	}
	return nil
}
