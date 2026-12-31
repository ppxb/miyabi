export const MOVIES_VIEW_STORAGE_KEY = 'miyabi-movies-view'
export type MoviesView = 'grid' | 'list'

export function parseMoviesView(value: string | null): MoviesView {
  return value === 'list' ? 'list' : 'grid'
}

export function readMoviesView(): MoviesView {
  try {
    return parseMoviesView(localStorage.getItem(MOVIES_VIEW_STORAGE_KEY))
  } catch {
    return 'grid'
  }
}

export function saveMoviesView(view: MoviesView) {
  try {
    localStorage.setItem(MOVIES_VIEW_STORAGE_KEY, view)
  } catch {
    return
  }
}
