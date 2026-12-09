package scan

import (
	"context"
	"errors"
	"fmt"
	"path"
	"regexp"
	"slices"
	"strings"

	"github.com/ppxb/miyabi/internal/codeid"
	"github.com/ppxb/miyabi/internal/database"
	"github.com/ppxb/miyabi/internal/domain"
	"github.com/ppxb/miyabi/internal/drive"
	"github.com/ppxb/miyabi/internal/ent"
	"github.com/ppxb/miyabi/internal/ent/file"
	"github.com/ppxb/miyabi/internal/ent/movie"
	"github.com/ppxb/miyabi/internal/pan"
	"github.com/ppxb/miyabi/internal/tasks"
)

// catalog discovers movie folders from the root listing. A folder whose name
// carries a catalogue number becomes a deferred folder index; only folders
// whose names are not catalogue numbers are listed in full.
func (r *scanRun) catalog(ctx context.Context) error {
	r.seen = map[string]bool{r.payload.Source.Directory.ID: true}
	r.codes = make(map[string]bool)
	directories, err := LoadScanCheckpoint(ctx, r.scanner.db, r.taskID)
	if err != nil {
		return err
	}
	r.directories = directories
	if len(r.directories) == 0 {
		r.directories = []Directory{{ID: r.payload.Source.Directory.ID, Path: r.payload.Source.Directory.Path}}
	}
	for _, directory := range r.directories {
		r.seen[directory.ID] = true
	}
	var indexedParents map[string]bool
	if r.payload.Incremental {
		var err error
		indexedParents, err = r.indexedParentSet(ctx)
		if err != nil {
			return fmt.Errorf("load indexed directories: %w", err)
		}
	}
	for next := 0; next < len(r.directories); next++ {
		directory := r.directories[next]
		r.payload.Scan.CurrentPath = directory.Path
		if err := r.checkpoint(ctx); err != nil {
			if retainErr := r.retainSkippedDirectories(ctx); retainErr != nil {
				return errors.Join(err, retainErr)
			}
			if saveErr := r.saveCheckpoint(ctx, next); saveErr != nil {
				return errors.Join(err, saveErr)
			}
			return err
		}
		if next%checkpointEvery == 0 {
			if err := r.retainSkippedDirectories(ctx); err != nil {
				return err
			}
			if err := r.saveCheckpoint(ctx, next); err != nil {
				return err
			}
		}
		if err := r.catalogDirectory(ctx, directory, indexedParents); err != nil {
			return err
		}
	}
	if err := r.retainSkippedDirectories(ctx); err != nil {
		return err
	}

	r.payload.Scan.Stage = "reconciling"
	r.payload.Scan.CurrentPath = r.payload.Source.Directory.Path
	if err := FinishScanTraversal(ctx, r.scanner.db, r.taskID, *r.payload, r.scanner.tasksSvc); err != nil {
		return err
	}
	if err := tasks.Checkpoint(ctx, r.scanner.db); err != nil {
		return err
	}
	return r.reconcile(ctx)
}

