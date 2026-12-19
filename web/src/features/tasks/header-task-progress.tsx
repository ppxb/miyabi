import { useState } from 'react'

import { useOfflineActivity } from '@/api/offline'
import { useTasks } from '@/api/tasks'
import {
  Popover,
  PopoverContent,
  PopoverHeader,
  PopoverTitle,
  PopoverTrigger
} from '@/components/ui/popover'
import { Progress } from '@/components/ui/progress'
import { useTaskConnection } from './task-events'
import { usePendingOffline } from './pending-offline'
import { collectActiveTasks, stabilizeProgress, type ProgressTask } from './task-progress-model'
import { TaskToastActions } from './task-toast-actions'

const ringRadius = 15
const ringCircumference = 2 * Math.PI * ringRadius

function sameProgress(previous: ReadonlyMap<string, number>, values: ReadonlyMap<string, number>) {
  if (previous.size !== values.size) return false
  for (const [key, value] of values) {
    if (previous.get(key) !== value) return false
  }
  return true
}

function ringLabel(rows: ProgressTask[], percent: number | null) {
  const primary = rows[0]!
  const value = percent === null ? '' : ` ${percent}%`
  const more = rows.length > 1 ? `，共 ${rows.length} 个任务` : ''
  return `${primary.title}：${primary.status}${value}${more}`
}

export function HeaderTaskProgress() {
  const tasks = useTasks()
  const disconnected = useTaskConnection().status !== 'connected'
  const activity = useOfflineActivity(disconnected)
  const pending = usePendingOffline()
  const [previousProgress, setPreviousProgress] = useState(() => new Map<string, number>())
  const collected = collectActiveTasks({
    scans: tasks.data,
    offline: activity.data?.tasks,
    pending
  })
  const { groups, values } = stabilizeProgress(collected, previousProgress)
  if (!sameProgress(previousProgress, values)) setPreviousProgress(values)

  const rows = [...groups.downloads, ...groups.scrapes]

  if (rows.length === 0) {
    return <div className="size-9 shrink-0" aria-hidden="true" />
  }

  const primary = rows[0]!
  const percent = primary.percent === null ? null : Math.round(primary.percent)
  const offset =
    primary.percent === null ? ringCircumference : ringCircumference * (1 - primary.percent / 100)
  const label = ringLabel(rows, percent)

  return (
    <Popover>
      <PopoverTrigger
        render={
          <button
            type="button"
            aria-label={label}
            title={label}
            className="relative inline-flex size-9 shrink-0 cursor-pointer items-center justify-center rounded-full outline-none focus-visible:ring-2 focus-visible:ring-ring/50"
          />
        }
      >
        <svg viewBox="0 0 36 36" className="size-9 -rotate-90" aria-hidden="true">
          <circle
            cx="18"
            cy="18"
            r={ringRadius}
            fill="none"
            strokeWidth="3.5"
            className="stroke-muted"
          />
          <circle
            cx="18"
            cy="18"
            r={ringRadius}
            fill="none"
            strokeWidth="3.5"
            strokeLinecap="round"
            strokeDasharray={ringCircumference}
            strokeDashoffset={offset}
            className="stroke-success transition-[stroke-dashoffset] duration-500"
          />
        </svg>
        <span className="absolute text-[9px] font-medium tabular-nums">
          {percent === null ? '…' : `${percent}%`}
        </span>
        {rows.length > 1 ? (
          <span
            aria-hidden="true"
            className="absolute -top-0.5 -right-0.5 inline-flex h-4 min-w-4 items-center justify-center rounded-full bg-primary px-1 text-[10px] leading-none font-medium text-primary-foreground"
          >
            {rows.length}
          </span>
        ) : null}
      </PopoverTrigger>
      <PopoverContent align="end" className="w-80 max-w-[calc(100vw-2rem)] p-0">
        <div className="max-h-96 space-y-3 overflow-y-auto p-3">
          <PopoverHeader className="px-1">
            <PopoverTitle>任务进度</PopoverTitle>
          </PopoverHeader>
          <TaskGroup title="下载" rows={groups.downloads} />
          <TaskGroup title="刮削" rows={groups.scrapes} />
        </div>
      </PopoverContent>
    </Popover>
  )
}

function TaskGroup({ title, rows }: { title: string; rows: ProgressTask[] }) {
  if (rows.length === 0) return null
  return (
    <section className="space-y-2">
      <h3 className="px-1 text-xs font-medium text-muted-foreground">{title}</h3>
      <div className="space-y-2">
        {rows.map(task => (
          <TaskRow key={task.key} task={task} />
        ))}
      </div>
    </section>
  )
}

function TaskRow({ task }: { task: ProgressTask }) {
  const percent = task.percent === null ? null : Math.round(task.percent)
  return (
    <div className="space-y-1.5 rounded-lg border p-2.5">
      <div className="flex items-center gap-2">
        <p className="min-w-0 flex-1 truncate text-sm font-medium">{task.title}</p>
        <span className="shrink-0 text-xs text-muted-foreground tabular-nums">
          {percent === null ? '…' : `${percent}%`}
        </span>
      </div>
      <Progress value={task.percent} variant="success" className="h-1" />
      <div className="flex items-center gap-2 text-xs text-muted-foreground">
        <p className="min-w-0 flex-1 truncate" title={task.status}>
          {task.status}
        </p>
        {task.detail ? (
          <span className="shrink-0 tabular-nums" title={task.detail}>
            {task.detail}
          </span>
        ) : null}
        {task.cancelTaskID !== undefined ? (
          <TaskToastActions cancelTaskID={task.cancelTaskID} />
        ) : null}
      </div>
    </div>
  )
}
