package scan

import (
	"context"
	"path"
	"regexp"
	"slices"
	"sort"
	"strings"

	"github.com/ppxb/miyabi/internal/codeid"
	"github.com/ppxb/miyabi/internal/database"
	"github.com/ppxb/miyabi/internal/drive"
	"github.com/ppxb/miyabi/internal/ent"
	"github.com/ppxb/miyabi/internal/ent/file"
	"github.com/ppxb/miyabi/internal/pan"
	"github.com/ppxb/miyabi/internal/tasks"
)

// catalogIndex snapshots the non-folder files already indexed for a source.
// Catalog scans consult it per movie folder, replacing one prefix LIKE EXISTS
// query per folder with a scoped snapshot per scan.
type catalogIndex struct {
	fileParents map[string]bool
	paths       []string
}

func (r *scanRun) loadCatalogIndex(ctx context.Context) (*catalogIndex, error) {
	// Include rows written by the current scan: a resumed scan must recognise
	// files it already retained.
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

// A numbered folder is either already expanded or indexed as a placeholder.
// Unnumbered children stay in the ordinary traversal queue.
func (r *scanRun) discoverDirectory(ctx context.Context, parent Directory, entry pan.File, pending *[]catalogFolderEntry) error {
	if r.seenDirectories[entry.ID] {
		return nil
	}
	r.seenDirectories[entry.ID] = true
	child := Directory{ID: entry.ID, Path: path.Join(parent.Path, entry.Name)}
	r.payload.Scan.DirectoriesDiscovered++
	var code string
	if r.catalog != nil {
		code = catalogCode(entry.Name)
	}
	if code == "" {
		r.directories = append(r.directories, child)
		return nil
	}
	r.payload.Scan.DirectoriesSkipped++
	if r.catalog.hasFilesUnder(child.ID, child.Path) {
		r.skippedDirectories = append(r.skippedDirectories, child)
		return nil
	}
	*pending = append(*pending, catalogFolderEntry{entry: entry, code: code, folderPath: child.Path})
	if len(*pending) == catalogFolderBatchSize {
		if err := r.saveCatalogFolders(ctx, parent.ID, *pending); err != nil {
			return err
		}
		*pending = (*pending)[:0]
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
		r.trackMovies(tx, ids)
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
