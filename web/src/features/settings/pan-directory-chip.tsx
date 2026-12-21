import { XIcon } from 'lucide-react'

import type { PanDirectory } from '@/api/pan'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'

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
      className={onRemove ? 'h-6 max-w-full pr-1 text-sm' : 'h-6 max-w-full text-sm'}
      title={label}
    >
      <span className="min-w-0 truncate">{label}</span>
      {onRemove ? (
        <Button
          type="button"
          variant="secondary"
          size="icon-xs"
          aria-label={`取消挂载 ${label}`}
          disabled={disabled}
          className="rounded-full"
          onClick={() => onRemove(directory)}
        >
          <XIcon className="size-3" />
        </Button>
      ) : null}
    </Badge>
  )
}
