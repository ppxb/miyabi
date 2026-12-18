import { useQueryClient, type QueryKey } from '@tanstack/react-query'
import { useCallback, useEffect, useMemo, useRef, useState, type PropsWithChildren } from 'react'

import { actorKeys } from '@/api/actors'
import type { AccessGateConfig } from '@/api/auth'
import { isUnauthorizedResponse, notifyUnauthorized } from '@/api/client'
import { movieStateKeys } from '@/api/movie-states'
import { cancelQueryRefresh, refreshQueries } from '@/api/query-refresh'
import { libraryKeys } from '@/api/library'
import { offlineKeys } from '@/api/offline'
import { subscriptionKeys, type SubscriptionTarget } from '@/api/subscriptions'
import { TaskConnectionContext, type ConnectionState } from '@/api/task-stream'
import { parseTasks, taskKeys, type Task, type TaskRevisions } from '@/api/tasks'

export { useTaskConnection } from '@/api/task-stream'

type TaskChanges = TaskRevisions & { subscription_targets?: SubscriptionTarget[] | null }

function parseTaskChanges(data: string): TaskChanges {
  const value: unknown = JSON.parse(data)
  if (!value || typeof value !== 'object' || Array.isArray(value)) {
    throw new TypeError('invalid task revisions event')
  }
  const candidate = value as Partial<Record<keyof TaskRevisions, unknown>>
  if (
    typeof candidate.library !== 'number' ||
    typeof candidate.offline !== 'number' ||
    typeof candidate.monitor !== 'number' ||
    (candidate.subscriptions !== undefined && typeof candidate.subscriptions !== 'number') ||
    (candidate.instance !== undefined && typeof candidate.instance !== 'string')
  ) {
    throw new TypeError('invalid task revisions event')
  }
  return value as TaskChanges
}

// Batch scrapes bump the library revision for every movie. Card lists and
// activity refresh at most once per interval: the first change refreshes at once,
// later ones within the interval share one trailing refresh.
const libraryRefreshInterval = 2000
const movieActivityKeys = [movieStateKeys.all, offlineKeys.all] as const

// A library revision changes the card lists and scan counters. Actor views
// derive from library movies but change far less often, so they refresh once
// after the scan settles instead of on every tick. Filter options and open
// movie details keep their own stale times.
const libraryChangeKeys = [
  ...libraryKeys.cards,
  libraryKeys.pending,
  libraryKeys.scrapeFailed,
  ...movieActivityKeys
] as const

