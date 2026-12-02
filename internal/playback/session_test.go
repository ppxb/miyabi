package playback

import (
	"context"
	"net/url"
	"sync"
	"testing"
	"time"

	"github.com/ppxb/miyabi/internal/domain"
	"github.com/ppxb/miyabi/internal/drive"
)

func TestCreateSessionRegistersSourcesAndRelease(t *testing.T) {
	service := &Service{sessions: make(map[string]*playSession), sessionTTL: time.Minute}
	source := domain.LibrarySource{AccountID: "100", Directory: domain.LibraryDirectory{ID: "10"}}
	result, err := service.createSession(source, 0, []mediaSpec{
		{address: "https://cdn.example/a.mp4", mediaType: "video/mp4", label: "原画"},
		{address: "https://cdn.example/master.m3u8", mediaType: "application/x-mpegurl", label: "1080p", playlist: true},
	})
	if err != nil {
		t.Fatal(err)
	}
	if result.ID == "" || len(result.Sources) != 2 {
		t.Fatalf("result = %+v", result)
	}
	if result.Sources[0].Src != "/api/play/"+result.ID+"/stream/0" || result.Sources[0].Type != "video/mp4" {
		t.Fatalf("first source = %+v", result.Sources[0])
	}
	if result.Sources[1].Src != "/api/play/"+result.ID+"/stream/1" || result.Sources[1].Type != "application/x-mpegurl" {
		t.Fatalf("second source = %+v", result.Sources[1])
	}
	if _, exists := service.sessions[result.ID]; !exists {
		t.Fatal("session not stored")
	}
	service.Release(result.ID)
	if _, exists := service.sessions[result.ID]; exists {
		t.Fatal("session not released")
	}
}

func TestRegisterDeduplicatesConcurrentPlaylistRewrites(t *testing.T) {
	session := &playSession{id: "session", byURL: make(map[string]int)}
	base, err := url.Parse("https://cdn.example/live/index.m3u8")
	if err != nil {
		t.Fatal(err)
	}
	playlist := []byte("#EXTM3U\n#EXTINF:6,\nsegment-1.ts\n#EXTINF:6,\nsegment-2.ts\n")
	var workers sync.WaitGroup
	for range 8 {
		workers.Go(func() {
			if _, err := rewritePlaylist(playlist, base, session.register); err != nil {
				t.Errorf("rewrite playlist: %v", err)
			}
		})
	}
	workers.Wait()
	if len(session.resources) != 2 || len(session.byURL) != 2 {
		t.Fatalf("resources = %d, byURL = %d, want 2 each", len(session.resources), len(session.byURL))
	}
}

func TestResourceReportsEndedSession(t *testing.T) {
	service := &Service{sessions: make(map[string]*playSession)}
	if _, _, err := service.resource("missing", 0); !domain.IsKind(err, domain.KindNotFound) {
		t.Fatalf("error = %v, want not-found", err)
	}
}

func TestResourceUsesSessionAuthorizationVersion(t *testing.T) {
	d, err := drive.NewWithClient(context.Background(), nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	service := &Service{sessions: make(map[string]*playSession), sessionTTL: time.Minute, drive: d}
	source := domain.LibrarySource{AccountID: "100", Directory: domain.LibraryDirectory{ID: "10"}}
	result, err := service.createSession(source, d.AuthorizationVersion(source.AccountID), []mediaSpec{
		{address: "https://cdn.example/a.mp4", mediaType: "video/mp4", label: "原画"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := service.resource(result.ID, 0); err != nil {
		t.Fatalf("resource with current authorization version = %v", err)
	}
	service.Release(result.ID)
}

func TestResourceRejectsChangedAuthorizationVersion(t *testing.T) {
	d, err := drive.NewWithClient(context.Background(), nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	service := &Service{sessions: make(map[string]*playSession), sessionTTL: time.Minute, drive: d}
	source := domain.LibrarySource{AccountID: "100", Directory: domain.LibraryDirectory{ID: "10"}}
	result, err := service.createSession(source, d.AuthorizationVersion(source.AccountID)+1, []mediaSpec{
		{address: "https://cdn.example/a.mp4", mediaType: "video/mp4", label: "原画"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := service.resource(result.ID, 0); !domain.IsKind(err, domain.KindNotFound) {
		t.Fatalf("resource with stale authorization version = %v, want not-found", err)
	}
	if _, exists := service.sessions[result.ID]; exists {
		t.Fatal("stale session was not released")
	}
}
