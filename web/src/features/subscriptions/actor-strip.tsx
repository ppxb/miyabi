import { UserRoundIcon } from 'lucide-react'
import { useEffect, useRef } from 'react'

import type { SubscriptionItem } from '@/api/subscriptions'
import { ActorAvatar } from '@/components/actor-avatar'
import { Button } from '@/components/ui/button'
import { cn } from 'cn'

// One row of followed actors. A vertical wheel scrolls it sideways until an
// edge, then the page takes over.
export function ActorStrip({
  actors,
  selectedID,
  onSelect
}: {
  actors: SubscriptionItem[]
  selectedID: number | null
  onSelect: (id: number | null) => void
}) {
  const ref = useRef<HTMLDivElement>(null)

  useEffect(() => {
    const element = ref.current
    if (!element) return
    // React wheel handlers are passive and cannot prevent the page scroll.
    const onWheel = (event: WheelEvent) => {
      if (Math.abs(event.deltaY) <= Math.abs(event.deltaX)) return
      // scrollLeft can be fractional under zoom, so leave a pixel of slack.
      const max = element.scrollWidth - element.clientWidth - 1
      if (
        (event.deltaY < 0 && element.scrollLeft <= 0) ||
        (event.deltaY > 0 && element.scrollLeft >= max)
      ) {
        return
      }
      event.preventDefault()
      element.scrollLeft += event.deltaY
    }
    element.addEventListener('wheel', onWheel, { passive: false })
    return () => element.removeEventListener('wheel', onWheel)
  }, [])

  return (
    <div ref={ref} className="no-scrollbar scroll-fade-x flex gap-4 overflow-x-auto pb-2">
      {actors.map(actor => {
        const selected = actor.id === selectedID
        return (
          <Button
            key={actor.id}
            type="button"
            variant="ghost"
            title={actor.title}
            aria-pressed={selected}
            className="h-auto w-20 flex-col gap-2 rounded-xl p-2"
            onClick={() => onSelect(selected ? null : actor.id)}
          >
            <ActorAvatar
              name={actor.title}
              avatar={actor.cover}
              className={cn(
                'size-14 ring-2 ring-offset-2 ring-offset-background transition',
                selected ? 'ring-primary' : 'ring-transparent'
              )}
              fallback={<UserRoundIcon className="size-6" />}
            />
            <span
              className={cn(
                'w-full truncate text-center text-xs',
                selected ? 'font-semibold text-foreground' : 'text-muted-foreground'
              )}
            >
              {actor.title}
            </span>
          </Button>
        )
      })}
    </div>
  )
}
