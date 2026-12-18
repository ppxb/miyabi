// Package mediapath owns the HTTP paths of media endpoints and the token query
// shared by exported .strm files, external-player links and in-app playback.
package mediapath

import "net/url"

const apiPrefix = "/api"

const (
	strmPlay     = "/strm/play/"
	localPlay    = "/play-local/"
	subtitleFile = "/subtitle-file/"
)

// URL prefixes for media endpoints.
const (
	STRMPlay     = apiPrefix + strmPlay
	LocalPlay    = apiPrefix + localPlay
	SubtitleFile = apiPrefix + subtitleFile
)

// Gin route patterns registered under the /api group.
const (
	STRMPlayRoute         = strmPlay + ":fileID"
	STRMPlayFilenameRoute = strmPlay + ":fileID/*filename"
	LocalPlayRoute        = localPlay + ":fileID"
	SubtitleFileRoute     = subtitleFile + ":trackID"
)

// WithToken appends the optional playback token query to address.
func WithToken(address, token string) string {
	if token == "" {
		return address
	}
	return address + "?token=" + url.QueryEscape(token)
}
