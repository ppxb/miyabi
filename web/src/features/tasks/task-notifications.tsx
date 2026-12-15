import { useEffect, useRef } from 'react'
import { toast } from 'sonner'

import { useOfflineActivity } from '@/api/offline'
import { useTasks } from '@/api/tasks'
import { sourceKey } from '@/lib/source'
import { useTaskConnection } from './task-events'
import {
  diffOfflineNotifications,
  diffScanNotifications,
  type OfflineEntry,
  type ScanHistory
} from './task-notification-diff'
import { notifyOfflineTask, notifyScanTask } from './task-toast'

function visibleToasts() {
  return new Set(toast.getToasts().map(item => String(item.id)))
}

export function TaskNotifications() {
  const tasks = useTasks()
  const disconnected = useTaskConnection().status !== 'connected'
  const activity = useOfflineActivity(disconnected)
  const waiting = disconnected || activity.isError
  const linkedScans = activity.data?.tasks.some(task => task.scan_task_id) ? tasks.data : undefined
  const scans = useRef<ScanHistory | undefined>(undefined)
  const offline = useRef<Map<string, OfflineEntry> | undefined>(undefined)
  const dismissed = useRef(new Set<string>())
  const scope = useRef<string | undefined>(undefined)

  useEffect(() => {
    if (!tasks.data) return
    const result = diffScanNotifications(tasks.data, scans.current, visibleToasts())
    for (const id of result.dismissIDs) toast.dismiss(id)
    for (const task of result.actions) notifyScanTask(task)
    scans.current = result.history
  }, [tasks.data])

  useEffect(() => {
    if (!activity.data) return
    const nextScope = sourceKey(activity.data.source)
    if (scope.current !== nextScope) {
      offline.current?.forEach((_, id) => toast.dismiss(id))
      offline.current = undefined
      dismissed.current.clear()
      scope.current = nextScope
    }

    const result = diffOfflineNotifications({
      tasks: activity.data.tasks,
      scans: linkedScans,
      waiting,
      previous: offline.current,
      dismissed: dismissed.current,
      announced: visibleToasts()
    })

    for (const dismissID of result.dismissIDs) {
      toast.dismiss(dismissID)
      dismissed.current.delete(dismissID)
    }

    for (const { id, task, scan } of result.actions) {
      notifyOfflineTask(task, { scan, waiting, onDismiss: () => dismissed.current.add(id) })
    }
    offline.current = result.nextEntries
  }, [linkedScans, activity.data, waiting])

  return null
}
