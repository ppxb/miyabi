import { useNavigate } from '@tanstack/react-router'
import { ChevronLeftIcon, ChevronRightIcon, FolderIcon } from 'lucide-react'
import { useState, type ReactElement } from 'react'
import { toast } from 'sonner'

import { usePanAccountFiles, useSelectPanAccountDirectory, type PanDirectory } from '@/api/pan'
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

export function PanDirectoryDialog({
  accountID,
  directory,
  children
}: {
  accountID: string
  directory?: PanDirectory
  children: ReactElement
}) {
  const [open, setOpen] = useState(false)
  const navigate = useNavigate()

  function handleSelected(selected: PanDirectory) {
    setOpen(false)
    toast.success('媒体目录已挂载', {
      description: `${selected.path} · 已开始扫描媒体库`,
      action: {
        label: '查看扫描',
        onClick: () => void navigate({ to: '/settings/data' })
      }
    })
  }

  return (
    <Dialog open={open} onOpenChange={setOpen}>
      <DialogTrigger render={children} />
      <DialogContent className="max-h-[calc(100dvh-2rem)] grid-cols-1 overflow-x-hidden overflow-y-auto sm:max-w-lg">
        <DialogHeader>
          <DialogTitle>选择媒体目录</DialogTitle>
          <DialogDescription>进入目标文件夹后，点击“挂载当前目录”。</DialogDescription>
        </DialogHeader>
        {/* Keep the picker mounted through DialogContent's exit animation. */}
        <DirectoryPicker
          accountID={accountID}
          initialID={directory?.id ?? '0'}
          mountedID={directory?.id}
          onSelected={handleSelected}
        />
      </DialogContent>
    </Dialog>
  )
}

function DirectoryPicker({
  accountID,
  initialID,
  mountedID,
  onSelected
}: {
  accountID: string
  initialID: string
  mountedID?: string
  onSelected: (directory: PanDirectory) => void
}) {
  const [location, setLocation] = useState({ id: initialID, offsets: [0] })
  const page = location.offsets.length
  const files = usePanAccountFiles(accountID, location.id, page)
  const select = useSelectPanAccountDirectory(accountID)
  const mounted = location.id === mountedID
  const count = files.data?.files?.length ?? 0
  const received = (location.offsets.at(-1) ?? 0) + count
  const hasNext = count > 0 && received < (files.data?.total ?? 0)

  function navigate(id: string, offsets = [0]) {
    select.reset()
    setLocation({ id, offsets })
  }

  return (
    <div className="min-w-0 space-y-4">
      <DirectoryBreadcrumbs
        path={files.data?.path}
        currentID={location.id}
        disabled={select.isPending}
        onNavigate={id => navigate(id)}
      />

      <DirectoryList files={files} disabled={select.isPending} onNavigate={id => navigate(id)} />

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
            disabled={page === 1 || files.isFetching || select.isPending}
            onClick={() => navigate(location.id, location.offsets.slice(0, -1))}
          >
            <ChevronLeftIcon />
          </Button>
          <Button
            type="button"
            variant="ghost"
            size="icon"
            aria-label="下一页"
            disabled={!hasNext || files.isError || files.isFetching || select.isPending}
            onClick={() => navigate(location.id, [...location.offsets, received])}
          >
            <ChevronRightIcon />
          </Button>
        </div>
      </div>
      {select.isError ? <InlineError>目录挂载未完成，请稍后重试。</InlineError> : null}
      <div className="flex justify-end">
        <Button
          type="button"
          disabled={mounted || !files.data || files.isError || files.isFetching || select.isPending}
          onClick={() => select.mutate(location.id, { onSuccess: onSelected })}
        >
          {select.isPending ? (
            <Spinner data-icon="inline-start" />
          ) : (
            <FolderIcon data-icon="inline-start" />
          )}
          {mounted ? '当前已挂载' : '挂载当前目录'}
        </Button>
      </div>
    </div>
  )
}
