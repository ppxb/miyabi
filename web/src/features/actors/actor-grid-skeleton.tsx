import { Skeleton } from '@/components/ui/skeleton'
import { ActorGridLayout } from './actor-grid-layout'

/** Grid of card placeholders matching the actor cards. */
export function ActorGridSkeleton({ count = 8 }: { count?: number }) {
  return (
    <ActorGridLayout>
      {Array.from({ length: count }, (_, index) => (
        <ActorCardSkeleton key={index} />
      ))}
    </ActorGridLayout>
  )
}

export function ActorCardSkeleton() {
  return (
    <div className="flex h-full flex-col gap-3 rounded-2xl border bg-card p-4">
      <div className="flex items-start justify-between gap-2">
        <Skeleton className="size-16 shrink-0 rounded-full" />
        <Skeleton className="h-8 w-20 rounded-full" />
      </div>
      <div className="flex flex-col gap-2">
        <Skeleton className="h-4 w-24" />
        <Skeleton className="h-3 w-16" />
        <div className="flex gap-1">
          <Skeleton className="h-5 w-12 rounded-full" />
          <Skeleton className="h-5 w-14 rounded-full" />
        </div>
      </div>
    </div>
  )
}
