import type { BrowseLibraryParams } from '@/api/library'
import type { SourceKind } from '@/api/sources'
import { isScrapeStatus, type ScrapeStatus } from '@/lib/library'
import { isSourceKind } from '@/lib/source'
import { parseSearchPage, parseSearchText } from '@/lib/search-schema'

export type MoviesFilter = Omit<BrowseLibraryParams, 'page'>

export type MoviesSearch = {
  q?: string
  sort?: 'recent' | 'rating' | 'release'
  source?: SourceKind
  status?: ScrapeStatus
  actors?: string[]
  makers?: string[]
  series?: string[]
  page?: number
}

function parseFilterNames(value: unknown): string[] | undefined {
  const names = typeof value === 'string' ? value.split(',') : value
  if (!Array.isArray(names)) return undefined
  const valid = names.map(parseSearchText).filter(name => name !== undefined)
  return valid.length ? [...new Set(valid)] : undefined
}

export function validateMoviesSearch(search: Record<string, unknown>): MoviesSearch {
  const { sort, source, status } = search
  return {
    q: parseSearchText(search.q),
    // 'recent' is the default sort, so it stays out of the URL.
    sort: sort === 'rating' || sort === 'release' ? sort : undefined,
    source: isSourceKind(source) ? source : undefined,
    status: isScrapeStatus(status) ? status : undefined,
    actors: parseFilterNames(search.actors),
    makers: parseFilterNames(search.makers),
    series: parseFilterNames(search.series),
    page: parseSearchPage(search.page)
  }
}

export function moviesFilterFromSearch(search: MoviesSearch): MoviesFilter {
  return {
    q: search.q,
    sort: search.sort,
    source: search.source,
    status: search.status,
    actorNames: search.actors,
    makerNames: search.makers,
    seriesNames: search.series
  }
}

export function moviesSearchFromFilter(filter: MoviesFilter): MoviesSearch {
  return {
    q: filter.q,
    sort: filter.sort,
    source: filter.source,
    status: filter.status,
    actors: filter.actorNames?.length ? filter.actorNames : undefined,
    makers: filter.makerNames?.length ? filter.makerNames : undefined,
    series: filter.seriesNames?.length ? filter.seriesNames : undefined
  }
}
