import { DownloadIcon, EyeIcon, EyeOffIcon, Trash2Icon } from 'lucide-react'
import { useState, type PropsWithChildren } from 'react'

import { describeApiError } from '@/api/client'
import {
  useDeleteSubtitle,
  useMovieSubtitles,
  usePreviewSubtitle,
  useSaveSubtitle,
  useSubtitleSearch,
  subtitleLanguageLabel,
  subtitleVersionLabels,
  type SubtitleOffer,
  type SubtitlePreview,
  type SubtitleTrack
} from '@/api/subtitles'
import { ConfirmDialog } from '@/components/confirm-dialog'
import { InlineError } from '@/components/error-state'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogHeader,
  DialogTitle
} from '@/components/ui/dialog'
import { Spinner } from '@/components/ui/spinner'

const languageLabel = subtitleLanguageLabel
const versionLabels = subtitleVersionLabels

function formatTime(seconds: number) {
  const total = Math.floor(seconds)
  const h = Math.floor(total / 3600)
  const m = Math.floor((total % 3600) / 60)
  const s = total % 60
  const mmss = `${String(m).padStart(2, '0')}:${String(s).padStart(2, '0')}`
  return h > 0 ? `${h}:${mmss}` : mmss
}

function KindBadges({
  language,
  version,
  format
}: {
  language: string
  version: string
  format: string
}) {
  return (
    <>
      <Badge variant="secondary">{languageLabel(language)}</Badge>
      {versionLabels[version] ? <Badge>{versionLabels[version]}</Badge> : null}
      <Badge>{format.toUpperCase()}</Badge>
    </>
  )
}

// Opens from the library card menu. Users pick subtitles themselves: online
// results are only listed, previewed on demand, and saved one at a time.
export function SubtitleDialog({
  movie,
  onClosed
}: {
  movie: { id: number; code: string }
  onClosed: () => void
}) {
  const [open, setOpen] = useState(true)

  return (
    <Dialog
      open={open}
      onOpenChange={setOpen}
      onOpenChangeComplete={next => {
        if (!next) onClosed()
      }}
    >
      <DialogContent className="flex max-h-[85vh] flex-col overflow-hidden sm:max-w-2xl">
        <DialogHeader>
          <DialogTitle>{movie.code} 的字幕</DialogTitle>
          <DialogDescription>预览确认内容与时长后再下载</DialogDescription>
        </DialogHeader>
        <ScrollBody>
          <SubtitleManager movieID={movie.id} />
        </ScrollBody>
      </DialogContent>
    </Dialog>
  )
}

/** Scrollable dialog body with the shared scroll fade; the header stays put. */
function ScrollBody({ children }: PropsWithChildren) {
  return (
    <div className="scroll-fade-y -mx-4 no-scrollbar min-h-0 flex-1 overflow-y-auto overscroll-contain px-4">
      {children}
    </div>
  )
}

