import type { ReactNode } from 'react'

import { cn } from 'cn'

type EmptyStateProps = {
  emoji?: string
  title: string
  actions?: ReactNode
  /** Stretch to fill the remaining flex space instead of keeping the fixed minimum height. */
  fill?: boolean
  className?: string
}

export function EmptyState({ emoji = '(˙ᯅ˙)', title, actions, fill, className }: EmptyStateProps) {
  return (
    <div
      className={cn(
        'flex min-h-80 w-full flex-col items-center justify-center gap-3 text-center',
        fill && 'min-h-0 flex-1 py-12',
        className
      )}
    >
      <p className="text-6xl font-bold">{emoji}</p>
      <p className="text-sm text-muted-foreground">{title}</p>
      {actions ? <div className="pointer-events-auto mt-1">{actions}</div> : null}
    </div>
  )
}
