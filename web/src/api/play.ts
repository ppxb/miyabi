import { useQuery } from '@tanstack/react-query'
import { useEffect } from 'react'

import { apiDelete, apiGet, apiPost } from '@/api/client'
import { playKeys } from '@/api/keys'

export type PlaySource = { src: string; type: string; label: string }

// Unified, extensible per-movie playback preferences. Future preferences
// (subtitles, audio tracks, ...) are just new fields here.
export type PlaybackSettings = {
  rate?: number
  quality?: string
  /** Chosen subtitle track id, or 'off'. */
  subtitle?: string
  /** Seconds the subtitle cues are shifted by; 0 is a saved choice too. */
  subtitle_offset?: number
}

export type PlaybackResume = {
  file_id: string
  position: number
  duration: number
  settings?: PlaybackSettings
}

export type Playback = {
  id: string
  file_id: string
  sources: PlaySource[]
  source: {
    provider?: string
    account_id: string
    directory: { id: string; name: string; path: string }
  }
  resume?: PlaybackResume
}

export function savePlaybackProgress(
  movieID: number,
  fileID: string,
  position: number,
  duration: number,
  settings?: PlaybackSettings
) {
  return apiPost('/api/play/progress', {
    movie_id: movieID,
    file_id: fileID,
    position,
    duration,
    settings
  })
}

const options = {
  gcTime: 0,
  staleTime: Infinity,
  refetchOnReconnect: false
} as const

export function usePlayQualities(fileID: string | undefined, enabled: boolean) {
  const query = useQuery({
    ...options,
    staleTime: 0,
    queryKey: playKeys.qualities(fileID),
    queryFn: ({ signal }) =>
      apiGet<Playback>('/api/play/qualities', { file_id: fileID ?? undefined }, signal),
    enabled: enabled && !!fileID
  })
  const id = query.data?.id

  useEffect(() => {
    if (!id) return
    return () => {
      void apiDelete(`/api/play/${id}`).catch(() => {})
    }
  }, [id])

  return query
}

export type MpvLink = { url: string; video_url?: string; relay_url?: string }

/** Build the miyabi-mpv:// deep link for a movie's primary file and subtitle. */
export function fetchMpvLink(movieID: number) {
  return apiGet<MpvLink>('/api/mpv-link', { movie_id: movieID })
}

export function useStartMoviePlayback(movieID: number | null) {
  const query = useQuery({
    ...options,
    staleTime: 0,
    queryKey: playKeys.start(movieID),
    queryFn: ({ signal }) =>
      apiGet<Playback>('/api/play/start', { movie_id: movieID ?? undefined }, signal),
    enabled: movieID !== null
  })
  const id = query.data?.id

  useEffect(() => {
    if (!id) return
    return () => {
      void apiDelete(`/api/play/${id}`).catch(() => {})
    }
  }, [id])

  return query
}
