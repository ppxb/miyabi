import { useQueryClient } from '@tanstack/react-query'
import { toast } from 'sonner'

import { isOfflineTaskActive, offlineTaskTitle, type OfflineSubmission } from '@/api/offline'
import { isTaskActive, taskKeys, type ScanTask } from '@/api/tasks'
import { offlineToastID, scanToastID } from './task-notification-diff'
import { TaskToastActions } from './task-toast-actions'

type TaskToastOptions = {
  onDismiss?: () => void
}

// Routine completions clear quickly; failures and warnings stay long enough to act on.
const completedToastDuration = 3000
const attentionToastDuration = 8000

function taskToastOptions(
  id: string,
  options: TaskToastOptions = {},
  retryTaskID?: number,
  cancelTaskID?: number
) {
  return {
    id,
    // Same-id toast updates merge options, so explicitly clear a previous spinner icon.
    icon: undefined,
    duration: attentionToastDuration,
    onDismiss: options.onDismiss,
    action:
      retryTaskID !== undefined || cancelTaskID !== undefined ? (
        <TaskToastActions retryTaskID={retryTaskID} cancelTaskID={cancelTaskID} />
      ) : undefined
  }
}

export function notifyTaskError(id: string, title: string, description: string) {
  toast.error(title, { ...taskToastOptions(id), description })
}

export function useNotifyScanTask() {
  const queryClient = useQueryClient()
  return (task: ScanTask) => {
    // Mutation callbacks may run after a refresh or SSE has already finished the task.
    const latest = queryClient
      .getQueryData<ScanTask[]>(taskKeys.all)
      ?.find(item => item.id === task.id)
    notifyScanTask(latest ?? task)
  }
}

export function notifyScanTask(task: ScanTask, options: TaskToastOptions = {}) {
  // In-progress scans use the header ring indicator instead of a toast;
  // only terminal results (completed/failed) surface a notification.
  if (isTaskActive(task)) return
  const action = task.rebuild ? '重建' : '同步'
  const title = task.movie_id ? `${task.code} 重新刮削` : `媒体库${action}`
  const props = taskToastOptions(
    scanToastID(task.id),
    options,
    task.can_retry ? task.id : undefined
  )
  if (task.status === 'failed') {
    toast.error(task.scan.metadata_failed && !task.movie_id ? `${title}结束` : `${title}失败`, {
      ...props,
      description:
        task.scan.metadata_failed && !task.movie_id
          ? `${task.scan.metadata_failed} 部影片失败`
          : task.error
    })
  } else {
    toast.success(`${title}完成`, {
      ...props,
      duration: completedToastDuration,
      // sonner merges updates into a same-id toast; clear a prior failure's
      // description (e.g., after a retry succeeds).
      description: undefined
    })
  }
}

export function notifyOfflineTask(
  task: OfflineSubmission,
  options: TaskToastOptions & { scan?: ScanTask } = {}
) {
  // Active downloads and processing are shown by the header progress ring;
  // toasts only report terminal results.
  if (isOfflineTaskActive(task)) return
  const id = offlineToastID(task.task_id)
  const props = taskToastOptions(
    id,
    options,
    options.scan?.can_retry ? options.scan.id : undefined,
    task.can_cancel ? task.task_id : undefined
  )
  const title = offlineTaskTitle(task)
  if (task.status === 'cancelled') {
    toast.info(title, {
      ...props,
      duration: completedToastDuration,
      description: '已取消下载'
    })
  } else if (task.phase === 'in_library') {
    const notify = task.error ? toast.warning : toast.success
    notify(title, {
      ...props,
      duration: task.error ? attentionToastDuration : completedToastDuration,
      description: task.error ? `元数据处理失败：${task.error}` : '下载与入库处理已完成'
    })
  } else if (task.error || task.status === 'failed') {
    toast.error(title, { ...props, description: task.error ?? '处理失败，请重试。' })
  } else {
    toast.warning(title, {
      ...props,
      description:
        task.phase === 'downloaded'
          ? '视频已下载，但尚未识别为对应影片，请在网盘检查文件名和大小后扫描并修复媒体库。'
          : '当前媒体目录内未找到该任务的视频文件。'
    })
  }
}
