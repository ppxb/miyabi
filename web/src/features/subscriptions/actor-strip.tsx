import { useEffect, useRef } from 'react'

import type { SubscriptionTarget } from '@/api/subscriptions'
import { ActorAvatar } from '@/components/actor-avatar'
import { Tooltip, TooltipContent, TooltipTrigger } from '@/components/ui/tooltip'
import { cn } from 'cn'

// One row of followed actors. A vertical wheel scrolls it sideways until an
// edge, then the page takes over.
export function ActorStrip({
  actors,
  selectedID,
  onSelect
}: {
  actors: SubscriptionTarget[]
  selectedID: number
  onSelect: (id: number) => void
}) {
  const ref = useRef<HTMLDivElement>(null)
  const selectedRef = useRef<HTMLButtonElement>(null)

  useEffect(() => {
    selectedRef.current?.scrollIntoView({ block: 'nearest', inline: 'nearest' })
  }, [selectedID])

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
    <div ref={ref} className="no-scrollbar scroll-fade-x flex gap-4 overflow-x-auto p-1.5">
      {actors.map(actor => {
        const selected = actor.id === selectedID
        const name = actor.title || actor.target_id
        return (
          <Tooltip key={actor.id}>
            <TooltipTrigger
              render={<button type="button" />}
              ref={selected ? selectedRef : undefined}
              aria-label={name}
              aria-pressed={selected}
              className="shrink-0 cursor-pointer scroll-mx-2 rounded-full focus-visible:outline-2 focus-visible:outline-offset-4 focus-visible:outline-ring"
              onClick={() => {
                if (!selected) onSelect(actor.id)
              }}
            >
              <ActorAvatar
                name={name}
                avatar={actor.cover}
                className={cn(
                  'size-14 ring-2 ring-offset-2 ring-offset-background transition-shadow',
                  selected ? 'ring-primary' : 'ring-transparent hover:ring-muted-foreground/40'
                )}
              />
            </TooltipTrigger>
            <TooltipContent>{name}</TooltipContent>
          </Tooltip>
        )
      })}
    </div>
  )
}
