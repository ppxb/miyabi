import { useNavigate } from '@tanstack/react-router'
import { ChevronLeftIcon, ChevronRightIcon, FolderMinusIcon, FolderPlusIcon } from 'lucide-react'
import { useState, type ReactElement } from 'react'
import { toast } from 'sonner'

import { usePanAccountFiles, useSetPanAccountMounts, type PanDirectory } from '@/api/pan'
import { InlineError } from '@/components/error-state'
import { Button } from '@/components/ui/button'
import { Spinner } from '@/components/ui/spinner'
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogHeader,
  DialogTitle,
  DialogTrigger
} from '@/components/ui/dialog'
import { DirectoryBreadcrumbs } from './directory-breadcrumbs'
import { DirectoryList } from './directory-list'
import { PanDirectoryChip, directoryLabel } from './pan-directory-chip'

export function PanDirectoryDialog({
  accountID,
  directories = [],
  children
}: {
  accountID: string
  directories?: PanDirectory[]
  children: ReactElement
}) {
  const [open, setOpen] = useState(false)

  return (
    <Dialog open={open} onOpenChange={setOpen}>
      <DialogTrigger render={children} />
      <DialogContent className="max-h-[calc(100dvh-2rem)] grid-cols-1 overflow-x-hidden overflow-y-auto sm:max-w-lg">
        <DialogHeader>
          <DialogTitle>管理媒体目录</DialogTitle>
          <DialogDescription>
            可同时挂载多个子目录，每个目录作为独立媒体源分别扫描入库。
          </DialogDescription>
        </DialogHeader>
        {/* Keep the picker mounted through DialogContent's exit animation. */}
        <DirectoryPicker accountID={accountID} directories={directories} />
      </DialogContent>
    </Dialog>
  )
}

function DirectoryPicker({
  accountID,
  directories
}: {
  accountID: string
  directories: PanDirectory[]
}) {
  const routerNavigate = useNavigate()
  const [location, setLocation] = useState({ id: '0', offsets: [0] })
  const page = location.offsets.length
  const files = usePanAccountFiles(accountID, location.id, page)
  const setMounts = useSetPanAccountMounts(accountID)
  const pending = setMounts.isPending
  const count = files.data?.files?.length ?? 0
  const received = (location.offsets.at(-1) ?? 0) + count
  const hasNext = count > 0 && received < (files.data?.total ?? 0)
  const mountedIDs = new Set(directories.map(directory => directory.id))
  const currentMounted = mountedIDs.has(location.id)
  const currentPath =
    '/' +
    (files.data?.path ?? [])
      .filter(segment => segment.id !== '0')
      .map(segment => segment.name)
      .join('/')

  function navigate(id: string, offsets = [0]) {
    setMounts.reset()
    setLocation({ id, offsets })
  }

  function toggle(directoryID: string, label?: string) {
    const adding = !mountedIDs.has(directoryID)
    if (adding && directoryID === '0' && directories.length > 0) {
      toast.warning('已挂载子目录，不能再挂载根目录', {
        description: '请先取消挂载的子目录，再挂载根目录。'
      })
      return
    }
    if (adding && mountedIDs.has('0')) {
      toast.warning('已挂载根目录，不能再挂载子目录', {
        description: '请先取消挂载根目录，再挂载子目录。'
      })
      return
    }
    const nextIDs = adding
      ? [...directories.map(directory => directory.id), directoryID]
      : directories.filter(directory => directory.id !== directoryID).map(directory => directory.id)
    setMounts.mutate(nextIDs, {
      onSuccess: next => {
        if (!adding) {
          toast.success('已取消挂载目录', { description: label ?? '' })
          return
        }
        const added = next.find(directory => directory.id === directoryID)
        toast.success('媒体目录已挂载', {
          description: `${(added && directoryLabel(added)) || label || ''} · 已开始扫描媒体库`,
          action: {
            label: '查看扫描',
            onClick: () => void routerNavigate({ to: '/settings/data' })
          }
        })
      }
    })
  }

  return (
    <div className="min-w-0 space-y-4">
      <div className="space-y-2">
        <span className="text-xs font-medium text-muted-foreground">
          已挂载 {directories.length > 0 ? directories.length : 0} 个目录
        </span>
        {directories.length > 0 ? (
          <div className="flex max-h-24 flex-wrap gap-1.5 overflow-y-auto">
            {directories.map(directory => (
              <PanDirectoryChip
                key={directory.id}
                directory={directory}
                disabled={pending}
                onRemove={target => toggle(target.id, directoryLabel(target))}
              />
            ))}
          </div>
        ) : (
          <p className="text-xs text-muted-foreground">
            还没有挂载目录，进入目标文件夹后点击“挂载当前目录”。
          </p>
        )}
      </div>

      <DirectoryBreadcrumbs
        path={files.data?.path}
        currentID={location.id}
        disabled={pending}
        onNavigate={id => navigate(id)}
      />

      <DirectoryList files={files} disabled={pending} onNavigate={id => navigate(id)} />

      <div className="flex items-center justify-between gap-3">
        <span className="text-xs text-muted-foreground">
          第 {page} 页{files.data ? ` · 共 ${files.data.total} 项` : ''}
        </span>
        <div className="flex items-center gap-1">
          <Button
            type="button"
            variant="ghost"
            size="icon"
            aria-label="上一页"
            disabled={page === 1 || files.isFetching || pending}
            onClick={() => navigate(location.id, location.offsets.slice(0, -1))}
          >
            <ChevronLeftIcon />
          </Button>
          <Button
            type="button"
            variant="ghost"
            size="icon"
            aria-label="下一页"
            disabled={!hasNext || files.isError || files.isFetching || pending}
            onClick={() => navigate(location.id, [...location.offsets, received])}
          >
            <ChevronRightIcon />
          </Button>
        </div>
      </div>
      {setMounts.isError ? <InlineError>目录挂载未完成，请稍后重试。</InlineError> : null}
      <div className="flex justify-end">
        <Button
          type="button"
          variant={currentMounted ? 'outline' : 'default'}
          disabled={!files.data || files.isError || files.isFetching || pending}
          onClick={() => toggle(location.id, currentPath)}
        >
          {pending ? (
            <Spinner data-icon="inline-start" />
          ) : currentMounted ? (
            <FolderMinusIcon data-icon="inline-start" />
          ) : (
            <FolderPlusIcon data-icon="inline-start" />
          )}
          {currentMounted ? '取消挂载当前目录' : '挂载当前目录'}
        </Button>
      </div>
    </div>
  )
}
