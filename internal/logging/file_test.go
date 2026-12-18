package logging

import (
	"bytes"
	"errors"
	"os"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestWriterFullQueueDropsNewRecordsWithoutWaiting(t *testing.T) {
	// Hold the consumer until the producer returns, independent of disk speed.
	w := &Writer{path: Path(t.TempDir()), queue: make(chan []byte, 1), done: make(chan struct{})}
	before := DroppedRecords()
	first := []byte("first\n")
	if _, err := w.Write(first); err != nil {
		t.Fatal(err)
	}
	first[0] = 'X'
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		for range 2 {
			if n, err := w.Write([]byte("extra\n")); err != nil || n != 6 {
				t.Errorf("saturated write = %d, %v", n, err)
			}
		}
	}()
	select {
	case <-finished:
	case <-time.After(time.Second):
		t.Error("producer waited for the consumer")
	}
	go w.run()
	<-finished
	for range 2 {
		if err := w.Close(); err == nil || !strings.Contains(err.Error(), "dropped 2 records") {
			t.Fatalf("close did not report dropped records: %v", err)
		}
	}
	if got := DroppedRecords() - before; got != 2 {
		t.Fatalf("DroppedRecords delta = %d, want 2", got)
	}
	if got, err := os.ReadFile(w.path); err != nil || string(got) != "first\n" {
		t.Fatalf("queued record = %q, %v", got, err)
	}
}

func TestWriterRotationFailureAppendsAndBacksOff(t *testing.T) {
	w := &Writer{path: Path(t.TempDir())}
	t.Cleanup(func() { _ = w.closeFile() })
	if err := os.Mkdir(w.path+".1", 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(w.path, bytes.Repeat([]byte("x"), maxLogBytes), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := w.openFile(); err != nil {
		t.Fatal(err)
	}
	if err := w.write([]byte("first\n")); err == nil || !w.retryRotation.After(time.Now()) {
		t.Fatalf("expected rotation error and backoff, got %v", err)
	}
	if err := w.write([]byte("second\n")); err != nil {
		t.Fatalf("write during backoff: %v", err)
	}
	got, err := os.ReadFile(w.path)
	if err != nil || !bytes.HasSuffix(got, []byte("first\nsecond\n")) || int64(len(got)) != w.size {
		t.Fatalf("fallback append: bytes=%d size=%d err=%v", len(got), w.size, err)
	}
}

func TestWriterRetriesOpenAfterRotationFailure(t *testing.T) {
	w := &Writer{path: Path(t.TempDir())}
	t.Cleanup(func() { _ = w.closeFile() })
	if err := w.openFile(); err != nil {
		t.Fatal(err)
	}
	// Point rotation at an unavailable directory, then restore the path.
	path := w.path
	w.path = Path(path)
	w.size = maxLogBytes
	if err := w.write([]byte("unavailable\n")); err == nil || w.file != nil {
		t.Fatalf("failed reopen retained a file handle: %v", err)
	}
	w.path = path
	if err := w.write([]byte("recovered\n")); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(path); err != nil || string(got) != "recovered\n" || w.size != int64(len(got)) {
		t.Fatalf("recovered log = %q, size=%d err=%v", got, w.size, err)
	}
}

func TestWriterDrainsQueueOnClose(t *testing.T) {
	dir := t.TempDir()
	w, err := Open(dir)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	lines := []string{"first\n", "second\n", "third\n"}
	for _, line := range lines {
		if _, err := w.Write([]byte(line)); err != nil {
			t.Fatalf("write: %v", err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
	content, err := os.ReadFile(Path(dir))
	if err != nil {
		t.Fatalf("read log: %v", err)
	}
	if got, want := string(content), strings.Join(lines, ""); got != want {
		t.Fatalf("log content = %q, want %q", got, want)
	}
}

func TestWriterRejectsWritesAfterClose(t *testing.T) {
	dir := t.TempDir()
	w, err := Open(dir)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	if err := w.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
	if _, err := w.Write([]byte("late\n")); !errors.Is(err, os.ErrClosed) {
		t.Fatalf("write after close = %v, want os.ErrClosed", err)
	}
}

func TestWriterConcurrentWritesDrainOnClose(t *testing.T) {
	dir := t.TempDir()
	w, err := Open(dir)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	const workers, writesPerWorker = 8, 32
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < writesPerWorker; j++ {
				if _, err := w.Write([]byte("line\n")); err != nil {
					t.Errorf("write: %v", err)
					return
				}
			}
		}()
	}
	wg.Wait()
	if err := w.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
	content, err := os.ReadFile(Path(dir))
	if err != nil {
		t.Fatalf("read log: %v", err)
	}
	if got, want := strings.Count(string(content), "\n"), workers*writesPerWorker; got != want {
		t.Fatalf("log lines = %d, want %d", got, want)
	}
}

func TestWriterRotatesOnSizeLimit(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(Path(dir)+".1", []byte("previous backup\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	w, err := Open(dir)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	if _, err := w.Write(bytes.Repeat([]byte("x"), maxLogBytes)); err != nil {
		t.Fatalf("write large: %v", err)
	}
	if _, err := w.Write([]byte("after\n")); err != nil {
		t.Fatalf("write after rotate: %v", err)
	}
	if err := w.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
	backup, err := os.ReadFile(Path(dir) + ".1")
	if err != nil {
		t.Fatalf("read backup: %v", err)
	}
	if len(backup) != maxLogBytes {
		t.Fatalf("backup size = %d, want %d", len(backup), maxLogBytes)
	}
	content, err := os.ReadFile(Path(dir))
	if err != nil {
		t.Fatalf("read log: %v", err)
	}
	if string(content) != "after\n" {
		t.Fatalf("log content = %q, want %q", string(content), "after\n")
	}
}