func (r *scanRun) catalogDirectory(ctx context.Context, directory Directory, indexedParents map[string]bool) error {
	var directoryVideos []Video
	var sidecars []pan.File
	err := drive.WalkFilePages(ctx, func(offset int) (pan.FilePage, error) {
		if r.scanner.pace != nil {
			if err := r.scanner.pace(ctx); err != nil {
				return pan.FilePage{}, err
			}
		}
		page, err := r.session.List(ctx, directory.ID, offset)
		if err != nil {
			return pan.FilePage{}, err
		}
		if r.payload.Source.Directory.ID != "0" &&
			!slices.ContainsFunc(page.Path, func(d pan.Directory) bool { return d.ID == r.payload.Source.Directory.ID }) {
			return pan.FilePage{}, domain.E(domain.KindConflict, "该文件夹已移出媒体目录，请重新扫描", nil)
		}
		return page, nil
	}, func(page pan.FilePage) (bool, error) {
		for _, entry := range page.Files {
			if r.seen[entry.ID] {
				continue
			}
			r.seen[entry.ID] = true
			if entry.IsDirectory {
				r.payload.Scan.DirectoriesDiscovered++
				if code := catalogCode(entry.Name); code != "" {
					if err := r.catalogFolder(ctx, directory, entry, code); err != nil {
						return false, err
					}
					continue
				}
				childPath := path.Join(directory.Path, entry.Name)
				if r.payload.Incremental && indexedParents[entry.ID] {
					r.skippedDirectories = append(r.skippedDirectories, Directory{ID: entry.ID, Path: childPath})
					r.payload.Scan.DirectoriesSkipped++
					continue
				}
				r.directories = append(r.directories, Directory{ID: entry.ID, Path: childPath})
				continue
			}
			r.payload.Scan.FilesScanned++
			if strings.EqualFold(path.Ext(entry.Name), ".nfo") {
				sidecars = append(sidecars, entry)
			}
			if domain.IsVideo(entry.Name) {
				directoryVideos = append(directoryVideos, IdentifyVideo(entry))
			}
		}
		if !page.HasMore {
			r.payload.Scan.DirectoriesScanned++
		}
		return true, nil
	})
	if err != nil {
		return fmt.Errorf("scan %s: %w", directory.Path, err)
	}
	if len(directoryVideos) == 0 {
		return nil
	}
	if err := resolveDirectoryParts(ctx, r.scanner.db, r.payload.Source.AccountID, directory.Path, directoryVideos, sidecars); err != nil {
		return err
	}
	if len(sidecars) > 0 {
		if err := applyKnownCodes(ctx, r.scanner.db, r.payload.Source.AccountID, directoryVideos, r.payload.OfflineTaskID == 0); err != nil {
			return err
		}
	}
	for start := 0; start < len(directoryVideos); start += 100 {
		chunk := directoryVideos[start:min(start+100, len(directoryVideos))]
		if err := r.savePage(ctx, directory.Path, chunk, func(identified []Video) []Video {
			for _, video := range identified {
				if video.Code != "" {
					r.payload.Scan.MatchedFiles++
					r.codes[video.Code] = true
				} else {
					r.payload.Scan.UnmatchedFiles++
				}
			}
			r.payload.Scan.Movies = len(r.codes)
			return identified
		}); err != nil {
			return err
		}
	}
	return nil
}

func (r *scanRun) catalogFolder(ctx context.Context, parent Directory, entry pan.File, code string) error {
	folderPath := path.Join(parent.Path, entry.Name)
	prefix := strings.TrimSuffix(folderPath, "/") + "/"
	hasFiles, err := r.scanner.db.File.Query().
		Where(database.LibraryFiles(r.payload.Source),
			file.Or(file.ParentIDEQ(entry.ID), file.PathHasPrefix(prefix)),
			file.IsFolderEQ(false)).
		Exist(ctx)
	if err != nil {
		return fmt.Errorf("check indexed movie folder %s: %w", entry.Name, err)
	}
	if hasFiles {
		r.skippedDirectories = append(r.skippedDirectories, Directory{ID: entry.ID, Path: folderPath})
		r.payload.Scan.DirectoriesSkipped++
		return nil
	}
	r.payload.Scan.DirectoriesSkipped++
	return r.withCommit(ctx, func(tx *ent.Tx) error {
		existed, err := tx.Movie.Query().Where(movie.CodeEQ(code)).Exist(ctx)
		if err != nil {
			return err
		}
		ids, err := indexMovies(ctx, tx, []string{code})
		if err != nil {
			return err
		}
		if !existed {
			r.payload.Scan.Movies++
		}
		if err := drive.CreateFolderPlaceholder(ctx, tx, r.payload.Source, ids[code], parent.ID, entry.ID,
			entry.Name, folderPath, r.payload.ScanID, entry.UploadTime); err != nil {
			return err
		}
		r.notifyAfterCommit(tx, tasks.ChangeLibrary, false)
		return nil
	})
}

var (
	folderCategory      = regexp.MustCompile(`(?i)(^|[-_. ])(S[0-9]+|SEASON|SERIES|VOL(?:UME)?|PART|DISC|CD|HD|FHD|UHD|4K|8K|CHS|CHT|SUB|BOX|SET|COLLECTION)([-_. ]?[0-9]*)?($|[-_. ])`)
	folderReleaseSuffix = regexp.MustCompile(`(?i)(?:[-_. ](?:4K|8K|UHD|FHD|HD|UC|CHS|CHT|SUB|CD[0-9]+|PART[0-9]+|DISC[0-9]+))+$`)
)

func catalogCode(name string) string {
	base := folderReleaseSuffix.ReplaceAllString(strings.TrimSpace(name), "")
	if folderCategory.MatchString(base) {
		return ""
	}
	code, ok := codeid.Parse(base)
	if !ok || !codeid.Valid(code) {
		return ""
	}
	return codeid.Normalize(code)
}
