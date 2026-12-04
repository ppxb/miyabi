import type { ReactNode } from 'react'

import { cn } from 'cn'

type AppPageProps = {
  children: ReactNode
  className?: string
}

export function AppPage({ children, className }: AppPageProps) {
  return (
    <div className={cn('relative flex min-h-0 flex-1 flex-col', className)}>
      <div className="flex w-full flex-1 flex-col gap-6">{children}</div>
    </div>
  )
}
