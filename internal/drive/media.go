package drive

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ppxb/miyabi/internal/domain"
	"github.com/ppxb/miyabi/internal/pan"
	"golang.org/x/sync/singleflight"
)

const (
	mediaCacheLimit       = 256
	mediaCacheTTL         = time.Minute
	mediaFallbackCacheTTL = 30 * time.Second
	mediaExpiryMargin     = 30 * time.Second
	mediaResolveTimeout   = 45 * time.Second
)

// MediaSession is the session subset required to resolve playable media.
type MediaSession interface {
	AuthorizationVersion() uint64
	Info(ctx context.Context, fileID string) (pan.FileInfo, error)
	DownloadURL(ctx context.Context, pickCode, userAgent string) (string, error)
	PlayURL(ctx context.Context, pickCode, userAgent string) ([]pan.PlaySource, error)
}

// mediaUserAgentScoped reports whether resolved media URLs depend on the
// caller's User-Agent. 115 signs download and transcode URLs against the UA;
// Guangya and PikPak ignore it, so their cache entries are shared across
// clients such as Emby probes and the direct-play proxy.
func mediaUserAgentScoped(sess MediaSession) bool {
	sourced, ok := sess.(interface{ Source() domain.LibrarySource })
	if !ok {
		return true
	}
	switch sourced.Source().Provider {
	case ProviderGuangya, ProviderPikPak:
		return false
	default:
		return true
	}
}

// Media is a resolved storage file: a direct download URL or transcoded streams.
type Media struct {
	DownloadURL string
	Streams     []pan.PlaySource
}

type mediaCacheEntry struct {
	media   Media
	expires time.Time
}

// mediaResolver shares recent direct URLs between web playback and the STRM relay.
type mediaResolver struct {
	group singleflight.Group
	mu    sync.Mutex
	urls  map[string]mediaCacheEntry
}

// ResolveMedia prefers a direct download URL and falls back to transcoded
// streams. Concurrent callers for the same source and file share one lookup;
// the user agent is part of the cache key only for providers whose URLs depend
// on it. Results are cached only until their signature expires.
func (d *Drive) ResolveMedia(ctx context.Context, sess MediaSession, accountID, fileID, pickCode, userAgent string) (Media, error) {
	ua := strings.TrimSpace(userAgent)
	cacheUA := ua
	if !mediaUserAgentScoped(sess) {
		cacheUA = ""
	}
	authVersion := sess.AuthorizationVersion()
	key := fmt.Sprintf("%d:%q:%q:%q", authVersion, accountID, fileID, cacheUA)
	if err := ctx.Err(); err != nil {
		return Media{}, err
	}
	if d.AuthorizationVersion(accountID) != authVersion {
		return Media{}, ErrSourceChanged
	}
	if media, ok := d.media.cached(key, time.Now()); ok {
		return media, nil
	}
	result := d.media.group.DoChan(key, func() (any, error) {
		done, ok := d.StartWork()
		if !ok {
			return Media{}, context.Canceled
		}
		defer done()
		// One caller's canceled request must not cancel another caller's lookup.
		resolveCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), mediaResolveTimeout)
		defer cancel()
		if media, ok := d.media.cached(key, time.Now()); ok {
			return media, nil
		}
		media, err := resolveMedia(resolveCtx, sess, fileID, pickCode, ua)
		if err != nil {
			return Media{}, err
		}
		d.media.remember(key, media, time.Now())
		return media, nil
	})
	select {
	case <-ctx.Done():
		return Media{}, ctx.Err()
	case completed := <-result:
		if completed.Err != nil {
			return Media{}, completed.Err
		}
		if err := ctx.Err(); err != nil {
			return Media{}, err
		}
		if d.AuthorizationVersion(accountID) != authVersion {
			return Media{}, ErrSourceChanged
		}
		media := completed.Val.(Media)
		return media, nil
	}
}

func resolveMedia(ctx context.Context, sess MediaSession, fileID, pickCode, userAgent string) (Media, error) {
	if pickCode == "" {
		info, err := sess.Info(ctx, fileID)
		if err != nil {
			return Media{}, fmt.Errorf("read video info: %w", err)
		}
		if info.PickCode == "" {
			return Media{}, domain.E(domain.KindNotFound, "未能获取到视频的播放句柄", nil)
		}
		pickCode = info.PickCode
	}
	// Prefer the direct download URL for full CDN throughput and instant seeking.
	address, err := sess.DownloadURL(ctx, pickCode, userAgent)
	if err == nil {
		return Media{DownloadURL: address}, nil
	}
	if !errors.Is(err, pan.ErrDownloadUnavailable) {
		return Media{}, fmt.Errorf("get download URL: %w", err)
	}
	streams, err := sess.PlayURL(ctx, pickCode, userAgent)
	if err != nil {
		if errors.Is(err, pan.ErrTranscodeUnavailable) {
			return Media{}, ErrTranscodeUnavailable
		}
		return Media{}, fmt.Errorf("get playback URL: %w", err)
	}
	return Media{Streams: streams}, nil
}

