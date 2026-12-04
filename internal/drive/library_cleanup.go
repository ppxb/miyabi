package drive

import (
	"context"

	"github.com/ppxb/miyabi/internal/ent"
	"github.com/ppxb/miyabi/internal/ent/file"
	"github.com/ppxb/miyabi/internal/ent/movie"
)

// removeAccountLibraryData removes the files indexed for one storage account
// and deletes the movies that no longer have any files. Movie-associated rows
// (actors, tags, subtitles and watch history) cascade from the movie delete.
func removeAccountLibraryData(ctx context.Context, tx *ent.Tx, accountID string) error {
	if accountID == "" {
		return nil
	}
	files, err := tx.File.Query().
		Where(file.AccountIDEQ(accountID), file.MovieIDNotNil()).
		Select(file.FieldMovieID).
		All(ctx)
	if err != nil {
		return err
	}
	movieIDs := make([]int, 0, len(files))
	seen := make(map[int]bool, len(files))
	for _, item := range files {
		if item.MovieID == nil || seen[*item.MovieID] {
			continue
		}
		seen[*item.MovieID] = true
		movieIDs = append(movieIDs, *item.MovieID)
	}
	if _, err := tx.File.Delete().Where(file.AccountIDEQ(accountID)).Exec(ctx); err != nil {
		return err
	}
	if len(movieIDs) == 0 {
		return nil
	}
	_, err = tx.Movie.Delete().Where(movie.IDIn(movieIDs...), movie.Not(movie.HasFiles())).Exec(ctx)
	return err
}
