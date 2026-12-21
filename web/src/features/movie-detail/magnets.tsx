import { Link } from '@tanstack/react-router'
import {
  CheckIcon,
  ChevronDownIcon,
  CloudDownloadIcon,
  CopyIcon,
  SkipForwardIcon
} from 'lucide-react'
import { toast } from 'sonner'
import { useRef, useState } from 'react'

import type { DiscoverMagnet, useDiscoverMagnets } from '@/api/discover'
import { describeApiError, isPanUnauthorized } from '@/api/client'
import {
  isOfflineTaskActive,
  useAddOffline,
  useMovieOfflineTasks,
  useOfflineControl,
  type OfflineSubmission
} from '@/api/offline'
import { usePanAccounts } from '@/api/pan'
import { sourceNames } from '@/api/source-names'
import { useTaskStreamConnected } from '@/api/task-stream'
import { InlineError } from '@/components/error-state'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Card, CardContent } from '@/components/ui/card'
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuGroup,
  DropdownMenuItem,
  DropdownMenuLabel,
  DropdownMenuSeparator,
  DropdownMenuTrigger
} from '@/components/ui/dropdown-menu'
import { Spinner } from '@/components/ui/spinner'
import { Tooltip, TooltipContent, TooltipTrigger } from '@/components/ui/tooltip'
import { formatSize } from '@/lib/format'
import { panProvider, providerLabel, type PanProvider } from '@/lib/source'
import { beginOfflinePending, endOfflinePending } from '@/features/tasks/pending-offline'
import { notifyOfflineTask, notifyTaskError } from '@/features/tasks/task-toast'
import { MovieMagnetsSkeleton } from './skeleton'

function SubmitLabel({
  pending,
  submitted,
  label
}: {
  pending: boolean
  submitted: boolean
  label: string
}) {
  return (
    <>
      {pending ? <Spinner /> : submitted ? <CheckIcon /> : <CloudDownloadIcon />}
      {label}
    </>
  )
}

const phaseLabels: Record<OfflineSubmission['phase'], string> = {
  available: '加入网盘',
  downloading: '下载中',
  processing: '入库处理中',
  in_library: '已入库',
  downloaded: '已下载'
}

export type OfflineAccount = {
  id: string
  directoryID: string
  name: string
  directory: string
  provider: PanProvider
}

async function writeClipboard(text: string) {
  if (navigator.clipboard) {
    try {
      await navigator.clipboard.writeText(text)
      return
    } catch {
      // 非安全上下文或权限被拒时降级
    }
  }
  const textarea = document.createElement('textarea')
  textarea.value = text
  textarea.setAttribute('readonly', '')
  textarea.style.position = 'fixed'
  textarea.style.opacity = '0'
  document.body.appendChild(textarea)
  textarea.select()
  const copied = document.execCommand('copy')
  textarea.remove()
  if (!copied) {
    throw new Error('copy failed')
  }
}

