import type { PointerEvent, ReactNode } from 'react'

import './spotlight-card.css'

function positionLight(card: HTMLDivElement, x: number, y: number) {
  const bounds = card.getBoundingClientRect()
  card.style.setProperty('--spotlight-x', `${x - bounds.left}px`)
  card.style.setProperty('--spotlight-y', `${y - bounds.top}px`)
}

function followPointer(event: PointerEvent<HTMLDivElement>) {
  positionLight(event.currentTarget, event.clientX, event.clientY)
}

export function SpotlightCard({ children }: { children: ReactNode }) {
  return (
    <div
      className="spotlight-card h-full rounded-2xl bg-card p-4 text-card-foreground motion-safe:transition-colors focus-within:ring-2 focus-within:ring-ring hover:bg-card/90"
      onPointerEnter={followPointer}
      onPointerMove={followPointer}
      onFocus={event => {
        if (!event.target.matches(':focus-visible')) return
        const box = event.target.getBoundingClientRect()
        positionLight(event.currentTarget, box.left + box.width / 2, box.top + box.height / 2)
      }}
    >
      {children}
      <span className="spotlight-card__rim" aria-hidden="true" />
    </div>
  )
}
