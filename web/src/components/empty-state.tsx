import type { ReactNode } from 'react'

import { cn } from 'cn'

type EmptyStateProps = {
  emoji?: string
  title: string
  actions?: ReactNode
  /** page: centered page-level empty that fills any remaining flex space;
   * inline: compact section-level empty. */
  variant?: 'page' | 'inline'
  className?: string
}

export function EmptyState({
  emoji = '(˙ᯅ˙)',
  title,
  actions,
  variant = 'page',
  className
}: EmptyStateProps) {
  const inline = variant === 'inline'
  return (
    <div
      className={cn(
        'flex w-full',
        inline
          ? 'items-start gap-2 text-left'
          : 'min-h-60 flex-1 flex-col items-center justify-center gap-3 py-12 text-center',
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
