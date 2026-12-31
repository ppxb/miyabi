package embycompat

import (
	"context"
	"fmt"
	"net/url"
	"path/filepath"
	"strings"

	"github.com/google/uuid"

	"github.com/ppxb/miyabi/internal/domain"
)

func containerFromName(name string) string {
	return strings.TrimPrefix(strings.ToLower(filepath.Ext(strings.TrimSpace(name))), ".")
}

func videoCodec(container string) string {
	switch container {
	case "mp4", "m4v", "mov", "mkv", "ts", "m2ts":
		return "h264"
	case "webm":
		return "vp9"
	case "avi":
		return "mpeg4"
	default:
		return ""
	}
}

func streamURL(base string, movieID int, fileRef, container, token string) string {
	base = strings.TrimRight(strings.TrimSpace(base), "/")
	path := fmt.Sprintf("/emby/Videos/%d/stream", movieID)
	if container != "" {
		path += "." + container
	}
	query := url.Values{}
	query.Set("MediaSourceId", fileRef)
	query.Set("Static", "true")
	if token != "" {
		query.Set("api_key", token)
	}
	return base + path + "?" + query.Encode()
}

func (s *Service) PlaybackInfo(ctx context.Context, movieID int, streamBase, token string) (PlaybackInfo, error) {
	if err := s.ensureMovieScope(ctx, movieID); err != nil {
		return PlaybackInfo{}, err
	}
	file, err := s.playback.PrimaryFile(ctx, movieID)
	if err != nil {
		return PlaybackInfo{}, err
	}
	if strings.TrimSpace(file.FileID) == "" {
		return PlaybackInfo{}, domain.E(domain.KindNotFound, "没有可播放的视频文件", nil)
	}
	minutes, err := s.movieDuration(ctx, movieID)
	if err != nil {
		return PlaybackInfo{}, err
	}
	container := containerFromName(file.Name)
	address := streamURL(streamBase, movieID, file.FileID, container, token)
	source := MediaSource{
		Id:                   file.FileID,
		Name:                 file.Name,
		Path:                 address,
		Protocol:             "Http",
		Type:                 "Default",
		Container:            container,
		RunTimeTicks:         durationTicks(minutes),
		IsRemote:             !file.Local,
		SupportsDirectPlay:   true,
		SupportsDirectStream: true,
		SupportsTranscoding:  false,
		DirectStreamUrl:      address,
		MediaStreams: []MediaStream{{
			Type:       "Video",
			Index:      0,
			Codec:      videoCodec(container),
			IsExternal: false,
			Protocol:   "File",
			IsDefault:  true,
			Default:    true,
		}},
	}
	return PlaybackInfo{
		MediaSources:  []MediaSource{source},
		PlaySessionId: uuid.NewString(),
	}, nil
}

func (s *Service) SaveProgress(ctx context.Context, movieID int, positionTicks int64, fileRef string) error {
	if movieID <= 0 || positionTicks <= 0 {
		return nil
	}
	if err := s.ensureMovieScope(ctx, movieID); err != nil {
		return err
	}
	minutes, err := s.movieDuration(ctx, movieID)
	if err != nil {
		return err
	}
	position := float64(positionTicks) / ticksPerSecond
	duration := float64(minutes * 60)
	if duration <= 0 {
		// Emby still needs resumable progress even when metadata has no runtime.
		duration = max(position*2, 1)
	}
	fileRef = strings.TrimSpace(fileRef)
	if fileRef == "" {
		file, err := s.playback.PrimaryFile(ctx, movieID)
		if err != nil {
			return err
		}
		fileRef = file.FileID
	}
	return s.playback.SaveProgress(ctx, movieID, fileRef, position, duration, nil, embyProgressVersion())
}

func embyProgressVersion() domain.PlaybackProgressVersion {
	generation, err := uuid.NewV7()
	if err != nil {
		generation = uuid.New()
	}
	return domain.PlaybackProgressVersion{Generation: generation.String(), Sequence: 1}
}

// StreamFile validates that the requested media source belongs to the movie in
// the visible library and reports whether it is served from local disk.
func (s *Service) StreamFile(ctx context.Context, movieID int, mediaSourceID string) (string, bool, error) {
	if err := s.ensureMovieScope(ctx, movieID); err != nil {
		return "", false, err
	}
	primary, err := s.playback.PrimaryFile(ctx, movieID)
	if err != nil {
		return "", false, err
	}
	requested := strings.TrimSpace(mediaSourceID)
	if requested != "" && requested != primary.FileID {
		return "", false, domain.E(domain.KindNotFound, "播放文件不属于当前影片", nil)
	}
	if strings.TrimSpace(primary.FileID) == "" {
		return "", false, domain.E(domain.KindNotFound, "没有可播放的视频文件", nil)
	}
	return primary.FileID, primary.Local, nil
}

func (s *Service) MarkPlayed(ctx context.Context, movieID int, played bool) (UserItemData, error) {
	if movieID <= 0 {
		return UserItemData{}, domain.E(domain.KindInvalid, "影片 ID 无效", nil)
	}
	if err := s.ensureMovieScope(ctx, movieID); err != nil {
		return UserItemData{}, err
	}
	if played {
		file, err := s.playback.PrimaryFile(ctx, movieID)
		if err != nil {
			return UserItemData{}, err
		}
		minutes, err := s.movieDuration(ctx, movieID)
		if err != nil {
			return UserItemData{}, err
		}
		duration := float64(minutes * 60)
		if duration <= 0 {
			duration = 1
		}
		if err := s.playback.SaveProgress(ctx, movieID, file.FileID, duration, duration, nil, embyProgressVersion()); err != nil {
			return UserItemData{}, err
		}
	} else if _, err := s.playback.DeleteHistory(ctx, movieID); err != nil {
		return UserItemData{}, err
	}
	states, err := s.watchStates(ctx, []int{movieID})
	if err != nil {
		return UserItemData{}, err
	}
	return watchData(states[movieID], movieID), nil
}
