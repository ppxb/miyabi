package drive

import (
	"errors"
	"testing"

	"github.com/ppxb/miyabi/internal/domain"
)

func TestOpenSourceRejectsMismatchedDirectory(t *testing.T) {
	d, _ := mountedTestDrive(t)
	mismatched := domain.LibrarySource{
		AccountID: testSource.AccountID,
		Directory: domain.LibraryDirectory{ID: "99", Name: "Other", Path: "/Other"},
	}
	if _, err := d.OpenSource(t.Context(), mismatched); !errors.Is(err, ErrSourceChanged) {
		t.Fatalf("open mismatched source = %v, want ErrSourceChanged", err)
	}
}

func TestOpenFileSourceVerifiesMountedRoot(t *testing.T) {
	d, _ := mountedTestDrive(t)
	sess, source, err := d.OpenFileSource(t.Context(), testSource.AccountID, testSource.Directory.ID)
	if err != nil {
		t.Fatal(err)
	}
	if source.Directory.ID != testSource.Directory.ID || sess.Source().AccountID != testSource.AccountID {
		t.Fatalf("source = %+v", source)
	}
	if _, _, err := d.OpenFileSource(t.Context(), testSource.AccountID, "99"); !errors.Is(err, ErrSourceChanged) {
		t.Fatalf("mismatched root = %v, want ErrSourceChanged", err)
	}
	if _, _, err := d.OpenFileSource(t.Context(), "missing", testSource.Directory.ID); !errors.Is(err, ErrSourceChanged) {
		t.Fatalf("missing account = %v, want ErrSourceChanged", err)
	}
}
