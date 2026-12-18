package library

import (
	"testing"

	"github.com/ppxb/miyabi/internal/domain"
	"github.com/ppxb/miyabi/internal/tasks"
)

func TestScanFinishedReturnsOfflineChangeOnlyForOfflineCloudScans(t *testing.T) {
	service := &Service{}
	source := domain.LibrarySource{AccountID: "100", Directory: domain.LibraryDirectory{ID: "10"}}
	for _, tc := range []struct {
		name    string
		payload domain.ScanPayload
		want    tasks.Change
	}{
		{"local", domain.ScanPayload{Source: domain.LibrarySource{AccountID: domain.LocalAccountID}}, 0},
		{"cloud", domain.ScanPayload{Source: source}, 0},
		{"offline cloud", domain.ScanPayload{Source: source, OfflineTaskID: 7}, tasks.ChangeOffline},
	} {
		t.Run(tc.name, func(t *testing.T) {
			payload, err := tasks.EncodePayload(tc.payload)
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
