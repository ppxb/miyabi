package scrape

import (
	"errors"
	"testing"

	"github.com/ppxb/miyabi/internal/database"
	"github.com/ppxb/miyabi/internal/domain"
	"github.com/ppxb/miyabi/internal/ent"
	"github.com/ppxb/miyabi/internal/tasks"
)

func TestFinishedReturnsOfflineChangeOnlyForOfflineScrapes(t *testing.T) {
	service := &Service{}
	for _, tc := range []struct {
		name    string
		offline int
		want    tasks.Change
	}{
		{"ordinary scrape", 0, 0},
		{"offline scrape", 42, tasks.ChangeOffline},
	} {
		t.Run(tc.name, func(t *testing.T) {
			payload, err := tasks.EncodePayload(MetadataPayload{
				Source:        domain.LibrarySource{AccountID: "100", Directory: domain.LibraryDirectory{ID: "10"}},
				MovieID:       1,
				Code:          "ABP-001",
				OfflineTaskID: tc.offline,
			})
			if err != nil {
				t.Fatal(err)
			}
			change, err := service.Finished(t.Context(), nil, tasks.Job{ID: 1, Payload: payload}, nil)
			if err != nil || change != tc.want {
				t.Fatalf("Finished = %v, %v; want %v", change, err, tc.want)
			}
		})
	}
}

func TestFinishedFailureKeepsOfflineChangeForOfflineScrapes(t *testing.T) {
	store, err := database.Open(t.Context(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	service := &Service{}
	var changes []tasks.Change
	err = ent.WithTx(t.Context(), store.Client, func(tx *ent.Tx) error {
		for _, offline := range []int{0, 42} {
			payload, err := tasks.EncodePayload(MetadataPayload{
				Source:        domain.LibrarySource{AccountID: "100", Directory: domain.LibraryDirectory{ID: "10"}},
				MovieID:       1,
				Code:          "ABP-001",
				OfflineTaskID: offline,
			})
			if err != nil {
				return err
			}
			change, err := service.Finished(t.Context(), tx, tasks.Job{ID: 1, Payload: payload}, errors.New("scrape failed"))
			if err != nil {
				return err
			}
			changes = append(changes, change)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	want := []tasks.Change{tasks.ChangeLibrary, tasks.ChangeLibrary | tasks.ChangeOffline}
	if len(changes) != len(want) || changes[0] != want[0] || changes[1] != want[1] {
		t.Fatalf("failure changes = %v, want %v", changes, want)
	}
}
