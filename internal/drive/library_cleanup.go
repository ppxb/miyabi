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
// It returns the codes of the removed movies so their exports can be cleaned.
func removeAccountLibraryData(ctx context.Context, tx *ent.Tx, accountID string) ([]string, error) {
	if accountID == "" {
		return nil, nil
	}
	files, err := tx.File.Query().
		Where(file.AccountIDEQ(accountID), file.MovieIDNotNil()).
		Select(file.FieldMovieID).
		All(ctx)
	if err != nil {
		return nil, err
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
		return nil, err
	}
	if len(movieIDs) == 0 {
		return nil, nil
	}
	movies, err := tx.Movie.Query().
		Where(movie.IDIn(movieIDs...), movie.Not(movie.HasFiles())).
		Select(movie.FieldID, movie.FieldCode).
		All(ctx)
	if err != nil {
		return nil, err
	}
	if len(movies) == 0 {
		return nil, nil
	}
	ids := make([]int, 0, len(movies))
	codes := make([]string, 0, len(movies))
	for _, item := range movies {
		ids = append(ids, item.ID)
		codes = append(codes, item.Code)
	}
	if _, err := tx.Movie.Delete().Where(movie.IDIn(ids...)).Exec(ctx); err != nil {
		return nil, err
	}
	return codes, nil
}
