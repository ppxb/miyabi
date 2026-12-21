import type { ReactNode } from 'react'
import { Link } from '@tanstack/react-router'

import type { ActorSummary } from '@/api/actors'
import { actorSourceName } from '@/api/metadata'
import { ActorAvatar } from '@/components/actor-avatar'
import { Badge } from '@/components/ui/badge'
import { SpotlightCard } from '@/components/ui/spotlight-card'
import { FollowButton } from './follow-button'

export function ActorCard({ actor }: { actor: ActorSummary }) {
  const providers = [...new Set(actor.sources.map(source => source.provider))]
  const visibleProviders = providers.slice(0, 2)
  const extraProviders = providers.length - visibleProviders.length

  return (
    <SpotlightCard>
      <Link
        to="/actors/$key"
        params={{ key: actor.key }}
        preload={false}
        aria-label={actor.name}
        className="absolute inset-0 z-0 rounded-2xl focus-visible:outline-hidden"
      />
      <div className="pointer-events-none relative z-10 flex flex-col gap-3">
        <div className="flex items-start justify-between gap-2">
          <ActorAvatar className="size-16 shrink-0" name={actor.name} avatar={actor.avatar} />
          <div className="pointer-events-auto">
            <FollowButton actorKey={actor.key} />
          </div>
        </div>
        <div className="flex min-w-0 flex-col gap-1">
          <h2 className="truncate text-2xl font-semibold">{actor.name}</h2>
          <div className="text-[15px] text-muted-foreground">库内 {actor.movie_count} 部作品</div>
        </div>
        <div className="flex flex-wrap gap-1">
          {visibleProviders.map(provider => (
            <Badge key={provider} variant="secondary" className="max-w-full">
              {actorSourceName(provider)}
            </Badge>
          ))}
          {extraProviders > 0 ? (
            <Badge variant="secondary" className="tabular-nums">
              +{extraProviders}
            </Badge>
          ) : null}
        </div>
      </div>
    </SpotlightCard>
  )
}

export function ActorGridLayout({ children }: { children: ReactNode }) {
  return (
    <div className="grid grid-cols-1 gap-3 sm:grid-cols-2 md:grid-cols-3 lg:grid-cols-4 xl:grid-cols-5">
      {children}
    </div>
  )
}
