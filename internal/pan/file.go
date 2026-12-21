package pan

import (
	"context"
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
)

type Directory struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// DirectoryInfo is the metadata needed to mount a directory without listing
// its contents: its canonical name and its path from the provider root.
type DirectoryInfo struct {
	Name string
	Path []Directory
}

type File struct {
	ID          string `json:"id"`
	ParentID    string `json:"parent_id"`
	Name        string `json:"name"`
	IsDirectory bool   `json:"is_directory"`
	Size        int64  `json:"size"`
	PickCode    string `json:"pick_code"`
	SHA1        string `json:"sha1"`
	// GCID is the Guangya content id used by its VOD playback endpoint. It is
	// empty for 115 files.
	GCID string `json:"-"`
	// UploadTime is the 115 upload timestamp in Unix seconds (the "upt" field).
	UploadTime int64 `json:"-"`
}

type FilePage struct {
	Files      []File
	Path       []Directory
	Total      int
	HasMore    *bool
	NextOffset int
}

func (client *Client) List(ctx context.Context, accessToken, directoryID string, offset, limit int) (FilePage, error) {
	type fileListWire struct {
		apiResponse
		CID   json.Number `json:"cid"`
		Count json.Number `json:"count"`
		Data  []struct {
			ID       string      `json:"fid"`
			ParentID string      `json:"pid"`
			Name     string      `json:"fn"`
			Category string      `json:"fc"`
			Size     json.Number `json:"fs"`
			PickCode string      `json:"pc"`
			SHA1     string      `json:"sha1"`
			Upload   json.Number `json:"upt"`
		} `json:"data"`
		Path []struct {
			ID   json.Number `json:"cid"`
			Name string      `json:"name"`
		} `json:"path"`
	}
	result, err := apiRequest[fileListWire](
		client,
		client.http.R().SetContext(ctx).SetAuthToken(accessToken).SetQueryParams(map[string]string{
			"cid": directoryID, "offset": strconv.Itoa(offset), "limit": strconv.Itoa(limit),
			"show_dir": "1", "stdir": "1", "cur": "1", "o": "file_name", "asc": "1",
		}),
		http.MethodGet,
		apiURL+"/open/ufile/files",
		"file list",
	)
	if err != nil {
		return FilePage{}, err
	}
	if result.CID.String() != directoryID || len(result.Path) == 0 || result.Path[len(result.Path)-1].ID.String() != directoryID {
		return FilePage{}, fmt.Errorf("115 returned a different directory than requested")
	}
	total, err := result.Count.Int64()
	if err != nil && result.Count != "" {
		return FilePage{}, fmt.Errorf("decode 115 file count: %w", err)
	}
	page := FilePage{
		Files: make([]File, len(result.Data)), Path: make([]Directory, len(result.Path)),
		Total: int(total), HasMore: new(int64(offset+len(result.Data)) < total),
	}
	for index, file := range result.Data {
		if file.Category != "0" && file.Category != "1" {
			return FilePage{}, fmt.Errorf("115 returned unknown file category %q", file.Category)
		}
		fileSize, err := file.Size.Int64()
		if err != nil && file.Size != "" {
			return FilePage{}, fmt.Errorf("decode 115 file size: %w", err)
		}
		uploadTime, err := file.Upload.Int64()
		if err != nil && file.Upload != "" {
			return FilePage{}, fmt.Errorf("decode 115 file upload time: %w", err)
		}
		page.Files[index] = File{
			ID: file.ID, ParentID: file.ParentID, Name: file.Name,
			IsDirectory: file.Category == "0", Size: fileSize, PickCode: file.PickCode, SHA1: file.SHA1,
			UploadTime: uploadTime,
		}
	}
	for index, directory := range result.Path {
		page.Path[index] = Directory{ID: directory.ID.String(), Name: directory.Name}
	}
	return page, nil
}

// ResolveDirectory returns a directory's name and path from one listing
// request. 115 includes the ancestry chain with every file list response, so
// no extra detail lookups are needed.
func (client *Client) ResolveDirectory(ctx context.Context, accessToken, directoryID string) (DirectoryInfo, error) {
	page, err := client.List(ctx, accessToken, directoryID, 0, 1)
	if err != nil {
		return DirectoryInfo{}, err
	}
	if len(page.Path) == 0 {
		return DirectoryInfo{}, ErrNotFound
	}
	return DirectoryInfo{Name: page.Path[len(page.Path)-1].Name, Path: page.Path}, nil
}

// SHA1 computes the uppercase hexadecimal SHA-1 digest for a byte slice.
func SHA1(body []byte) string {
	sum := sha1.Sum(body)
	return strings.ToUpper(hex.EncodeToString(sum[:]))
}
