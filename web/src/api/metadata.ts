import { settingsKeys } from './keys'
import { toggleListApi, type ToggleSource } from './toggle-list'

// Settings toggles share one shape; this is distinct from the actor profile
// source (`ActorSource`) exported by api/actors.
export type ScrapingSource = ToggleSource
export type ActorSourceToggle = ToggleSource

export const sourceNames: Record<string, string> = {
  fanza: 'FANZA',
  avwho: 'avwho',
  fc2: 'FC2 官方',
  fc2db: 'FC2 备用库',
  heyzo: 'HEYZO 官方',
  pacopacomama: 'Pacopacomama 官方',
  javdb: 'JavDB',
  javbus: 'JavBus',
  javbooks: 'JavBooks',
  jav321: 'Jav321',
  avmoo: 'AVMOO',
  tokyohot: 'Tokyo-Hot',
  heydouga: 'Hey動画',
  caribbeancom: 'Caribbeancom',
  caribbeancompr: 'Caribbeancom Premium',
  c0930: 'C0930',
  h0930: 'H0930',
  h4610: 'H4610',
  '10musume': '10musume',
  muramura: 'ムラムラ',
  dahlia: 'Dahlia',
  duga: 'DUGA',
  r18dev: 'r18.dev',
  onepondo: '一本道',
  codeav: 'CodeAV',
  freejavbt: 'FreeJavBT'
}

export const actorSourceNames: Record<string, string> = {
  'av-league': 'AV-LEAGUE',
  'minnano-av': 'MINNANO-AV',
  gfriends: 'gfriends'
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
