// Package strm resolves the fixed URLs written into exported .strm files to
// short-lived storage media URLs, so Emby clients stream directly from the
// upstream CDN.
package strm

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"time"

	"github.com/ppxb/miyabi/internal/database"
	"github.com/ppxb/miyabi/internal/domain"
	"github.com/ppxb/miyabi/internal/drive"
	"github.com/ppxb/miyabi/internal/ent"
	"github.com/ppxb/miyabi/internal/ent/file"
	"github.com/ppxb/miyabi/internal/pan"
)

// originalDefinition marks the untranscoded source among playback streams.
const originalDefinition = 100

// Relay exchanges indexed video IDs for playable media URLs.
type Relay struct {
	database *ent.Client
	drive    *drive.Drive
}

// New requires an initialized database and drive.
func New(database *ent.Client, d *drive.Drive) *Relay {
	return &Relay{database: database, drive: d}
}

// Stream is a playable URL resolved once, together with the account that owns it.
type Stream interface {
	URL() string
	Probe(ctx context.Context, headers http.Header) (*http.Response, error)
}

type resolvedStream struct {
	url       string
	accountID string
	relay     *Relay
}

func (stream *resolvedStream) URL() string { return stream.url }

// Probe forwards a HEAD request through the client that owns the resolved file,
// so every provider's media is probed by its own client.
func (stream *resolvedStream) Probe(ctx context.Context, headers http.Header) (*http.Response, error) {
	return stream.relay.drive.OpenMediaFor(ctx, stream.accountID, http.MethodHead, stream.url, headers)
}

// Resolve exchanges an indexed video ID for a playable URL exactly once: the
// indexed record, folder expansion, pick code and source session follow the
// same rules as regular playback, and an empty stream is reported as an error.
func (relay *Relay) Resolve(ctx context.Context, fileID, userAgent string) (_ Stream, err error) {
	started := time.Now()
	var indexedElapsed, sourceElapsed, playableElapsed, mediaElapsed time.Duration
	defer func() {
		attrs := []any{
			"file_id", fileID,
			"indexed", indexedElapsed,
			"source", sourceElapsed,
			"playable", playableElapsed,
			"media", mediaElapsed,
			"total", time.Since(started),
		}
		if err != nil {
			attrs = append(attrs, "error", err)
		}
		slog.InfoContext(ctx, "strm resolve timing", attrs...)
	}()

	stageStarted := started
	record, err := relay.indexedFile(ctx, fileID)
	indexedElapsed = time.Since(stageStarted)
	if err != nil {
		return nil, err
	}

	stageStarted = time.Now()
	sess, source, err := relay.drive.OpenFileSource(ctx, record.AccountID, record.RootID)
	sourceElapsed = time.Since(stageStarted)
	if err != nil {
		if errors.Is(err, drive.ErrSourceChanged) {
			return nil, domain.E(domain.KindNotFound, "当前挂载目录中未找到该影片的媒体文件", nil)
		}
		return nil, err
	}

	stageStarted = time.Now()
	playable, err := drive.OpenPlayable(ctx, sess, source, record)
	playableElapsed = time.Since(stageStarted)
	if err != nil {
		return nil, err
	}

	stageStarted = time.Now()
	media, err := relay.drive.ResolveMedia(ctx, sess, source.AccountID, playable.FileID, playable.PickCode, userAgent)
	mediaElapsed = time.Since(stageStarted)
	if err != nil {
		return nil, err
	}

	address, err := streamAddress(media)
	if err != nil {
		return nil, err
	}
	return &resolvedStream{url: address, accountID: source.AccountID, relay: relay}, nil
}

// streamAddress picks the direct download URL, then the best transcoded stream.
func streamAddress(media drive.Media) (string, error) {
	if media.DownloadURL != "" {
		return media.DownloadURL, nil
	}
	if address := bestStream(media.Streams); address != "" {
		return address, nil
	}
	return "", domain.E(domain.KindUpstream, "未能获取到可播放的视频流", nil)
}

// bestStream prefers the original stream, then the highest transcoded resolution.
func bestStream(sources []pan.PlaySource) string {
	var best string
	bestScore := -1
	for _, source := range sources {
		if source.URL == "" {
			continue
		}
		score := source.Height
		if source.Definition == originalDefinition {
			score += 1 << 20
		}
		if score > bestScore {
			best, bestScore = source.URL, score
		}
	}
	return best
}

func (relay *Relay) indexedFile(ctx context.Context, fileID string) (*ent.File, error) {
	query := relay.database.File.Query().Where(file.AccountIDNEQ(domain.LocalAccountID)).
		Select(
			file.FieldFileID, file.FieldScanID, file.FieldAccountID, file.FieldRootID,
			file.FieldPickCode, file.FieldName, file.FieldPath, file.FieldIsFolder, file.FieldMovieID,
		)
	record, err := database.ReferencedFile(ctx, query, fileID)
	if err != nil {
		if ent.IsNotFound(err) {
			return nil, domain.E(domain.KindNotFound, "视频索引不存在，请重新扫描媒体库", err)
		}
		return nil, fmt.Errorf("read indexed video: %w", err)
	}
	return record, nil
}
