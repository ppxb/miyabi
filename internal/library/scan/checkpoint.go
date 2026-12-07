package scan

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"

	"github.com/ppxb/miyabi/internal/domain"
	"github.com/ppxb/miyabi/internal/ent"
	"github.com/ppxb/miyabi/internal/ent/scancheckpoint"
	"github.com/ppxb/miyabi/internal/tasks"
)

// encodeCheckpoint compresses the remaining directory queue. Paths repeat
// heavily, so gzip keeps the persisted row small.
func encodeCheckpoint(directories []Directory) ([]byte, error) {
	body, err := json.Marshal(directories)
	if err != nil {
		return nil, fmt.Errorf("encode scan checkpoint: %w", err)
	}
	var compressed bytes.Buffer
	writer := gzip.NewWriter(&compressed)
	if _, err := writer.Write(body); err != nil {
		return nil, fmt.Errorf("compress scan checkpoint: %w", err)
	}
	if err := writer.Close(); err != nil {
		return nil, fmt.Errorf("compress scan checkpoint: %w", err)
	}
	return compressed.Bytes(), nil
}

// decodeCheckpoint restarts the walk from the source root when the checkpoint
// is unreadable instead of resuming a partial queue that would skip paths.
func decodeCheckpoint(ctx context.Context, data []byte) []Directory {
	if len(data) == 0 {
		return nil
	}
	reader, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		slog.WarnContext(ctx, "restarting scan from an unreadable checkpoint", "error", err)
		return nil
	}
	body, err := io.ReadAll(reader)
	if closeErr := reader.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		slog.WarnContext(ctx, "restarting scan from an unreadable checkpoint", "error", err)
		return nil
	}
	var directories []Directory
	if err := json.Unmarshal(body, &directories); err != nil {
		slog.WarnContext(ctx, "restarting scan from an unreadable checkpoint", "error", err)
		return nil
	}
	return directories
}

// LoadScanCheckpoint returns the directories left by an interrupted scan.
func LoadScanCheckpoint(ctx context.Context, client *ent.Client, taskID int) ([]Directory, error) {
	record, err := client.ScanCheckpoint.Query().Where(scancheckpoint.TaskID(taskID)).Only(ctx)
	if ent.IsNotFound(err) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("load scan checkpoint: %w", err)
	}
	return decodeCheckpoint(ctx, record.Directories), nil
}

// SaveScanCheckpoint stores progress and the directory queue in one
// transaction, so persisted counters always match the checkpoint they describe.
func SaveScanCheckpoint(ctx context.Context, client *ent.Client, taskID int, payload domain.ScanPayload, directories []Directory) error {
	encodedPayload, err := tasks.EncodePayload(payload)
	if err != nil {
		return err
	}
	encodedCheckpoint, err := encodeCheckpoint(directories)
	if err != nil {
		return err
	}
	tx, err := client.Tx(ctx)
	if err != nil {
		return fmt.Errorf("begin scan checkpoint transaction: %w", err)
	}
	if err := tx.Task.UpdateOneID(taskID).SetPayload(encodedPayload).Exec(ctx); err != nil {
		_ = tx.Rollback()
		return fmt.Errorf("save scan progress: %w", err)
	}
	if err := tx.ScanCheckpoint.Create().
		SetTaskID(taskID).
		SetDirectories(encodedCheckpoint).
		OnConflictColumns(scancheckpoint.FieldTaskID).
		UpdateDirectories().
		Exec(ctx); err != nil {
		_ = tx.Rollback()
		return fmt.Errorf("save scan checkpoint: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit scan checkpoint: %w", err)
	}
	return nil
}

// DeleteScanCheckpoint drops the resume queue once traversal finishes or a
// fresh walk replaces it.
func DeleteScanCheckpoint(ctx context.Context, client *ent.Client, taskID int) error {
	if _, err := client.ScanCheckpoint.Delete().Where(scancheckpoint.TaskID(taskID)).Exec(ctx); err != nil {
		return fmt.Errorf("delete scan checkpoint: %w", err)
	}
	return nil
}

// FinishScanTraversal advances the task to reconciliation and drops its queue
// in one transaction, so a crash cannot leave a reconciling task without the
// checkpoint counters that belong to it.
func FinishScanTraversal(ctx context.Context, client *ent.Client, taskID int, payload domain.ScanPayload, tasksSvc *tasks.Service) error {
	encodedPayload, err := tasks.EncodePayload(payload)
	if err != nil {
		return err
	}
	tx, err := client.Tx(ctx)
	if err != nil {
		return fmt.Errorf("begin scan traversal transaction: %w", err)
	}
	if err := tx.Task.UpdateOneID(taskID).SetPayload(encodedPayload).Exec(ctx); err != nil {
		_ = tx.Rollback()
		return fmt.Errorf("save scan progress: %w", err)
	}
	if _, err := tx.ScanCheckpoint.Delete().Where(scancheckpoint.TaskID(taskID)).Exec(ctx); err != nil {
		_ = tx.Rollback()
		return fmt.Errorf("delete scan checkpoint: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit scan traversal: %w", err)
	}
	if tasksSvc != nil {
		tasksSvc.NotifyUI()
	}
	return nil
}
