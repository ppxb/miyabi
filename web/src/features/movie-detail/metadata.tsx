import type { ReactNode } from 'react'

import type { Zone } from '@/api/discover'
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
  return (
    <dl className="space-y-3 text-sm">
      <EntityRow label={movieLabels.maker}>
        <EntityLink entity={movie.maker} />
      </EntityRow>
      <EntityRow label="系列">
        <EntityLink entity={movie.series} />
      </EntityRow>
      {movie.actors.length > 0 ? (
        <EntityRow label="演员">
          {movie.actors.map((actor, index) => (
            <span
              key={`${actor.provider}:${actor.id || actor.name}:${index}`}
              className="inline-flex max-w-full items-center gap-3"
            >
              {index > 0 ? <span className="text-muted-foreground">/</span> : null}
              <EntityLink entity={actor} />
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
              <Badge key={`${tag.provider}:${tag.id || tag.name}:${index}`} variant="outline">
                {tag.name}
              </Badge>
            ))}
          </dd>
        </div>
      ) : null}
    </dl>
  )
}

function EntityLink({ entity }: { entity?: LibraryEntity }) {
  if (!entity?.name) return <span className="text-muted-foreground">{movieLabels.empty}</span>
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
