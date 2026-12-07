package logging

import (
	"fmt"
	"os"
	"path/filepath"
	"sync"
)

// FileName is the runtime log file kept under the data directory.
const FileName = "miyabi.log"

const (
	maxLogBytes    = 5 << 20
	writeQueueSize = 256
)

// Path returns the runtime log path for a data directory.
func Path(dataDir string) string {
	return filepath.Join(dataDir, FileName)
}

// Writer appends logs to a size-bounded file, rotating one backup when needed.
// Records are queued and written by a single goroutine so request handlers do
// not block on disk I/O.
type Writer struct {
	mu     sync.Mutex
	path   string
	file   *os.File
	size   int64
	queue  chan []byte
	done   chan struct{}
	closed bool
	err    error
}

func Open(dataDir string) (*Writer, error) {
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		return nil, fmt.Errorf("create log directory: %w", err)
	}
	path := Path(dataDir)
	file, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return nil, fmt.Errorf("open log file: %w", err)
	}
	info, err := file.Stat()
	if err != nil {
		_ = file.Close()
		return nil, fmt.Errorf("stat log file: %w", err)
	}
	w := &Writer{
		path:  path,
		file:  file,
		size:  info.Size(),
		queue: make(chan []byte, writeQueueSize),
		done:  make(chan struct{}),
	}
	go w.run()
	return w, nil
}

func (w *Writer) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed {
		return 0, os.ErrClosed
	}
	// slog reuses its encoding buffer after Write returns, so queue a copy.
	entry := make([]byte, len(p))
	copy(entry, p)
	w.queue <- entry
	return len(p), nil
}

func (w *Writer) run() {
	defer close(w.done)
	for p := range w.queue {
		if err := w.write(p); err != nil && w.err == nil {
			w.err = err
		}
	}
	if err := w.file.Close(); err != nil && w.err == nil {
		w.err = err
	}
	w.file = nil
}

func (w *Writer) write(p []byte) error {
	if w.size > 0 && w.size+int64(len(p)) > maxLogBytes {
		if err := w.rotate(); err != nil {
			return err
		}
	}
	n, err := w.file.Write(p)
	w.size += int64(n)
	return err
}

func (w *Writer) rotate() error {
	if err := w.file.Close(); err != nil {
		return err
	}
	backup := w.path + ".1"
	_ = os.Remove(backup)
	if err := os.Rename(w.path, backup); err != nil {
		// Keep the writer usable: reopen the original file and append to it.
		if file, reopenErr := os.OpenFile(w.path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644); reopenErr == nil {
			w.file = file
			if info, statErr := file.Stat(); statErr == nil {
				w.size = info.Size()
			}
		}
		return fmt.Errorf("rotate log file: %w", err)
	}
	file, err := os.OpenFile(w.path, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o644)
	if err != nil {
		return fmt.Errorf("reopen log file: %w", err)
	}
	w.file = file
	w.size = 0
	return nil
}

func (w *Writer) Close() error {
	w.mu.Lock()
	if !w.closed {
		w.closed = true
		close(w.queue)
	}
	w.mu.Unlock()

	<-w.done
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.err
}