export function TaskEventsProvider({ children }: PropsWithChildren) {
  const queryClient = useQueryClient()
  const [connection, setConnection] = useState<ConnectionState>('connecting')
  const [attempt, setAttempt] = useState(0)
  const snapshotRequested = useRef(false)
  // Kept across reconnects so a reconnect only refetches the groups that
  // actually changed. The server instance detects a restart (revisions reset).
  const revisionsRef = useRef<TaskRevisions | undefined>(undefined)
  const reconnect = useCallback(() => {
    setConnection('connecting')
    setAttempt(value => value + 1)
    // Prefer the new stream's snapshot; failure or timeout may request HTTP again.
    snapshotRequested.current = false
  }, [])

  useEffect(() => {
    let events: EventSource
    let retryTimer: ReturnType<typeof setTimeout> | undefined
    let connectionTimer: ReturnType<typeof setTimeout> | undefined
    let probeTimer: ReturnType<typeof setTimeout> | undefined
    let probeController: AbortController | undefined
    let libraryTimer: ReturnType<typeof setTimeout> | undefined
    let libraryPending = false
    let activityPending = false
    let actorRefreshPending = false
    let disposed = false
    let receivedSnapshot = false

    function refreshLibrary() {
      if (libraryTimer) {
        libraryPending = true
        return
      }
      void refreshQueries(queryClient, ...libraryChangeKeys)
      libraryTimer = setTimeout(() => {
        libraryTimer = undefined
        if (activityPending && !libraryPending) void refreshQueries(queryClient, ...movieActivityKeys)
        activityPending = false
        if (!libraryPending) {
          // A whole interval without library changes means the scan settled;
          // actor views derived from it can refresh once at the end.
          if (actorRefreshPending) {
            actorRefreshPending = false
            void refreshQueries(queryClient, actorKeys.all)
          }
          return
        }
        libraryPending = false
        refreshLibrary()
      }, libraryRefreshInterval)
    }

    function markDisconnected() {
      setConnection('disconnected')
      // Reconcile cached "running" tasks once per outage, including a missed completion event.
      if (!snapshotRequested.current) {
        snapshotRequested.current = true
        void queryClient.invalidateQueries({ queryKey: taskKeys.all }, { cancelRefetch: false })
      }
    }

    async function restartConnection() {
      if (disposed || probeController || retryTimer) return
      events.close()
      clearTimeout(connectionTimer)
      clearTimeout(retryTimer)
      markDisconnected()

      const controller = new AbortController()
      probeController = controller
      // The public access-gate endpoint reports an expired session with HTTP 200.
      probeTimer = setTimeout(() => controller.abort(), 5000)
      try {
        const response = await fetch('/api/auth/config', {
          cache: 'no-store',
          signal: controller.signal
        })
        if (disposed) return
        controller.signal.throwIfAborted()
        if (response.ok || response.status === 401) {
          const payload = (await response.json().catch(() => null)) as
            | (AccessGateConfig & { code?: string })
            | null
          if (disposed) return
          controller.signal.throwIfAborted()
          const expired = response.ok
            ? payload?.enabled === true && payload.authenticated === false
            : isUnauthorizedResponse(response.status, payload?.code)
          if (expired) {
            notifyUnauthorized()
            return
          }
        }
      } catch {
        // Network error, abort, or offline falls through to reconnect retry
      } finally {
        clearTimeout(probeTimer)
        controller.abort()
        probeTimer = undefined
        probeController = undefined
      }

      if (!disposed) {
        retryTimer = setTimeout(() => setAttempt(value => value + 1), 3000)
      }
    }

    function waitForSnapshot() {
      receivedSnapshot = false
      clearTimeout(connectionTimer)
      connectionTimer = setTimeout(() => void restartConnection(), 15_000)
    }

    function waitForActivity() {
      if (disposed || probeController || retryTimer) return
      // Heartbeats and revision events cannot replace the initial task snapshot.
      if (!receivedSnapshot) return
      clearTimeout(connectionTimer)
      connectionTimer = setTimeout(() => void restartConnection(), 45_000)
    }

    try {
      events = new EventSource('/api/tasks/events')
    } catch {
      markDisconnected()
      return
    }

    events.addEventListener('tasks', async (event: MessageEvent<string>) => {
      if (disposed) return
      let snapshot: Task[]
      try {
        snapshot = parseTasks(JSON.parse(event.data))
      } catch {
        // A contract-incompatible snapshot cannot be trusted. Drop the stream,
        // fall back to HTTP and retry instead of waiting forever in "connecting".
        void restartConnection()
        return
      }
      await cancelQueryRefresh(queryClient, taskKeys.all)
      if (disposed || events.readyState !== EventSource.OPEN) return
      queryClient.setQueryData(taskKeys.all, snapshot)
      snapshotRequested.current = false
      receivedSnapshot = true
      waitForActivity()
      setConnection('connected')
    })

    events.addEventListener('changes', (event: MessageEvent<string>) => {
      if (disposed) return
      let next: TaskChanges
      try {
        next = parseTaskChanges(event.data)
      } catch {
        // A malformed revision event cannot be trusted; reconnect for a fresh snapshot.
        void restartConnection()
        return
      }
      waitForActivity()
      // The stream always opens with a full revision snapshot. With no stored
      // baseline this is the app's first event: seed the baseline instead of
      // refetching what the mount queries are already fetching.
      const stored = revisionsRef.current
      if (!stored) {
        if (next.subscription_targets) {
          queryClient.setQueryData(subscriptionKeys.targets('actor'), next.subscription_targets)
        }
        revisionsRef.current = next
        return
      }
      // Revisions reset to zero when the server restarts. A changed instance
      // means the stored counters are stale, so re-baseline (refetch all).
      const prev = stored.instance === next.instance ? stored : undefined
      const keys: QueryKey[] = []
      const libraryChanged = prev?.library !== next.library
      // Actor catalog and detail derive from library movies (counts, films, merges).
      if (libraryChanged) {
        actorRefreshPending = true
        refreshLibrary()
      } else if (prev?.offline !== next.offline) {
        // A successful scrape may publish its offline revision separately.
        if (libraryTimer) activityPending = true
        else keys.push(...movieActivityKeys)
      }
      if (!prev) {
        if (next.subscription_targets) {
          queryClient.setQueryData(subscriptionKeys.targets('actor'), next.subscription_targets)
          keys.push(subscriptionKeys.lists, subscriptionKeys.feeds, actorKeys.all)
        } else {
          keys.push(subscriptionKeys.all, actorKeys.all)
        }
      } else if (prev.subscriptions !== next.subscriptions) {
        if (next.subscription_targets) {
          // The server embeds the current follow state, so targets do not need
          // another HTTP read. The mutation only marks filtered catalogs stale;
          // the snapshot refreshes them here, including in other tabs.
          queryClient.setQueryData(subscriptionKeys.targets('actor'), next.subscription_targets)
          keys.push(subscriptionKeys.lists, subscriptionKeys.feeds)
          void queryClient.invalidateQueries({
            queryKey: actorKeys.catalogs,
            predicate: query => Boolean(query.queryKey[3])
          })
        } else {
          // Older servers without the snapshot fall back to the previous refresh.
          keys.push(subscriptionKeys.all, actorKeys.all)
        }
      } else if (prev.monitor !== next.monitor) {
        if (next.subscriptions === undefined) {
          // Old servers only ship the monitor revision; keep the full fallback.
          keys.push(subscriptionKeys.all, actorKeys.all)
        } else {
          keys.push(subscriptionKeys.lists, subscriptionKeys.feeds)
        }
      }
      if (keys.includes(actorKeys.all)) actorRefreshPending = false
      revisionsRef.current = next
      if (keys.length) void refreshQueries(queryClient, ...keys)
    })

    // The server sends a heartbeat every 15 seconds, even when no task changes.
    events.addEventListener('ping', () => waitForActivity())
    events.onerror = () => {
      if (disposed) return
      // Keep revisionsRef across reconnects: the next changes event is compared
      // against it, and re-baselined only when the server instance changed.
      // Native EventSource retries transport interruptions, but not a terminal CLOSED state.
      if (events.readyState === EventSource.CLOSED) void restartConnection()
      else {
        markDisconnected()
        if (receivedSnapshot) waitForSnapshot()
      }
    }
    waitForSnapshot()

    return () => {
      disposed = true
      events.close()
      probeController?.abort()
      clearTimeout(probeTimer)
      clearTimeout(retryTimer)
      clearTimeout(connectionTimer)
      clearTimeout(libraryTimer)
      // The revisions are already recorded, so a reconnect would not repeat it.
      if (libraryPending) void refreshQueries(queryClient, ...libraryChangeKeys)
      else if (activityPending) void refreshQueries(queryClient, ...movieActivityKeys)
      if (actorRefreshPending) void refreshQueries(queryClient, actorKeys.all)
    }
  }, [queryClient, attempt])

  const value = useMemo(() => ({ status: connection, reconnect }), [connection, reconnect])
  return <TaskConnectionContext value={value}>{children}</TaskConnectionContext>
}
