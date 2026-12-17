package scan

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"

	"github.com/ppxb/miyabi/internal/codeid"
	"github.com/ppxb/miyabi/internal/domain"
	"github.com/ppxb/miyabi/internal/ent"
	"github.com/ppxb/miyabi/internal/ent/file"
	"github.com/ppxb/miyabi/internal/ent/movie"
	"github.com/ppxb/miyabi/internal/ent/predicate"
	"github.com/ppxb/miyabi/internal/export"
	mediaimage "github.com/ppxb/miyabi/internal/image"
	"github.com/ppxb/miyabi/internal/library/scrape"
	"github.com/ppxb/miyabi/internal/nfo"
)

const localScanBatchSize = 32

type localMedia struct {
	path, name, code                string
	size                            int64
	nfoPath, posterPath, fanartPath string
	subPaths                        []string
	rel, fileID                     string
	signature                       string // sidecar fingerprint of the last applied import
	linked                          bool   // fileID was read from a Miyabi .strm URL
	fanartFailed                    bool   // fanart exists but could not be read, so the import must retry
	document                        *nfo.Movie
	artwork                         mediaimage.Artwork
}

// sidecarSignature fingerprints the NFO and artwork sidecars a local import
// consumes. Size and modification time let a rescan skip reading and
// re-encoding files that have not changed; the paths keep replacing one
// sidecar with another detectable.
func sidecarSignature(media *localMedia) string {
	return strings.Join([]string{
		sidecarStamp(media.nfoPath),
		sidecarStamp(media.posterPath),
		sidecarStamp(media.fanartPath),
	}, "\x00")
}

func sidecarStamp(path string) string {
	if path == "" {
		return "-"
	}
	info, err := os.Stat(path)
	if err != nil {
		// An unstattable sidecar never matches a recorded signature, so the
		// import retries and reports the read error.
		return "?"
	}
	return fmt.Sprintf("%s:%d:%d", path, info.Size(), info.ModTime().UnixNano())
}

// sidecarsApplied reports whether every sidecar that exists was imported. A
// failure leaves the fingerprint unset so the next scan retries.
func sidecarsApplied(media *localMedia, hasImages bool) bool {
	if media.nfoPath != "" && media.document == nil {
		return false
	}
	if media.fanartFailed {
		return false
	}
	if hasImages && media.posterPath != "" && media.artwork == (mediaimage.Artwork{}) {
		return false
	}
	return true
}

// identifyMedia derives the file identity; a Miyabi .strm names the file it plays.
func identifyMedia(rootDir string, media *localMedia) error {
	if domain.IsSTRM(media.name) {
		body, err := os.ReadFile(media.path)
		if err != nil {
			return fmt.Errorf("read local .strm %s: %w", media.path, err)
		}
		media.fileID = export.ParseSTRMFileID(string(body))
		media.linked = media.fileID != ""
	}
	rel, err := filepath.Rel(rootDir, media.path)
	if err != nil {
		return fmt.Errorf("compute relative path for %s: %w", media.path, err)
	}
	media.rel = rel
	if media.fileID == "" {
		// Scan normalizes the root first, so the absolute path distinguishes
		// identical relative names in different libraries without aliasing rescans.
		hash := sha256.Sum256([]byte(media.path))
		media.fileID = domain.LocalFileIDPrefix + hex.EncodeToString(hash[:16])
	}
	return nil
}

// Resolve a whole batch both before preparing sidecars and inside the write
// transaction. A nil entry marks an ambiguous legacy link or a scoped link
// whose source is missing. Neither may be rebound to another account.
func localImportFiles(ctx context.Context, query *ent.FileQuery, batch []localMedia) (map[string]*ent.File, error) {
	filters := make([]predicate.File, 0, len(batch))
	files := make(map[string]*ent.File, len(batch))
	var legacy []string
	for _, media := range batch {
		account, id := domain.ParseFileReference(media.fileID)
		if account == "" {
			legacy = append(legacy, id)
			continue
		}
		filters = append(filters, file.And(file.AccountIDEQ(account), file.FileIDEQ(id)))
		if account != domain.LocalAccountID {
			files[media.fileID] = nil
		}
	}
	if len(legacy) > 0 {
		filters = append(filters, file.FileIDIn(legacy...))
	}
	if len(filters) == 0 {
		return files, nil
	}
	records, err := query.Where(file.Or(filters...)).All(ctx)
	if err != nil {
		return nil, err
	}
	byID := make(map[string]*ent.File, len(records))
	for _, record := range records {
		files[domain.FileReference(record.AccountID, record.FileID)] = record
		if _, seen := byID[record.FileID]; seen {
			byID[record.FileID] = nil
		} else {
			byID[record.FileID] = record
		}
	}
	for _, id := range legacy {
		if record, ok := byID[id]; ok {
			files[id] = record
		}
	}
	return files, nil
}

