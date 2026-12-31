import {
  CaptionsIcon,
  CopyIcon,
  InfoIcon,
  PencilIcon,
  PlayIcon,
  RefreshCwIcon,
  StarIcon,
  Trash2Icon
} from 'lucide-react'
import { useContext, useEffect, useId, useState } from 'react'

import { describeApiError } from '@/api/client'
import { useRescrapeLibraryMovie, useSetMovieFavorite, type LibraryMovie } from '@/api/library'
import { InlineError } from '@/components/error-state'
import { Button } from '@/components/ui/button'
import { Field, FieldError, FieldLabel } from '@/components/ui/field'
import { ContextMenuContent, ContextMenuItem } from '@/components/ui/context-menu'
import { Spinner } from '@/components/ui/spinner'
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle
} from '@/components/ui/dialog'
import { Input } from '@/components/ui/input'
import { SubtitleDialog } from '@/features/library/subtitle-dialog'
import { MovieDetailDialogContext } from '@/features/movie-detail/dialog-context'
import { notifyTaskError, useNotifyScanTask } from '@/features/tasks/task-toast'
import {
  externalPlayerName,
  externalPlayerPlayLabel,
  launchExternalPlayer
} from '@/lib/external-player'

// Renders the context-menu content and its correction dialog. The ContextMenu
// root/trigger live in the card so right-clicking the whole card opens it.
export function LibraryMovieActions({
  movie,
  menuOpen,
  onIdle,
  onRemoveHistory
}: {
  movie: Pick<LibraryMovie, 'id' | 'code'> & { favorite?: boolean }
  menuOpen: boolean
  onIdle: () => void
  onRemoveHistory?: () => void
}) {
  const openMovie = useContext(MovieDetailDialogContext)
  const [dialog, setDialog] = useState<'correction' | 'subtitles' | null>(null)
  const scrape = useRescrapeLibraryMovie(movie.id)
  const favorite = useSetMovieFavorite()
  const favorited = movie.favorite === true
  const notifyScan = useNotifyScanTask()
  const busy = scrape.isPending || favorite.isPending
  const [launchingExternal, setLaunchingExternal] = useState(false)

  // Menu selection closes the popup before dialogs and mutation callbacks finish.
  useEffect(() => {
    if (!menuOpen && !dialog && !busy && !launchingExternal) onIdle()
  }, [menuOpen, dialog, busy, launchingExternal, onIdle])

  async function playWithExternalPlayer() {
    if (launchingExternal) return
    setLaunchingExternal(true)
    try {
      await launchExternalPlayer(movie.id, movie.code)
    } finally {
      setLaunchingExternal(false)
    }
  }

  return (
    <>
      <ContextMenuContent>
        <ContextMenuItem
          disabled={busy}
          onClick={() =>
            scrape.mutate(undefined, {
              onSuccess: notifyScan,
              onError: error =>
                notifyTaskError(
                  `movie:${movie.id}:submit-error`,
                  '无法创建刮削任务',
                  describeApiError(error)
                )
            })
          }
        >
          <RefreshCwIcon />
          重新刮削
        </ContextMenuItem>
        <ContextMenuItem
          disabled={busy}
          onClick={() => {
            scrape.reset()
            setDialog('correction')
          }}
        >
          <PencilIcon />
          纠正番号
        </ContextMenuItem>
        <ContextMenuItem onClick={() => setDialog('subtitles')}>
          <CaptionsIcon />
          字幕下载
        </ContextMenuItem>
        <ContextMenuItem disabled={launchingExternal} onClick={() => void playWithExternalPlayer()}>
          {externalPlayerName() ? <PlayIcon /> : <CopyIcon />}
          {externalPlayerPlayLabel()}
        </ContextMenuItem>
        <ContextMenuItem onClick={() => openMovie?.({ libraryId: movie.id, code: movie.code })}>
          <InfoIcon />
          查看详情
        </ContextMenuItem>
        <ContextMenuItem
          disabled={busy}
          onClick={() => favorite.mutate({ id: movie.id, favorite: !favorited })}
        >
          <StarIcon className={favorited ? 'fill-current' : undefined} />
          {favorited ? '取消收藏' : '加入收藏'}
        </ContextMenuItem>
        {onRemoveHistory ? (
          <ContextMenuItem variant="destructive" onClick={onRemoveHistory}>
            <Trash2Icon />
            删除观看记录
          </ContextMenuItem>
        ) : null}
      </ContextMenuContent>
      {dialog === 'subtitles' ? (
        <SubtitleDialog movie={movie} onClosed={() => setDialog(null)} />
      ) : null}
      {dialog === 'correction' ? (
        <CorrectionDialog movie={movie} scrape={scrape} onClosed={() => setDialog(null)} />
      ) : null}
    </>
  )
}

function CorrectionDialog({
  movie,
  scrape,
  onClosed
}: {
  movie: Pick<LibraryMovie, 'id' | 'code'>
  scrape: ReturnType<typeof useRescrapeLibraryMovie>
  onClosed: () => void
}) {
  const [open, setOpen] = useState(true)
  const codeId = useId()
  const [code, setCode] = useState(movie.code)
  const [codeError, setCodeError] = useState<string | null>(null)
  const notifyScan = useNotifyScanTask()
  const busy = scrape.isPending

  return (
    <Dialog
      open={open}
      onOpenChange={next => {
        if (!busy) setOpen(next)
      }}
      onOpenChangeComplete={next => {
        if (!next) onClosed()
      }}
    >
      <DialogContent>
        <DialogHeader>
          <DialogTitle>纠正番号</DialogTitle>
          <DialogDescription>
            当前番号：{movie.code}。保存后会重新刮削，并在后续同步与重建时沿用纠正结果。
          </DialogDescription>
        </DialogHeader>
        <form
          className="space-y-6"
          onSubmit={event => {
            event.preventDefault()
            if (busy) return
            const trimmed = code.trim()
            if (!trimmed) {
              setCodeError('番号不能为空')
              return
            }
            if (trimmed === movie.code) {
              setCodeError('番号未变化，无需保存')
              return
            }
            setCodeError(null)
            scrape.mutate(trimmed, {
              onSuccess: task => {
                setOpen(false)
                notifyScan(task)
              }
            })
          }}
        >
          <Field data-invalid={Boolean(codeError)}>
            <FieldLabel htmlFor={codeId}>新番号</FieldLabel>
            <Input
              id={codeId}
              value={code}
              onChange={event => {
                setCode(event.target.value)
                setCodeError(null)
              }}
              maxLength={120}
              disabled={scrape.isPending}
              aria-invalid={Boolean(codeError)}
              aria-describedby={codeError ? `${codeId}-error` : undefined}
              autoFocus
            />
            {codeError ? <FieldError id={`${codeId}-error`}>{codeError}</FieldError> : null}
          </Field>
          {scrape.error ? <InlineError>{describeApiError(scrape.error)}</InlineError> : null}
          <DialogFooter>
            <Button
              type="button"
              variant="outline"
              disabled={scrape.isPending}
              onClick={() => setOpen(false)}
            >
              取消
            </Button>
            <Button type="submit" disabled={busy}>
              {scrape.isPending ? <Spinner data-icon="inline-start" /> : null}
              保存并重新刮削
            </Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  )
}
