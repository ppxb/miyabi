package logging

import (
	"bytes"
	"errors"
	"os"
	"strings"
	"sync"
	"testing"
)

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
