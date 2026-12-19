import { useSyncExternalStore } from 'react'

export type PendingOffline = {
  key: string
  code: string
  hash: string
  startedAt: number
}

const pending = new Map<string, PendingOffline>()
const listeners = new Set<() => void>()
const emptySnapshot: PendingOffline[] = []
let snapshot: PendingOffline[] = emptySnapshot

function emit() {
  snapshot = [...pending.values()].sort((left, right) => left.startedAt - right.startedAt)
  for (const listener of listeners) listener()
}

export function beginOfflinePending(code: string, hash: string) {
  const key = `${code}:${hash.toLowerCase()}`
  if (!pending.has(key)) {
    pending.set(key, { key, code, hash: hash.toLowerCase(), startedAt: Date.now() })
    emit()
  }
  return key
}

export function endOfflinePending(key: string) {
  if (pending.delete(key)) emit()
}

function subscribe(listener: () => void) {
  listeners.add(listener)
  return () => {
    listeners.delete(listener)
  }
}

function getSnapshot() {
  return snapshot
}

function getServerSnapshot() {
  return emptySnapshot
}

export function usePendingOffline() {
  return useSyncExternalStore(subscribe, getSnapshot, getServerSnapshot)
}
