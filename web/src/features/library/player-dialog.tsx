import { useScrollFade } from '@animate-ui/react/primitives/effects/scroll-fade'
import { useQueryClient } from '@tanstack/react-query'
import { HlsJsVideo } from '@videojs/react/media/hlsjs-video'
import { I18nProvider } from '@videojs/react/i18n'
import { usePlayer, Video, VideoPlayer } from '@videojs/react/video'
import {
  useEffect,
  useEffectEvent,
  useMemo,
  useRef,
  useState,
  type ReactNode,
  type RefObject
} from 'react'

import { useLibraryMovie } from '@/api/library'
import { refreshCardBadges } from '@/api/history'
import { savePlaybackProgress, usePlayQualities, useStartMoviePlayback } from '@/api/play'
import type { PlaybackResume } from '@/api/play'
import { useMovieSubtitles } from '@/api/subtitles'
import { InlineError } from '@/components/error-state'
import { LibraryMovieBadges } from '@/components/movie/movie-badges'
import { MovieStats } from '@/components/movie/movie-stats'
import { Badge } from '@/components/ui/badge'
import { Dialog, DialogContent, DialogTitle } from '@/components/ui/dialog'
import { Skeleton } from '@/components/ui/skeleton'
import { Spinner } from '@/components/ui/spinner'
import { VideoSkin } from '@/components/videojs/video/skin'
import { PlayerSubtitles, subtitleOffsetOptions } from '@/features/library/player-subtitles'

// The subset of the player store the parent needs to snapshot before a quality
// switch. Kept structural so the ref stays decoupled from the store's full type.
type PlayerControls = {
  state: { currentTime: number; duration: number; paused: boolean; playbackRate: number }
  seek: (time: number) => Promise<number>
  setPlaybackRate: (rate: number) => void
  play: () => Promise<void>
}

// A playhead snapshot to re-apply after the media element remounts on a switch.
type PendingSeek = { time: number; rate: number; paused: boolean }

export function LibraryPlayerDialog({
  movieId,
  onClose
}: {
  movieId: number
  onClose: () => void
}) {
  const [open, setOpen] = useState(true)
  const surfaceRef = useRef<HTMLDivElement>(null)
  return (
    <Dialog
      open={open}
      onOpenChange={setOpen}
      disablePointerDismissal
      onOpenChangeComplete={next => {
        if (!next) onClose()
      }}
    >
      <DialogContent
        initialFocus={() => surfaceRef.current}
        className="flex h-[min(54rem,calc(100dvh-2rem))] w-[calc(100%-2rem)] max-w-[96rem] flex-col gap-0 overflow-hidden p-0 sm:max-w-[96rem] lg:flex-row"
      >
        <LibraryPlayer movieId={movieId} surfaceRef={surfaceRef} />
      </DialogContent>
    </Dialog>
  )
}

