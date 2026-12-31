import { queryOptions, useMutation, useQuery, useQueryClient } from '@tanstack/react-query'

import { apiGet, apiPost } from '@/api/client'
import { offlineKeys } from '@/api/keys'
import { movieStateKeys } from '@/api/movie-states'
import { refreshQueries, updateIfCurrent } from '@/api/query-refresh'
import type { LibrarySource } from '@/api/tasks'
import { sameSource } from '@/lib/source'

export function isOfflineTaskActive(task: OfflineSubmission) {
  return task.phase === 'downloading' || task.processing
}

export type OfflineSubmission = {
  task_id: number
  code: string
  library_id?: number
  account_id: string
  directory_id: string
  scan_task_id?: number
  hash: string
  status: 'queued' | 'running' | 'done' | 'failed' | 'cancelled'
  phase: 'available' | 'downloading' | 'processing' | 'in_library' | 'downloaded'
  processing: boolean
  progress: number
  error?: string
  download_state?:
    | 'queued'
    | 'stalled'
    | 'exhausted'
    | 'switching'
    | 'submitting'
    | 'cancelling'
    | 'waiting'
  attempt_count?: number
  switch_reason?: string
  can_cancel?: boolean
  can_switch?: boolean
  retry_at?: string
}

export type OfflineActivity = { source?: LibrarySource; tasks: OfflineSubmission[] }

export function offlineTaskTitle(task: Pick<OfflineSubmission, 'code' | 'hash'>) {
  return task.code || task.hash.slice(0, 8)
}

export { offlineKeys }

const activityOptions = queryOptions({
  queryKey: offlineKeys.activity,
  queryFn: ({ signal }) => apiGet<OfflineActivity>('/api/offline/tasks', undefined, signal),
  staleTime: Infinity,
  refetchOnMount: 'always'
})

// Poll only while the SSE stream is unavailable: task-events refreshes this
// query on every offline revision change, so a connected client needs no polls.
export function offlineActivityOptions(poll: boolean) {
  return queryOptions({
    ...activityOptions,
    refetchInterval: query =>
      poll && query.state.data?.tasks.some(isOfflineTaskActive) ? 5000 : false
  })
}

export function useOfflineActivity(poll = true) {
  return useQuery(offlineActivityOptions(poll))
}

export function useMovieOfflineTasks(movieID: string, poll = true) {
  return useQuery(
    queryOptions({
      queryKey: offlineKeys.code(movieID),
      queryFn: ({ signal }) =>
        apiGet<OfflineActivity>('/api/offline/tasks', { code: movieID }, signal),
      staleTime: Infinity,
      refetchOnMount: 'always',
      refetchInterval: query =>
        poll && query.state.data?.tasks.some(isOfflineTaskActive) ? 5000 : false
    })
  )
}

function mergeSubmission(activity: OfflineActivity | undefined, submission: OfflineSubmission) {
  return activity
    ? {
        ...activity,
        tasks: [
          submission,
          ...activity.tasks.filter(
            task => task.task_id !== submission.task_id && task.hash !== submission.hash
          )
        ]
      }
    : activity
}

function replaceSubmission(activity: OfflineActivity | undefined, submission: OfflineSubmission) {
  return activity
    ? {
        ...activity,
        tasks: activity.tasks.map(task => (task.task_id === submission.task_id ? submission : task))
      }
    : activity
}

export function useAddOffline(movieID: string) {
  const queryClient = useQueryClient()
  const codeKey = offlineKeys.code(movieID)
  return useMutation({
    mutationFn: ({
      accountID,
      directoryID,
      hash
    }: {
      accountID: string
      directoryID: string
      hash: string
    }) =>
      apiPost<OfflineSubmission>(`/api/discover/movies/${encodeURIComponent(movieID)}/offline`, {
        account_id: accountID,
        directory_id: directoryID,
        hash
      }),
    onMutate: () => ({
      activity: queryClient.getQueryData<OfflineActivity>(offlineKeys.activity),
      code: queryClient.getQueryData<OfflineActivity>(codeKey)
    }),
    onSuccess: (submission, _vars, previous) => {
      // Merge the new task unless a read/SSE refresh already superseded it.
      updateIfCurrent(queryClient, offlineKeys.activity, previous.activity, activity =>
        mergeSubmission(activity, submission)
      )
      updateIfCurrent(queryClient, codeKey, previous.code, activity =>
        mergeSubmission(activity, submission)
      )
      void refreshQueries(queryClient, movieStateKeys.all, offlineKeys.all)
    }
  })
}

export function useAddOfflineLink() {
  const queryClient = useQueryClient()
  return useMutation({
    mutationFn: ({
      accountID,
      directoryID,
      link
    }: {
      accountID: string
      directoryID: string
      link: string
    }) =>
      apiPost<OfflineSubmission>('/api/offline/tasks', {
        account_id: accountID,
        directory_id: directoryID,
        link
      }),
    onMutate: () => ({
      activity: queryClient.getQueryData<OfflineActivity>(offlineKeys.activity)
    }),
    onSuccess: (submission, _vars, previous) => {
      updateIfCurrent(queryClient, offlineKeys.activity, previous.activity, activity =>
        mergeSubmission(activity, submission)
      )
      void refreshQueries(queryClient, offlineKeys.all)
    }
  })
}

export function useOfflineControl(action: 'cancel' | 'next', movieID?: string) {
  const queryClient = useQueryClient()
  const codeKey = movieID ? offlineKeys.code(movieID) : undefined
  return useMutation({
    mutationFn: (taskID: number) =>
      apiPost<OfflineSubmission>(`/api/offline/tasks/${taskID}/${action}`),
    onMutate: () => ({
      activity: queryClient.getQueryData<OfflineActivity>(offlineKeys.activity),
      code: codeKey ? queryClient.getQueryData<OfflineActivity>(codeKey) : undefined
    }),
    onSuccess: (submission, _taskID, previous) => {
      updateIfCurrent(queryClient, offlineKeys.activity, previous.activity, activity =>
        activity && sameSource(activity.source, submission)
          ? replaceSubmission(activity, submission)
          : activity
      )
      if (codeKey && previous.code !== undefined) {
        updateIfCurrent(queryClient, codeKey, previous.code, activity =>
          replaceSubmission(activity, submission)
        )
      }
      void refreshQueries(queryClient, movieStateKeys.all)
    },
    onSettled: () => refreshQueries(queryClient, offlineKeys.all),
    meta: { errorTitle: action === 'cancel' ? '取消下载失败' : '切换磁力失败' }
  })
}
