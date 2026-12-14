import type { ReactNode } from 'react'
import { Link } from '@tanstack/react-router'

import type { Zone } from '@/api/discover'
import { useJavDBStatus } from '@/api/javdb'
import type { LibraryEntity } from '@/api/library'
import { movieLabels } from '@/api/metadata'
import { Badge } from '@/components/ui/badge'

export type MovieMetadataValues = {
  maker?: LibraryEntity
  series?: LibraryEntity
  director?: LibraryEntity
  actors: LibraryEntity[]
  tags: LibraryEntity[]
  zone?: Zone | 'unknown'
}

export function MovieMetadata({ movie }: { movie: MovieMetadataValues }) {
  const status = useJavDBStatus()
  const canSearch = status.isSuccess && status.data.authenticated

  return (
    <dl className="space-y-3 text-sm">
      <EntityRow label={movieLabels.maker}>
        <EntityLink entity={movie.maker} />
      </EntityRow>
      <EntityRow label="系列">
        <EntityLink entity={movie.series} searchable={canSearch} />
      </EntityRow>
      {movie.actors.length > 0 ? (
        <EntityRow label="演员">
          {movie.actors.map((actor, index) => (
            <span
              key={`${actor.provider}:${actor.id || actor.name}:${index}`}
              className="inline-flex max-w-full items-center gap-3"
            >
              {index > 0 ? <span className="text-muted-foreground">/</span> : null}
              <EntityLink entity={actor} searchable={canSearch} />
            </span>
          ))}
        </EntityRow>
      ) : null}
      <EntityRow label="导演">
        <EntityLink entity={movie.director} />
      </EntityRow>
      {movie.tags.length > 0 ? (
        <div className="flex items-start gap-4">
          <dt className="shrink-0 text-muted-foreground">标签</dt>
          <dd className="flex min-w-0 flex-wrap gap-2">
            {movie.tags.map((tag, index) => (
              <Badge
                key={`${tag.provider}:${tag.id || tag.name}:${index}`}
                variant="outline"
                render={
                  canSearch && tag.name.trim() ? (
                    <Link to="/search" search={{ q: tag.name }} />
                  ) : undefined
                }
              >
                {tag.name}
              </Badge>
            ))}
          </dd>
        </div>
      ) : null}
    </dl>
  )
}

function EntityLink({ entity, searchable }: { entity?: LibraryEntity; searchable?: boolean }) {
  if (!entity?.name.trim())
    return <span className="text-muted-foreground">{movieLabels.empty}</span>
  if (searchable) {
    return (
      <Link
        to="/search"
        search={{ q: entity.name }}
        className="max-w-full wrap-break-word underline-offset-4 hover:underline focus-visible:underline"
      >
        {entity.name}
      </Link>
    )
  }
  return <span className="max-w-full wrap-break-word">{entity.name}</span>
}

function EntityRow({ label, children }: { label: string; children: ReactNode }) {
  return (
    <div className="flex items-start gap-4">
      <dt className="shrink-0 text-muted-foreground">{label}</dt>
      <dd className="flex min-w-0 flex-wrap gap-x-3 gap-y-1">{children}</dd>
    </div>
  )
}
