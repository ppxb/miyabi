import { useEffect, useState } from 'react'
import { useNavigate } from '@tanstack/react-router'
import { keepPreviousData, useQuery } from '@tanstack/react-query'
import { ArrowRightIcon, SearchIcon, UserIcon } from 'lucide-react'

import { apiGet, imageURL } from '@/api/client'
import type { ActorPage } from '@/api/actors'
import type { LibraryPage } from '@/api/library'
import { MediaImage } from '@/components/media-image'
import { Avatar, AvatarFallback, AvatarImage } from '@/components/ui/avatar'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import {
  Command,
  CommandDialog,
  CommandEmpty,
  CommandGroup,
  CommandInput,
  CommandItem,
  CommandList
} from '@/components/ui/command'
import { Kbd, KbdGroup } from '@/components/ui/kbd'

const MODIFIER_KEY =
  typeof navigator !== 'undefined' && /Mac|iPhone|iPad|iPod/.test(navigator.platform) ? '⌘' : 'Ctrl'

const SEARCH_LIMIT = 10

type SearchItem = {
  id: string
  label: string
  badge?: string
  details?: string[]
  image?: string
  kind: 'movie' | 'actor'
  run: () => void
}

function useDebounced(value: string, delay: number) {
  const [debounced, setDebounced] = useState(value)
  useEffect(() => {
    const timer = setTimeout(() => setDebounced(value), delay)
    return () => clearTimeout(timer)
  }, [value, delay])
  return debounced
}

function movieDetails(movie: LibraryPage['movies'][number]) {
  return [
    [movie.release_date, movie.duration > 0 ? `${movie.duration} 分钟` : '']
      .filter(Boolean)
      .join(' / '),
    movie.actors
      .map(actor => actor.name)
      .filter(Boolean)
      .join(' / ')
  ].filter(Boolean)
}

/** Header trigger; the palette itself is mounted once by the shell and opened through props. */
export function SearchTrigger({ onOpen }: { onOpen: () => void }) {
  return (
    <Button onClick={onOpen} variant="secondary" className="font-normal text-muted-foreground">
      <SearchIcon data-icon="inline-start" />
      搜索
      <KbdGroup>
        <Kbd>{MODIFIER_KEY}</Kbd>
        <Kbd>J</Kbd>
      </KbdGroup>
    </Button>
  )
}

function ResultRow({ item }: { item: SearchItem }) {
  const isActor = item.kind === 'actor'
  return (
    <div className="flex w-full min-w-0 items-center gap-3">
      {isActor ? (
        <Avatar size="lg">
          <AvatarImage src={item.image ? imageURL(item.image) : undefined} alt={item.label} />
          <AvatarFallback>
            <UserIcon className="size-4 text-muted-foreground" />
          </AvatarFallback>
        </Avatar>
      ) : (
        <div className="h-24 w-36 shrink-0 overflow-hidden rounded-md">
          <MediaImage source={item.image ?? ''} width={288} className="object-cover" />
        </div>
      )}
      <span className="flex min-w-0 flex-1 flex-col gap-0.5">
        <span className="truncate text-sm font-medium">{item.label}</span>
        {item.badge ? (
          <Badge variant="outline" className="tabular-nums">
            {item.badge}
          </Badge>
        ) : null}
        {item.details?.map((line, index) => (
          <span key={index} className="truncate text-xs text-muted-foreground">
            {line}
          </span>
        ))}
      </span>
    </div>
  )
}

