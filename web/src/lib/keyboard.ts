import type { KeyboardEvent } from 'react'

/** Enter/Space activate a clickable div; cards contain their own action buttons,
 * so their wrapper is a role="button" div rather than a native button. */
export function activateOnKeyDown(event: KeyboardEvent<HTMLDivElement>) {
  if (event.defaultPrevented || event.target !== event.currentTarget) return
  if (event.key !== 'Enter' && event.key !== ' ') return
  event.preventDefault()
  if (!event.repeat) event.currentTarget.click()
}
