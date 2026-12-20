import { useQuery } from '@tanstack/react-query'

import { settingsKeys } from '@/api/keys'

export type LatestRelease = {
  tag_name: string
  html_url: string
}

export function useLatestRelease() {
  return useQuery({
    queryKey: settingsKeys.latestRelease,
    staleTime: 30 * 60_000,
    queryFn: async ({ signal }) => {
      const response = await fetch('https://api.github.com/repos/ppxb/miyabi/releases/latest', {
        headers: { Accept: 'application/vnd.github+json' },
        signal
      })
      if (!response.ok) throw new Error(`GitHub API ${response.status}`)
      return (await response.json()) as LatestRelease
    }
  })
}
