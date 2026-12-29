import { toast } from 'sonner'

import { describeApiError } from '@/api/client'
import { fetchMpvLink, type MpvLink } from '@/api/play'
import { writeClipboard } from '@/lib/clipboard'

function userAgent(): string {
  return typeof navigator === 'undefined' ? '' : navigator.userAgent
}

export type ExternalPlayer = 'SenPlayer' | 'MPV' | 'PotPlayer'
export type WindowsExternalPlayer = 'MPV' | 'PotPlayer'

const WINDOWS_PLAYER_KEY = 'miyabi.windows-external-player'

/** Preferred external player for Windows browsers; MPV unless PotPlayer was chosen in settings. */
export function windowsExternalPlayer(): WindowsExternalPlayer {
  try {
    return localStorage.getItem(WINDOWS_PLAYER_KEY) === 'PotPlayer' ? 'PotPlayer' : 'MPV'
  } catch {
    return 'MPV'
  }
}

export function setWindowsExternalPlayer(player: WindowsExternalPlayer): boolean {
  try {
    localStorage.setItem(WINDOWS_PLAYER_KEY, player)
    return true
  } catch {
    // Storage can be unavailable in private or embedded contexts.
    return false
  }
}

/** iPhone, iPad and iPod report an iOS user agent; iPadOS desktop mode reports MacIntel with touch points. */
export function isIOSDevice(): boolean {
  if (typeof navigator === 'undefined') return false
  return (
    /iPad|iPhone|iPod/.test(navigator.userAgent) ||
    (navigator.platform === 'MacIntel' && navigator.maxTouchPoints > 1)
  )
}

/** Name of the external player used on this device; null when no launchable player is known. */
export function externalPlayerName(): ExternalPlayer | null {
  if (isIOSDevice()) return 'SenPlayer'
  const agent = userAgent()
  if (/Android|Macintosh|Mac OS X/i.test(agent)) return 'SenPlayer'
  if (/Windows/i.test(agent)) return windowsExternalPlayer()
  return null
}

/** Menu and button label for the external player fallback. */
export function externalPlayerPlayLabel(): string {
  const player = externalPlayerName()
  return player ? `使用 ${player} 播放` : '复制播放链接'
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

/** Build a PotPlayer bridge deep link for a movie's primary file and optional subtitle. */
export function potPlayerURL(link: MpvLink): string {
  const videoURL = link.video_url || link.relay_url
  if (!videoURL) throw new Error('缺少外部播放地址')
  const params = [`u=${encodeURIComponent(videoURL)}`]
  if (link.subtitle_url) params.push(`s=${encodeURIComponent(link.subtitle_url)}`)
  return `miyabi-potplayer://play?${params.join('&')}`
}

/** Resolve the external action for a movie: a launch URL, or a stream URL to copy when no player is available. */
export async function resolveExternalPlayerURL(
  movieID: number,
  name?: string
): Promise<{ url: string; player: ExternalPlayer | null }> {
  const link = await fetchMpvLink(movieID)
  const player = externalPlayerName()
  if (player === 'SenPlayer') return { url: senPlayerURL(link, name), player }
  if (player === 'MPV') return { url: link.url, player }
  if (player === 'PotPlayer') return { url: potPlayerURL(link), player }
  const url = link.video_url || link.relay_url
  if (!url) throw new Error('缺少外部播放地址')
  return { url, player: null }
}

/** Launch the external player, or copy the stream URL when the platform has no supported player. */
export async function launchExternalPlayer(movieID: number, name?: string): Promise<void> {
  const player = externalPlayerName()
  try {
    const target = await resolveExternalPlayerURL(movieID, name)
    if (target.player) {
      window.location.href = target.url
      return
    }
    try {
      await writeClipboard(target.url)
    } catch {
      toast.error('复制播放链接失败', { description: '请检查浏览器剪贴板权限后重试。' })
      return
    }
    toast.success('已复制播放链接')
  } catch (error) {
    toast.error(player ? `无法唤起 ${player}` : '复制播放链接失败', {
      description: describeApiError(error)
    })
  }
}