// importDecisions finds the files whose sidecar preparation can be skipped
// before the batch transaction: Miyabi's own exports of completed movies with
// cached artwork, and files whose sidecars and cached artwork match what the
// previous import applied. Importing them again would only rewrite unchanged
// metadata and re-encode the exported JPEGs into new cache entries.
func (s *LocalScanner) importDecisions(ctx context.Context, batch []localMedia) (settled, unchanged map[string]bool, err error) {
	existing, err := localImportFiles(ctx, s.db.File.Query().WithMovie(), batch)
	if err != nil {
		return nil, nil, fmt.Errorf("find local import state: %w", err)
	}
	settled = make(map[string]bool, len(existing))
	unchanged = make(map[string]bool, len(existing))
	for i := range batch {
		media := &batch[i]
		record := existing[media.fileID]
		if record == nil || record.Edges.Movie == nil {
			continue
		}
		if media.linked && s.images != nil && record.Edges.Movie.ScrapeStatus == movie.ScrapeStatusDone {
			// Artwork outside the cache, or missing from it, is restored by the import.
			if cached, err := s.images.Exists(scrape.MovieArtwork(record.Edges.Movie)); err == nil && cached {
				settled[media.fileID] = true
				continue
			}
		}
		// Manual corrections override sidecars, so decoding them is wasted work.
		if record.Edges.Movie.ManualCode != "" {
			unchanged[media.fileID] = true
			continue
		}
		if record.SidecarSignature != media.signature || sidecarFactsChanged(media, record) {
			continue
		}
		if media.posterPath != "" && s.images != nil {
			if cached, err := s.images.Exists(scrape.MovieArtwork(record.Edges.Movie)); err != nil || !cached {
				continue
			}
		}
		unchanged[media.fileID] = true
	}
	return settled, unchanged, nil
}

// sidecarFactsChanged reports whether a file row still describes the local
// file. Rows for the file a .strm plays are refreshed from the cloud, not the
// local walk.
func sidecarFactsChanged(media *localMedia, record *ent.File) bool {
	referencesLocal := media.linked && strings.HasPrefix(media.fileID, domain.LocalFileIDPrefix)
	if record.AccountID != domain.LocalAccountID || referencesLocal {
		return false
	}
	return record.Name != media.name || record.Size != media.size || record.Path != media.path
}

// Prepare sidecars and artwork before taking SQLite's writer lock. Only one
// bounded batch is prepared at a time; decoded images are not kept in memory.
func (s *LocalScanner) prepareMedia(ctx context.Context, media *localMedia) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if media.nfoPath != "" {
		body, err := os.ReadFile(media.nfoPath)
		if err != nil {
			slog.WarnContext(ctx, "failed to read local NFO", "path", media.nfoPath, "error", err)
		} else if doc, err := nfo.Decode(body); err != nil {
			slog.WarnContext(ctx, "failed to decode local NFO", "path", media.nfoPath, "error", err)
		} else {
			doc.Code = codeid.Normalize(doc.Code)
			if doc.Code == "" {
				doc.Code = media.code
			}
			media.document = &doc
		}
	}
	if s.images != nil && media.posterPath != "" {
		poster, err := os.ReadFile(media.posterPath)
		if err != nil {
			slog.WarnContext(ctx, "failed to read local poster", "path", media.posterPath, "error", err)
		} else if len(poster) == 0 {
			slog.WarnContext(ctx, "local poster is empty", "path", media.posterPath)
		} else {
			var fanart []byte
			if media.fanartPath != "" {
				read, readErr := os.ReadFile(media.fanartPath)
				if readErr != nil {
					// The poster fallback below keeps the artwork behavior, but an
					// unreadable sidecar must leave the fingerprint unset to retry.
					slog.WarnContext(ctx, "failed to read local fanart", "path", media.fanartPath, "error", readErr)
					media.fanartFailed = true
				} else {
					fanart = read
				}
			}
			var artwork mediaimage.Artwork
			var restoreErr error
			if len(fanart) > 0 {
				artwork, restoreErr = s.images.Restore(poster, fanart)
			} else {
				artwork, restoreErr = s.images.Restore(poster, poster)
			}
			if restoreErr != nil {
				slog.WarnContext(ctx, "failed to restore local artwork",
					"poster", media.posterPath, "fanart", media.fanartPath, "error", restoreErr)
			} else {
				media.artwork = artwork
			}
		}
	}
	return ctx.Err()
}

