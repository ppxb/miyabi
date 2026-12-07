package database

import (
	"context"
	"database/sql"
)

// Ent only creates the (movie_id, actor_id) primary key for the join table.
// The actor catalog counts movies from the actor side, so it needs the reverse
// (actor_id, movie_id) index; the trailing movie_id keeps the count covering.
func createMovieActorIndex(ctx context.Context, db *sql.DB) error {
	_, err := db.ExecContext(ctx, `CREATE INDEX IF NOT EXISTS movie_actors_actor_id
		ON movie_actors (actor_id, movie_id)`)
	return err
}
