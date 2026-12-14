import { settingsKeys } from './keys'
import { sourceNames } from './source-names'
import { toggleListApi, type ToggleSource } from './toggle-list'

export { sourceNames }

export const movieLabels = { maker: '厂商', empty: 'N/A' }

// Settings toggles share one shape; this is distinct from the actor profile
// source (`ActorSource`) exported by api/actors.
export type ScrapingSource = ToggleSource
export type ActorSourceToggle = ToggleSource

export const actorSourceNames: Record<string, string> = {
  'av-league': 'AV-LEAGUE',
  'minnano-av': 'MINNANO-AV',
  gfriends: 'gfriends'
}

export function actorSourceName(provider: string) {
  return actorSourceNames[provider] ?? sourceNames[provider] ?? provider
}

const scrapingApi = toggleListApi<ScrapingSource>('/api/settings/scraping', settingsKeys.scraping)
const actorSourceApi = toggleListApi<ActorSourceToggle>(
  '/api/settings/actor-sources',
  settingsKeys.actorSources
)

export const useScrapingSources = scrapingApi.useList
export const useUpdateScrapingSources = scrapingApi.useUpdate
export const useActorSources = actorSourceApi.useList
export const useUpdateActorSources = actorSourceApi.useUpdate
