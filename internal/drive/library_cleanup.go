package drive

import (
	"context"

	subtitlemeta "github.com/ppxb/miyabi/internal/domain/subtitle"
	"github.com/ppxb/miyabi/internal/ent"
	"github.com/ppxb/miyabi/internal/ent/file"
	"github.com/ppxb/miyabi/internal/ent/movie"
	"github.com/ppxb/miyabi/internal/ent/subtitle"
	"github.com/ppxb/miyabi/internal/nfo"
)

// removedAccountMovie names a deleted movie and its verified exported subtitles.
type removedAccountMovie struct {
	code      string
	subtitles []string
}

// removeAccountLibraryData removes the files indexed for one storage account
// and deletes the movies that no longer have any files. Movie-associated rows
// (actors, tags, subtitles and watch history) cascade from the movie delete.
// It returns the removed movies and their exported subtitle names so their
// exports can be cleaned.
func removeAccountLibraryData(ctx context.Context, tx *ent.Tx, accountID string) ([]removedAccountMovie, error) {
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
	codesByID := make(map[int]string, len(movies))
	removed := make([]removedAccountMovie, 0, len(movies))
	indexByCode := make(map[string]int, len(movies))
	for _, item := range movies {
		ids = append(ids, item.ID)
		codesByID[item.ID] = item.Code
		indexByCode[item.Code] = len(removed)
		removed = append(removed, removedAccountMovie{code: item.Code})
	}
	tracks, err := tx.Subtitle.Query().
		Where(subtitle.MovieIDIn(ids...), subtitle.SourceURLNEQ("")).
		Select(subtitle.FieldMovieID, subtitle.FieldLanguage, subtitle.FieldVersionTag, subtitle.FieldFormat).All(ctx)
	if err != nil {
		return nil, err
	}
	for _, track := range tracks {
		code, ok := codesByID[track.MovieID]
		if !ok {
			continue
		}
		target := subtitlemeta.Target{Stem: nfo.FileStem(code)}
		name := target.ExportFileName(subtitlemeta.Kind{
			Language: subtitlemeta.Language(track.Language),
			Version:  subtitlemeta.VersionTag(track.VersionTag),
			Format:   track.Format,
		})
		index := indexByCode[code]
		removed[index].subtitles = append(removed[index].subtitles, name)
	}
	if _, err := tx.Movie.Delete().Where(movie.IDIn(ids...)).Exec(ctx); err != nil {
		return nil, err
	}
	return removed, nil
}
