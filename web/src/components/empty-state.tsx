import type { ReactNode } from 'react'

import { cn } from 'cn'

type EmptyStateProps = {
  emoji?: string
  title: string
  actions?: ReactNode
  /** page: centered page-level empty; inline: compact section-level empty. */
  variant?: 'page' | 'inline'
  /** Stretch a page-level empty state to fill the remaining flex space. */
  fill?: boolean
  className?: string
}

export function EmptyState({
  emoji = '(˙ᯅ˙)',
  title,
  actions,
  variant = 'page',
  fill = false,
  className
}: EmptyStateProps) {
  const inline = variant === 'inline'
  return (
    <div
      className={cn(
        'flex w-full',
        inline
          ? 'items-start gap-2 text-left'
          : 'min-h-60 flex-col items-center justify-center gap-3 text-center',
        !inline && fill && 'min-h-0 flex-1 py-12',
        className
      )}
    >
      <p className={cn('font-bold', inline ? 'text-lg leading-6' : 'text-[40px] leading-none')}>
        {emoji}
      </p>
      <p className={cn('text-sm text-muted-foreground', inline ? 'min-w-0 flex-1' : 'text-center')}>
        {title}
      </p>
      {actions ? (
        <div className={cn('pointer-events-auto', inline ? 'shrink-0' : 'mt-1')}>{actions}</div>
      ) : null}
    </div>
  )
}
