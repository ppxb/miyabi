import { settingsKeys } from './keys'
import { toggleListApi, type ToggleSource } from './toggle-list'

export type MagnetSource = ToggleSource

const magnetSourceApi = toggleListApi<MagnetSource>(
  '/api/settings/magnet-sources',
  settingsKeys.magnetSources
)

export const useMagnetSources = magnetSourceApi.useList
export const useUpdateMagnetSources = magnetSourceApi.useUpdate