function LibraryPlayer({
  movieId,
  surfaceRef
}: {
  movieId: number
  surfaceRef: RefObject<HTMLDivElement | null>
}) {
  const detail = useLibraryMovie(movieId)
  const playback = useStartMoviePlayback(movieId)
  const asideRef = useRef<HTMLElement>(null)
  useScrollFade(asideRef)
  const [qualitiesRequested, setQualitiesRequested] = useState(false)

  // Saved rendition is restored by deriving the effective label from the resume
  // payload; only a manual pick overrides it. No effect/state sync needed.
  const resume = playback.data?.resume
  const resumeApplies = !!resume && resume.file_id === playback.data?.file_id
  const savedLabel = resumeApplies ? resume?.settings?.quality || 'direct' : 'direct'
  const [selectedLabel, setSelectedLabel] = useState<string | null>(null)
  const effectiveLabel = selectedLabel ?? savedLabel
  // Local files are served directly by this server and have no 115 renditions.
  const isLocal = playback.data?.source?.account_id === 'local'
  const needsQualities = effectiveLabel !== 'direct' && !isLocal

  const qualities = usePlayQualities(
    playback.data?.file_id,
    !!playback.data?.file_id && !isLocal && (qualitiesRequested || needsQualities)
  )
  const playerRef = useRef<PlayerControls | null>(null)
  const pendingSeekRef = useRef<PendingSeek | null>(null)

  // Subtitle preferences are per movie, so they apply whichever file resumes.
  const subtitles = useMovieSubtitles(movieId, true)
  const savedSettings = playback.data?.resume?.settings
  const [subtitleChoice, setSubtitleChoice] = useState<string | undefined>()
  const [offsetChoice, setOffsetChoice] = useState<number | null>(null)
  const subtitleOffset = offsetChoice ?? savedSettings?.subtitle_offset ?? 0
  const subtitleTracks = subtitles.data ?? []

  const qualityOptions = useMemo(() => {
    const options = [{ value: 'direct', label: '原画' }]
    for (const item of qualities.data?.sources ?? []) {
      options.push({ value: item.src, label: item.label })
    }
    return options
  }, [qualities.data])

  // Wait for the rendition list before mounting when a non-original rendition is
  // restored, so we start on it instead of the original then remounting.
  const waitingQuality = needsQualities && !qualities.data && !qualities.isError

  const matchedSource = needsQualities
    ? qualities.data?.sources.find(item => item.label === effectiveLabel)
    : undefined
  const originalSource =
    playback.data?.sources?.find(item => item.label.startsWith('原画')) ??
    playback.data?.sources?.[0]
  const source = matchedSource ?? originalSource
  const qualityValue = matchedSource?.src ?? 'direct'
  // Persist the rendition only once the list resolved. A saved rendition the
  // list no longer offers is replaced by the original, so later opens stop
  // waiting for the list. While the list is pending or failed, omit it so the
  // backend keeps the previously saved rendition.
  const qualityForSave = needsQualities
    ? qualities.data
      ? (matchedSource?.label ?? 'direct')
      : undefined
    : 'direct'

  const handleQualityChange = (value: string) => {
    if (value === qualityValue) return
    // Snapshot the playhead before the media element remounts so the new
    // rendition resumes where the old one left off instead of restarting at 0.
    // Keep an existing snapshot when the new media has not produced a time yet.
    const current = playerRef.current
    if (current) {
      const time = current.state.currentTime
      if (Number.isFinite(time) && time > 0) {
        pendingSeekRef.current = {
          time,
          rate: current.state.playbackRate,
          paused: current.state.paused
        }
      } else if (!pendingSeekRef.current) {
        pendingSeekRef.current = {
          time: 0,
          rate: current.state.playbackRate,
          paused: current.state.paused
        }
      }
    }
    if (value === 'direct') {
      setSelectedLabel('direct')
      return
    }
    const next = qualities.data?.sources.find(item => item.src === value)
    if (next) setSelectedLabel(next.label)
  }
  const error = playback.isError

  // The player mounts only after the playback source resolves; move focus onto
  // it so keyboard shortcuts work immediately instead of staying on the dialog.
  useEffect(() => {
    if (!source || error) return
    surfaceRef.current?.querySelector<HTMLElement>('.media-skin')?.focus({ preventScroll: true })
  }, [source, error, surfaceRef])

  const title = detail.data?.title || detail.data?.code || '播放'
  const hls = source?.type.includes('mpegurl') ?? false

  return (
    <>
      <DialogTitle className="sr-only">{title}</DialogTitle>
      <div
        ref={surfaceRef}
        tabIndex={-1}
        className="relative flex min-w-0 flex-1 items-center justify-center bg-black outline-none"
      >
        {source && !error && !waitingQuality ? (
          <I18nProvider locale="zh-CN">
            <VideoPlayer title={title}>
              <VideoSkin
                className="aspect-video w-full [font-family:var(--font-sans)] [--media-font-family:var(--font-sans)]"
                qualityOptions={qualityOptions}
                qualityValue={qualityValue}
                onQualityChange={handleQualityChange}
                mpvMovieId={movieId}
                onSettingsOpen={() => setQualitiesRequested(true)}
                subtitleOffsetMenu={
                  subtitleTracks.length > 0
                    ? {
                        options: subtitleOffsetOptions,
                        value: String(subtitleOffset),
                        onValueChange: value => setOffsetChoice(Number(value))
                      }
                    : undefined
                }
              >
                {hls ? (
                  <HlsJsVideo
                    source={{
                      src: source.src,
                      type: 'application/vnd.apple.mpegurl',
                      preferPlayback: 'mse'
                    }}
                    playsInline
                    autoPlay
                  />
                ) : (
                  <Video src={source.src} playsInline autoPlay />
                )}
              </VideoSkin>
              {subtitleTracks.length > 0 ? (
                <PlayerSubtitles
                  movieID={movieId}
                  tracks={subtitleTracks}
                  offset={subtitleOffset}
                  savedChoice={savedSettings?.subtitle}
                  onChoiceChange={setSubtitleChoice}
                />
              ) : null}
              <PlaybackSync
                movieId={movieId}
                fileID={playback.data?.file_id}
                resume={playback.data?.resume}
                sourceKey={qualityValue}
                quality={qualityForSave}
                subtitle={subtitleChoice}
                subtitleOffset={offsetChoice ?? undefined}
                playerRef={playerRef}
                pendingSeekRef={pendingSeekRef}
              />
            </VideoPlayer>
          </I18nProvider>
        ) : error ? (
          <InlineError
            onRetry={() => void playback.refetch()}
            retrying={playback.isFetching}
            retryLabel="重试"
          >
            播放地址加载失败
          </InlineError>
        ) : (
          <div className="flex items-center gap-2 text-sm text-white/70">
            <Spinner />
            正在加载播放地址
          </div>
        )}
      </div>
      <aside
        ref={asideRef}
        className="min-w-0 shrink-0 overflow-y-auto border-t bg-background p-5 lg:w-[26rem] lg:border-t-0 lg:border-l"
      >
        <MovieInfo movieId={movieId} />
      </aside>
    </>
  )
}

