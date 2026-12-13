package offline

import (
	"context"
	"sync"
	"time"

	"github.com/ppxb/miyabi/internal/domain"
	"github.com/ppxb/miyabi/internal/drive"
	"github.com/ppxb/miyabi/internal/ent"
	"github.com/ppxb/miyabi/internal/tasks"
)

// ErrMagnetNotFound is returned when attempting to add a magnet hash that does not belong to the movie.
var ErrMagnetNotFound = domain.E(domain.KindInvalid, "磁力链不属于当前影片，请刷新后重试", nil)

// Catalogue supplies movie metadata and magnet availability verification.
type Catalogue interface {
	CatalogueMagnetsByCode(ctx context.Context, code string) ([]domain.Magnet, error)
}

// MetadataWarmer pre-fetches metadata for a code so a later library scrape can
// reuse the cached sources instead of hitting the networks again.
type MetadataWarmer interface {
	Resolve(context.Context, domain.MovieRef) (domain.MovieMetadata, error)
}

// Library schedules scans and projects their current workflow status.
type Library interface {
	Workflows(context.Context, []*ent.Task) ([]domain.TaskInfo, error)
	EnqueueTargetedScan(ctx context.Context, tx *ent.Tx, source domain.LibrarySource, targetID string, offlineTaskID int, code string) (int, error)
}

// Service coordinates offline download submissions, remote polling, and indexing transitions.
type Service struct {
	database  *ent.Client
	catalogue Catalogue
	drive     *drive.Drive
	tasks     *tasks.Service
	library   Library
	metadata  MetadataWarmer
	// submitTimeout bounds one remote submission once it has started; the
	// caller may have gone away but the mutation must be recorded.
	submitTimeout time.Duration
	operations    offlineOperations
	now           func() time.Time
	policy        recoveryPolicy
	wake          chan struct{}
	// rootCtx bounds background metadata warmups to the service lifetime.
	rootCtx    context.Context
	rootCancel context.CancelFunc
	warmMu     sync.Mutex
	warming    map[string]bool
	warmers    sync.WaitGroup
}

// New creates a new offline download management service. metadata prewarms the
// scrape cache when a movie is added to the drive; nil disables prewarming.
func New(database *ent.Client, catalogue Catalogue, drive *drive.Drive, tasks *tasks.Service, library Library, metadata MetadataWarmer, submitTimeout time.Duration) *Service {
	rootCtx, rootCancel := context.WithCancel(context.Background())
	return &Service{
		database:  database,
		catalogue: catalogue,
		drive:     drive,
		tasks:     tasks,
		library:   library,
		metadata:  metadata,

		submitTimeout: submitTimeout,
		now:           time.Now,
		wake:          make(chan struct{}, 1),
		rootCtx:       rootCtx,
		rootCancel:    rootCancel,
		warming:       make(map[string]bool),
		policy: recoveryPolicy{
			zeroProgressTimeout: 15 * time.Minute,
			stalledTimeout:      30 * time.Minute,
			completionGrace:     60 * time.Minute,
			maxAttempts:         3,
		},
	}
}

// Close cancels in-flight metadata warmups and waits for them to finish.
func (service *Service) Close() {
	service.warmMu.Lock()
	service.rootCancel()
	service.warmMu.Unlock()
	service.warmers.Wait()
}

// Pending signals the periodic sync after a submission or control operation
// changes remote state, so progress is observed without waiting for the tick.
func (service *Service) Pending() <-chan struct{} { return service.wake }

func (service *Service) wakeSync() {
	select {
	case service.wake <- struct{}{}:
	default:
	}
}
