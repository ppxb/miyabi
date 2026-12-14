package pan

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"strconv"
	"strings"
)

type OfflineTask struct {
	Hash     string
	Status   int
	Progress int
	// RawProgress retains sub-percent advances for stall detection.
	RawProgress     float64
	ProgressUnknown bool
	FileID          string
	DirectoryID     string
}

// 115 offline task status codes.
const (
	OfflineStatusWaiting = 0
	OfflineStatusRunning = 1
	OfflineStatusDone    = 2
	OfflineStatusFailed  = -1
)

type offlineTaskWire struct {
	Hash        string      `json:"info_hash"`
	Status      int         `json:"status"`
	Progress    json.Number `json:"percentDone"`
	FileID      string      `json:"file_id"`
	DirectoryID string      `json:"wp_path_id"`
}

// ClampProgress bounds a provider's percentage while retaining fractional progress.
func ClampProgress[T int | float64](progress T) T {
	return max(0, min(100, progress))
}

// 115 can return fractional percentages or numeric strings alongside integers.
func (wire offlineTaskWire) task() (OfflineTask, error) {
	var progress float64
	if wire.Progress != "" {
		var err error
		progress, err = wire.Progress.Float64()
		if err != nil {
			return OfflineTask{}, fmt.Errorf("decode 115 offline progress: %w", err)
		}
		if math.IsNaN(progress) || math.IsInf(progress, 0) {
			return OfflineTask{}, fmt.Errorf("115 returned non-finite offline progress")
		}
	}
	progress = ClampProgress(progress)
	return OfflineTask{
		Hash: strings.ToLower(wire.Hash), Status: wire.Status, Progress: int(progress),
		RawProgress:     progress,
		ProgressUnknown: wire.Progress == "",
		FileID:          wire.FileID, DirectoryID: wire.DirectoryID,
	}, nil
}

// RemoveOffline removes one offline task while preserving its source files.
func (client *Client) RemoveOffline(ctx context.Context, accessToken, hash string) error {
	_, err := apiRequest[apiResponse](
		client,
		client.http.R().SetContext(ctx).SetAuthToken(accessToken).SetFormData(map[string]string{
			"info_hash": hash, "del_source_file": "0",
		}),
		http.MethodPost,
		apiURL+"/open/offline/del_task",
		"offline removal",
	)
	return err
}

type OfflinePage struct {
	PageCount            int
	Tasks                []OfflineTask
	OmitsTargetDirectory bool
}

func (client *Client) AddOffline(ctx context.Context, accessToken, uri, directoryID string) (string, error) {
	type addOfflineWire struct {
		apiResponse
		Data []struct {
			apiResponse
			Hash string `json:"info_hash"`
		} `json:"data"`
	}
	result, err := apiRequest[addOfflineWire](
		client,
		client.http.R().SetContext(ctx).SetAuthToken(accessToken).SetMultipartFormData(map[string]string{
			"urls": uri, "wp_path_id": directoryID,
		}),
		http.MethodPost,
		apiURL+"/open/offline/add_task_urls",
		"offline submission",
	)
	if err != nil {
		return "", err
	}
	if len(result.Data) != 1 {
		return "", fmt.Errorf("115 returned %d results for one offline task", len(result.Data))
	}
	item := result.Data[0]
	if err := item.err(); err != nil {
		return "", err
	}
	if item.Hash == "" {
		return "", fmt.Errorf("115 offline submission is missing info_hash")
	}
	return strings.ToLower(item.Hash), nil
}

func (client *Client) OfflineTasks(ctx context.Context, accessToken string, page int) (OfflinePage, error) {
	type offlineTasksWire struct {
		apiResponse
		Data *struct {
			PageCount int               `json:"page_count"`
			Tasks     []offlineTaskWire `json:"tasks"`
		} `json:"data"`
	}
	result, err := apiRequest[offlineTasksWire](
		client,
		client.http.R().SetContext(ctx).SetAuthToken(accessToken).SetQueryParam("page", strconv.Itoa(page)),
		http.MethodGet,
		apiURL+"/open/offline/get_task_list",
		"offline tasks",
	)
	if err != nil {
		return OfflinePage{}, err
	}
	if result.Data == nil {
		return OfflinePage{}, fmt.Errorf("115 offline task list is missing data")
	}
	pageResult := OfflinePage{PageCount: result.Data.PageCount}
	if result.Data.Tasks != nil {
		pageResult.Tasks = make([]OfflineTask, len(result.Data.Tasks))
	}
	for i, wire := range result.Data.Tasks {
		task, err := wire.task()
		if err != nil {
			return OfflinePage{}, err
		}
		pageResult.Tasks[i] = task
	}
	return pageResult, nil
}

// MagnetHash extracts the 40-digit BTIH used by offline task APIs.
func MagnetHash(raw string) (string, bool) {
	_, hash, ok := strings.Cut(strings.ToLower(strings.TrimSpace(raw)), "btih:")
	if !ok {
		return "", false
	}
	if end := strings.IndexAny(hash, "&?#"); end >= 0 {
		hash = hash[:end]
	}
	if len(hash) != 40 {
		return "", false
	}
	if _, err := hex.DecodeString(hash); err != nil {
		return "", false
	}
	return hash, true
}
