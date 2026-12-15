package playback

import (
	"context"
	"sync"
	"time"

	"github.com/ppxb/miyabi/internal/domain"
	"github.com/ppxb/miyabi/internal/drive"
	"github.com/ppxb/miyabi/internal/ent"
	"github.com/ppxb/miyabi/internal/ent/predicate"
)

type MediaSource struct {
	Src   string `json:"src"`
	Type  string `json:"type"`
	Label string `json:"label"`
}

type Playback struct {
	ProgressGeneration string               `json:"progress_generation,omitempty"`
	ID                 string               `json:"id"`
	FileID             string               `json:"file_id"`
	Sources            []MediaSource        `json:"sources"`
	Source             domain.LibrarySource `json:"source"`
	Resume             *domain.WatchResume  `json:"resume,omitempty"`
}

// Service manages playback sessions and stream proxying.
type Service struct {
	database *ent.Client
	drive    *drive.Drive
	mu       sync.Mutex
	sessions map[string]*playSession
	// sessionTTL releases sessions abandoned by a closed tab.
	sessionTTL time.Duration
	// localRoots lists the configured local source directories, used to turn an
	// indexed relative path back into an absolute path for local playback.
	localRoots func(context.Context) ([]string, error)
	// fileScope restricts watch history to movies in the visible library sources.
	fileScope func(context.Context) (predicate.File, error)
}

func New(database *ent.Client, d *drive.Drive, sessionTTL time.Duration, localRoots func(context.Context) ([]string, error)) *Service {
	return &Service{
		database:   database,
		drive:      d,
		sessions:   make(map[string]*playSession),
		sessionTTL: sessionTTL,
		localRoots: localRoots,
	}
}

// SetFileScope binds the library file scope so watch history hides movies from
// sources that are currently unavailable. Call during startup; nil disables
// scoping.
func (service *Service) SetFileScope(scope func(context.Context) (predicate.File, error)) {
	service.fileScope = scope
}

func (service *Service) Close() {
	service.mu.Lock()
	defer service.mu.Unlock()
	for id, session := range service.sessions {
		session.timer.Stop()
		session.cancel()
		delete(service.sessions, id)
	}
}
