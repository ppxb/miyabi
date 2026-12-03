import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'

import { apiGet, apiPut } from './client'

export type ToggleSource = { id: string; enabled: boolean }

/** Query and save hooks for a list of on/off sources stored as a whole array. */
export function toggleListApi<T extends ToggleSource>(
  path: string,
  queryKey: readonly unknown[],
  options?: { meta?: { errorTitle?: string }; invalidateOnError?: boolean }
) {
  function useList() {
    return useQuery({
      queryKey,
      queryFn: ({ signal }) => apiGet<T[]>(path, undefined, signal)
    })
  }

  function useUpdate() {
    const queryClient = useQueryClient()
    return useMutation({
      mutationFn: (items: T[]) => apiPut<T[]>(path, items),
      ...(options?.meta ? { meta: options.meta } : {}),
      onSuccess: (items: T[]) => queryClient.setQueryData(queryKey, items),
      ...(options?.invalidateOnError
        ? {
            onError: () => {
              void queryClient.invalidateQueries({ queryKey })
            }
          }
        : {})
    })
  }

  return { useList, useUpdate }
}
