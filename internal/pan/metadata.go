package pan

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"time"

	"github.com/ppxb/miyabi/internal/domain"
)

type FileInfo struct {
	File
	Path []Directory
}

func (client *Client) Info(ctx context.Context, accessToken, fileID string) (FileInfo, error) {
	type fileInfoWire struct {
		apiResponse
		Data json.RawMessage `json:"data"`
	}
	result, err := apiRequest[fileInfoWire](
		client,
		client.http.R().SetContext(ctx).SetAuthToken(accessToken).SetQueryParam("file_id", fileID),
		http.MethodGet,
		apiURL+"/open/folder/get_info",
		"file info",
	)
	if err != nil {
		return FileInfo{}, err
	}
	data := result.Data
	if len(data) > 0 && data[0] == '[' {
		var entries []json.RawMessage
		if err := json.Unmarshal(data, &entries); err != nil {
			return FileInfo{}, fmt.Errorf("decode 115 file info list: %w", err)
		}
		if len(entries) == 0 {
			return FileInfo{}, ErrNotFound
		}
		if len(entries) != 1 {
			return FileInfo{}, fmt.Errorf("115 returned multiple objects for one file")
		}
		data = entries[0]
	}
	var wire struct {
		ID       string `json:"file_id"`
		Name     string `json:"file_name"`
		Category string `json:"file_category"`
		Size     int64  `json:"size_byte"`
		PickCode string `json:"pick_code"`
		SHA1     string `json:"sha1"`
		Paths    []struct {
			ID   string `json:"file_id"`
			Name string `json:"file_name"`
		} `json:"paths"`
	}
	if err := json.Unmarshal(data, &wire); err != nil {
		return FileInfo{}, fmt.Errorf("decode 115 file info data: %w", err)
	}
	if wire.ID != fileID || (wire.Category != "0" && wire.Category != "1") {
		return FileInfo{}, fmt.Errorf("115 returned invalid file info for %s", fileID)
	}
	info := FileInfo{File: File{ID: wire.ID, Name: wire.Name, ParentID: "0",
		IsDirectory: wire.Category == "0", Size: wire.Size, PickCode: wire.PickCode, SHA1: wire.SHA1},
		Path: make([]Directory, len(wire.Paths)),
	}
	for i, dir := range wire.Paths {
		info.Path[i] = Directory{ID: dir.ID, Name: dir.Name}
		info.ParentID = dir.ID
	}
	return info, nil
}

// ReadMetadata reads a small sidecar, never the video itself. The signed URL
// request uses the same User-Agent as downurl and carries no access token.
// Only downurl consumes API quota; CDN reads use the media transport.
func (client *Client) ReadMetadata(ctx context.Context, accessToken, pickCode string, limit int64) ([]byte, error) {
	downloadURL, err := client.DownloadURL(ctx, accessToken, pickCode, MediaUserAgent)
	if err != nil {
		return nil, err
	}
	// Optional NFO failures fall back to filename identification, so retain bounded
	// retries here instead of relying on the scan task to retry the download.
	for attempt := 0; ; attempt++ {
		body, err := client.readMetadataURL(ctx, downloadURL, limit)
		delay, retry := domain.RetryDelay(err)
		if !retry || attempt == 3 || ctx.Err() != nil {
			return body, err
		}
		timer := time.NewTimer(max(delay, time.Second<<attempt))
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil, ctx.Err()
		case <-timer.C:
		}
	}
}

func (client *Client) readMetadataURL(ctx context.Context, address string, limit int64) ([]byte, error) {
	// Video streams have no total timeout; sidecars must bound headers and body.
	ctx, cancel := context.WithTimeout(ctx, requestTimeout)
	defer cancel()
	download, err := client.OpenMedia(ctx, http.MethodGet, address, http.Header{"User-Agent": {MediaUserAgent}})
	if err != nil {
		return nil, err
	}
	defer download.Body.Close()
	if download.StatusCode < 200 || download.StatusCode >= 300 {
		return nil, &domain.HTTPError{Source: "115 metadata", StatusCode: download.StatusCode, RetryAfter: domain.ParseRetryAfter(download.Header.Get("Retry-After"), time.Now())}
	}
	body, err := io.ReadAll(io.LimitReader(download.Body, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(body)) > limit {
		return nil, fmt.Errorf("115 metadata exceeds %d bytes", limit)
	}
	return body, nil
}

// ReadMetadataRange reads at most limit bytes, even when the CDN ignores Range.
// The provider supplies the HTTP error so its retry semantics are preserved.
func ReadMetadataRange(ctx context.Context, media *http.Client, address string, limit int64, source string, statusError func(*http.Response) error) ([]byte, error) {
	if limit <= 0 {
		limit = 2 << 20
	}
	headers := http.Header{"Range": {fmt.Sprintf("bytes=0-%d", limit-1)}}
	resp, err := OpenMedia(ctx, media, http.MethodGet, address, headers, MediaUserAgent)
	if err != nil {
		return nil, domain.E(domain.KindUpstream, source+"失败", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusPartialContent {
		return nil, statusError(resp)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, limit))
	if err != nil {
		return nil, domain.E(domain.KindUpstream, source+"内容失败", err)
	}
	return body, nil
}
