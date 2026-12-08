import {
  keepPreviousData,
  queryOptions,
  useMutation,
  useQuery,
  useQueryClient,
  type QueryClient
} from '@tanstack/react-query'
import { toast } from 'sonner'

import { actorKeys, SUBSCRIPTION_PAGE_SIZE, subscriptionKeys, type SubscriptionKind } from './keys'
import { apiDelete, apiGet, apiPatch, apiPost } from './client'
import { refreshQueries } from './query-refresh'

export type { SubscriptionKind }

export type SubscriptionStatus = 'waiting' | 'added' | 'stale' | 'active' | 'paused'

export type SubscriptionItem = {
  id: number
  kind: SubscriptionKind
  target_id: string
  code: string
  title: string
  cover: string
  release_date?: string
  origin_id?: number
  status: SubscriptionStatus
  next_check_at?: string
  last_checked_at?: string
  checks: number
  error?: string
  created_at: string
  updated_at: string
}

export type ActorFeedPage = {
  items: SubscriptionItem[]
  total: number
  page: number
  limit: number
}

export type SubscriptionTarget = {
  id: number
  kind: SubscriptionKind
  target_id: string
  origin_id?: number
  status: SubscriptionStatus
}

export { SUBSCRIPTION_PAGE_SIZE, subscriptionKeys }

const listOptions = {
  staleTime: Infinity,
  refetchOnMount: 'always',
  placeholderData: keepPreviousData
} as const

// Stable module-level select so the index map is only rebuilt when the data
// changes, not on every render.
function indexTargets(targets: SubscriptionTarget[]) {
  const map = new Map<string, SubscriptionTarget>()
  for (const item of targets) {
    map.set(item.target_id, item)
  }
  return { list: targets, map }
}

export function useSubscriptionTargets(kind?: SubscriptionKind) {
  return useQuery({
    queryKey: subscriptionKeys.targets(kind),
    queryFn: ({ signal }) =>
      apiGet<SubscriptionTarget[]>(
        '/api/subscriptions/targets',
        kind ? { kind } : undefined,
        signal
      ),
    staleTime: Infinity,
    select: indexTargets
  })
}

export function subscriptionListOptions(
  kind: SubscriptionKind,
  page = 1,
  limit = SUBSCRIPTION_PAGE_SIZE
) {
  return queryOptions({
    ...listOptions,
    queryKey: subscriptionKeys.list(kind, page, limit),
    queryFn: ({ signal }) =>
      apiGet<SubscriptionItem[]>('/api/subscriptions', { kind, page, limit }, signal)
  })
}

export function useSubscriptions(kind: SubscriptionKind, page = 1, limit = SUBSCRIPTION_PAGE_SIZE) {
  return useQuery(subscriptionListOptions(kind, page, limit))
}

export function useSubscription(kind: SubscriptionKind, targetID: string) {
  const targets = useSubscriptionTargets(kind)
  return {
    subscription: targets.data?.map.get(targetID),
    isPending: targets.isPending
  }
}

export function actorFeedOptions(actorID: number | null, page = 1) {
  const url = actorID
    ? `/api/subscriptions/actors/${actorID}/feed`
    : '/api/subscriptions/actors/feed'
  return queryOptions({
    ...listOptions,
    queryKey: subscriptionKeys.feed(actorID, page),
    queryFn: ({ signal }) => apiGet<ActorFeedPage>(url, { page }, signal)
  })
}

export function useActorFeed(actorID: number | null, page = 1) {
  return useQuery(actorFeedOptions(actorID, page))
}

function restoreTargets(queryClient: QueryClient, previous: SubscriptionTarget[] | undefined) {
  if (previous) {
    queryClient.setQueryData(subscriptionKeys.targets('actor'), previous)
  }
}

function toTarget(item: SubscriptionItem): SubscriptionTarget {
  return {
    id: item.id,
    kind: item.kind,
    target_id: item.target_id,
    origin_id: item.origin_id,
    status: item.status
  }
}

