package scan

import (
	"context"
	"errors"
	"fmt"
	"path"
	"regexp"
	"slices"
	"sort"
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
	// Directory skipping keeps the original all-row set, so a folder whose only
	// child is a movie placeholder is still considered indexed.
	var indexedParents map[string]bool
	if r.payload.Incremental {
		var err error
		indexedParents, err = r.indexedParentSet(ctx)
		if err != nil {
			return fmt.Errorf("load indexed directories: %w", err)
		}
	}
	indexed, err := r.loadCatalogIndex(ctx)
	if err != nil {
		return fmt.Errorf("load catalog file index: %w", err)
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
		if err := r.catalogDirectory(ctx, directory, indexedParents, indexed); err != nil {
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

// catalogIndex snapshots the non-folder files already indexed for a source.
// Catalog scans consult it per movie folder, replacing one prefix LIKE EXISTS
// query per folder with a scoped snapshot per scan.
type catalogIndex struct {
	fileParents map[string]bool
	paths       []string
}

func (r *scanRun) loadCatalogIndex(ctx context.Context) (*catalogIndex, error) {
	// Include rows written by the current scan: a resumed scan must recognise
	// files it already retained, and catalogFolder never filters by scan ID.
	scope := database.LibraryFiles(r.payload.Source)
	query := r.scanner.db.File.Query().Where(scope, file.IsFolderEQ(false))
	var parentIDs []string
	if err := query.GroupBy(file.FieldParentID).Scan(ctx, &parentIDs); err != nil {
		return nil, err
	}
	index := &catalogIndex{fileParents: make(map[string]bool, len(parentIDs))}
	for _, id := range parentIDs {
		if id != "" {
			index.fileParents[id] = true
		}
	}
	// The paths are sorted for binary-search prefix checks. Files without a
	// path are still covered by their parent ID.
	if err := r.scanner.db.File.Query().
		Where(scope, file.IsFolderEQ(false), file.PathNEQ("")).
		Select(file.FieldPath).Scan(ctx, &index.paths); err != nil {
		return nil, err
	}
	slices.Sort(index.paths)
	return index, nil
}

// hasFilesUnder reports whether an indexed file sits directly in the folder or
// anywhere below it. Paths cover nested files whose parent belongs to a
// descendant directory that the catalog never listed.
func (index *catalogIndex) hasFilesUnder(folderID, folderPath string) bool {
	if index.fileParents[folderID] {
		return true
	}
	prefix := strings.TrimSuffix(folderPath, "/") + "/"
	next := sort.SearchStrings(index.paths, prefix)
	return next < len(index.paths) && strings.HasPrefix(index.paths[next], prefix)
}

const catalogFolderBatchSize = 100

type catalogFolderEntry struct {
	entry      pan.File
	code       string
	folderPath string
}

func (r *scanRun) catalogDirectory(ctx context.Context, directory Directory, indexedParents map[string]bool, indexed *catalogIndex) error {
	var directoryVideos []Video
	var sidecars []pan.File
	var pendingFolders []catalogFolderEntry
	flushFolders := func() error {
		if len(pendingFolders) == 0 {
			return nil
		}
		err := r.saveCatalogFolders(ctx, directory.ID, pendingFolders)
		pendingFolders = pendingFolders[:0]
		return err
	}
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
					folderPath := path.Join(directory.Path, entry.Name)
					r.payload.Scan.DirectoriesSkipped++
					if indexed.hasFilesUnder(entry.ID, folderPath) {
						r.skippedDirectories = append(r.skippedDirectories, Directory{ID: entry.ID, Path: folderPath})
						continue
					}
					pendingFolders = append(pendingFolders, catalogFolderEntry{
						entry:      entry,
						code:       code,
						folderPath: folderPath,
					})
					if len(pendingFolders) >= catalogFolderBatchSize {
						if err := flushFolders(); err != nil {
							return false, err
						}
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
	if err := flushFolders(); err != nil {
		return err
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

func (r *scanRun) saveCatalogFolders(ctx context.Context, parentID string, batch []catalogFolderEntry) error {
	if len(batch) == 0 {
		return nil
	}
	seenCodes := make(map[string]struct{}, len(batch))
	codes := make([]string, 0, len(batch))
	for _, item := range batch {
		if _, ok := seenCodes[item.code]; ok {
			continue
		}
		seenCodes[item.code] = struct{}{}
		codes = append(codes, item.code)
	}
	return r.withCommit(ctx, func(tx *ent.Tx) error {
		existingCodes, err := tx.Movie.Query().Where(movie.CodeIn(codes...)).Select(movie.FieldCode).Strings(ctx)
		if err != nil {
			return err
		}
		existed := make(map[string]struct{}, len(existingCodes))
		for _, code := range existingCodes {
			existed[code] = struct{}{}
		}
		ids, err := indexMovies(ctx, tx, codes)
		if err != nil {
			return err
		}
		placeholders := make([]drive.FolderPlaceholder, len(batch))
		for i, item := range batch {
			placeholders[i] = drive.FolderPlaceholder{
				MovieID:    ids[item.code],
				ParentID:   parentID,
				FolderID:   item.entry.ID,
				Name:       item.entry.Name,
				FolderPath: item.folderPath,
				UploadTime: item.entry.UploadTime,
			}
		}
		if err := drive.CreateFolderPlaceholders(ctx, tx, r.payload.Source, r.payload.ScanID, placeholders); err != nil {
			return err
		}
		for _, code := range codes {
			if _, ok := existed[code]; !ok {
				r.payload.Scan.Movies++
			}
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
