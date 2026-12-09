import { StarIcon } from 'lucide-react'
import type { ReactNode } from 'react'

import { GradualBlur } from './gradual-blur'

/** Rating pill shown at the top-right of a cover; renders nothing for unrated. */
export function MovieRatingPill({ rating }: { rating: number }) {
  if (!(rating > 0)) return null
  return (
    <div className="pointer-events-none absolute top-2 right-2 flex items-center gap-1 rounded-full bg-background px-2 py-0.5 text-xs font-semibold">
      <StarIcon className="size-3.5 fill-rating text-rating" />
      <span className="tabular-nums">{rating.toFixed(1)}</span>
    </div>
  )
}

/** Gradient caption at the bottom of a cover: title, an optional subtitle line,
 * plus a feature-specific slot. */
export function MovieCoverCaption({
  title,
  subtitle,
  children
}: {
  title: string
  subtitle?: string | undefined
  children?: ReactNode
}) {
  return (
    <div className="pointer-events-none absolute inset-x-0 bottom-0 p-3 pt-8">
      <GradualBlur
        position="bottom"
        height="4rem"
        strength={4}
        layers={2}
        tint="var(--cover-scrim)"
      />
      <div className="relative z-10">
        <h3 className="truncate text-sm leading-5 font-semibold text-cover-foreground">{title}</h3>
        {subtitle ? (
          <p className="mt-0.5 truncate text-xs text-cover-muted-foreground">{subtitle}</p>
        ) : null}
        {children}
      </div>
    </div>
  )
}
