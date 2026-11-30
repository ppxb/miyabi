import { Link } from '@tanstack/react-router'
import { BookmarkCheckIcon } from 'lucide-react'

import { ACTOR_PAGE_SIZE, useActorCatalog, type ActorFollowFilter } from '@/api/actors'
import { useSubscriptionTargets } from '@/api/subscriptions'
import { imageURL } from '@/api/client'
import { AppPage } from '@/components/app-page'
import { EmptyState } from '@/components/empty-state'
import { ErrorState } from '@/components/error-state'
import { ListPagination } from '@/components/list-pagination'
import { PageHeader } from '@/components/page-header'
import { Avatar, AvatarFallback, AvatarImage } from '@/components/ui/avatar'
import { Input } from '@/components/ui/input'
import {
  Select,
  SelectContent,
  SelectGroup,
  SelectItem,
  SelectTrigger,
  SelectValue
} from '@/components/ui/select'
import { Skeleton } from '@/components/ui/skeleton'
import { useDebouncedSearch } from '@/hooks/use-debounced-search'

const FOLLOW_OPTIONS = [
  { value: 'all', label: '全部状态' },
  { value: 'followed', label: '已关注' },
  { value: 'unfollowed', label: '未关注' }
] as const

export function ActorsCatalogPage({
  q,
  follow,
  page,
  onSearchChange
}: {
  q?: string
  follow?: ActorFollowFilter
  page: number
  onSearchChange: (next: { q?: string; follow?: ActorFollowFilter; page?: number }) => void
}) {
  const [query, setQuery] = useDebouncedSearch(q, next =>
    onSearchChange({ q: next, follow, page: undefined })
  )

  const catalog = useActorCatalog({ q: q ?? '', follow, page })
  const followTargets = useSubscriptionTargets('actor')
  const items = catalog.data?.actors ?? []
  const totalPages = Math.max(1, Math.ceil((catalog.data?.total ?? 0) / ACTOR_PAGE_SIZE))

  return (
    <AppPage>
      <PageHeader title="演员" description="浏览演员详细信息" />
      <div className="flex flex-wrap items-center gap-2">
        <Input
          aria-label="搜索演员名称"
          className="w-full sm:w-60"
          placeholder="搜索演员名称"
          value={query}
          onChange={event => setQuery(event.target.value)}
        />
        <Select
          items={FOLLOW_OPTIONS}
          value={follow ?? 'all'}
          onValueChange={next =>
            onSearchChange({
              q: q?.trim() || undefined,
              follow: next === 'all' ? undefined : (next as ActorFollowFilter),
              page: undefined
            })
          }
        >
          <SelectTrigger className="w-36">
            <SelectValue />
          </SelectTrigger>
          <SelectContent align="start">
            <SelectGroup>
              {FOLLOW_OPTIONS.map(option => (
                <SelectItem key={option.value} value={option.value}>
                  {option.label}
                </SelectItem>
              ))}
            </SelectGroup>
          </SelectContent>
        </Select>
      </div>
      {catalog.isPending ? (
        <div className="grid grid-cols-1 gap-3 sm:grid-cols-2 md:grid-cols-3 lg:grid-cols-5">
          {Array.from({ length: 10 }).map((_, index) => (
            <div key={index} className="flex items-center gap-3 p-3">
              <Skeleton className="size-16 shrink-0 rounded-full" />
              <div className="flex min-w-0 flex-col gap-2">
                <Skeleton className="h-4 w-24" />
                <Skeleton className="h-3 w-16" />
              </div>
            </div>
          ))}
        </div>
      ) : catalog.isError ? (
        <ErrorState
          message="无法读取演员，请检查后端服务后重试"
          onRetry={() => void catalog.refetch()}
          retrying={catalog.isFetching}
        />
      ) : items.length === 0 ? (
        <EmptyState title="没有匹配的演员" />
      ) : (
        <>
          <div className="grid grid-cols-1 gap-3 sm:grid-cols-2 md:grid-cols-3 lg:grid-cols-5">
            {items.map(actor => (
              <Link
                key={actor.key}
                to="/actors/$key"
                params={{ key: actor.key }}
                className="group relative flex items-center gap-3 rounded-2xl border p-3 transition-colors hover:bg-muted"
              >
                <Avatar className="size-16 shrink-0">
                  <AvatarFallback>{actor.name.slice(0, 1)}</AvatarFallback>
                  <AvatarImage
                    keepMounted
                    src={actor.avatar ? imageURL(actor.avatar) : undefined}
                    alt={actor.name}
                    className="absolute inset-0 data-error:invisible data-loading:invisible"
                  />
                </Avatar>
                <div className="flex min-w-0 flex-col pr-4">
                  <span className="truncate text-sm font-medium">{actor.name}</span>
                  <span className="text-xs text-muted-foreground">{actor.movie_count} 部作品</span>
                </div>
                {followTargets.data?.map.has(actor.key) ? (
                  <BookmarkCheckIcon
                    role="img"
                    aria-label="已关注"
                    className="absolute top-2 right-2 size-4 text-primary"
                  />
                ) : null}
              </Link>
            ))}
          </div>
          <ListPagination
            page={page}
            totalPages={totalPages}
            hasMore={catalog.data?.has_more ?? false}
            disabled={catalog.isFetching}
            onPageChange={next =>
              onSearchChange({
                q: q?.trim() || undefined,
                follow,
                page: next > 1 ? next : undefined
              })
            }
          />
        </>
      )}
    </AppPage>
  )
}
