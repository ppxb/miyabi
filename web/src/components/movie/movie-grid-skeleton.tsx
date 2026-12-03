import { Card } from '@/components/ui/card'
import { Skeleton } from '@/components/ui/skeleton'
import { MovieGridLayout } from './movie-grid-layout'

/** Grid of card placeholders matching the cover-only movie cards. */
export function MovieGridSkeleton({ count = 8 }: { count?: number }) {
  return (
    <MovieGridLayout>
      {Array.from({ length: count }, (_, index) => (
        <MovieCardSkeleton key={index} />
      ))}
    </MovieGridLayout>
  )
}

export function MovieCardSkeleton() {
  return (
    <Card size="sm" className="h-full gap-0 py-0">
      <Skeleton className="aspect-3/2 w-full rounded-none" />
    </Card>
  )
}
