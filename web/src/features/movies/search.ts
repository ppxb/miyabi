import type { SourceKind } from '@/api/sources'
import { isScrapeStatus, type ScrapeStatus } from '@/lib/library'
import { isSourceKind } from '@/lib/source'
import { parseSearchPage, parseSearchText } from '@/lib/search-schema'
import type { MoviesFilter } from './types'

/** URL search state for the movies page. List filters are comma-joined strings. */
export type MoviesSearch = {
  q?: string
  sort?: 'recent' | 'rating' | 'release'
  source?: SourceKind
  status?: ScrapeStatus
  actors?: string
  makers?: string
  series?: string
  page?: number
}

function splitList(value?: string): string[] | undefined {
  if (!value) return undefined
  const items = value
    .split(',')
    .map(item => item.trim())
    .filter(Boolean)
  return items.length ? items : undefined
}

function joinList(value?: string[]): string | undefined {
  return value && value.length ? value.join(',') : undefined
}

export function validateMoviesSearch(search: Record<string, unknown>): MoviesSearch {
  const { sort, source, status } = search
  return {
    q: parseSearchText(search.q),
    // 'recent' is the default sort, so it stays out of the URL.
    sort: sort === 'rating' || sort === 'release' ? sort : undefined,
    source: isSourceKind(source) ? source : undefined,
    status: isScrapeStatus(status) ? status : undefined,
    actors: parseSearchText(search.actors),
    makers: parseSearchText(search.makers),
    series: parseSearchText(search.series),
    page: parseSearchPage(search.page)
  }
}

export function moviesFilterFromSearch(search: MoviesSearch): MoviesFilter {
  return {
    q: search.q,
    sort: search.sort,
    source: search.source,
    status: search.status,
    actorNames: splitList(search.actors),
    makerNames: splitList(search.makers),
    seriesNames: splitList(search.series)
  }
}

export function moviesSearchFromFilter(filter: MoviesFilter): MoviesSearch {
  return {
    q: filter.q,
    sort: filter.sort,
    source: filter.source,
    status: filter.status,
    actors: joinList(filter.actorNames),
    makers: joinList(filter.makerNames),
    series: joinList(filter.seriesNames)
  }
}