function PlaybackSync({
  movieId,
  fileID,
  resume,
  sourceKey,
  quality,
  subtitle,
  subtitleOffset,
  playerRef,
  pendingSeekRef
}: {
  movieId: number
  fileID?: string
  resume?: PlaybackResume
  sourceKey: string
  quality?: string
  /** Undefined until the subtitle tracks report a choice; omitted keeps the saved one. */
  subtitle?: string
  /** Undefined until changed in this session; omitted keeps the saved offset. */
  subtitleOffset?: number
  playerRef: RefObject<PlayerControls | null>
  pendingSeekRef: RefObject<PendingSeek | null>
}) {
  // Bare store access does not subscribe, so the continuously changing
  // currentTime no longer re-renders this component on every frame. Only the
  // low-frequency paused/duration/rate values are subscribed.
  const player = usePlayer()
  const paused = usePlayer(state => state.paused)
  const duration = usePlayer(state => state.duration)
  const playbackRate = usePlayer(state => state.playbackRate)
  const queryClient = useQueryClient()
  const resumed = useRef(false)
  const appliedSeekKey = useRef<string | null>(null)
  // The source for which the media has been observed at duration 0, i.e. a
  // fresh load. A carry-over seek waits for this so it never runs against the
  // previous source's still-valid duration.
  const resetForSource = useRef<string | null>(null)
  // The media element is detached before this component's cleanup runs, which
  // resets the player store to its initial zero state. Keep the last valid
  // snapshot in a ref, without subscribing React to currentTime, so the final
  // save still has a position.
  const lastProgress = useRef<{
    currentTime: number
    duration: number
    playbackRate: number
  } | null>(null)

  // Expose the live player so the parent can snapshot the playhead before it
  // swaps rendition (the media element remounts and would otherwise reset to 0).
  useEffect(() => {
    playerRef.current = player
    return () => {
      playerRef.current = null
    }
  }, [player, playerRef])

  useEffect(() => {
    if (fileID) lastProgress.current = null
    const sync = () => {
      const { currentTime, duration, playbackRate } = player.state
      if (!(currentTime > 0) || !(duration > 0)) return
      lastProgress.current = { currentTime, duration, playbackRate }
    }
    sync()
    return player.subscribe(sync)
  }, [fileID, player])

  // Single source of truth for persisting progress and settings. As an effect
  // event it reads the current player state, quality and subtitle at call time
  // while keeping a stable identity for the heartbeat.
  const saveProgress = useEffectEvent(async (targetFileID = fileID, targetMovieID = movieId) => {
    if (!targetFileID) return
    try {
      const live = player.state
      const snapshot =
        live.duration > 0
          ? {
              currentTime: live.currentTime,
              duration: live.duration,
              playbackRate: live.playbackRate
            }
          : lastProgress.current
      if (!snapshot || !(snapshot.currentTime > 0) || !(snapshot.duration > 0)) return
      await savePlaybackProgress(
        targetMovieID,
        targetFileID,
        snapshot.currentTime,
        snapshot.duration,
        {
          rate: snapshot.playbackRate,
          ...(quality ? { quality } : {}),
          ...(subtitle ? { subtitle } : {}),
          ...(subtitleOffset !== undefined ? { subtitle_offset: subtitleOffset } : {})
        }
      )
    } catch {
      // The player can be torn down before this cleanup runs.
    }
  })

  // Restore the saved position and speed once the media is ready.
  useEffect(() => {
    if (resumed.current || !fileID || !resume || resume.file_id !== fileID) return
    if (!Number.isFinite(duration) || duration <= 0) return
    resumed.current = true
    const rate = resume.settings?.rate
    if (rate && rate > 0) player.setPlaybackRate(rate)
    if (resume.position > 0) {
      void player.seek(Math.min(resume.position, Math.max(0, duration - 1))).catch(() => {})
    }
  }, [duration, fileID, resume, player])

  // Mark each source that reaches a zero duration so a not-yet-reloaded new
  // source is never mistaken for a ready one.
  useEffect(() => {
    if (!Number.isFinite(duration) || duration <= 0) {
      resetForSource.current = sourceKey
    }
  }, [sourceKey, duration])

  // Re-apply the playhead snapshot after a rendition switch, only once the new
  // source has actually loaded (observed a duration reset, then a duration).
  useEffect(() => {
    const pending = pendingSeekRef.current
    if (!pending || appliedSeekKey.current === sourceKey) return
    if (resetForSource.current !== sourceKey) return
    if (!Number.isFinite(duration) || duration <= 0) return
    const target = Math.min(pending.time, Math.max(0, duration - 1))
    appliedSeekKey.current = sourceKey
    player
      .seek(target)
      .then(() => {
        if (pendingSeekRef.current === pending) pendingSeekRef.current = null
      })
      .catch(() => {
        // Allow a retry on the next duration change.
        appliedSeekKey.current = null
      })
    if (pending.rate > 0) player.setPlaybackRate(pending.rate)
    if (!pending.paused) void player.play().catch(() => {})
  }, [sourceKey, duration, player, pendingSeekRef])

  // Persist speed, quality and subtitle changes promptly; the heartbeat also carries them.
  useEffect(() => {
    void saveProgress()
  }, [playbackRate, quality, subtitle, subtitleOffset])

  useEffect(() => {
    if (!fileID) return
    const timer = setInterval(() => {
      if (!player.state.paused) void saveProgress(fileID, movieId)
    }, 5000)
    return () => {
      clearInterval(timer)
      // Refresh only after the progress POST settles; otherwise an active
      // ContinueWatching query can refetch before the server sees the write.
      void saveProgress(fileID, movieId).finally(() => void refreshCardBadges(queryClient))
    }
  }, [fileID, movieId, player, queryClient])

  useEffect(() => {
    if (!paused) return
    void saveProgress()
  }, [paused])

  return null
}

