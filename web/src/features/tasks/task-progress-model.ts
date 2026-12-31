import { isOfflineTaskActive, offlineTaskTitle, type OfflineSubmission } from '@/api/offline'
import { isTaskActive, type ScanTask } from '@/api/tasks'
import { clamp } from '@/lib/math'
import { downloadStatus } from './download-status'
import type { PendingOffline } from './pending-offline'
import { scanCount, scanStage, scanStatus } from './scan-status'
import { taskProgressState } from './task-progress-state'

export type ProgressTask = {
  key: string
  progressKey: string
  kind: 'download' | 'scrape'
  title: string
  status: string
  detail?: string
  percent: number | null
  cancelTaskID?: number
}

export type ProgressGroups = {
  downloads: ProgressTask[]
  scrapes: ProgressTask[]
}

function finitePercent(value: number): number | null {
  if (!Number.isFinite(value)) return null
  return clamp(value, 0, 100)
}

function ratioPercent(part: number, total: number): number | null {
  if (!(total > 0)) return null
  return finitePercent((part / total) * 100)
}

export function scanTaskPercent(task: ScanTask): number | null {
  const { scan } = task
  const phase =
    scan.metadata_total > 0
      ? ratioPercent(scan.metadata_completed, scan.metadata_total)
      : scan.directories_discovered > 0
        ? ratioPercent(
            scan.directories_scanned + (scan.directories_skipped ?? 0),
            scan.directories_discovered
          )
        : isTaskActive(task)
          ? null
          : finitePercent(task.progress)
  if (phase === null) return null
  if (!isTaskActive(task)) return task.status === 'done' ? 100 : phase
  // Movie rescrapes have no directory phase, so their metadata count is the
  // whole progress. Library scans also cover scanning and reconciliation.
  if (task.movie_id || task.bulk_rescrape) return phase
  return taskProgressState(scanStage(task), false, phase).value ?? phase
}

function scanTitle(task: ScanTask, fallbackCode?: string) {
  if (fallbackCode) return fallbackCode
  if (task.movie_id) return task.code ?? '重新刮削'
  if (task.bulk_rescrape) return '批量重新刮削'
  return task.rebuild ? '媒体库重建' : '媒体库同步'
}

function scanRow(task: ScanTask, fallbackCode?: string): ProgressTask {
  return {
    key: `scan:${task.id}`,
    progressKey: `scan:${task.id}`,
    kind: 'scrape',
    title: scanTitle(task, fallbackCode),
    status: scanStatus(task),
    detail: scanCount(task),
    percent: scanTaskPercent(task)
  }
}

function downloadRow(task: OfflineSubmission): ProgressTask {
  return {
    key: `offline:${task.task_id}`,
    progressKey: `offline:${task.task_id}:${task.hash}:${task.attempt_count ?? 0}`,
    kind: 'download',
    title: offlineTaskTitle(task),
    status: downloadStatus(task),
    percent: finitePercent(task.progress),
    cancelTaskID: task.can_cancel ? task.task_id : undefined
  }
}

export function collectActiveTasks({
  scans,
  offline,
  pending
}: {
  scans: ScanTask[] | undefined
  offline: OfflineSubmission[] | undefined
  pending: PendingOffline[]
}): ProgressGroups {
  const activeScans = (scans ?? []).filter(isTaskActive)
  const scansByID = new Map(activeScans.map(task => [task.id, task] as const))
  const activeOffline = (offline ?? []).filter(isOfflineTaskActive)
  const activeOfflineByID = new Map(activeOffline.map(task => [task.task_id, task] as const))

  const downloads: ProgressTask[] = pending.map(task => ({
    key: `pending:${task.key}`,
    progressKey: `pending:${task.key}`,
    kind: 'download',
    title: task.code,
    status: '正在提交下载',
    percent: null
  }))
  const claimedScans = new Map<number, string>()
  const waitingScrapes: ProgressTask[] = []

  for (const task of activeOffline) {
    if (task.phase === 'downloading') {
      downloads.push(downloadRow(task))
      continue
    }
    const linked = task.scan_task_id ? scansByID.get(task.scan_task_id) : undefined
    if (linked) {
      if (!claimedScans.has(linked.id)) claimedScans.set(linked.id, offlineTaskTitle(task))
      continue
    }
    waitingScrapes.push({
      key: `offline:${task.task_id}`,
      progressKey: `offline:${task.task_id}`,
      kind: 'scrape',
      title: offlineTaskTitle(task),
      status: task.scan_task_id ? '等待扫描' : '已下载，等待网盘返回文件信息',
      percent: null
    })
  }

  const scrapes: ProgressTask[] = []
  for (const task of activeScans) {
    if (
      task.offline_task_id &&
      activeOfflineByID.has(task.offline_task_id) &&
      !claimedScans.has(task.id)
    ) {
      continue
    }
    scrapes.push(scanRow(task, claimedScans.get(task.id)))
  }
  scrapes.push(...waitingScrapes)
  return { downloads, scrapes }
}

// Clamp each task's displayed progress so late or interleaved snapshots cannot
// make the ring move backwards. Keys include the download candidate so a
// deliberate source switch starts its own progress.
export function stabilizeProgress(
  groups: ProgressGroups,
  previous: ReadonlyMap<string, number>
): { groups: ProgressGroups; values: Map<string, number> } {
  const values = new Map<string, number>()
  const stabilize = (rows: ProgressTask[]) =>
    rows.map(task => {
      if (task.percent === null) return task
      const last = previous.get(task.progressKey)
      const percent = last === undefined ? task.percent : Math.max(last, task.percent)
      values.set(task.progressKey, percent)
      return percent === task.percent ? task : { ...task, percent }
    })
  return {
    groups: { downloads: stabilize(groups.downloads), scrapes: stabilize(groups.scrapes) },
    values
  }
}