func (s *LocalScanner) ingestBatch(ctx context.Context, rootDir string, batch []localMedia, result *LocalScanResult) error {
	codes := make([]string, len(batch))
	for i := range batch {
		if err := identifyMedia(rootDir, &batch[i]); err != nil {
			return err
		}
		codes[i] = batch[i].code
		batch[i].signature = sidecarSignature(&batch[i])
	}
	settled, unchanged, err := s.importDecisions(ctx, batch)
	if err != nil {
		return err
	}
	if s.images != nil {
		for _, media := range batch {
			if media.posterPath != "" && !settled[media.fileID] && !unchanged[media.fileID] {
				if err := s.images.RLockArtwork(ctx); err != nil {
					return err
				}
				defer s.images.RUnlockArtwork()
				break
			}
		}
	}
	for i := range batch {
		if settled[batch[i].fileID] || unchanged[batch[i].fileID] {
			continue
		}
		if err := s.prepareMedia(ctx, &batch[i]); err != nil {
			return fmt.Errorf("prepare %s: %w", batch[i].path, err)
		}
	}
	var added, nfoRead int
	err = ent.WithTx(ctx, s.db, func(tx *ent.Tx) error {
		files, err := localImportFiles(ctx, tx.File.Query(), batch)
		if err != nil {
			return err
		}
		var associatedIDs []int
		for _, media := range batch {
			if record := files[media.fileID]; record != nil && record.MovieID != nil {
				associatedIDs = append(associatedIDs, *record.MovieID)
			}
		}
		matcher, err := loadMovieMatcher(ctx, tx, codes, associatedIDs...)
		if err != nil {
			return err
		}
		manualMovies := make(map[int]bool)
		var movieIDs []int
		seenMovies := make(map[int]bool)
		for _, group := range matcher {
			for _, record := range group {
				manualMovies[record.ID] = record.ManualCode != ""
				if !seenMovies[record.ID] {
					seenMovies[record.ID] = true
					movieIDs = append(movieIDs, record.ID)
				}
			}
		}
		subtitles, err := loadLocalSubtitleIndex(ctx, tx, movieIDs)
		if err != nil {
			return err
		}
		directories := make(map[string]bool)
		for _, media := range batch {
			if err := ctx.Err(); err != nil {
				return err
			}
			existing, matched := files[media.fileID]
			if matched && existing == nil {
				slog.WarnContext(ctx, "skip STRM with missing or ambiguous file reference", "name", media.name)
				continue
			}
			// A .strm exported for a local file names that file's row; it must not
			// move the row onto the .strm, or local playback reads the .strm instead.
			referencesLocal := media.linked && strings.HasPrefix(media.fileID, domain.LocalFileIDPrefix)
			if existing != nil && existing.AccountID == domain.LocalAccountID && !referencesLocal &&
				(existing.RootID != rootDir || existing.Name != media.name || existing.Size != media.size || existing.Path != media.path) {
				updated, err := tx.File.UpdateOneID(existing.ID).SetRootID(rootDir).SetName(media.name).SetSize(media.size).SetPath(media.path).Save(ctx)
				if err != nil {
					return err
				}
				existing, files[media.fileID] = updated, updated
			}
			// A stale exported NFO must not undo a manual correction or reassign its files.
			if existing != nil && existing.MovieID != nil && manualMovies[*existing.MovieID] {
				continue
			}
			// Unchanged Miyabi output for a completed movie: its sidecars were not
			// read and Emby already has the directory.
			if settled[media.fileID] && existing != nil && existing.MovieID != nil {
				for _, subPath := range media.subPaths {
					if err := indexLocalSubtitle(ctx, tx, subtitles, *existing.MovieID, subPath); err != nil {
						return err
					}
				}
				continue
			}
			// Sidecars and cached artwork match the previous import, so the movie
			// and its Emby entry are already current.
			if unchanged[media.fileID] && existing != nil && existing.MovieID != nil {
				if current := matcher.find(media.code); current != nil && current.ID == *existing.MovieID {
					if media.document == nil && current.ScrapeStatus == movie.ScrapeStatusPending {
						result.addPending(current.ID)
					}
					for _, subPath := range media.subPaths {
						if err := indexLocalSubtitle(ctx, tx, subtitles, current.ID, subPath); err != nil {
							return err
						}
					}
					continue
				}
			}
			signature := ""
			if sidecarsApplied(&media, s.images != nil) {
				signature = media.signature
			}
			record := matcher.find(media.code)
			if record == nil {
				// Create lazily so manual corrections and settled exports never
				// produce a movie row; store the spelling indexMovies would pick
				// when it indexes equivalent new codes together.
				record, err = tx.Movie.Create().SetCode(preferredNewMovieCode(media.code, codes)).Save(ctx)
				if err != nil {
					return err
				}
				matcher.add(record)
				added++
			}
			// An old exported NFO does not mean a failed refresh has recovered.
			if media.document != nil && record.ScrapeStatus != movie.ScrapeStatusFailed {
				nfoRead++
				var current *ent.Movie
				if err := scrape.SaveMovieMetadata(ctx, tx, record.ID, *media.document); err != nil {
					slog.WarnContext(ctx, "failed to save movie metadata from local NFO", "path", media.nfoPath, "error", err)
					// Leave the fingerprint unset so the next scan retries the NFO
					// instead of permanently skipping a previously failed update.
					signature = ""
					// Even a rejected NFO may have changed fields before a later write failed.
					current, err = tx.Movie.Get(ctx, record.ID)
					if err != nil {
						return err
					}
				} else {
					current, err = tx.Movie.UpdateOneID(record.ID).SetScrapeStatus(movie.ScrapeStatusDone).Save(ctx)
					if err != nil {
						return err
					}
				}
				matcher.remove(record)
				matcher.add(current)
				record = current
			}
			if media.document == nil && record.ScrapeStatus == movie.ScrapeStatusPending {
				result.addPending(record.ID)
			}
			if media.artwork != (mediaimage.Artwork{}) {
				if err := tx.Movie.UpdateOneID(record.ID).SetPoster(media.artwork.Poster).
					SetCover(media.artwork.Thumbnail).SetFanarts([]string{media.artwork.Fanart}).Exec(ctx); err != nil {
					return err
				}
			}
			if existing == nil {
				created, err := tx.File.Create().SetFileID(media.fileID).SetName(media.name).SetSize(media.size).
					SetAccountID(domain.LocalAccountID).SetRootID(rootDir).
					SetPath(media.path).SetMovieID(record.ID).SetSidecarSignature(signature).Save(ctx)
				if err != nil {
					return err
				}
				files[media.fileID] = created
			} else if existing.MovieID == nil || *existing.MovieID != record.ID || existing.SidecarSignature != signature {
				updated, err := tx.File.UpdateOneID(existing.ID).SetMovieID(record.ID).SetSidecarSignature(signature).Save(ctx)
				if err != nil {
					return err
				}
				files[media.fileID] = updated
			}
			for _, subPath := range media.subPaths {
				if err := indexLocalSubtitle(ctx, tx, subtitles, record.ID, subPath); err != nil {
					return err
				}
			}
			directories[filepath.Dir(media.path)] = true
		}
		if s.notifier != nil {
			for dir := range directories {
				if err := s.notifier.NotifyUpdatedTx(ctx, tx, dir); err != nil {
					return err
				}
			}
		}
		return nil
	})
	if err != nil {
		return fmt.Errorf("ingest local batch starting at %s: %w", batch[0].path, err)
	}
	result.MoviesAdded += added
	result.NFORead += nfoRead
	return nil
}
