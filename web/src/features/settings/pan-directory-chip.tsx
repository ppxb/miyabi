import { FolderIcon, XIcon } from 'lucide-react'

import type { PanDirectory } from '@/api/pan'
import { Badge } from '@/components/ui/badge'

export function directoryLabel(directory: PanDirectory) {
  return directory.path || directory.name || directory.id
}

// PanDirectoryChip renders one mounted directory as a badge. Passing onRemove
// turns the chip into a removable filter-style chip.
export function PanDirectoryChip({
  directory,
  onRemove,
  disabled = false
}: {
  directory: PanDirectory
  onRemove?: (directory: PanDirectory) => void
  disabled?: boolean
}) {
  const label = directoryLabel(directory)
  return (
    <Badge
      variant="secondary"
      className={onRemove ? 'max-w-full pr-1' : 'max-w-full'}
      title={label}
    >
      <FolderIcon data-icon="inline-start" />
      <span className="min-w-0 truncate">{label}</span>
      {onRemove ? (
        <button
          type="button"
          aria-label={`取消挂载 ${label}`}
          disabled={disabled}
          onClick={() => onRemove(directory)}
          className="inline-flex size-3.5 shrink-0 items-center justify-center rounded-full text-muted-foreground transition-colors hover:bg-foreground/10 hover:text-foreground disabled:pointer-events-none disabled:opacity-50"
        >
          <XIcon className="size-3" />
        </button>
      ) : null}
    </Badge>
  )
}
