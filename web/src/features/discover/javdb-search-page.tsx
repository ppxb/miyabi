import { useState, type SubmitEvent } from 'react'
import { Link } from '@tanstack/react-router'
import { KeyRoundIcon } from 'lucide-react'

import { describeApiError } from '@/api/client'
import { useJavDBSearch } from '@/api/discover'
import { useJavDBStatus } from '@/api/javdb'
import { AppPage } from '@/components/app-page'
import { EmptyState } from '@/components/empty-state'
import { ErrorState } from '@/components/error-state'
import { ListPagination } from '@/components/list-pagination'
import { MovieGridSkeleton } from '@/components/movie'
import { PageHeader } from '@/components/page-header'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { Skeleton } from '@/components/ui/skeleton'
import { DISCOVER_PAGE_SIZE } from './constants'
import { MovieGrid } from './movie-card'
import type { JavDBSearch } from './javdb-search'

export function JavDBSearchPage({
  search,
  onSearchChange
}: {
  search: JavDBSearch
  onSearchChange: (next: JavDBSearch) => void
}) {
  const status = useJavDBStatus()
  const authenticated = status.data?.authenticated === true
  const keyword = search.q ?? ''
  const page = search.page ?? 1

  return (
    <AppPage>
      <PageHeader title="搜索" description="搜索 JavDB 影片" />
      {status.isPending && <Skeleton className="h-8 w-full rounded-lg sm:w-60" />}
      {status.data !== undefined && (
        <JavDBSearchForm
          key={keyword}
          keyword={keyword}
          disabled={!authenticated}
          onSubmit={next => onSearchChange({ q: next })}
        />
      )}

      {status.isPending ? null : status.isError ? (
        <ErrorState
          message={describeApiError(status.error)}
          onRetry={() => void status.refetch()}
          retrying={status.isFetching}
        />
      ) : !authenticated ? (
        <JavDBLoginPrompt configured={status.data?.configured === true} />
      ) : keyword ? (
        <JavDBSearchResults
          keyword={keyword}
          page={page}
          onPageChange={next => onSearchChange({ q: keyword, page: next > 1 ? next : undefined })}
        />
      ) : (
        <EmptyState title="输入关键词，搜索 JavDB 影片" />
      )}
    </AppPage>
  )
}

function JavDBSearchForm({
  keyword,
  disabled,
  onSubmit
}: {
  keyword: string
  disabled: boolean
  onSubmit: (keyword: string) => void
}) {
  const [query, setQuery] = useState(keyword)

  const submit = (event: SubmitEvent<HTMLFormElement>) => {
    event.preventDefault()
    const next = query.trim()
    if (!next || disabled) return
    onSubmit(next)
  }

  return (
    <form onSubmit={submit}>
      <Input
        aria-label="搜索 JavDB 影片"
        enterKeyHint="search"
        className="w-full sm:w-60"
        placeholder={disabled ? '登录 JavDB 后可搜索' : '输入番号、影片名或演员搜索'}
        value={query}
        disabled={disabled}
        onChange={event => setQuery(event.target.value)}
      />
    </form>
  )
}

function JavDBLoginPrompt({ configured }: { configured: boolean }) {
  return (
    <div className="mx-auto flex w-full max-w-2xl flex-col items-center gap-3 rounded-2xl border bg-muted/30 px-6 py-10 text-center">
      <KeyRoundIcon className="size-8 text-muted-foreground" />
      <p className="font-semibold">JavDB 搜索需要登录</p>
      <p className="text-sm text-muted-foreground">
        {configured
          ? 'JavDB 登录已失效，请前往设置重新登录后再搜索。'
          : '搜索由 JavDB 提供，请先在设置中配置账号并完成登录。'}
      </p>
      <Button variant="outline" nativeButton={false} render={<Link to="/settings/javdb" />}>
        前往设置登录
      </Button>
    </div>
  )
}

function JavDBSearchResults({
  keyword,
  page,
  onPageChange
}: {
  keyword: string
  page: number
  onPageChange: (page: number) => void
}) {
  const results = useJavDBSearch({ q: keyword, page, limit: DISCOVER_PAGE_SIZE })

  if (results.isError) {
    return (
      <ErrorState
        message={describeApiError(results.error)}
        onRetry={() => void results.refetch()}
        retrying={results.isFetching}
      />
    )
  }
  if (results.isPending) {
    return <MovieGridSkeleton count={DISCOVER_PAGE_SIZE} />
  }
  const movies = results.data?.movies ?? []
  if (movies.length === 0 && page === 1) {
    return <EmptyState title={`没有找到与「${keyword}」相关的影片`} />
  }
  return (
    <div className="flex flex-1 flex-col gap-6">
      <MovieGrid movies={movies} />
      <ListPagination
        page={page}
        hasMore={results.data?.has_more ?? false}
        disabled={results.isFetching}
        onPageChange={onPageChange}
      />
    </div>
  )
}
