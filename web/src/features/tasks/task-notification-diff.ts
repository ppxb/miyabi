import { isOfflineTaskActive, type OfflineSubmission } from '@/api/offline'
import { isTaskActive, type ScanTask } from '@/api/tasks'
import { sourceKey } from '@/lib/source'
import { scanStage, scanStatus } from './scan-status'

export type OfflineEntry = {
  active: boolean
  inLibrary: boolean
  retryable: boolean
  historical: boolean
  fingerprint: string
}

export const scanToastID = (id: number) => `scan:${id}`

export const offlineToastID = (id: number) => `offline:${id}`

function retryRevision(task: ScanTask) {
  return task.retry_count ?? (task.status === 'failed' ? task.updated_at : undefined)
}

function scanResultChanged(old: ScanTask, task: ScanTask) {
  return (
    old.status !== task.status ||
    old.error !== task.error ||
    old.scan.metadata_failed !== task.scan.metadata_failed ||
    old.can_retry !== task.can_retry ||
    old.movie_id !== task.movie_id ||
    old.code !== task.code ||
    old.rebuild !== task.rebuild ||
    retryRevision(old) !== retryRevision(task)
  )
}

export type ScanHistory = {
  entries: Map<number, ScanTask>
  sources: Set<string>
}

export function diffScanNotifications(
  tasks: ScanTask[],
  previous: ScanHistory | undefined,
  announced: Set<string>
) {
  const actions: ScanTask[] = []
  const dismissIDs: string[] = []
  const entries = new Map<number, ScanTask>()
  const sources = new Set<string>()
  let sameScope = !previous?.sources.size

  for (const task of tasks) {
    if (task.offline_task_id) continue
    const source = sourceKey(task.source)
    sources.add(source)
    if (previous?.sources.has(source)) sameScope = true
    entries.set(task.id, task)
  }

  for (const task of entries.values()) {
    if (!previous) continue
    const old = previous.entries.get(task.id)
    if (old === task) continue
    if (old && old.source !== task.source && sourceKey(old.source) !== sourceKey(task.source)) {
      dismissIDs.push(scanToastID(task.id))
      continue
    }
    if (isTaskActive(task)) continue
    if (!old) {
      if (sameScope) actions.push(task)
      continue
    }
    if (isTaskActive(old) || (announced.has(scanToastID(task.id)) && scanResultChanged(old, task))) {
      actions.push(task)
    }
  }

  previous?.entries.forEach((_, id) => {
    if (!entries.has(id)) dismissIDs.push(scanToastID(id))
  })
  const history = { entries, sources: !sources.size && previous ? previous.sources : sources }
  return { actions, dismissIDs, history }
}

export type OfflineContext = {
  tasks: OfflineSubmission[]
  scans: ScanTask[] | undefined
  waiting: boolean
  previous: Map<string, OfflineEntry> | undefined
  dismissed: Set<string>
  announced: Set<string>
}

export function diffOfflineNotifications(ctx: OfflineContext) {
  const actions: { id: string; task: OfflineSubmission; scan?: ScanTask }[] = []
  const dismissIDs: string[] = []
  const nextEntries = new Map<string, OfflineEntry>()
  let scansByID: Map<number, ScanTask> | undefined

  for (const task of ctx.tasks) {
    const id = offlineToastID(task.task_id)
    if (task.scan_task_id && ctx.scans && !scansByID) {
      scansByID = new Map(ctx.scans.map(scan => [scan.id, scan]))
    }
    const scan = task.scan_task_id ? scansByID?.get(task.scan_task_id) : undefined
    const active = isOfflineTaskActive(task)
    const retryable = !!scan?.can_retry
    const progressScan = active && !ctx.waiting && task.phase !== 'downloading' ? scan : undefined
    const fingerprint = JSON.stringify([
      task.code,
      task.status,
      task.phase,
      task.processing,
      task.error,
      task.can_cancel,
      task.scan_task_id,
      retryable,
      active && ctx.waiting,
      active && !ctx.waiting && task.switch_reason,
      task.phase === 'downloading' &&
        !ctx.waiting && [task.progress, task.download_state, task.attempt_count, task.hash],
      progressScan && [
        scanStage(progressScan),
        scanStatus(progressScan),
        progressScan.paused,
        progressScan.scan.metadata_total > 0 && progressScan.progress
      ],
      !active && scan && retryRevision(scan)
    ])
    const old = ctx.previous?.get(id)
    const historical = !active && (!ctx.previous || !!old?.historical)
    nextEntries.set(id, {
      active,
      inLibrary: task.phase === 'in_library',
      retryable,
      historical,
      fingerprint
    })
    if (old?.fingerprint === fingerprint) continue
    const notify = active
      ? !ctx.dismissed.has(id)
      : ctx.announced.has(id) ||
        (!historical && (!old || old.active || (retryable && !old.retryable)))
    if (notify) {
      actions.push({ id, task, scan })
    }

    if (!active && task.phase !== 'in_library' && old?.inLibrary) {
      dismissIDs.push(id)
    }
  }

  ctx.previous?.forEach((_, id) => {
    if (!nextEntries.has(id)) dismissIDs.push(id)
  })

  return { actions, dismissIDs, nextEntries }
}
