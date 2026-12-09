import { Maximize2Icon } from 'lucide-react'
import { useState } from 'react'

import type { PreviewImage } from '@/api/discover'
import { MediaImage } from '@/components/media-image'
import { Button } from '@/components/ui/button'
import { MoviePreviewViewer } from './preview-viewer'

export function MoviePreviews({ images }: { images: PreviewImage[] }) {
  // The viewer stays mounted so its closing animation can play; the index outlives `open`.
  const [viewerOpen, setViewerOpen] = useState(false)
  const [viewerIndex, setViewerIndex] = useState(0)

  const openViewer = (index: number) => {
    setViewerIndex(index)
    setViewerOpen(true)
  }

  return (
    <section className="space-y-4">
      <h2 id="movie-previews-title" className="text-xl font-semibold">
        预览图
      </h2>
      {images.length === 0 ? (
        <p className="text-sm text-muted-foreground">暂无预览图</p>
      ) : (
        <div className="grid grid-cols-2 gap-2 sm:grid-cols-4 lg:grid-cols-8">
          {images.map((preview, index) => (
            <Button
              key={`${preview.original}:${index}`}
              type="button"
              aria-label={`查看预览图 ${index + 1}`}
              variant="ghost"
              onClick={() => openViewer(index)}
              className="group relative aspect-video h-auto w-full overflow-hidden rounded-xl p-0"
            >
              <MediaImage source={preview.thumbnail || preview.original} width={320} className="object-cover" />
              <span className="absolute inset-0 hidden items-center justify-center bg-black/40 text-white opacity-0 transition-opacity group-hover:opacity-100 sm:flex">
                <Maximize2Icon className="size-5" />
              </span>
            </Button>
          ))}
        </div>
      )}
      <MoviePreviewViewer
        images={images}
        index={viewerIndex}
        open={viewerOpen}
        onIndexChange={setViewerIndex}
        onClose={() => setViewerOpen(false)}
      />
    </section>
  )
}
