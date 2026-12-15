import { useRouter } from '@tanstack/react-router'
import { lazy, Suspense, useCallback, useContext, useEffect, useState, type PropsWithChildren } from 'react'

import { Dialog, DialogContent, DialogTitle } from '@/components/ui/dialog'
import { LibraryPlayerOpenContext } from '@/features/library/player-dialog-lazy'
import { MovieDetailDialogContext, movieDetailKey, type MovieDetailTarget } from './dialog-context'
import { MovieDetailSkeleton } from './skeleton'

const MovieDetailContent = lazy(() =>
  import('./content').then(module => ({ default: module.MovieDetailContent }))
)

/** Scrollable detail body with a CSS scroll-driven fade at the clipped edges. */
function DetailScrollBody({ children }: PropsWithChildren) {
  return (
    <div className="no-scrollbar min-h-0 flex-1 scroll-fade-y overflow-y-auto overscroll-contain p-4 sm:p-6">
      {children}
    </div>
  )
}

export function MovieDetailDialogProvider({ children }: PropsWithChildren) {
  const router = useRouter()
  const playerOpen = useContext(LibraryPlayerOpenContext)
  const [movie, setMovie] = useState<MovieDetailTarget>()
  const [open, setOpen] = useState(false)
  const openMovie = useCallback((target: MovieDetailTarget) => {
    setMovie(target)
    setOpen(true)
  }, [])

  useEffect(() => router.subscribe('onBeforeNavigate', () => setOpen(false)), [router])

  return (
    <MovieDetailDialogContext value={openMovie}>
      {children}
      <Dialog
        open={open}
        onOpenChange={(next, details) => {
          if (!next && playerOpen) return details.cancel()
          setOpen(next)
        }}
      >
        <DialogContent
          showCloseButton={true}
          className="flex h-[min(56rem,calc(100dvh-2rem))] w-[calc(100%-2rem)] flex-col gap-0 overflow-hidden p-0 sm:max-w-6xl"
        >
          <DialogTitle className="sr-only">影片详情</DialogTitle>
          <DetailScrollBody key={movie && movieDetailKey(movie)}>
            <Suspense fallback={<MovieDetailSkeleton />}>
              {movie ? <MovieDetailContent movie={movie} /> : null}
            </Suspense>
          </DetailScrollBody>
        </DialogContent>
      </Dialog>
    </MovieDetailDialogContext>
  )
}
