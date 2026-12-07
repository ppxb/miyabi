import { Link } from '@tanstack/react-router'
import type { CSSProperties } from 'react'

import type { ActorSummary } from '@/api/actors'
import { sourceNames } from '@/api/metadata'
import { ActorAvatar } from '@/components/actor-avatar'
import { Badge } from '@/components/ui/badge'
import { SpotlightCard } from '@/components/ui/spotlight-card'
import { useTheme } from '@/stores/theme'
import { FollowButton } from './follow-button'

export function ActorCard({ actor }: { actor: ActorSummary }) {
  const { resolvedTheme } = useTheme()
  const providers = [...new Set(actor.sources.map(source => source.provider))]

  return (
    <SpotlightCard
      theme={resolvedTheme}
      spotlightColor="var(--primary)"
      intensity={0.14}
      spotlightSize={200}
      proximity={0}
      grain={0}
      ambient={false}
      className="h-full rounded-2xl bg-card p-4 text-card-foreground transition-colors focus-within:ring-2 focus-within:ring-ring hover:bg-card/90"
      style={{ '--spotlight-card-border': 'var(--border)' } as CSSProperties}
    >
      <Link
        to="/actors/$key"
        params={{ key: actor.key }}
        search={{ page: undefined }}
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
          <div className="text-[15px] text-muted-foreground">{actor.movie_count} 部作品</div>
        </div>
        <div className="flex flex-wrap gap-1">
          {providers.map(provider => (
            <Badge key={provider} variant="secondary" className="max-w-full">
              {sourceNames[provider] ?? provider}
            </Badge>
          ))}
        </div>
      </div>
    </SpotlightCard>
  )
}
