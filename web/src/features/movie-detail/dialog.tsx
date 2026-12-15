import { useRouter } from '@tanstack/react-router'
import { ArrowLeftIcon } from 'lucide-react'
import { lazy, Suspense, useCallback, useContext, useEffect, useRef, useState, type PropsWithChildren } from 'react'

import { Button } from '@/components/ui/button'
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
  const [movies, setMovies] = useState<MovieDetailTarget[]>([])
  const [open, setOpen] = useState(false)
  const openRef = useRef(false)
  const movie = movies.at(-1)
  const changeOpen = useCallback((next: boolean) => {
    openRef.current = next
    setOpen(next)
  }, [])
  const openMovie = useCallback((target: MovieDetailTarget) => {
    const alreadyOpen = openRef.current
    setMovies(previous => {
      if (!alreadyOpen) return [target]
      const current = previous.at(-1)
      return current && movieDetailKey(current) === movieDetailKey(target)
        ? previous
        : [...previous, target]
    })
    changeOpen(true)
  }, [changeOpen])

  useEffect(() => router.subscribe('onBeforeNavigate', () => changeOpen(false)), [router, changeOpen])

  return (
    <MovieDetailDialogContext value={openMovie}>
      {children}
      <Dialog
        open={open}
        onOpenChange={(next, details) => {
          if (!next && playerOpen) return details.cancel()
          changeOpen(next)
        }}
        onOpenChangeComplete={next => {
          if (!next && !openRef.current) setMovies([])
        }}
      >
        <DialogContent
          showCloseButton={true}
          className="flex h-[min(56rem,calc(100dvh-2rem))] w-[calc(100%-2rem)] flex-col gap-0 overflow-hidden p-0 sm:max-w-6xl"
        >
          <DialogTitle className="sr-only">影片详情</DialogTitle>
          {movies.length > 1 ? (
            <div className="shrink-0 border-b px-4 py-2 pr-12 sm:px-6 sm:pr-12">
              <Button variant="ghost" size="sm" onClick={() => setMovies(previous => previous.slice(0, -1))}>
                <ArrowLeftIcon /> 返回上一部
              </Button>
            </div>
          ) : null}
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
