package drive

import (
	"context"
	"fmt"
	"path"
	"strings"
	"time"

	"github.com/ppxb/miyabi/internal/domain"
	"github.com/ppxb/miyabi/internal/ent"
	"github.com/ppxb/miyabi/internal/ent/file"
	"github.com/ppxb/miyabi/internal/pan"
)

// FolderPlaceholder describes a movie folder registered as a deferred file index.
type FolderPlaceholder struct {
	MovieID    int
	ParentID   string
	FolderID   string
	Name       string
	FolderPath string
	UploadTime int64
}

// CreateFolderPlaceholder registers a movie folder as a deferred file index.
// The folder row keeps the movie visible in the library until playback or
// export resolves its contents.
func CreateFolderPlaceholder(ctx context.Context, tx *ent.Tx, source domain.LibrarySource, movieID int, parentID, folderID, name, folderPath, scanID string, uploadTime int64) error {
	return CreateFolderPlaceholders(ctx, tx, source, scanID, []FolderPlaceholder{{
		MovieID:    movieID,
		ParentID:   parentID,
		FolderID:   folderID,
		Name:       name,
		FolderPath: folderPath,
		UploadTime: uploadTime,
	}})
}

// CreateFolderPlaceholders registers a batch of movie folders as deferred file
// indexes in a single statement.
func CreateFolderPlaceholders(ctx context.Context, tx *ent.Tx, source domain.LibrarySource, scanID string, folders []FolderPlaceholder) error {
	if len(folders) == 0 {
		return nil
	}
	builders := make([]*ent.FileCreate, len(folders))
	for i, folder := range folders {
		builders[i] = tx.File.Create().
			SetFileID(folder.FolderID).
			SetParentID(folder.ParentID).
			SetName(folder.Name).
			SetSize(0).
			SetAccountID(source.AccountID).
			SetRootID(source.Directory.ID).
			SetPath(folder.FolderPath).
			SetUploadTime(folder.UploadTime).
			SetIsFolder(true).
			SetScanID(scanID).
			SetMovieID(folder.MovieID)
	}
	if err := tx.File.CreateBulk(builders...).
		OnConflictColumns(file.FieldAccountID, file.FieldFileID).
		UpdateNewValues().
		UpdateMovieID().
		UpdateIsFolder().
		Exec(ctx); err != nil {
		return fmt.Errorf("create movie folder placeholders: %w", err)
	}
	return nil
}

// ResolveFolder lists a movie folder and its descendants, replaces the folder
// placeholder with real video rows, and returns the resolved files.
func ResolveFolder(ctx context.Context, sess Session, source domain.LibrarySource, movieID int, folder *ent.File) ([]*ent.File, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	folderID, folderPath, scanID := folder.FileID, folder.Path, folder.ScanID
	account, ok := sess.(*accountSession)
	if !ok {
		return resolveFolder(ctx, sess, source, movieID, folderID, folderPath, scanID)
	}
	if err := account.checkSource(); err != nil {
		return nil, err
	}
	d := account.drive
	key := fmt.Sprintf("%q:%q:%d:%d:%q:%q:%q", source.AccountID, source.Directory.ID,
		sess.AuthorizationVersion(), movieID, folderID, folderPath, scanID)
	ready := d.folderRequests.DoChan(key, func() (any, error) {
		finish, ok := d.StartWork()
		if !ok {
			return nil, context.Canceled
		}
		defer finish()
		if _, empty := d.emptyFolders.Get(key); empty {
			return nil, errEmptyMovieFolder
		}
		shared, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Minute)
		defer cancel()
		files, err := resolveFolder(shared, sess, source, movieID, folderID, folderPath, scanID)
		if err == errEmptyMovieFolder {
			d.emptyFolders.Set(key, true)
		}
		return files, err
	})
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case result := <-ready:
		if result.Err != nil {
			return nil, result.Err
		}
		return result.Val.([]*ent.File), nil
	}
}

var errEmptyMovieFolder = domain.E(domain.KindNotFound, "影片文件夹中没有可播放的视频", nil)

