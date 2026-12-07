package scan

import (
	"context"
	"errors"
	"io/fs"
	"path/filepath"
	"testing"

	"github.com/ppxb/miyabi/internal/database"
	"github.com/ppxb/miyabi/internal/domain"
	"github.com/ppxb/miyabi/internal/ent"
)

func TestDecodeCheckpointRestartsOnCorruptData(t *testing.T) {
	valid := []Directory{{ID: "a", Path: "/a"}, {ID: "b", Path: "/b"}}
	body, err := encodeCheckpoint(valid)
	if err != nil {
		t.Fatal(err)
	}
	got := decodeCheckpoint(t.Context(), body)
	if len(got) != 2 || got[0].ID != "a" || got[1].ID != "b" {
		t.Fatalf("resumed directories = %+v", got)
	}
	if got := decodeCheckpoint(t.Context(), nil); got != nil {
		t.Fatalf("empty checkpoint = %+v, want nil", got)
	}
	// Truncated or non-gzip data must restart rather than resume a partial
	// list that would skip directories.
	for _, corrupt := range [][]byte{[]byte("{not gzip"), body[:len(body)/2]} {
		if got := decodeCheckpoint(t.Context(), corrupt); got != nil {
			t.Fatalf("corrupt checkpoint %q resumed %+v, want restart", corrupt, got)
		}
	}
}

func TestWalkSurfacesResumeCodeLookupErrors(t *testing.T) {
	store, err := database.Open(t.Context(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	failure := errors.New("code lookup failed")
	store.Client.Intercept(ent.InterceptFunc(func(next ent.Querier) ent.Querier {
		return ent.QuerierFunc(func(ctx context.Context, query ent.Query) (ent.Value, error) {
			if _, ok := query.(*ent.MovieQuery); ok {
				return nil, failure
			}
			return next.Query(ctx, query)
		})
	}))
	run := &scanRun{scanner: &Scanner{db: store.Client}, payload: &domain.ScanPayload{ScanID: "scan"}}
	err = run.walk(t.Context(), Directory{ID: "root", Path: "/Movies"}, true)
	if !errors.Is(err, failure) {
		t.Fatalf("walk error = %v, want %v", err, failure)
	}
}

func TestIdentifyMediaSurfacesSTRMReadErrors(t *testing.T) {
	root := t.TempDir()
	media := localMedia{path: filepath.Join(root, "ABP-001.strm"), name: "ABP-001.strm"}
	if err := identifyMedia(root, &media); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("identifyMedia error = %v, want missing file", err)
	}
}
