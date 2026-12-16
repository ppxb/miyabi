import { useQuery } from '@tanstack/react-query'
import { useEffect } from 'react'

import { apiDelete, apiGet, apiPost } from '@/api/client'
import { playKeys } from '@/api/keys'
import type { LibrarySource } from '@/api/tasks'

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
  progress_generation?: string
  file_id: string
  sources: PlaySource[]
  source: LibrarySource
  resume?: PlaybackResume
}

export type PlaybackProgressVersion = { generation: string; sequence: number }

export function savePlaybackProgress(
  movieID: number,
  fileID: string,
  position: number,
  duration: number,
  settings?: PlaybackSettings,
  options?: { keepalive?: boolean; version?: PlaybackProgressVersion }
) {
  return apiPost(
    '/api/play/progress',
    {
      movie_id: movieID,
      file_id: fileID,
      position,
      duration,
      settings,
      ...(options?.version ? { version: options.version } : {})
    },
    { keepalive: options?.keepalive }
  )
}

const options = {
  gcTime: 0,
  refetchOnReconnect: false
} as const

// A playback session is released on the server when its query unmounts.
export function releasePlayback(id: string) {
  // keepalive lets the release finish while the page unloads.
  return apiDelete<void>(`/api/play/${id}`, { keepalive: true }).catch(error => {
    console.warn(`Failed to release playback session ${id}`, error)
  })
}

function useReleasePlayback(id: string | undefined) {
  useEffect(() => {
    if (!id) return
    return () => {
      void releasePlayback(id)
    }
  }, [id])
}

export function usePlayQualities(fileID: string | undefined, enabled: boolean) {
  const query = useQuery({
    ...options,
    queryKey: playKeys.qualities(fileID),
    queryFn: ({ signal }) => apiGet<Playback>('/api/play/qualities', { file_id: fileID }, signal),
    enabled: enabled && !!fileID
  })
  useReleasePlayback(query.data?.id)

  return query
}

export type MpvLink = {
  url: string
  video_url?: string
  relay_url?: string
  subtitle_url?: string
}

/** Build the external player link for a movie's primary file and subtitle. */
export function fetchMpvLink(movieID: number) {
  return apiGet<MpvLink>('/api/mpv-link', {
    movie_id: movieID,
    origin: window.location.origin
  })
}

export function useStartMoviePlayback(movieID: number | null) {
  const query = useQuery({
    ...options,
    queryKey: playKeys.start(movieID),
    queryFn: ({ signal }) =>
      apiGet<Playback>('/api/play/start', { movie_id: movieID ?? undefined }, signal),
    enabled: movieID !== null
  })
  useReleasePlayback(query.data?.id)

  return query
}