function refreshActorLists(queryClient: QueryClient) {
  return refreshQueries(queryClient, [...subscriptionKeys.lists, 'actor'])
}

// Only catalogs filtered by follow status depend on subscription membership.
// The SSE subscription snapshot refreshes active catalogs; mutations only mark
// them stale so the two paths cannot race each other into duplicate reads.
function invalidateFollowedActorCatalogs(queryClient: QueryClient) {
  void queryClient.invalidateQueries({
    queryKey: actorKeys.catalogs,
    predicate: query => Boolean(query.queryKey[3]),
    refetchType: 'none'
  })
}

// Following a library actor, by actor key, records their new works for the
// follow page.
export function useAddSubscription() {
  const queryClient = useQueryClient()
  return useMutation({
    mutationFn: (actorKey: string) =>
      apiPost<SubscriptionItem>('/api/subscriptions', { kind: 'actor', target_id: actorKey }),
    // Put the target in the shared cache before the request so every follow
    // button switches state immediately; the server response replaces the
    // placeholder and the invalidation reconciles the list.
    onMutate: async actorKey => {
      const key = subscriptionKeys.targets('actor')
      await queryClient.cancelQueries({ queryKey: key })
      const previous = queryClient.getQueryData<SubscriptionTarget[]>(key)
      if (previous) {
        queryClient.setQueryData<SubscriptionTarget[]>(key, [
          ...previous.filter(target => target.target_id !== actorKey),
          { id: -1, kind: 'actor', target_id: actorKey, status: 'waiting' }
        ])
      }
      return { previous }
    },
    onError: (_error, _actorKey, context) => {
      restoreTargets(queryClient, context?.previous)
    },
    onSuccess: async (item, actorKey) => {
      queryClient.setQueryData<SubscriptionTarget[]>(subscriptionKeys.targets('actor'), targets =>
        targets
          ? [
              ...targets.filter(
                target => target.target_id !== item.target_id && target.target_id !== actorKey
              ),
              toTarget(item)
            ]
          : targets
      )
      await refreshActorLists(queryClient)
      invalidateFollowedActorCatalogs(queryClient)
      toast.success(`已关注 ${item.title}`, {
        description: '正在后台检查新作；之后每天检查一次。'
      })
    },
    meta: { errorTitle: '关注失败' }
  })
}

export function useUpdateSubscription() {
  const queryClient = useQueryClient()
  return useMutation({
    mutationFn: ({ id, ...patch }: { id: number; status?: 'active' | 'paused' }) =>
      apiPatch<SubscriptionItem>(`/api/subscriptions/${id}`, patch),
    onSuccess: async item => {
      queryClient.setQueryData<SubscriptionTarget[]>(subscriptionKeys.targets('actor'), targets =>
        targets?.map(target => (target.id === item.id ? toTarget(item) : target))
      )
      await refreshActorLists(queryClient)
    },
    meta: { errorTitle: '更新关注失败' }
  })
}

export function useRemoveSubscription() {
  const queryClient = useQueryClient()
  return useMutation({
    mutationFn: (item: { id: number; target_id: string }) =>
      apiDelete<void>(`/api/subscriptions/${item.id}`),
    onMutate: async item => {
      const key = subscriptionKeys.targets('actor')
      await queryClient.cancelQueries({ queryKey: key })
      const previous = queryClient.getQueryData<SubscriptionTarget[]>(key)
      if (previous) {
        queryClient.setQueryData<SubscriptionTarget[]>(
          key,
          previous.filter(target => target.target_id !== item.target_id)
        )
      }
      return { previous }
    },
    onError: (_error, _item, context) => {
      restoreTargets(queryClient, context?.previous)
    },
    onSuccess: async () => {
      await refreshQueries(queryClient, subscriptionKeys.lists, subscriptionKeys.feeds)
      invalidateFollowedActorCatalogs(queryClient)
    },
    meta: { errorTitle: '取消关注失败' }
  })
}
