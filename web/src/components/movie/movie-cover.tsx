import { MediaImage } from '@/components/media-image'

export function MovieCover({
  source,
  loading = 'lazy',
  width,
  blurredBackground = false
}: {
  source: string
  loading?: 'eager' | 'lazy'
  width?: number
  blurredBackground?: boolean
}) {
  return (
    <MediaImage
      source={source}
      loading={loading}
      width={width}
      blurredBackground={blurredBackground}
      className="object-contain"
    />
  )
}
