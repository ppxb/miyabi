package domain

// ScanPayload describes the stored JSON payload of a library scan task.
type ScanPayload struct {
	MovieID       int           `json:"movie_id,omitempty"`
	Rebuild       bool          `json:"rebuild,omitempty"`
	ScanID        string        `json:"scan_id,omitempty"`
	Source        LibrarySource `json:"source"`
	Scan          ScanProgress  `json:"scan"`
	TargetID      string        `json:"target_id,omitempty"`
	TargetPath    string        `json:"target_path,omitempty"`
	TargetFile    bool          `json:"target_file,omitempty"`
	OfflineTaskID int           `json:"offline_task_id,omitempty"`
	Code          string        `json:"code,omitempty"`
	// MetadataOnly keeps local scans from auto-completing metadata from sources.
	MetadataOnly bool `json:"metadata_only,omitempty"`
	// FolderCatalog discovers movie folders from the root listing and defers
	// their file contents until playback, export, or a targeted scan.
	FolderCatalog bool `json:"folder_catalog,omitempty"`
	// Incremental skips directories that already have indexed files and limits
	// metadata work to still-pending movies.
	Incremental bool `json:"incremental,omitempty"`
	// BulkRescrape marks the parent workflow created by the bulk failed-movie retry.
	BulkRescrape bool `json:"bulk_rescrape,omitempty"`
	// ReusedTasks links this scan to work already owned by another scan.
	ReusedTasks []int `json:"reused_tasks,omitempty"`
	// ObsoleteCodes survives chunk commits until reassigned exports are cleaned.
	ObsoleteCodes []string `json:"obsolete_codes,omitempty"`
	// ObsoleteSubtitles names exported subtitle files owned by obsolete movies,
	// keyed by movie code, until their exports are cleaned.
	ObsoleteSubtitles map[string][]string `json:"obsolete_subtitles,omitempty"`
	// RemovedCodes names movies deleted by reconciliation whose Emby exports
	// still need removal. It is saved with the removal transaction and cleared
	// only after the cleanup succeeds, so a failed removal is retried.
	RemovedCodes []string `json:"removed_codes,omitempty"`
	// RemovedSubtitles names exported subtitle files owned by removed movies,
	// saved with RemovedCodes so a failed cleanup can be retried.
	RemovedSubtitles map[string][]string `json:"removed_subtitles,omitempty"`
	// ExportedCodes names exports reconciliation rewrote. It survives a failed
	// commit, whose retry finds the files complete, until Emby is notified.
	ExportedCodes []string `json:"exported_codes,omitempty"`
}
