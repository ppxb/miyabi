// Central query and mutation keys. Keep this module free of imports so any API
// module can use the keys it needs without creating an import cycle.

export const actorKeys = {
  all: ['actors'] as const,
  catalog: (q: string, follow: string, page: number, sort = '') =>
    ['actors', 'catalog', q, follow, page, sort] as const,
  catalogs: ['actors', 'catalog'] as const,
  detail: (key: string) => ['actors', 'detail', key] as const,
  // Filmography queries live under the detail prefix so card-badge refreshes
  // (viewed state, subtitles, library admission) invalidate them too.
  works: (key: string, page = 1, filter: 'all' | 'in_library' | 'not_in_library' = 'all') =>
    ['actors', 'detail', key, 'works', filter, page] as const,
  // Actor pages embed library cards, so playback and subtitle changes refresh them.
  details: ['actors', 'detail'] as const
}

export const authKeys = {
  config: ['auth', 'config'] as const
}

export const browseHistoryKeys = {
  viewed: ['browse-history', 'viewed'] as const,
  record: (id: string) => ['browse-history', 'record', id] as const
}

export const discoverKeys = {
  all: ['discover'] as const,
  movies: (params?: unknown) => ['discover', 'movies', params] as const,
  search: (params: unknown) => ['discover', 'search', params] as const,
  tags: (zone: string) => ['discover', 'tags', zone] as const,
  movie: (id: string, javdbID?: string) => ['discover', 'movie', id, javdbID ?? ''] as const,
  magnets: (id: string, code?: string, javdbID?: string) =>
    ['discover', 'magnets', id, code ?? '', javdbID ?? ''] as const
}

export const headerSearchKeys = {
  movies: (query: string) => ['header-search', 'movies', query] as const,
  actors: (query: string) => ['header-search', 'actors', query] as const
}

export const historyKeys = {
  all: ['history'] as const,
  page: (page: number) => ['history', page] as const
}

export const libraryKeys = {
  all: ['library'] as const,
  detail: (id: number) => ['library', 'detail', id] as const,
  browse: (params: unknown) => ['library', 'browse', params] as const,
  topRated: () => ['library', 'top-rated'] as const,
  filterOptions: ['library', 'filter-options'] as const,
  scrapeFailed: ['library', 'scrape-failed'] as const,
  pending: ['library', 'pending'] as const,
  // Lists that render card badges (finished, has_subtitle). Progress and
  // subtitle changes refresh these instead of every library query.
  cards: [
    ['library', 'browse'],
    ['library', 'top-rated']
  ] as const
}

export const movieStateKeys = {
  all: ['movie-states'] as const,
  movie: (id: string) => ['movie-states', id] as const
}

export const offlineKeys = {
  all: ['offline'] as const,
  activity: ['offline', 'activity'] as const,
  code: (code: string) => ['offline', 'code', code] as const
}

export const panKeys = {
  // Prefix covering the account list, per-account status and directory files.
  accounts: ['pan', 'accounts'] as const,
  accountStatus: (accountID: string) => ['pan', 'accounts', accountID] as const,
  accountFiles: (accountID: string, directoryID: string, page: number) =>
    ['pan', 'accounts', accountID, 'files', directoryID, page] as const,
  login: (provider: '115' | 'guangya' | 'pikpak', id: string) =>
    ['pan', 'login', provider, id] as const
}

export const playKeys = {
  qualities: (fileID: string | undefined) => ['play', 'qualities', fileID] as const,
  start: (movieID: number | null) => ['play', 'start', movieID] as const
}

// Settings screens share the ['settings'] prefix. Keeping every settings key
// here prevents same-named settings from pointing at different cache entries.
export const settingsKeys = {
  system: ['settings', 'system'] as const,
  logs: ['settings', 'logs'] as const,
  scraping: ['settings', 'scraping'] as const,
  actorSources: ['settings', 'actor-sources'] as const,
  sources: ['settings', 'sources'] as const,
  magnetSources: ['settings', 'magnet-sources'] as const,
  emby: ['settings', 'emby'] as const,
  jellyfin: ['settings', 'jellyfin'] as const,
  server: ['settings', 'server'] as const,
  builtinEmby: ['settings', 'builtin-emby'] as const,
  network: ['settings', 'network'] as const,
  subscription: ['settings', 'subscription'] as const,
  javdb: ['settings', 'javdb'] as const,
  javdbStatus: ['settings', 'javdb', 'status'] as const,
  latestRelease: ['settings', 'latest-release'] as const
}

export const SUBSCRIPTION_PAGE_SIZE = 20

export type SubscriptionKind = 'movie' | 'actor'

export const subscriptionKeys = {
  all: ['subscriptions'] as const,
  targets: (kind?: SubscriptionKind) => ['subscriptions', 'targets', kind ?? 'all'] as const,
  list: (kind: SubscriptionKind, page = 1, limit = SUBSCRIPTION_PAGE_SIZE) =>
    ['subscriptions', 'list', kind, { page, limit }] as const,
  lists: ['subscriptions', 'list'] as const,
  feed: (actorID: number | null, page = 1) =>
    ['subscriptions', 'feed', actorID ?? 'all', page] as const,
  feeds: ['subscriptions', 'feed'] as const
}

export const subtitleKeys = {
  all: ['subtitles'] as const,
  tracks: (movieID: number) => ['subtitles', movieID, 'tracks'] as const,
  search: (movieID: number) => ['subtitles', movieID, 'search'] as const,
  preview: (movieID: number, url?: string) => ['subtitles', movieID, 'preview', url] as const,
  cues: (movieID: number, trackID: number) => ['subtitles', movieID, 'cues', trackID] as const
}

export const taskKeys = { all: ['tasks'] as const }