function MovieInfo({ movieId }: { movieId: number }) {
  const detail = useLibraryMovie(movieId)
  const movie = detail.data

  if (detail.isError) {
    return (
      <InlineError
        onRetry={() => void detail.refetch()}
        retrying={detail.isFetching}
        retryLabel="重试"
      >
        影片信息加载失败
      </InlineError>
    )
  }

  if (!movie) {
    return <MovieInfoSkeleton />
  }

  return (
    <div className="space-y-4">
      <div className="space-y-2">
        <div className="flex flex-wrap items-center gap-1.5">
          <Badge variant="frosted">{movie.code}</Badge>
          <LibraryMovieBadges movie={movie} />
        </div>
        <h2 className="text-xl leading-snug font-bold">{movie.title || movie.code}</h2>
        {movie.origin_title && movie.origin_title !== movie.title ? (
          <p className="text-sm text-muted-foreground">{movie.origin_title}</p>
        ) : null}
      </div>

      <MovieStats movie={movie} />

      <InfoRow label="厂商">{movie.maker?.name || 'N/A'}</InfoRow>
      <InfoRow label="系列">{movie.series?.name || 'N/A'}</InfoRow>

      <InfoRow label="演员">
        {movie.actors.length > 0 ? (
          <span className="flex flex-wrap gap-x-2 gap-y-1">
            {movie.actors.map((actor, index) => (
              <span
                key={`${actor.provider ?? ''}:${actor.id || actor.name}:${index}`}
                className="inline-flex items-center gap-2"
              >
                {index > 0 ? <span className="text-muted-foreground">/</span> : null}
                {actor.name}
              </span>
            ))}
          </span>
        ) : (
          <span className="text-muted-foreground">N/A</span>
        )}
      </InfoRow>

      <InfoRow label="标签">
        {movie.tags.length > 0 ? (
          <span className="flex flex-wrap gap-1.5">
            {movie.tags.map(tag => (
              <Badge key={`${tag.provider}:${tag.id}`} variant="outline">
                {tag.name}
              </Badge>
            ))}
          </span>
        ) : (
          <span className="text-muted-foreground">N/A</span>
        )}
      </InfoRow>

      {movie.plot ? (
        <InfoRow label="简介">
          <p className="whitespace-pre-line">{movie.plot}</p>
        </InfoRow>
      ) : null}
    </div>
  )
}

function MovieInfoSkeleton() {
  return (
    <div className="space-y-4" aria-hidden>
      <div className="space-y-2">
        <div className="flex gap-1.5">
          <Skeleton className="h-5 w-16" />
          <Skeleton className="h-5 w-10" />
        </div>
        <Skeleton className="h-6 w-3/4" />
        <Skeleton className="h-4 w-1/2" />
      </div>
      <Skeleton className="h-16 w-full" />
      <div className="space-y-2">
        <Skeleton className="h-3 w-12" />
        <Skeleton className="h-4 w-40" />
      </div>
      <div className="space-y-2">
        <Skeleton className="h-3 w-12" />
        <Skeleton className="h-4 w-32" />
      </div>
      <div className="space-y-2">
        <Skeleton className="h-3 w-12" />
        <Skeleton className="h-4 w-full" />
      </div>
    </div>
  )
}

function InfoRow({ label, children }: { label: string; children: ReactNode }) {
  return (
    <div className="space-y-1">
      <p className="text-xs text-muted-foreground">{label}</p>
      <div className="text-sm leading-6">{children}</div>
    </div>
  )
}
