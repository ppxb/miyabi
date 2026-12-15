import { ErrorDialog as ErrorDialogPrimitive } from '@videojs/react'
import { usePlayer } from '@videojs/react/video'
import { useState } from 'react'
import { toast } from 'sonner'

import { describeApiError } from '@/api/client'
import { Button } from '@/components/videojs/ui/button'
import {
  externalPlayerName,
  externalPlayerPlayLabel,
  isIOSDevice,
  resolveExternalPlayerURL
} from '@/lib/external-player'
import { cn } from '@/lib/resolve-class-name'

const primaryButtonClass =
  'h-media-control w-full min-w-0 flex-1 bg-media-primary! px-4 py-2 font-medium whitespace-nowrap text-media-primary-foreground!'

export function ErrorDialog({ movieId, movieName }: { movieId?: number; movieName?: string }) {
  const error = usePlayer(state => state.error)
  const dismissError = usePlayer(state => state.dismissError)
  const [launching, setLaunching] = useState(false)
  // Decode (3) and unsupported-source/format (4) errors are exactly the cases
  // where the external player is the useful fallback.
  const undecodable = error != null && (error.code === 3 || error.code === 4)
  const ios = isIOSDevice()
  const showExternalPlayer = undecodable && movieId !== undefined && !ios

  async function playWithExternalPlayer() {
    if (launching || movieId === undefined) return
    setLaunching(true)
    try {
      const { url } = await resolveExternalPlayerURL(movieId, movieName)
      window.location.href = url
    } catch (err) {
      toast.error(`无法唤起 ${externalPlayerName()}`, { description: describeApiError(err) })
    } finally {
      setLaunching(false)
    }
  }

  return (
    <ErrorDialogPrimitive.Root>
      <ErrorDialogPrimitive.Backdrop
        onClick={event => {
          event.stopPropagation()
          dismissError?.()
        }}
        className={cn(
          'absolute inset-0 z-40 rounded-[inherit] bg-media-backdrop/20 opacity-100 backdrop-filter-media-dialog',
          'transition-opacity delay-media-dialog duration-media-dialog ease-out not-data-open:hidden',
          'data-ending-style:delay-0 media-transitioning:opacity-0',
          'data-[scope=document]:fixed data-[scope=document]:rounded-none',
          'data-ending-style:duration-media-slower'
        )}
      />
      <ErrorDialogPrimitive.Popup
        className={cn(
          'absolute top-1/2 left-1/2 z-50 flex max-h-[calc(100%-0.5rem)] w-media-dialog-width max-w-media-dialog -translate-x-1/2 -translate-y-1/2 flex-col gap-3 rounded-media-dialog text-media-popover-foreground outline-hidden not-data-open:hidden',
          'transition-[opacity,scale] delay-media-dialog duration-media-dialog ease-out text-shadow-media-dialog',
          'data-ending-style:delay-0 media-transitioning:scale-media-hidden-popup media-transitioning:opacity-0',
          'data-[scope=document]:fixed data-[scope=document]:max-h-[calc(100dvh-1rem)]',
          'bg-media-popover surface-media after:surface-media-inset',
          'p-3',
          'data-ending-style:duration-media-slower'
        )}
      >
        <div className={cn('flex min-h-0 flex-col gap-2 overflow-y-auto', 'px-2 pt-2 pb-1.5')}>
          <ErrorDialogPrimitive.Title className={'m-0 text-media-lg leading-tight font-semibold'}>
            {undecodable ? '在线播放器解码失败' : null}
          </ErrorDialogPrimitive.Title>
          <ErrorDialogPrimitive.Description className={'m-0 wrap-anywhere opacity-70'}>
            {undecodable
              ? ios
                ? `当前视频的编码浏览器无法解码，请点击页面中的「${externalPlayerPlayLabel()}」按钮观看。`
                : '当前视频的编码浏览器无法解码，请使用本地 MPV 播放器观看。'
              : null}
          </ErrorDialogPrimitive.Description>
        </div>
        <div className={'flex shrink-0 gap-2'}>
          {showExternalPlayer ? (
            <Button
              type="button"
              disabled={launching}
              onClick={() => void playWithExternalPlayer()}
              className={primaryButtonClass}
            >
              {launching ? '正在唤起…' : externalPlayerPlayLabel()}
            </Button>
          ) : (
            <ErrorDialogPrimitive.Close render={<Button />} className={primaryButtonClass} />
          )}
        </div>
      </ErrorDialogPrimitive.Popup>
    </ErrorDialogPrimitive.Root>
  )
}
