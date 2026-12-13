package domain

import (
	"encoding/base64"
	"strings"
)

// LocalAccountID identifies files and scan tasks in the local library.
const LocalAccountID = "local"

// LocalFileIDPrefix starts every file ID assigned by a local scan, so exported
// .strm URLs can tell local files apart from 115 file IDs.
const LocalFileIDPrefix = "local-"

// FileReference is a single URL-safe path segment. Provider calls and the
// files table continue to use the original file ID. Older imported STRM rows
// can have a bare provider ID even when they belong to the local library.
func FileReference(accountID, fileID string) string {
	if accountID == "" || (accountID == LocalAccountID && strings.HasPrefix(fileID, LocalFileIDPrefix)) {
		return fileID
	}
	encode := base64.RawURLEncoding.EncodeToString
	return "~1." + encode([]byte(accountID)) + "." + encode([]byte(fileID))
}

// ParseFileReference returns an empty account for legacy, unqualified links.
func ParseFileReference(ref string) (accountID, fileID string) {
	if strings.HasPrefix(ref, LocalFileIDPrefix) {
		return LocalAccountID, ref
	}
	if rest, ok := strings.CutPrefix(ref, "~1."); ok {
		account, id, _ := strings.Cut(rest, ".")
		a, errA := base64.RawURLEncoding.DecodeString(account)
		f, errF := base64.RawURLEncoding.DecodeString(id)
		if errA == nil && errF == nil && len(a) > 0 && len(f) > 0 {
			return string(a), string(f)
		}
	}
	return "", ref
}

// LocalScanTarget is an enabled local source directory and its metadata mode.
type LocalScanTarget struct {
	Path         string
	MetadataOnly bool
}

// LibraryDirectory describes a mounted media directory on remote storage.
type LibraryDirectory struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Path string `json:"path"`
}

// LibrarySource uniquely identifies a mounted media storage location and account.
type LibrarySource struct {
	Provider  string           `json:"provider,omitempty"`
	AccountID string           `json:"account_id"`
	Directory LibraryDirectory `json:"directory"`
}

// ScanProgress records the state and statistics of a library scan.
type ScanProgress struct {
	Stage                 string `json:"stage"`
	CurrentPath           string `json:"current_path"`
	DirectoriesDiscovered int    `json:"directories_discovered"`
	DirectoriesScanned    int    `json:"directories_scanned"`
	DirectoriesSkipped    int    `json:"directories_skipped,omitempty"`
	FilesScanned          int    `json:"files_scanned"`
	VideoFiles            int    `json:"video_files"`
	MatchedFiles          int    `json:"matched_files"`
	UnmatchedFiles        int    `json:"unmatched_files"`
	Movies                int    `json:"movies"`
	RemovedFiles          int    `json:"removed_files"`
	RemovedMovies         int    `json:"removed_movies"`
	MetadataTotal         int    `json:"metadata_total"`
	MetadataCompleted     int    `json:"metadata_completed"`
	MetadataRetrying      int    `json:"metadata_retrying,omitempty"`
	MetadataFailed        int    `json:"metadata_failed,omitempty"`
}
