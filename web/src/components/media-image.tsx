import { ImageIcon } from 'lucide-react'
import { useState } from 'react'

import { imageURL } from '@/api/client'
import { cn } from 'cn'
import { useSettingsStore } from '@/stores/settings'

type MediaImageProps = {
  source: string
  alt?: string
  original?: string
  loading?: 'eager' | 'lazy'
  blurredBackground?: boolean
  /** Requested thumbnail width in pixels; the proxy skips images that are already narrower. */
  width?: number
  onImageLoad?: (image: HTMLImageElement) => void
  className?: string
}

export function MediaImage(props: MediaImageProps) {
  const nsfwMode = useSettingsStore(state => state.nsfwMode)
  return (
    <MediaImageContent
      key={JSON.stringify([props.source, props.original, props.width])}
      {...props}
      concealed={nsfwMode}
    />
  )
}

function MediaImageContent({
  source,
  alt = '',
  original,
  loading = 'lazy',
  blurredBackground = false,
  width,
  onImageLoad,
  concealed,
  className
}: MediaImageProps & { concealed: boolean }) {
  const [loaded, setLoaded] = useState<{ src: string } | 'error' | null>(null)
  const showImage = !concealed && source.length > 0 && loaded !== 'error'
  const src = imageURL(source, width)

  const imageProps = {
    src,
    srcSet: original
      ? `${src} 1x, ${imageURL(original, width ? width * 2 : undefined)} 2x`
      : undefined,
    loading,
    decoding: 'async',
    referrerPolicy: 'no-referrer'
  } as const

  return (
    <div className="relative size-full overflow-hidden bg-muted">
      <ImagePlaceholder />
      {showImage ? (
        <div className={cn('absolute inset-0', !loaded && 'opacity-0')}>
          {/* Wait for lazy loading and reuse the browser's selected srcSet candidate. */}
          {blurredBackground && loaded ? (
            <div
              className="pointer-events-none absolute inset-0 scale-125 bg-cover bg-center blur-md brightness-75"
              style={{ backgroundImage: `url("${loaded.src}")` }}
            />
          ) : null}
          <img
            {...imageProps}
            alt={alt}
            className={cn('relative size-full', className)}
            onLoad={event => {
              const image = event.currentTarget
              setLoaded({ src: image.currentSrc || image.src })
              onImageLoad?.(image)
            }}
            onError={() => setLoaded('error')}
          />
        </div>
      ) : null}
    </div>
  )
}

function ImagePlaceholder() {
  return (
    <div className="flex size-full items-center justify-center bg-muted text-muted-foreground">
      <ImageIcon className="size-6" />
    </div>
  )
}
