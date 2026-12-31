package playback

import (
	"context"
	dbsql "database/sql"
	"errors"
	"fmt"
	"math"
	"time"

	"entgo.io/ent/dialect/sql"
	"github.com/google/uuid"
	"github.com/ppxb/miyabi/internal/database"
	"github.com/ppxb/miyabi/internal/domain"
	"github.com/ppxb/miyabi/internal/drive"
	"github.com/ppxb/miyabi/internal/ent"
	"github.com/ppxb/miyabi/internal/ent/actor"
	"github.com/ppxb/miyabi/internal/ent/file"
	"github.com/ppxb/miyabi/internal/ent/movie"
	"github.com/ppxb/miyabi/internal/ent/panaccount"
	"github.com/ppxb/miyabi/internal/ent/panmount"
	"github.com/ppxb/miyabi/internal/ent/predicate"
	"github.com/ppxb/miyabi/internal/ent/watchhistory"
	"github.com/ppxb/miyabi/internal/movieflags"
)

const HistoryPageSize = 20

// Resume returns the last saved progress for a movie, if any.
func (service *Service) Resume(ctx context.Context, movieID int) (*domain.WatchResume, error) {
	record, err := service.database.WatchHistory.Query().
		Where(watchhistory.MovieIDEQ(movieID)).
		Select(watchhistory.FieldFileID, watchhistory.FieldPosition, watchhistory.FieldDuration, watchhistory.FieldSettings).
		Only(ctx)
	if err != nil {
		if ent.IsNotFound(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("read watch history: %w", err)
	}
	settings := record.Settings
	return &domain.WatchResume{
		FileID:   record.FileID,
		Position: record.Position,
		Duration: record.Duration,
		Settings: settings,
	}, nil
}

// SaveProgress validates the file and upserts the movie's playback progress and
// the extensible playback settings (speed, rendition, ...). A nil settings keeps
// whatever was stored before.
func (service *Service) SaveProgress(ctx context.Context, movieID int, fileID string, position, duration float64, settings *domain.PlaybackSettings, versions ...domain.PlaybackProgressVersion) error {
	if movieID <= 0 || fileID == "" || position < 0 || duration <= 0 ||
		math.IsNaN(position) || math.IsInf(position, 0) || math.IsNaN(duration) || math.IsInf(duration, 0) {
		return domain.E(domain.KindInvalid, "观看进度无效", nil)
	}
	position = math.Min(position, duration)
	now := time.Now().UTC()
	var version domain.PlaybackProgressVersion
	if len(versions) > 0 {
		version = versions[0]
		generation, err := uuid.Parse(version.Generation)
		if err != nil || generation.Version() != 7 || version.Sequence < 1 || version.Sequence > 9007199254740991 {
			return domain.E(domain.KindInvalid, "播放进度版本无效", nil)
		}
		version.Generation = generation.String()
	}

	// Merge and upsert in one transaction so a concurrent save cannot interleave
	// between reading the stored settings and writing the merged blob.
	tx, err := service.database.Tx(ctx)
	if err != nil {
		return fmt.Errorf("begin watch progress transaction: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	query := tx.File.Query().Where(file.MovieIDEQ(movieID)).Select(file.FieldAccountID, file.FieldFileID)
	record, err := database.ReferencedFile(ctx, query, fileID)
	if ent.IsNotFound(err) {
		return domain.E(domain.KindNotFound, "播放文件不存在", nil)
	}
	if err != nil {
		return fmt.Errorf("check playback file: %w", err)
	}
	fileID = domain.FileReference(record.AccountID, record.FileID)

	var merged *domain.PlaybackSettings
	if settings != nil {
		existing, err := existingSettingsTx(ctx, tx, movieID)
		if err != nil {
			return err
		}
		merged = mergePlaybackSettings(existing, settings)
	}
	create := tx.WatchHistory.Create().
		SetMovieID(movieID).SetFileID(fileID).SetPosition(position).SetDuration(duration).SetWatchedAt(now).
		SetProgressGeneration(version.Generation).SetProgressSequence(version.Sequence)
	if merged != nil {
		create.SetSettings(merged)
	}
	// Compare in the upsert itself: a late heartbeat must not overwrite a
	// pagehide snapshot, even after the proxy playback session was released.
	newer := sql.Or(
		sql.LT(watchhistory.FieldProgressGeneration, version.Generation),
		sql.And(sql.EQ(watchhistory.FieldProgressGeneration, version.Generation),
			sql.LT(watchhistory.FieldProgressSequence, version.Sequence)),
	)
	if version.Generation == "" {
		// Old clients can still save untouched history, but cannot overwrite
		// a versioned snapshot whose ordering they cannot express.
		newer = sql.EQ(watchhistory.FieldProgressGeneration, "")
	}
	if err := create.OnConflict(sql.ConflictColumns(watchhistory.FieldMovieID), sql.UpdateWhere(newer)).
		Update(func(update *ent.WatchHistoryUpsert) {
			update.SetFileID(fileID).SetPosition(position).SetDuration(duration).SetWatchedAt(now)
			update.SetProgressGeneration(version.Generation).SetProgressSequence(version.Sequence)
			if merged != nil {
				update.SetSettings(merged)
			}
		}).Exec(ctx); err != nil && !errors.Is(err, dbsql.ErrNoRows) {
		return fmt.Errorf("save watch progress: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit watch progress: %w", err)
	}
	return nil
}

// existingSettingsTx reads the stored settings blob for a movie within tx.
func existingSettingsTx(ctx context.Context, tx *ent.Tx, movieID int) (*domain.PlaybackSettings, error) {
	record, err := tx.WatchHistory.Query().
		Where(watchhistory.MovieIDEQ(movieID)).
		Select(watchhistory.FieldSettings).Only(ctx)
	if err != nil {
		if ent.IsNotFound(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("read playback settings: %w", err)
	}
	return record.Settings, nil
}

// mergePlaybackSettings overlays the provided fields onto the stored ones so a
// partial update never clears a preference it did not mention. This keeps the
// single settings blob additive as new preferences (audio tracks, subtitles,
// ...) are introduced.
func mergePlaybackSettings(base, incoming *domain.PlaybackSettings) *domain.PlaybackSettings {
	if base == nil {
		return incoming
	}
	merged := *base
	if incoming.Rate > 0 {
		merged.Rate = incoming.Rate
	}
	if incoming.Quality != "" {
		merged.Quality = incoming.Quality
	}
	if incoming.Subtitle != "" {
		merged.Subtitle = incoming.Subtitle
	}
	if incoming.SubtitleOffset != nil {
		merged.SubtitleOffset = incoming.SubtitleOffset
	}
	return &merged
}

// History lists watched movies newest first.
func (service *Service) History(ctx context.Context, page int) (domain.WatchHistoryPage, error) {
	result := domain.WatchHistoryPage{Items: []domain.WatchHistoryItem{}, Page: page, Limit: HistoryPageSize}
	preds := []predicate.WatchHistory{watchhistory.HasMovie()}
	var fileScope predicate.File
	if service.fileScope != nil {
		scope, err := service.fileScope(ctx)
		if err != nil {
			return result, fmt.Errorf("resolve library scope: %w", err)
		}
		if scope != nil {
			fileScope = scope
			preds = append(preds, watchhistory.HasMovieWith(movie.HasFilesWith(scope)))
		}
	}
	query := service.database.WatchHistory.Query().Where(preds...)
	total, err := query.Clone().Count(ctx)
	if err != nil {
		return result, fmt.Errorf("count watch history: %w", err)
	}
	result.Total = total
	if total == 0 {
		return result, nil
	}
	records, err := query.
		Order(ent.Desc(watchhistory.FieldWatchedAt), ent.Desc(watchhistory.FieldID)).
		Offset((page - 1) * HistoryPageSize).Limit(HistoryPageSize).All(ctx)
	if err != nil {
		return result, fmt.Errorf("list watch history: %w", err)
	}
	if len(records) == 0 {
		return result, nil
	}
	ids := make([]int, 0, len(records))
	for _, record := range records {
		ids = append(ids, record.MovieID)
	}
	movies, err := service.database.Movie.Query().Where(movie.IDIn(ids...)).
		Select(movie.FieldID, movie.FieldCode, movie.FieldTitle, movie.FieldCover, movie.FieldPoster, movie.FieldRating10, movie.FieldFavorite).
		WithActors(func(query *ent.ActorQuery) {
			query.Select(actor.FieldProvider, actor.FieldSourceID, actor.FieldName)
		}).All(ctx)
	if err != nil {
		return result, fmt.Errorf("read history movies: %w", err)
	}
	byID := make(map[int]*ent.Movie, len(movies))
	for _, item := range movies {
		byID[item.ID] = item
	}
	accounts, err := service.database.PanAccount.Query().
		Select(panaccount.FieldAccountID, panaccount.FieldProvider).All(ctx)
	if err != nil {
		return result, fmt.Errorf("read history accounts: %w", err)
	}
	providers := make(map[string]string, len(accounts))
	for _, account := range accounts {
		provider := account.Provider
		if provider == "" {
			provider = drive.Provider115
		}
		providers[account.AccountID] = provider
	}
	mounts, err := service.database.PanMount.Query().
		Select(panmount.FieldAccountID, panmount.FieldDirectoryID).All(ctx)
	if err != nil {
		return result, fmt.Errorf("read history mounts: %w", err)
	}
	mounted := make(map[[2]string]bool, len(mounts))
	for _, mount := range mounts {
		mounted[[2]string{mount.AccountID, mount.DirectoryID}] = true
	}
	var flagScope []predicate.File
	if fileScope != nil {
		flagScope = []predicate.File{fileScope}
	}
	flags, err := movieflags.Load(ctx, service.database, ids, providers, mounted, flagScope...)
	if err != nil {
		return result, err
	}
	for _, record := range records {
		item, ok := byID[record.MovieID]
		if !ok {
			continue
		}
		actors := make([]domain.Actor, 0, len(item.Edges.Actors))
		for _, person := range item.Edges.Actors {
			actors = append(actors, domain.Actor{Provider: person.Provider, ID: person.SourceID, Name: person.Name})
		}
		result.Items = append(result.Items, domain.WatchHistoryItem{
			MovieID: item.ID, Code: item.Code, Title: item.Title, Cover: item.Cover, Poster: item.Poster,
			Rating: item.Rating10, Favorite: item.Favorite,
			Actors: actors, Source: flags.Source[record.MovieID], FileSources: flags.Sources[record.MovieID], HasSubtitle: flags.HasSubtitle[record.MovieID],
			WatchedAt: record.WatchedAt, Position: record.Position, Duration: record.Duration,
		})
	}
	return result, nil
}

// DeleteHistory deletes the watch history entry of one movie.
func (service *Service) DeleteHistory(ctx context.Context, movieID int) (int, error) {
	count, err := service.database.WatchHistory.Delete().
		Where(watchhistory.MovieIDEQ(movieID)).
		Exec(ctx)
	if err != nil {
		return 0, fmt.Errorf("delete watch history: %w", err)
	}
	return count, nil
}

// ClearHistory deletes all history entries.
func (service *Service) ClearHistory(ctx context.Context) (int, error) {
	count, err := service.database.WatchHistory.Delete().Exec(ctx)
	if err != nil {
		return 0, fmt.Errorf("clear watch history: %w", err)
	}
	return count, nil
}