export function MovieMagnets({
  code,
  query
}: {
  code: string
  query: ReturnType<typeof useDiscoverMagnets>
}) {
  const panAccounts = usePanAccounts()
  const unauthorized = isPanUnauthorized(panAccounts.error)
  const accounts: OfflineAccount[] = unauthorized
    ? []
    : (panAccounts.data ?? []).flatMap(status =>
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
  const hasAccounts = (panAccounts.data?.length ?? 0) > 0
  const connected = useTaskStreamConnected()
  const offline = useMovieOfflineTasks(code, !connected)
  const add = useAddOffline(code)
  const next = useOfflineControl('next', code)
  const operationInFlight = useRef(false)
  const [operation, setOperation] = useState<{ hash: string; action: 'add' | 'next' } | null>(null)
  const tasks = new Map((offline.data?.tasks ?? []).map(task => [task.hash, task] as const))
  const checkingStatus = offline.isPending

  async function runOperation(hash: string, action: 'add' | 'next', execute: () => Promise<OfflineSubmission>) {
    // The ref also closes the gap before React commits the disabled buttons.
    if (operationInFlight.current) return
    operationInFlight.current = true
    setOperation({ hash, action })
    const pendingKey = action === 'add' ? beginOfflinePending(code, hash) : undefined
    try {
      notifyOfflineTask(await execute())
    } catch (error) {
      if (action === 'add') {
        notifyTaskError(`offline:submit-error:${code}`, '加入网盘失败', describeApiError(error))
      }
      // The next mutation already provides its error toast through meta.
    } finally {
      if (pendingKey) endOfflinePending(pendingKey)
      operationInFlight.current = false
      setOperation(null)
    }
  }

  async function copy(magnet: DiscoverMagnet) {
    try {
      await writeClipboard(magnet.uri)
      toast.success('磁力链接已复制')
    } catch {
      toast.error('复制失败，请手动复制磁力链接')
    }
  }

  return (
    <section className="space-y-4">
      <h2 className="text-xl font-semibold">磁力链</h2>
      {hasAccounts && accounts.length === 0 ? (
        <p className="text-sm text-muted-foreground">
          请先到{' '}
          <Link to="/settings/sources" className="text-foreground underline underline-offset-4">
            设置 → 存储源
          </Link>{' '}
          为网盘账号挂载媒体目录，再一键加入网盘。
        </p>
      ) : null}
      {offline.isError ? (
        <InlineError onRetry={() => void offline.refetch()} retrying={offline.isFetching}>
          离线任务状态读取失败，请重试。
        </InlineError>
      ) : null}
      {query.isPending ? (
        <MovieMagnetsSkeleton />
      ) : query.isError ? (
        <InlineError onRetry={() => void query.refetch()} retrying={query.isFetching}>
          磁力加载失败
        </InlineError>
      ) : query.data.length === 0 ? (
        <p className="text-sm text-muted-foreground">暂无可用磁力</p>
      ) : (
        <div className="space-y-4">
          {query.data.map(magnet => (
            <MagnetCard
              key={`${code}:${magnet.hash}`}
              magnet={magnet}
              task={tasks.get(magnet.hash)}
              checkingStatus={checkingStatus}
              statusError={offline.isError}
              accounts={accounts}
              writing={operation !== null}
              pendingAction={operation?.hash === magnet.hash ? operation.action : undefined}
              onSubmit={(accountID, directoryID) =>
                void runOperation(magnet.hash, 'add', () =>
                  add.mutateAsync({ accountID, directoryID, hash: magnet.hash })
                )
              }
              onNext={taskID => void runOperation(magnet.hash, 'next', () => next.mutateAsync(taskID))}
              onCopy={() => void copy(magnet)}
            />
          ))}
        </div>
      )}
    </section>
  )
}

function MagnetCard({
  magnet,
  task,
  checkingStatus,
  statusError,
  accounts,
  writing,
  pendingAction,
  onSubmit,
  onNext,
  onCopy
}: {
  magnet: DiscoverMagnet
  task?: OfflineSubmission
  checkingStatus: boolean
  statusError: boolean
  accounts: OfflineAccount[]
  writing: boolean
  pendingAction?: 'add' | 'next'
  onSubmit: (accountID: string, directoryID: string) => void
  onNext: (taskID: number) => void
  onCopy: () => void
}) {
  const submitted = task !== undefined && task.phase !== 'available'
  const adding = pendingAction === 'add'
  const switching = pendingAction === 'next'
  const busy = writing || (checkingStatus && !submitted)
  const providers = new Set(accounts.map(account => account.provider))
  let label =
    providers.size === 1 && providers.has('guangya')
      ? `加入 ${providerLabel('guangya')}`
      : providers.size === 1 && providers.has('115')
        ? `加入 ${providerLabel('115')}`
        : providers.size === 1 && providers.has('pikpak')
          ? `加入 ${providerLabel('pikpak')}`
          : '加入网盘'
  if (adding) {
    label = '提交中'
  } else if (submitted) {
    label =
      task.phase === 'downloading' && task.download_state === 'submitting'
        ? '提交中'
        : phaseLabels[task.phase]
  } else if (checkingStatus) {
    label = '读取状态'
  } else if (statusError) {
    label = '状态暂不可用'
  }

  const error = !adding ? task?.error : undefined
  const disabled = busy || statusError || submitted || accounts.length === 0
  const pendingSubmit = adding || (checkingStatus && !submitted) || (task ? isOfflineTaskActive(task) : false)

  return (
    <Card size="sm">
      <CardContent className="space-y-3">
        <div className="flex flex-col gap-4 sm:flex-row sm:items-center">
          <div className="min-w-0 flex-1 space-y-2">
            <h3 className="text-base leading-6 font-semibold wrap-break-word">{magnet.name}</h3>
            <p className="w-fit max-w-full text-xs break-all text-muted-foreground">{magnet.uri}</p>
            <div className="flex flex-wrap items-center gap-x-4 gap-y-2 text-sm leading-6 text-muted-foreground">
              <span className="text-xs">{magnet.size > 0 ? formatSize(magnet.size) : '未知'}</span>
              {magnet.sources?.map(source => (
                <Badge key={source} variant="outline">
                  {sourceNames[source] ?? source}
                </Badge>
              ))}
              {magnet.tags?.map(tag => (
                <Badge key={tag} variant="outline">
                  {tag}
                </Badge>
              ))}
            </div>
          </div>
          <div className="flex shrink-0 items-center gap-2 self-end sm:self-center">
            {task?.can_switch ? (
              <Tooltip>
                <TooltipTrigger
                  render={
                    <Button
                      type="button"
                      variant="outline"
                      size="icon-sm"
                      aria-label="尝试下一条磁力"
                      disabled={writing || checkingStatus || statusError}
                      onClick={() => onNext(task.task_id)}
                    />
                  }
                >
                  {switching ? <Spinner /> : <SkipForwardIcon />}
                </TooltipTrigger>
                <TooltipContent>尝试下一条磁力</TooltipContent>
              </Tooltip>
            ) : null}
            <Tooltip>
              <TooltipTrigger
                render={
                  <Button
                    type="button"
                    variant="outline"
                    size="icon-sm"
                    aria-label="复制磁力链接"
                    onClick={onCopy}
                  />
                }
              >
                <CopyIcon />
              </TooltipTrigger>
              <TooltipContent>复制磁力链接</TooltipContent>
            </Tooltip>
            {accounts.length > 1 ? (
              <DropdownMenu>
                <DropdownMenuTrigger
                  render={<Button type="button" size="sm" disabled={disabled} />}
                >
                  <SubmitLabel pending={pendingSubmit} submitted={submitted} label={label} />
                  <ChevronDownIcon className="size-3.5 opacity-70" />
                </DropdownMenuTrigger>
                <DropdownMenuContent
                  align="end"
                  className="max-w-[min(24rem,calc(100vw-2rem))] min-w-52"
                >
                  <DropdownMenuGroup>
                    <DropdownMenuLabel>选择加入的网盘</DropdownMenuLabel>
                    <DropdownMenuSeparator />
                    {accounts.map(account => (
                      <DropdownMenuItem
                        key={`${account.id}:${account.directoryID}`}
                        className="items-start"
                        disabled={disabled}
                        onClick={() => onSubmit(account.id, account.directoryID)}
                      >
                        <CloudDownloadIcon className="mt-0.5" />
                        <div className="min-w-0 flex-1">
                          <div className="flex flex-wrap items-start gap-1.5">
                            <p className="min-w-0 text-sm break-words">{account.name}</p>
                            <Badge variant="outline">{providerLabel(account.provider)}</Badge>
                          </div>
                          <p className="mt-0.5 text-xs break-words text-muted-foreground">
                            {account.directory}
                          </p>
                        </div>
                      </DropdownMenuItem>
                    ))}
                  </DropdownMenuGroup>
                </DropdownMenuContent>
              </DropdownMenu>
            ) : accounts.length === 1 ? (
              <Button
                type="button"
                size="sm"
                disabled={disabled}
                onClick={() => onSubmit(accounts[0]!.id, accounts[0]!.directoryID)}
              >
                <SubmitLabel pending={pendingSubmit} submitted={submitted} label={label} />
              </Button>
            ) : null}
          </div>
        </div>
        {task?.phase === 'in_library' && task.processing ? (
          <p className="text-sm text-muted-foreground">文件已入库，后台整理中。</p>
        ) : null}
        {task && (task.attempt_count ?? 0) > 1 ? (
          <p className="text-xs text-muted-foreground">
            已尝试 {task.attempt_count} 条磁力{task.switch_reason ? ` · ${task.switch_reason}` : ''}
          </p>
        ) : null}
        {error ? <InlineError>{error}</InlineError> : null}
      </CardContent>
    </Card>
  )
}
