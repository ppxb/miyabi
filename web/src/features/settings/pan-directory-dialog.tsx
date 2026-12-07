import { ChevronLeftIcon, ChevronRightIcon, FolderIcon } from 'lucide-react'
import { useState, type ReactElement } from 'react'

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
          onSelected={() => setOpen(false)}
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
  onSelected: () => void
}) {
  const [location, setLocation] = useState({ id: initialID, page: 1 })
  const files = usePanAccountFiles(accountID, location.id, location.page)
  const select = useSelectPanAccountDirectory(accountID)
  const mounted = location.id === mountedID
  const totalPages = Math.max(
    1,
    Math.ceil((files.data?.total ?? 0) / Math.max(1, files.data?.limit ?? 1))
  )

  function navigate(id: string, page = 1) {
    select.reset()
    setLocation({ id, page })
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
          第 {location.page} 页{files.data ? ` · 共 ${files.data.total} 项` : ''}
        </span>
        <div className="flex items-center gap-1">
          <Button
            type="button"
            variant="ghost"
            size="icon"
            aria-label="上一页"
            disabled={location.page === 1 || files.isFetching || select.isPending}
            onClick={() => navigate(location.id, location.page - 1)}
          >
            <ChevronLeftIcon />
          </Button>
          <Button
            type="button"
            variant="ghost"
            size="icon"
            aria-label="下一页"
            disabled={
              location.page >= totalPages || files.isError || files.isFetching || select.isPending
            }
            onClick={() => navigate(location.id, location.page + 1)}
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
