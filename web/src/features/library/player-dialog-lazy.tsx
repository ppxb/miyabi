import { useRouter } from '@tanstack/react-router'
import {
  createContext,
  lazy,
  Suspense,
  useContext,
  useEffect,
  useRef,
  useState,
  type PropsWithChildren
} from 'react'

import { useStartMoviePlayback } from '@/api/play'
import { Dialog, DialogContent, DialogTitle } from '@/components/ui/dialog'
import { Skeleton } from '@/components/ui/skeleton'
import { Spinner } from '@/components/ui/spinner'

const loadLibraryPlayer = () => import('@/features/library/player-dialog')

/** Warm the player chunk on idle or keyboard focus. */
export function preloadLibraryPlayer() {
  void loadLibraryPlayer().catch(() => {})
}

const LibraryPlayerBody = lazy(() =>
  loadLibraryPlayer().then(module => ({ default: module.LibraryPlayerBody }))
)

const PlayMovieContext = createContext<((movieId: number) => void) | null>(null)
export const LibraryPlayerOpenContext = createContext(false)

export function usePlayMovie() {
  const playMovie = useContext(PlayMovieContext)
  if (!playMovie) throw new Error('usePlayMovie requires LibraryPlayerDialogProvider')
  return playMovie
}

export function LibraryPlayerDialogProvider({ children }: PropsWithChildren) {
  const [movieId, setMovieId] = useState<number | null>(null)
  return (
    <PlayMovieContext value={setMovieId}>
      <LibraryPlayerOpenContext value={movieId !== null}>{children}</LibraryPlayerOpenContext>
      {movieId !== null && (
        <LibraryPlayerDialogShell
          key={movieId}
          movieId={movieId}
          onClose={() => setMovieId(null)}
        />
      )}
    </PlayMovieContext>
  )
}

function LibraryPlayerDialogShell({ movieId, onClose }: { movieId: number; onClose: () => void }) {
  const router = useRouter()
  const [open, setOpen] = useState(true)
  const surfaceRef = useRef<HTMLDivElement>(null)
  useEffect(() => router.subscribe('onBeforeNavigate', () => setOpen(false)), [router])
  // Start resolving the playback source immediately; the heavy player body and
  // this request now load in parallel instead of one after the other.
  const playback = useStartMoviePlayback(movieId)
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
        closeClassName="max-lg:top-2.5 max-lg:size-9 max-lg:rounded-full max-lg:bg-black/35 max-lg:text-white max-lg:backdrop-blur-sm max-lg:hover:bg-black/50 max-lg:hover:text-white"
      >
        <DialogTitle className="sr-only">播放器</DialogTitle>
        <Suspense fallback={<PlayerDialogSkeleton />}>
          <LibraryPlayerBody
            movieId={movieId}
            open={open}
            surfaceRef={surfaceRef}
            playback={playback}
          />
        </Suspense>
      </DialogContent>
    </Dialog>
  )
}

function PlayerDialogSkeleton() {
  return (
    <>
      <div className="flex aspect-video max-h-[55%] w-full shrink-0 flex-col items-center justify-center gap-2 bg-black text-sm text-white/70 lg:aspect-auto lg:max-h-none lg:min-h-0 lg:w-auto lg:min-w-0 lg:flex-1">
        <Spinner />
        正在加载播放器
      </div>
      <aside className="min-h-0 min-w-0 flex-1 overflow-hidden border-t bg-background p-5 lg:w-[26rem] lg:flex-none lg:border-t-0 lg:border-l">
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
        </div>
      </aside>
    </>
  )
}
