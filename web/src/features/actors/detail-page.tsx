import { Link } from '@tanstack/react-router'
import {
  ArrowUpRightIcon,
  BadgeCheckIcon,
  CakeIcon,
  CalendarDaysIcon,
  CupSodaIcon,
  DropletIcon,
  MapPinIcon,
  PersonStandingIcon,
  RulerIcon,
  type LucideIcon
} from 'lucide-react'

import { ACTOR_WORKS_PAGE_SIZE, useActorDetail, type ActorWorksFilter } from '@/api/actors'
import { describeApiError } from '@/api/client'
import { actorSourceName } from '@/api/metadata'
import { ActorAvatar } from '@/components/actor-avatar'
import { AppPage } from '@/components/app-page'
import { ErrorState } from '@/components/error-state'
import { MovieGridSkeleton } from '@/components/movie/movie-grid-skeleton'
import { PageBackButton } from '@/components/page-back-button'
import { StatList } from '@/components/stat-list'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Skeleton } from '@/components/ui/skeleton'
import { FollowButton } from './follow-button'
import { ActorWorksSection } from './works-section'

function ActorStats({ actor }: { actor: ReturnType<typeof useActorDetail>['data'] }) {
  if (!actor) return null
  // Show the whole strip for actors with any data; missing values use "—".
  const text = (value?: string) => (value && value !== '-' ? value : '—')
  const stats: Array<{ label: string; value: string; icon: LucideIcon }> = [
    { label: '生日', value: text(actor.birthday), icon: CakeIcon },
    { label: '身高', value: actor.height ? `${actor.height} cm` : '—', icon: RulerIcon },
    { label: '三围', value: text(actor.measurements), icon: PersonStandingIcon },
    { label: '罩杯', value: text(actor.cup_size), icon: CupSodaIcon },
    { label: '血型', value: text(actor.blood_type), icon: DropletIcon },
    { label: '出身', value: text(actor.nationality), icon: MapPinIcon },
    { label: '出道', value: text(actor.debut_date), icon: CalendarDaysIcon }
  ]
  if (stats.every(stat => stat.value === '—')) return null

  return <StatList stats={stats} />
}

export function ActorDetailPage({
  actorKey,
  worksPage,
  worksFilter = 'all',
  onWorksPageChange,
  onWorksFilterChange
}: {
  actorKey: string
  worksPage: number
  worksFilter?: ActorWorksFilter
  onWorksPageChange: (page: number, options?: { replace?: boolean }) => void
  onWorksFilterChange?: (filter: ActorWorksFilter) => void
}) {
  const detail = useActorDetail(actorKey)

  if (detail.isPending) {
    return (
      <AppPage>
        <PageBackButton fallback="/actors" />
        <div className="flex flex-col gap-4 sm:flex-row sm:items-center">
          <Skeleton className="size-32 rounded-full" />
          <div className="flex flex-col gap-2">
            <Skeleton className="h-10 w-56" />
            <Skeleton className="h-4 w-32" />
            <Skeleton className="h-4 w-40" />
          </div>
        </div>
        <div className="flex flex-wrap gap-2">
          {Array.from({ length: 5 }).map((_, index) => (
            <Skeleton key={index} className="h-20 min-w-24 flex-1 rounded-2xl" />
          ))}
        </div>
        <Skeleton className="h-6 w-24" />
        <MovieGridSkeleton count={ACTOR_WORKS_PAGE_SIZE} />
      </AppPage>
    )
  }
  if (detail.isError || !detail.data) {
    return (
      <AppPage>
        <PageBackButton fallback="/actors" />
        <ErrorState
          message={describeApiError(detail.error)}
          onRetry={() => void detail.refetch()}
          retrying={detail.isFetching}
          actions={
            <Button variant="outline" size="sm" nativeButton={false} render={<Link to="/actors" />}>
              返回演员列表
            </Button>
          }
        />
      </AppPage>
    )
  }

  const actor = detail.data
  const sourceLinks = actor.source_links?.length
    ? actor.source_links
    : actor.source_url
      ? [{ provider: '', url: actor.source_url }]
      : []
  const providers = new Set([
    ...actor.sources.map(source => source.provider),
    ...sourceLinks.map(link => link.provider)
  ])
  const visibleSources = actor.sources.slice(0, 2)
  const extraSources = actor.sources.length - visibleSources.length
  const profileComplete =
    !actor.enriching &&
    (actor.enriched ?? true) &&
    providers.has('avactress') &&
    providers.has('minnano-av')

  return (
    <AppPage>
      <PageBackButton fallback="/actors" />

      <div className="flex flex-col gap-4 sm:flex-row sm:items-center">
        <ActorAvatar className="size-32" name={actor.name} avatar={actor.avatar} />
        <div className="flex flex-col gap-2">
          <div className="flex flex-wrap items-center gap-2">
            <h1 className="text-3xl font-bold">{actor.name}</h1>
            {profileComplete ? (
              <BadgeCheckIcon className="size-6 text-primary" aria-label="资料已补全" />
            ) : null}
            {actor.enriching ? <Badge variant="secondary">后台补全中</Badge> : null}
            <FollowButton actorKey={actor.key} />
          </div>
          {actor.aliases.length ? (
            <p className="text-sm text-muted-foreground">{actor.aliases.join(' / ')}</p>
          ) : null}
          <div className="flex flex-wrap items-center gap-2 text-sm text-muted-foreground">
            {visibleSources.map(source => (
              <Badge key={`${source.provider}:${source.source_id}`}>
                {actorSourceName(source.provider)}
              </Badge>
            ))}
            {extraSources > 0 ? (
              <Badge className="tabular-nums">+{extraSources}</Badge>
            ) : null}
            {sourceLinks.map(link => (
              <Button
                key={`${link.provider}:${link.url}`}
                variant="link"
                nativeButton={false}
                render={<a href={link.url} target="_blank" rel="noreferrer" />}
              >
                {actorSourceName(link.provider) || '资料来源'}
                <ArrowUpRightIcon data-icon="inline-end" />
              </Button>
            ))}
          </div>
        </div>
      </div>

      <ActorStats actor={actor} />

      {actor.summary ? (
        <p className="text-sm leading-6 whitespace-pre-line text-muted-foreground">
          {actor.summary}
        </p>
      ) : null}

      <ActorWorksSection
        actorKey={actor.key}
        page={worksPage}
        filter={worksFilter}
        onPageChange={onWorksPageChange}
        onFilterChange={onWorksFilterChange}
      />
    </AppPage>
  )
}
