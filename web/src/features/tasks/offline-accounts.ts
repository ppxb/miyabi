import type { PanAccountStatus } from '@/api/pan'
import { panProvider, type PanProvider } from '@/lib/source'

export type OfflineAccount = {
  id: string
  directoryID: string
  name: string
  directory: string
  provider: PanProvider
}

export function offlineAccountKey(account: Pick<OfflineAccount, 'id' | 'directoryID'>) {
  return `${account.id}:${account.directoryID}`
}

/** Mounted account directories that can receive an offline download. */
export function offlineAccounts(statuses: PanAccountStatus[] | undefined): OfflineAccount[] {
  return (statuses ?? []).flatMap(status =>
    status.connected && status.account
      ? (status.directories ?? []).map(directory => ({
          id: status.account!.id,
          directoryID: directory.id,
          name: status.account!.name || status.account!.id,
          directory: directory.path || directory.name,
          provider: panProvider(status.provider)
        }))
      : []
  )
}
