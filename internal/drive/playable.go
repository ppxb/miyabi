package drive

import (
	"context"
	"fmt"
	"io/fs"

	"github.com/ppxb/miyabi/internal/domain"
	"github.com/ppxb/miyabi/internal/ent"
)

// PlayableFile is a resolved video ready for media lookups on its session.
type PlayableFile struct {
	FileID   string
	PickCode string
	Name     string
}

// OpenPlayable resolves an indexed file into a playable video: folder
// placeholders are expanded, a missing pick code is read from the provider,
// and the video must still live within the mounted library source.
func OpenPlayable(ctx context.Context, sess Session, source domain.LibrarySource, record *ent.File) (PlayableFile, error) {
	fileID := record.FileID
	if record.IsFolder {
		if record.MovieID == nil {
			return PlayableFile{}, domain.E(domain.KindNotFound, "影片文件夹未关联影片", nil)
		}
		resolved, err := ResolveFolder(ctx, sess, source, *record.MovieID, record)
		if err != nil {
			return PlayableFile{}, err
		}
		if len(resolved) == 0 {
			return PlayableFile{}, domain.E(domain.KindNotFound, "影片文件夹中没有可播放的视频", nil)
		}
		record = resolved[0]
		fileID = record.FileID
	}
	pickCode, name := record.PickCode, record.Name
	// Only ask the provider for file info when the index predates pick-code storage.
	if pickCode == "" {
		info, err := sess.Info(ctx, fileID)
		if err != nil {
			return PlayableFile{}, fmt.Errorf("read video: %w", err)
		}
		if info.IsDirectory || !domain.IsVideo(info.Name) || !WithinSource(info, source) {
			return PlayableFile{}, domain.E(domain.KindNotFound, "视频已不在当前媒体目录中，请重新扫描", fs.ErrNotExist)
		}
		pickCode, name = info.PickCode, info.Name
	}
	if !domain.IsVideo(name) {
		return PlayableFile{}, domain.E(domain.KindNotFound, "视频已不在当前媒体目录中，请重新扫描", fs.ErrNotExist)
	}
	if pickCode == "" {
		return PlayableFile{}, domain.E(domain.KindNotFound, "未能获取到视频的播放句柄", nil)
	}
	return PlayableFile{FileID: fileID, PickCode: pickCode, Name: name}, nil
}
