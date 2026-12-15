import { createFileRoute } from '@tanstack/react-router'

import { recentMoviesOptions } from '@/api/library'
import { LibraryPage } from '@/features/library/page'

export const Route = createFileRoute('/')({
  loader: ({ context }) => {
    void context.queryClient.prefetchQuery(recentMoviesOptions())
  },
  component: LibraryPage
})