func resolveFolder(ctx context.Context, sess Session, source domain.LibrarySource, movieID int, folderID, folderPath, scanID string) ([]*ent.File, error) {
	type directory struct {
		id   string
		path string
	}
	queue := []directory{{id: folderID, path: folderPath}}
	seen := make(map[string]bool)
	type resolvedVideo struct {
		file pan.File
		path string
	}
	var videos []resolvedVideo
	for len(queue) > 0 {
		current := queue[0]
		queue = queue[1:]
		if seen[current.id] {
			continue
		}
		seen[current.id] = true
		entries, err := DirectoryEntries(ctx, sess, current.id)
		if err != nil {
			return nil, fmt.Errorf("list movie folder %s: %w", current.path, err)
		}
		for _, entry := range entries {
			if entry.IsDirectory {
				queue = append(queue, directory{id: entry.ID, path: path.Join(current.path, entry.Name)})
				continue
			}
			if !playableFolderFile(entry) {
				continue
			}
			if entry.ParentID == "" {
				entry.ParentID = current.id
			}
			videos = append(videos, resolvedVideo{file: entry, path: path.Join(current.path, entry.Name)})
		}
	}
	if len(videos) == 0 {
		return nil, errEmptyMovieFolder
	}

	var resolved []*ent.File
	err := sess.Commit(ctx, func(tx *ent.Tx) error {
		prefix := strings.TrimSuffix(folderPath, "/") + "/"
		indexed := func() error {
			var err error
			resolved, err = tx.File.Query().
				Where(file.MovieIDEQ(movieID), file.IsFolderEQ(false),
					file.AccountIDEQ(source.AccountID), file.RootIDEQ(source.Directory.ID),
					file.Or(file.ParentIDEQ(folderID), file.PathHasPrefix(prefix))).
				Order(ent.Desc(file.FieldSize), ent.Asc(file.FieldPath), ent.Asc(file.FieldID)).All(ctx)
			return err
		}
		placeholder, err := tx.File.Query().Where(file.AccountIDEQ(source.AccountID),
			file.FileIDEQ(folderID), file.IsFolderEQ(true)).Only(ctx)
		if ent.IsNotFound(err) {
			// A concurrent resolution already committed. Reuse its indexed files.
			return indexed()
		}
		if err != nil {
			return fmt.Errorf("read movie folder placeholder: %w", err)
		}
		if placeholder.ScanID != scanID || placeholder.MovieID == nil || *placeholder.MovieID != movieID ||
			placeholder.AccountID != source.AccountID || placeholder.RootID != source.Directory.ID || placeholder.Path != folderPath {
			return ErrSourceChanged
		}
		if err := tx.File.DeleteOneID(placeholder.ID).Exec(ctx); err != nil {
			return fmt.Errorf("remove movie folder placeholder: %w", err)
		}
		if _, err := tx.File.Delete().
			Where(file.MovieIDEQ(movieID), file.IsFolderEQ(false),
				file.AccountIDEQ(source.AccountID), file.RootIDEQ(source.Directory.ID),
				file.Or(file.ParentIDEQ(folderID), file.PathHasPrefix(prefix))).
			Exec(ctx); err != nil {
			return fmt.Errorf("remove stale folder files: %w", err)
		}
		builders := make([]*ent.FileCreate, 0, len(videos))
		for _, video := range videos {
			builders = append(builders, tx.File.Create().
				SetFileID(video.file.ID).
				SetParentID(video.file.ParentID).
				SetName(video.file.Name).
				SetSize(video.file.Size).
				SetPickCode(video.file.PickCode).
				SetSha1(video.file.SHA1).
				SetAccountID(source.AccountID).
				SetRootID(source.Directory.ID).
				SetUploadTime(video.file.UploadTime).
				SetPath(video.path).
				SetScanID(placeholder.ScanID).
				SetMovieID(movieID))
		}
		if err := tx.File.CreateBulk(builders...).
			OnConflictColumns(file.FieldAccountID, file.FieldFileID).
			UpdateNewValues().
			UpdateMovieID().
			Exec(ctx); err != nil {
			return fmt.Errorf("index movie folder videos: %w", err)
		}
		return indexed()
	})
	if err != nil {
		return nil, err
	}
	return resolved, nil
}

func playableFolderFile(entry pan.File) bool {
	return !entry.IsDirectory && domain.IsVideo(entry.Name) && entry.Size >= domain.MinVideoSize
}
