import { createFileRoute } from '@tanstack/react-router'

import { libraryMoviesOptions } from '@/api/library'
import { LibraryPage } from '@/features/library/page'

export const Route = createFileRoute('/')({
  // Warm the page-1 cache the library and "recent" sections both read from.
  loader: ({ context }) => {
    void context.queryClient.prefetchQuery(libraryMoviesOptions(1)).catch(() => undefined)
  },
  component: LibraryPage
})
