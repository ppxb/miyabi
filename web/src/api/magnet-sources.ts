import { settingsKeys } from './keys'
import { toggleListApi, type ToggleSource } from './toggle-list'

export type MagnetSource = ToggleSource

export const magnetSourceNames: Record<string, string> = {
  sukebei: 'Sukebei',
  projectjav: 'ProjectJav'
}

const magnetSourceApi = toggleListApi<MagnetSource>(
  '/api/settings/magnet-sources',
  settingsKeys.magnetSources
)

export const useMagnetSources = magnetSourceApi.useList
export const useUpdateMagnetSources = magnetSourceApi.useUpdate
