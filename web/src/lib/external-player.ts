import { fetchMpvLink, type MpvLink } from '@/api/play'

/** iPhone, iPad and iPod report an iOS user agent; iPadOS desktop mode reports MacIntel with touch points. */
export function isIOSDevice(): boolean {
  if (typeof navigator === 'undefined') return false
  return (
    /iPad|iPhone|iPod/.test(navigator.userAgent) ||
    (navigator.platform === 'MacIntel' && navigator.maxTouchPoints > 1)
  )
}

/** Name of the external player used on this device. */
export function externalPlayerName(): 'SenPlayer' | 'MPV' {
  return isIOSDevice() ? 'SenPlayer' : 'MPV'
}

/** Menu and button label for the external player fallback. */
export function externalPlayerPlayLabel(): string {
  return `使用 ${externalPlayerName()} 播放`
}

/** Build a SenPlayer deep link for a movie's primary file and optional subtitle. */
export function senPlayerURL(link: MpvLink, name?: string): string {
  const videoURL = link.video_url || link.relay_url
  if (!videoURL) throw new Error('缺少外部播放地址')
  const params = [`url=${encodeURIComponent(videoURL)}`]
  if (name) params.push(`name=${encodeURIComponent(name)}`)
  if (link.subtitle_url) params.push(`sub=${encodeURIComponent(link.subtitle_url)}`)
  return `senplayer://x-callback-url/play?${params.join('&')}`
}

/** Resolve the external player URL for a movie: SenPlayer on iOS, local MPV elsewhere. */
export async function resolveExternalPlayerURL(
  movieID: number,
  name?: string
): Promise<{ url: string; player: string }> {
  const link = await fetchMpvLink(movieID)
  if (isIOSDevice()) {
    return { url: senPlayerURL(link, name), player: 'SenPlayer' }
  }
  return { url: link.url, player: 'MPV' }
}
