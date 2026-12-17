package scrape

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	subtitlemeta "github.com/ppxb/miyabi/internal/domain/subtitle"
	"github.com/ppxb/miyabi/internal/ent"
	"github.com/ppxb/miyabi/internal/ent/movie"
	"github.com/ppxb/miyabi/internal/ent/subtitle"
	"github.com/ppxb/miyabi/internal/export"
	"github.com/ppxb/miyabi/internal/nfo"
)

// Remove files matching the previous movie's generated names after publishing
// the corrected identity. Unrelated files and unowned subtitles in the old
// directory remain untouched.
func (service *Service) removePreviousExport(ctx context.Context, root string, record *ent.Movie, code string) (string, error) {
	if root == "" || record.MetadataSnapshot == nil || record.MetadataSnapshot.Code == "" {
		return "", nil
	}
	oldCode := record.MetadataSnapshot.Code
	oldDir := export.EmbyMovieDir(root, oldCode)
	if strings.EqualFold(oldDir, export.EmbyMovieDir(root, code)) {
		return "", nil
	}
	claimed, err := service.db.Movie.Query().Where(movie.CodeEQ(oldCode), movie.IDNEQ(record.ID)).Exist(ctx)
	if err != nil || claimed {
		return "", err
	}
	entries, err := os.ReadDir(oldDir)
	if os.IsNotExist(err) {
		return oldDir, nil
	}
	if err != nil {
		return "", err
	}
	stem := nfo.FileStem(oldCode)
	target := subtitlemeta.Target{Stem: stem}
	tracks, err := service.db.Subtitle.Query().
		Where(subtitle.MovieIDEQ(record.ID), subtitle.SourceURLNEQ("")).
		Select(subtitle.FieldLanguage, subtitle.FieldVersionTag, subtitle.FieldFormat).All(ctx)
	if err != nil {
		return "", fmt.Errorf("find exported subtitles: %w", err)
	}
	ownedSubtitles := make(map[string]bool, len(tracks))
	for _, track := range tracks {
		ownedSubtitles[strings.ToLower(target.ExportFileName(subtitlemeta.Kind{
			Language: subtitlemeta.Language(track.Language),
			Version:  subtitlemeta.VersionTag(track.VersionTag),
			Format:   track.Format,
		}))] = true
	}
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !export.GeneratedExportName(name, stem) {
			continue
		}
		if target.MatchesName(name) && !ownedSubtitles[strings.ToLower(name)] {
			continue
		}
		if err := os.Remove(filepath.Join(oldDir, name)); err != nil && !os.IsNotExist(err) {
			return "", fmt.Errorf("remove previous export: %w", err)
		}
	}
	// Remove the old movie directory only if it is now empty, then prune the
	// empty prefix bucket. A directory with user files stays untouched.
	if err := os.Remove(oldDir); err == nil {
		_ = os.Remove(filepath.Dir(oldDir))
	}
	return oldDir, nil
}
