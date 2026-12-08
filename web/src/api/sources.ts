import { settingsKeys } from '@/api/keys'
import { toggleListApi } from '@/api/toggle-list'
import type { SourceKind } from '@/lib/source'

export type { SourceKind }

export type StorageSource = {
  id: string
  kind: SourceKind
  name: string
  enabled: boolean
  config?: Record<string, string>
}

const sourcesApi = toggleListApi<StorageSource>('/api/settings/sources', settingsKeys.sources, {
  meta: { errorTitle: '存储源保存失败' },
  invalidateOnError: true
})

export const useSources = sourcesApi.useList
export const useSaveSources = sourcesApi.useUpdate
