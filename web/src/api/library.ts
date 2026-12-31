import {
  keepPreviousData,
  queryOptions,
  useMutation,
  useQuery,
  useQueryClient,
  type QueryClient
} from '@tanstack/react-query'

import { apiGet, apiPost, apiPut } from '@/api/client'
import type { DiscoverMovieDetail } from '@/api/discover'
import { actorKeys, historyKeys, libraryKeys, subscriptionKeys } from '@/api/keys'
import { movieStateKeys } from '@/api/movie-states'
import { refreshQueries, updateIfCurrent } from '@/api/query-refresh'
import { useTaskStreamConnected } from '@/api/task-stream'
import {
  parseTask,
  taskKeys,
  taskRefreshKeys,
  type LibrarySource,
  type ScanTask,
  type Task
} from '@/api/tasks'
import type { ScrapeStatus } from '@/lib/library'
import type { SourceKind } from './sources'

export type { ScrapeStatus } from '@/lib/library'

export const LIBRARY_PAGE_SIZE = 20

export type LibraryEntity = { provider?: string; id?: string; name: string }

export type LibraryMovie = {
  id: number
  code: string
  title: string
  cover?: string
  poster?: string
  fanart?: string
  release_date?: string
  duration: number
  rating: number
  maker?: LibraryEntity
  series?: LibraryEntity
  director?: LibraryEntity
  actors: LibraryEntity[]
  tags: Array<{ id: number; provider: string; source_id: string; name: string }>
  scrape_status: ScrapeStatus
  source?: string
  file_sources?: string[]
  has_subtitle?: boolean
  has_uncensored?: boolean
  has_cracked?: boolean
  finished?: boolean
  favorite: boolean
}

export type LibraryPage = {
  source?: LibrarySource
  movies: LibraryMovie[]
  total: number
  page: number
  limit: number
}

export type LibraryFilterOption = { id: string; name: string }

export type LibraryFilterOptions = {
  actors: LibraryFilterOption[]
  makers: LibraryFilterOption[]
  series: LibraryFilterOption[]
}

export type BrowseLibraryParams = {
  q?: string
  sort?: 'recent' | 'rating' | 'release'
  source?: SourceKind
  status?: ScrapeStatus
  favorite?: boolean
  actorNames?: string[]
  makerNames?: string[]
  seriesNames?: string[]
  page?: number
  limit?: number
}

export { libraryKeys }

export type LibraryMovieDetail = Omit<DiscoverMovieDetail, 'release_status'> & {
  library_id: number
  scrape_status: LibraryMovie['scrape_status']
  source?: string
  file_sources?: string[]
}

export function useLibraryMovie(id: number) {
  return useQuery({
    queryKey: libraryKeys.detail(id),
    queryFn: ({ signal }) =>
      apiGet<LibraryMovieDetail>(`/api/library/movies/${id}`, undefined, signal),
    staleTime: 5 * 60_000,
    gcTime: 30 * 60_000
  })
}

export function useTopRatedMovies() {
  return useQuery({
    queryKey: libraryKeys.topRated(),
    queryFn: ({ signal }) => apiGet<LibraryMovie[]>('/api/library/top-rated', undefined, signal)
  })
}

export function recentMoviesOptions() {
  return browseLibraryMoviesOptions({ sort: 'recent', page: 1, limit: 12 })
}

export function useRecentMovies() {
  return useQuery(recentMoviesOptions())
}

export function browseLibraryMoviesOptions(params: BrowseLibraryParams) {
  return queryOptions({
    queryKey: libraryKeys.browse(params),
    placeholderData: keepPreviousData,
    queryFn: ({ signal }) =>
      apiGet<LibraryPage>(
        '/api/library/browse',
        {
          q: params.q,
          sort: params.sort,
          source: params.source,
          status: params.status,
          favorite: params.favorite ? 'true' : undefined,
          actor: params.actorNames,
          maker: params.makerNames,
          series: params.seriesNames,
          page: params.page,
          limit: params.limit
        },
        signal
      )
  })
}

export function useBrowseLibraryMovies(params: BrowseLibraryParams) {
  return useQuery(browseLibraryMoviesOptions(params))
}

export function useLibraryFilterOptions() {
  return useQuery({
    queryKey: libraryKeys.filterOptions,
    queryFn: ({ signal }) =>
      apiGet<LibraryFilterOptions>('/api/library/filter-options', undefined, signal),
    staleTime: 5 * 60_000
  })
}

export function useStartLibraryScan() {
  const queryClient = useQueryClient()
  const streamConnected = useTaskStreamConnected()
  return useMutation({
    mutationFn: async (rebuild: boolean) =>
      parseTask(await apiPost<unknown>(rebuild ? '/api/library/rebuild' : '/api/library/scan')),
    onMutate: () => queryClient.getQueryData<Task[]>(taskKeys.all),
    onSuccess: (task, _rebuild, previous) => {
      cacheScanTask(queryClient, task, previous)
      return refreshQueries(queryClient, ...taskRefreshKeys(streamConnected))
    }
  })
}

export function useRescrapeFailedMovies() {
  const queryClient = useQueryClient()
  const streamConnected = useTaskStreamConnected()
  return useMutation({
    mutationFn: () =>
      apiPost<{ created: number; reused: number; skipped: number }>('/api/library/scrape-failed'),
    meta: { errorTitle: '提交重新刮削失败' },
    onSuccess: () =>
      refreshQueries(queryClient, ...taskRefreshKeys(streamConnected), libraryKeys.all)
  })
}

export function useFailedRescrapeCount() {
  return useQuery({
    queryKey: libraryKeys.scrapeFailed,
    queryFn: ({ signal }) =>
      apiGet<{ count: number }>('/api/library/scrape-failed', undefined, signal),
    staleTime: 15_000
  })
}

export function useLibraryPending() {
  return useQuery({
    queryKey: libraryKeys.pending,
    queryFn: ({ signal }) => apiGet<{ count: number }>('/api/library/pending', undefined, signal),
    staleTime: 30_000
  })
}

export function useRescrapeLibraryMovie(id: number) {
  const queryClient = useQueryClient()
  const streamConnected = useTaskStreamConnected()
  return useMutation({
    mutationFn: async (code?: string) =>
      parseTask(await apiPost<unknown>(`/api/library/movies/${id}/scrape`, { code })),
    onMutate: () => queryClient.getQueryData<Task[]>(taskKeys.all),
    onSuccess: (task, _code, previous) => {
      cacheScanTask(queryClient, task, previous)
      return refreshQueries(
        queryClient,
        ...taskRefreshKeys(streamConnected),
        libraryKeys.all,
        movieStateKeys.all
      )
    }
  })
}

export function useSetMovieFavorite() {
  const queryClient = useQueryClient()
  return useMutation({
    mutationFn: ({ id, favorite }: { id: number; favorite: boolean }) =>
      apiPut<{ favorite: boolean }>(`/api/library/movies/${id}/favorite`, { favorite }),
    meta: { errorTitle: '更新收藏失败' },
    onSuccess: () =>
      refreshQueries(
        queryClient,
        libraryKeys.all,
        subscriptionKeys.feeds,
        historyKeys.all,
        actorKeys.details
      )
  })
}

function cacheScanTask(queryClient: QueryClient, task: ScanTask, previous: Task[] | undefined) {
  updateIfCurrent(queryClient, taskKeys.all, previous, tasks => [
    task,
    ...(tasks ?? []).filter(item => item.id !== task.id)
  ])
}