export function SearchDialog({
  open,
  onOpenChange,
  onPlay
}: {
  open: boolean
  onOpenChange: (open: boolean) => void
  onPlay: (movieId: number) => void
}) {
  const navigate = useNavigate()
  const [query, setQuery] = useState('')
  const keyword = query.trim()
  const debounced = useDebounced(keyword, 200)
  const searching = keyword.length > 0
  const settled = searching && debounced === keyword

  const handleOpenChange = (value: boolean) => {
    onOpenChange(value)
    if (!value) setQuery('')
  }

  // Each group only loads its first page; "view all" hands the rest to the list pages.
  const movies = useQuery({
    queryKey: ['header-search', 'movies', debounced] as const,
    queryFn: ({ signal }) =>
      apiGet<LibraryPage>(
        '/api/library/browse',
        { q: debounced, page: 1, limit: SEARCH_LIMIT },
        signal
      ),
    enabled: searching && debounced.length > 0,
    placeholderData: keepPreviousData,
    staleTime: 30_000
  })
  const actors = useQuery({
    queryKey: ['header-search', 'actors', debounced] as const,
    queryFn: ({ signal }) =>
      apiGet<ActorPage>('/api/actors', { q: debounced, page: 1, limit: SEARCH_LIMIT }, signal),
    enabled: searching && debounced.length > 0,
    placeholderData: keepPreviousData,
    staleTime: 30_000
  })

  const movieItem = (movie: LibraryPage['movies'][number]): SearchItem => {
    const hasTitle = Boolean(movie.title)
    return {
      id: `movie:${movie.id}`,
      label: hasTitle ? movie.title : movie.code,
      badge: hasTitle ? movie.code : undefined,
      details: movieDetails(movie),
      image: movie.cover || movie.poster,
      kind: 'movie',
      run: () => onPlay(movie.id)
    }
  }

  const actorItem = (actor: ActorPage['actors'][number]): SearchItem => ({
    id: `actor:${actor.key}`,
    label: actor.name,
    details: actor.movie_count > 0 ? [`${actor.movie_count} 部作品`] : undefined,
    image: actor.avatar,
    kind: 'actor',
    run: () => {
      void navigate({ to: '/actors/$key', params: { key: actor.key } })
    }
  })

  // Queries keep the previous keyword's data as a placeholder; an empty query must not fall back
  // to it, otherwise the initial "no results" state would show stale rows.
  const movieItems = searching ? (movies.data?.movies ?? []).map(movieItem) : []
  const actorItems = searching ? (actors.data?.actors ?? []).map(actorItem) : []
  const items = [...movieItems, ...actorItems]

  const loading =
    searching && (movies.isPending || actors.isPending || movies.isFetching || actors.isFetching)
  const failed = searching && settled && (movies.isError || actors.isError)
  const emptyMessage = loading
    ? '搜索中'
    : searching
      ? failed
        ? '搜索失败，请检查后端服务'
        : '没有找到结果'
      : '暂无搜索结果'

  const handleSelect = (item: SearchItem) => {
    handleOpenChange(false)
    item.run()
  }

  const viewAllMovies = () => {
    handleOpenChange(false)
    void navigate({ to: '/movies', search: { q: debounced } })
  }

  const viewAllActors = () => {
    handleOpenChange(false)
    void navigate({ to: '/actors', search: { q: debounced } })
  }

  return (
    <CommandDialog
      open={open}
      onOpenChange={handleOpenChange}
      title="搜索"
      description="搜索本地影片与演员"
      className="top-1/2 max-h-[90vh] -translate-y-1/2 sm:max-w-2xl"
    >
      <Command shouldFilter={false} vimBindings={false}>
        <CommandInput
          placeholder="输入番号、影片名或演员进行搜索"
          value={query}
          onValueChange={setQuery}
        />
        <CommandList className="h-[min(30rem,calc(88vh-3.5rem))] max-h-none scroll-fade-y [&_[cmdk-list-sizer]]:h-full">
          {failed && items.length > 0 ? (
            <p className="px-2 py-1.5 text-xs text-destructive">部分结果加载失败，请检查后端服务</p>
          ) : null}
          {items.length === 0 ? (
            <CommandEmpty className="flex h-full items-center justify-center text-muted-foreground">
              {emptyMessage}
            </CommandEmpty>
          ) : null}
          {movieItems.length > 0 ? (
            <CommandGroup heading="影片">
              {movieItems.map(item => (
                <CommandItem key={item.id} value={item.id} onSelect={() => handleSelect(item)}>
                  <ResultRow item={item} />
                </CommandItem>
              ))}
              {!movies.isPlaceholderData && movies.data?.has_more ? (
                <CommandItem
                  value="view-all:movies"
                  onSelect={viewAllMovies}
                  className="text-muted-foreground"
                >
                  <ArrowRightIcon />
                  查看全部影片
                </CommandItem>
              ) : null}
            </CommandGroup>
          ) : null}
          {movieItems.length > 0 && actorItems.length > 0 ? (
            <div className="-mx-1 h-px bg-border" />
          ) : null}
          {actorItems.length > 0 ? (
            <CommandGroup heading="演员">
              {actorItems.map(item => (
                <CommandItem key={item.id} value={item.id} onSelect={() => handleSelect(item)}>
                  <ResultRow item={item} />
                </CommandItem>
              ))}
              {!actors.isPlaceholderData && actors.data?.has_more ? (
                <CommandItem
                  value="view-all:actors"
                  onSelect={viewAllActors}
                  className="text-muted-foreground"
                >
                  <ArrowRightIcon />
                  查看全部演员
                </CommandItem>
              ) : null}
            </CommandGroup>
          ) : null}
        </CommandList>
      </Command>
    </CommandDialog>
  )
}