func (resolver *mediaResolver) cached(key string, now time.Time) (Media, bool) {
	resolver.mu.Lock()
	defer resolver.mu.Unlock()
	for key, entry := range resolver.urls {
		if !now.Before(entry.expires) {
			delete(resolver.urls, key)
		}
	}
	entry, ok := resolver.urls[key]
	return entry.media, ok
}

func (resolver *mediaResolver) remember(key string, media Media, now time.Time) {
	expires := mediaExpiry(media, now)
	if !now.Before(expires) {
		return
	}
	resolver.mu.Lock()
	defer resolver.mu.Unlock()
	if resolver.urls == nil {
		resolver.urls = make(map[string]mediaCacheEntry)
	}
	for key, entry := range resolver.urls {
		if !now.Before(entry.expires) {
			delete(resolver.urls, key)
		}
	}
	if len(resolver.urls) >= mediaCacheLimit {
		var oldest string
		var deadline time.Time
		for key, entry := range resolver.urls {
			if deadline.IsZero() || entry.expires.Before(deadline) {
				oldest, deadline = key, entry.expires
			}
		}
		delete(resolver.urls, oldest)
	}
	resolver.urls[key] = mediaCacheEntry{media: media, expires: expires}
}

// mediaExpiry returns the earliest signature deadline. A direct URL without a
// recognized expiry parameter gets a short conservative cache; streams with an
// unknown expiry are not cached because every segment URL must stay valid.
func mediaExpiry(media Media, now time.Time) time.Time {
	if media.DownloadURL != "" {
		deadline, hasExpiry := mediaCacheDeadline(media.DownloadURL, now)
		if !deadline.IsZero() {
			return deadline
		}
		if !hasExpiry && !hasSignatureLikeQuery(media.DownloadURL) {
			return now.Add(mediaFallbackCacheTTL)
		}
		return time.Time{}
	}
	var expires time.Time
	for _, stream := range media.Streams {
		deadline, _ := mediaCacheDeadline(stream.URL, now)
		if deadline.IsZero() {
			return time.Time{}
		}
		if expires.IsZero() || deadline.Before(expires) {
			expires = deadline
		}
	}
	return expires
}

// Signed download links carry a Unix expiry in t; explicit expires timestamps
// and the common expire/expiry variants are also accepted. Malformed expiry
// values are never persisted in the cache. Keep the original URL intact and
// stop reusing it before its signature ends.
func mediaCacheDeadline(address string, now time.Time) (time.Time, bool) {
	parsed, err := url.Parse(address)
	if err != nil {
		return time.Time{}, true
	}
	query, err := url.ParseQuery(parsed.RawQuery)
	if err != nil {
		return time.Time{}, true
	}
	expires := now.Add(mediaCacheTTL)
	known := false
	for name, values := range query {
		switch strings.ToLower(name) {
		case "t", "expires", "expire", "expiry", "x-oss-expires":
		default:
			continue
		}
		for _, value := range values {
			seconds, err := strconv.ParseInt(value, 10, 64)
			if err != nil || seconds <= 0 {
				return time.Time{}, true
			}
			deadline := time.Unix(seconds, 0).Add(-mediaExpiryMargin)
			if deadline.Before(expires) {
				expires = deadline
			}
			known = true
		}
	}
	if !known {
		return time.Time{}, false
	}
	return expires, true
}

// hasSignatureLikeQuery reports whether a URL carries a signing parameter whose
// expiry cannot be derived safely. Such URLs must not use the fallback cache.
func hasSignatureLikeQuery(address string) bool {
	parsed, err := url.Parse(address)
	if err != nil {
		return true
	}
	query, err := url.ParseQuery(parsed.RawQuery)
	if err != nil {
		return true
	}
	for name := range query {
		switch strings.ToLower(name) {
		case "sign", "signature", "sig", "auth_key", "token", "access_token",
			"x-amz-signature", "x-amz-credential", "x-oss-credential":
			return true
		}
	}
	return false
}
