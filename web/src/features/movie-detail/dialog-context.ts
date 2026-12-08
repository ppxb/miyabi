import { createContext } from 'react'

export type MovieDetailTarget =
  | { id: string; code?: string; javdbId?: string }
  | { code: string; javdbId?: string }
  | { libraryId: number; code: string }

export function movieDetailKey(movie: MovieDetailTarget) {
  if ('libraryId' in movie) return `library:${movie.libraryId}`
  return 'id' in movie
    ? `id:${movie.id}:${movie.javdbId ?? ''}`
    : `code:${movie.code}:${movie.javdbId ?? ''}`
}

export const MovieDetailDialogContext = createContext<((movie: MovieDetailTarget) => void) | null>(
  null
)
