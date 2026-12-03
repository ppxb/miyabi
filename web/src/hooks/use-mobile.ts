import * as React from 'react'

const MOBILE_BREAKPOINT = 768
const MOBILE_QUERY = `(max-width: ${MOBILE_BREAKPOINT - 1}px)`

let mobileQuery: MediaQueryList | undefined

function getMobileQuery() {
  return (mobileQuery ??= window.matchMedia(MOBILE_QUERY))
}

function subscribe(onStoreChange: () => void) {
  const list = getMobileQuery()
  list.addEventListener('change', onStoreChange)
  return () => list.removeEventListener('change', onStoreChange)
}

function getSnapshot() {
  return getMobileQuery().matches
}

function getServerSnapshot() {
  return false
}

export function useIsMobile() {
  return React.useSyncExternalStore(subscribe, getSnapshot, getServerSnapshot)
}