function SubtitleManager({ movieID }: { movieID: number }) {
  const tracks = useMovieSubtitles(movieID, true)
  const search = useSubtitleSearch(movieID, true)
  const remove = useDeleteSubtitle(movieID)
  const save = useSaveSubtitle(movieID)
  const [previewing, setPreviewing] = useState<SubtitleOffer | null>(null)
  const preview = usePreviewSubtitle(movieID, previewing)
  const [deleteTarget, setDeleteTarget] = useState<SubtitleTrack | null>(null)
  const downloaded = new Set((tracks.data ?? []).map(track => track.source_url).filter(Boolean))

  const togglePreview = (offer: SubtitleOffer) => {
    setPreviewing(previewing?.url === offer.url ? null : offer)
  }

  return (
    <div className="space-y-6">
      <section className="space-y-2">
        <h3 className="font-medium">已有字幕</h3>
        {tracks.isPending ? (
          <p className="flex items-center gap-2 text-muted-foreground">
            <Spinner /> 正在加载字幕…
          </p>
        ) : tracks.isError ? (
          <InlineError onRetry={() => void tracks.refetch()} retrying={tracks.isFetching}>
            {describeApiError(tracks.error)}
          </InlineError>
        ) : tracks.data.length === 0 ? (
          <p className="text-muted-foreground">暂无字幕</p>
        ) : (
          <ul className="divide-y rounded-lg border">
            {tracks.data.map(track => (
              <TrackRow
                key={track.id}
                track={track}
                deleting={remove.isPending && remove.variables === track.id}
                onDelete={() => {
                  remove.reset()
                  setDeleteTarget(track)
                }}
              />
            ))}
          </ul>
        )}
      </section>

      <section className="space-y-2">
        <h3 className="font-medium">在线搜索</h3>
        {search.isPending ? (
          <p className="flex items-center gap-2 text-muted-foreground">
            <Spinner /> 正在搜索字幕来源…
          </p>
        ) : search.isError ? (
          <InlineError onRetry={() => void search.refetch()} retrying={search.isFetching}>
            {describeApiError(search.error)}
          </InlineError>
        ) : search.data.length === 0 ? (
          <p className="text-muted-foreground">未找到匹配的字幕</p>
        ) : (
          <ul className="divide-y rounded-lg border">
            {search.data.map(offer => (
              <li key={offer.url} className="space-y-2 p-3">
                <div className="flex flex-wrap items-center gap-2">
                  <Badge variant="frosted">{offer.provider}</Badge>
                  <KindBadges
                    language={offer.language}
                    version={offer.version}
                    format={offer.format}
                  />
                  <span
                    className="min-w-0 flex-1 truncate text-muted-foreground"
                    title={offer.name}
                  >
                    {offer.name}
                  </span>
                  <Button size="sm" variant="outline" onClick={() => togglePreview(offer)}>
                    {previewing?.url === offer.url ? <EyeOffIcon /> : <EyeIcon />}
                    {previewing?.url === offer.url ? '收起' : '预览'}
                  </Button>
                  <Button
                    size="sm"
                    disabled={save.isPending || tracks.isPending || tracks.isError || downloaded.has(offer.url)}
                    onClick={() => save.mutate(offer)}
                  >
                    {save.isPending && save.variables?.url === offer.url ? (
                      <Spinner />
                    ) : (
                      <DownloadIcon />
                    )}
                    {downloaded.has(offer.url) ? '已下载' : '下载'}
                  </Button>
                </div>
                {save.isError && save.variables?.url === offer.url ? (
                  <InlineError>{describeApiError(save.error)}</InlineError>
                ) : null}
                {previewing?.url === offer.url ? (
                  preview.isPending ? (
                    <Spinner />
                  ) : preview.isError ? (
                    <InlineError onRetry={() => void preview.refetch()} retrying={preview.isFetching}>
                      {describeApiError(preview.error)}
                    </InlineError>
                  ) : preview.data ? (
                    <PreviewPanel preview={preview.data} />
                  ) : null
                ) : null}
              </li>
            ))}
          </ul>
        )}
      </section>

      {deleteTarget ? (
        <ConfirmDialog
          open
          onOpenChange={next => {
            if (!next) {
              setDeleteTarget(null)
              remove.reset()
            }
          }}
          title="删除字幕？"
          description={`将删除字幕「${deleteTarget.name}」，此操作不可撤销。`}
          confirmLabel="删除"
          pending={remove.isPending}
          onConfirm={() =>
            remove.mutate(deleteTarget.id, { onSuccess: () => setDeleteTarget(null) })
          }
        >
          {remove.isError && remove.variables === deleteTarget.id ? (
            <InlineError>{describeApiError(remove.error)}</InlineError>
          ) : null}
        </ConfirmDialog>
      ) : null}
    </div>
  )
}

function TrackRow({
  track,
  deleting,
  onDelete
}: {
  track: SubtitleTrack
  deleting: boolean
  onDelete: () => void
}) {
  return (
    <li className="flex flex-wrap items-center gap-2 p-3">
      <KindBadges language={track.language} version={track.version} format={track.format} />
      <span className="min-w-0 flex-1 truncate text-muted-foreground" title={track.name}>
        {track.name}
      </span>
      {track.removable ? (
        <Button size="sm" variant="destructive" disabled={deleting} onClick={onDelete}>
          {deleting ? <Spinner /> : <Trash2Icon />}
          删除
        </Button>
      ) : (
        <span className="text-xs text-muted-foreground">本地文件</span>
      )}
    </li>
  )
}

function PreviewPanel({ preview }: { preview: SubtitlePreview }) {
  // A subtitle ending well before the movie is usually partial or for another cut.
  const short = preview.runtime > 0 && preview.end < preview.runtime * 60 * 0.8
  return (
    <div className="space-y-2 rounded-md bg-muted/50 p-3">
      <p className="text-xs text-muted-foreground">
        {languageLabel(preview.language)} · 共 {preview.cues} 条 · 最后一条{' '}
        {formatTime(preview.end)}
        {preview.runtime > 0 ? ` · 影片时长 ${preview.runtime} 分钟` : ''}
      </p>
      {short ? (
        <p className="text-xs text-destructive">
          字幕结束时间明显早于影片时长，可能不完整或不对应此版本。
        </p>
      ) : null}
      <ol className="scroll-fade-y no-scrollbar max-h-48 space-y-1 overflow-y-auto overscroll-contain text-xs">
        {preview.lines.map((line, index) => (
          <li key={index} className="flex gap-3">
            <span className="shrink-0 text-muted-foreground tabular-nums">
              {formatTime(line.start)}
            </span>
            <span>{line.text}</span>
          </li>
        ))}
      </ol>
    </div>
  )
}
