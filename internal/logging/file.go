package logging

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"
)

// FileName is the runtime log file kept under the data directory.
const FileName = "miyabi.log"

const (
	maxLogBytes = 5 << 20
	// MaxFileBytes is the size at which the active log file rotates.
	MaxFileBytes = maxLogBytes
	// BackupSuffix is appended to the active log path for the single rotated backup.
	BackupSuffix = ".1"

	writeQueueSize     = 256
	rotationRetryDelay = 30 * time.Second
)

// droppedRecords counts records dropped by this process because the async
// write queue was full. It is process-wide so diagnostics can read it without
// holding the writer.
var droppedRecords atomic.Uint64

// DroppedRecords reports how many log records were dropped while the writer
// queue was saturated.
func DroppedRecords() uint64 { return droppedRecords.Load() }

// Path returns the runtime log path for a data directory.
func Path(dataDir string) string {
	return filepath.Join(dataDir, FileName)
}

// Writer appends logs to a size-bounded file, rotating one backup when needed.
// Records are queued and written by a single goroutine so request handlers do
// not block on disk I/O.
type Writer struct {
	mu      sync.Mutex
	queue   chan []byte
	done    chan struct{}
	closed  bool
	dropped uint64

	// Only the background writer touches the file after Open returns.
	path          string
	file          *os.File
	size          int64
	retryRotation time.Time
	err           error
}

func Open(dataDir string) (*Writer, error) {
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		return nil, fmt.Errorf("create log directory: %w", err)
	}
	w := &Writer{
		path:  Path(dataDir),
		queue: make(chan []byte, writeQueueSize),
		done:  make(chan struct{}),
	}
	if err := w.openFile(); err != nil {
		return nil, err
	}
	go w.run()
	return w, nil
}

func (w *Writer) openFile() error {
	file, err := os.OpenFile(w.path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return fmt.Errorf("open log file: %w", err)
	}
	info, err := file.Stat()
	if err != nil {
		_ = file.Close()
		return fmt.Errorf("stat log file: %w", err)
	}
	w.file, w.size = file, info.Size()
	return nil
}

func (w *Writer) closeFile() error {
	if w.file == nil {
		return nil
	}
	file := w.file
	w.file = nil
	return file.Close()
}

// Write drops incoming records when the queue is full. Close reports the count.
func (w *Writer) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed {
		return 0, os.ErrClosed
	}
	// All senders hold mu, so a free slot stays available until this send.
	// Check before cloning slog's buffer to avoid allocations during overload.
	if len(w.queue) == cap(w.queue) {
		w.dropped++
		droppedRecords.Add(1)
		return len(p), nil
	}
	w.queue <- bytes.Clone(p)
	return len(p), nil
}

func (w *Writer) run() {
	defer close(w.done)
	for p := range w.queue {
		if err := w.write(p); err != nil && w.err == nil {
			w.err = err
		}
	}
	if err := w.closeFile(); err != nil && w.err == nil {
		w.err = err
	}
	// Closing the queue publishes the final count to this goroutine.
	if w.dropped > 0 {
		w.err = errors.Join(w.err, fmt.Errorf("log queue full: dropped %d records", w.dropped))
	}
}

func (w *Writer) write(p []byte) error {
	if w.file == nil {
		if err := w.openFile(); err != nil {
			return err
		}
	}
	var rotationErr error
	if w.size > 0 && w.size+int64(len(p)) > maxLogBytes && !time.Now().Before(w.retryRotation) {
		rotationErr = w.rotate()
		if w.file == nil {
			return rotationErr
		}
	}
	n, err := w.file.Write(p)
	w.size += int64(n)
	if err != nil {
		return errors.Join(rotationErr, err)
	}
	return rotationErr
}

func (w *Writer) rotate() error {
	err := w.closeFile()
	if err == nil {
		err = os.Rename(w.path, w.path+BackupSuffix)
	}
	if err != nil {
		w.retryRotation = time.Now().Add(rotationRetryDelay)
		err = fmt.Errorf("rotate log file: %w", err)
	}
	// Append to the original on failure or create the new log on success.
	return errors.Join(err, w.openFile())
}

func (w *Writer) Close() error {
	w.mu.Lock()
	if !w.closed {
		w.closed = true
		close(w.queue)
	}
	w.mu.Unlock()

	<-w.done
	return w.err
}
