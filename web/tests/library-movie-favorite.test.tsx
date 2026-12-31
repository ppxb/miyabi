import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { Children, isValidElement, type ReactElement, type ReactNode } from 'react'
import { renderToStaticMarkup } from 'react-dom/server'
import { expect, test, vi } from 'vitest'

import { useSetMovieFavorite } from '@/api/library'
import { LibraryMovieActions } from '@/features/library/movie-actions'

vi.mock('@/api/library', () => ({
  useRescrapeLibraryMovie: () => ({ mutate: vi.fn(), reset: vi.fn(), isPending: false }),
  useSetMovieFavorite: vi.fn()
}))

function elements(node: ReactNode): ReactElement<Record<string, unknown>>[] {
  return Children.toArray(node).flatMap(child => {
    if (!isValidElement<Record<string, unknown>>(child)) return []
    return [child, ...elements(child.props.children as ReactNode)]
  })
}

function renderFavoriteItem(favorite: boolean) {
  const mutate = vi.fn()
  vi.mocked(useSetMovieFavorite).mockReturnValue({
    mutate,
    isPending: false
  } as unknown as ReturnType<typeof useSetMovieFavorite>)
  let tree: ReactNode
  function Capture() {
    tree = LibraryMovieActions({
      menuOpen: true,
      onIdle: vi.fn(),
      movie: { id: 48, code: 'ABP-001', favorite }
    })
    return null
  }
  renderToStaticMarkup(
    <QueryClientProvider client={new QueryClient()}>
      <Capture />
    </QueryClientProvider>
  )
  return { tree, mutate }
}

function favoriteMenuItem(tree: ReactNode, label: string) {
  return elements(tree).find(element =>
    Children.toArray(element.props.children as ReactNode).includes(label)
  )
}

test('favorite menu item offers to add a movie and toggles it on', () => {
  const { tree, mutate } = renderFavoriteItem(false)
  const item = favoriteMenuItem(tree, '加入收藏')
  expect(item).toBeDefined()
  expect(favoriteMenuItem(tree, '取消收藏')).toBeUndefined()
  ;(item!.props.onClick as () => void)()
  expect(mutate).toHaveBeenCalledExactlyOnceWith({ id: 48, favorite: true })
})

test('favorited movies offer to remove the favorite', () => {
  const { tree, mutate } = renderFavoriteItem(true)
  const item = favoriteMenuItem(tree, '取消收藏')
  expect(item).toBeDefined()
  expect(favoriteMenuItem(tree, '加入收藏')).toBeUndefined()
  ;(item!.props.onClick as () => void)()
  expect(mutate).toHaveBeenCalledExactlyOnceWith({ id: 48, favorite: false })
})
