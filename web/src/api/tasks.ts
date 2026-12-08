import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'

import { apiGet, apiPost, apiPut } from '@/api/client'
import { offlineKeys, taskKeys } from '@/api/keys'
import { refreshQueries } from '@/api/query-refresh'
import type { PanDirectory } from '@/api/pan'
import { useTaskStreamAvailable, useTaskStreamConnected } from '@/api/task-stream'

export type LibrarySource = {
  provider?: string
  account_id: string
  directory: PanDirectory
}

export type TaskRevisions = {
  library: number
  offline: number
  monitor: number
  subscriptions?: number
  instance?: string
}

export const TASK_STATUSES = ['queued', 'running', 'done', 'failed'] as const
export type TaskStatus = (typeof TASK_STATUSES)[number]

export const TASK_STAGES = [
  'queued',
  'scanning',
  'reconciling',
  'scraping',
  'artwork',
  'done'
] as const
export type TaskStage = (typeof TASK_STAGES)[number]

type TaskBase = {
  id: number
  status: TaskStatus
  progress: number
  error?: string
  can_retry?: boolean
  retry_at?: string
  retry_count?: number
  created_at: string
  updated_at: string
}

export type ScanTask = TaskBase & {
  type: 'scan'
  movie_id?: number
  code?: string
  rebuild?: boolean
  bulk_rescrape?: boolean
  source: LibrarySource
  offline_task_id?: number
  paused?: boolean
  scan: {
    stage: TaskStage
    current_path: string
    directories_discovered: number
    directories_scanned: number
    directories_skipped?: number
    files_scanned: number
    video_files: number
    matched_files: number
    unmatched_files: number
    movies: number
    removed_files: number
    removed_movies: number
    metadata_total: number
    metadata_completed: number
    metadata_retrying?: number
    metadata_failed?: number
  }
}

export type Task = ScanTask

export { taskKeys }

// The task SSE stream pushes authoritative snapshots, so refresh over HTTP
// only while it is unavailable.
export function taskRefreshKeys(streamConnected: boolean) {
  return streamConnected ? [] : [taskKeys.all]
}

export function useTasks() {
  const streamAvailable = useTaskStreamAvailable()
  return useQuery({
    queryKey: taskKeys.all,
    queryFn: async ({ signal }) =>
      parseTasks(await apiGet<unknown>('/api/tasks', undefined, signal)),
    staleTime: Infinity,
    // The SSE stream sends an authoritative snapshot on connect; only fall
    // back to an extra HTTP fetch once the stream is known to be unavailable.
    refetchOnMount: streamAvailable ? false : 'always'
  })
}

export function useRetryTask() {
  const queryClient = useQueryClient()
  const streamConnected = useTaskStreamConnected()
  return useMutation({
    mutationFn: async (id: number) => parseTask(await apiPost<unknown>(`/api/tasks/${id}/retry`)),
    onSuccess: () =>
      refreshQueries(queryClient, ...taskRefreshKeys(streamConnected), offlineKeys.all),
    meta: { errorTitle: '重试失败' }
  })
}

export function useSetLibraryPaused() {
  const queryClient = useQueryClient()
  const streamConnected = useTaskStreamConnected()
  return useMutation({
    mutationFn: (paused: boolean) => apiPut('/api/tasks/library-control', { paused }),
    onSuccess: () => refreshQueries(queryClient, ...taskRefreshKeys(streamConnected)),
    meta: { errorTitle: '操作失败' }
  })
}

export function isScanTask(task: Task): task is ScanTask {
  return task.type === 'scan'
}

export function isTaskActive(task: Task) {
  return task.status === 'queued' || task.status === 'running'
}

export function isTaskStatus(value: unknown): value is TaskStatus {
  return typeof value === 'string' && (TASK_STATUSES as readonly string[]).includes(value)
}

function isTask(value: unknown): value is Task {
  if (typeof value !== 'object' || value === null) return false
  const candidate = value as { type?: unknown; status?: unknown; scan?: { stage?: unknown } }
  // Stage values are free-form on the backend; unknown stages degrade to the
  // "等待进度同步" UI instead of rejecting the whole task snapshot.
  return (
    candidate.type === 'scan' &&
    isTaskStatus(candidate.status) &&
    typeof candidate.scan?.stage === 'string'
  )
}

/** Validates the task status contract at the API boundary. */
export function parseTask(value: unknown): Task {
  if (!isTask(value)) throw new Error('invalid task response')
  return value
}

export function parseTasks(value: unknown): Task[] {
  if (!Array.isArray(value) || !value.every(isTask)) {
    throw new Error('invalid task response')
  }
  return value
}
