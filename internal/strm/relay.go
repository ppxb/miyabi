// Package strm resolves the fixed URLs written into exported .strm files to
// short-lived storage media URLs, so Emby clients stream directly from the
// upstream CDN.
package strm

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"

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

// StreamURL shares short-lived signed URLs within the same source, authorization
// and user agent, and verifies the session including on cache hits.
func (relay *Relay) StreamURL(ctx context.Context, fileID, userAgent string) (string, error) {
	sess, source, pickCode, err := relay.sessionForFile(ctx, fileID)
	if err != nil {
		return "", err
	}
	_, providerID := domain.ParseFileReference(fileID)
	media, err := relay.drive.ResolveMedia(ctx, sess, source.AccountID, providerID, pickCode, userAgent)
	if err != nil {
		return "", err
	}
	if media.DownloadURL != "" {
		return media.DownloadURL, nil
	}
	return bestStream(media.Streams), nil
}

// MPVTargets returns the video URL and the stable relay URL for an external
// player. Local files use the local endpoint; providers with directly playable
// URLs hand them out when available; other providers keep the relay so
// short-lived signed URLs are resolved at playback time.
func (relay *Relay) MPVTargets(ctx context.Context, fileID, provider string, local bool, base, token, userAgent string) (videoURL, relayURL string) {
	if local {
		return tokenURL(base+"/api/play-local/"+fileID, token), ""
	}
	relayURL = tokenURL(base+"/api/strm/play/"+fileID, token)
	if provider == drive.ProviderGuangya || provider == drive.ProviderPikPak {
		if direct, err := relay.StreamURL(ctx, fileID, userAgent); err == nil && direct != "" {
			return direct, relayURL
		} else if err != nil {
			slog.WarnContext(ctx, "resolve direct playback url failed",
				"file_id", fileID, "provider", provider, "error", err)
		}
	}
	return relayURL, relayURL
}

func tokenURL(address, token string) string {
	if token == "" {
		return address
	}
	return address + "?token=" + url.QueryEscape(token)
}

// bestStream prefers the original stream, then the highest transcoded resolution.
func bestStream(sources []pan.PlaySource) string {
	var best string
	bestScore := -1
	for _, source := range sources {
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

// Probe forwards a HEAD request through the client that owns the indexed file,
// so every provider's media is probed by its own client.
func (relay *Relay) Probe(ctx context.Context, fileID, address string, headers http.Header) (*http.Response, error) {
	record, err := relay.indexedFile(ctx, fileID)
	if err != nil {
		return nil, err
	}
	return relay.drive.OpenMediaFor(ctx, record.AccountID, http.MethodHead, address, headers)
}

func (relay *Relay) indexedFile(ctx context.Context, fileID string) (*ent.File, error) {
	query := relay.database.File.Query().Where(file.AccountIDNEQ(domain.LocalAccountID)).
		Select(file.FieldAccountID, file.FieldRootID, file.FieldPickCode)
	record, err := database.ReferencedFile(ctx, query, fileID)
	if err != nil {
		if ent.IsNotFound(err) {
			return nil, domain.E(domain.KindNotFound, "视频索引不存在，请重新扫描媒体库", err)
		}
		return nil, fmt.Errorf("read indexed video: %w", err)
	}
	return record, nil
}

// sessionForFile opens the session for the storage account that owns the
// indexed video, so STRM streams also work for files from any account.
func (relay *Relay) sessionForFile(ctx context.Context, fileID string) (drive.Session, domain.LibrarySource, string, error) {
	record, err := relay.indexedFile(ctx, fileID)
	if err != nil {
		return nil, domain.LibrarySource{}, "", err
	}
	sess, source, err := relay.drive.OpenFileSource(ctx, record.AccountID, record.RootID)
	if err != nil {
		return nil, domain.LibrarySource{}, "", err
	}
	return sess, source, record.PickCode, nil
}
