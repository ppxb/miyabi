import { beforeEach, expect, test, vi } from 'vitest'

import { MovieDetailDialogProvider } from '@/features/movie-detail/dialog'
import type { MovieDetailTarget } from '@/features/movie-detail/dialog-context'

const state = vi.hoisted(() => ({
  cursor: 0, slots: [] as unknown[], playerOpen: false, navigate: () => {}
}))
// Capture the provider's state transitions without a DOM or animation timers.
vi.mock('react', async importOriginal => ({
  ...(await importOriginal<typeof import('react')>()),
  useState: (initial: unknown) => {
    const slot = state.cursor++
    if (!(slot in state.slots)) state.slots[slot] = initial
    return [state.slots[slot], (next: unknown) => {
      state.slots[slot] = typeof next === 'function' ? next(state.slots[slot]) : next
    }]
  },
  useRef: (initial: unknown) => {
    const slot = state.cursor++
    if (!(slot in state.slots)) state.slots[slot] = { current: initial }
    return state.slots[slot]
  },
  useContext: () => state.playerOpen,
  useCallback: (callback: unknown) => callback,
  useEffect: (effect: () => void) => effect()
}))
vi.mock('@tanstack/react-router', () => ({ useRouter: () => ({
  subscribe: (_event: string, callback: () => void) => { state.navigate = callback; return () => {} }
}) }))

function render() {
  state.cursor = 0
  const tree = MovieDetailDialogProvider({ children: null })
  const dialog = tree.props.children[1]
  return {
    open: tree.props.value as (movie: MovieDetailTarget) => void,
    dialog: dialog.props,
    targets: state.slots[0] as MovieDetailTarget[],
    back: dialog.props.children.props.children[1]?.props.children.props.onClick as (() => void) | undefined
  }
}

beforeEach(() => {
  state.slots = []
  state.playerOpen = false
})

test('recommendations push a distinct target and the back button restores the previous movie', () => {
  render().open({ code: 'A' })
  render().open({ code: 'B' })
  render().open({ code: 'B' })
  expect(render().targets).toEqual([{ code: 'A' }, { code: 'B' }])
  render().back!()
  expect(render().targets).toEqual([{ code: 'A' }])
  expect(render().back).toBeUndefined()
})

test('close retains the exiting movie then clears it only after the animation completes', () => {
  render().open({ code: 'A' })
  render().dialog.onOpenChange(false, { cancel: vi.fn() })
  expect(render().targets).toEqual([{ code: 'A' }])
  render().dialog.onOpenChangeComplete(false)
  expect(render().targets).toEqual([])
})

test('a late close callback cannot clear a newly opened movie or retain the previous return stack', () => {
  render().open({ code: 'A' })
  const closing = render().dialog
  closing.onOpenChange(false, { cancel: vi.fn() })
  render().open({ code: 'B' })
  closing.onOpenChangeComplete(false)
  expect(render().targets).toEqual([{ code: 'B' }])
  expect(render().dialog.open).toBe(true)
})

test('an active player prevents dismissal, while route navigation closes and clears details', () => {
  render().open({ code: 'A' })
  state.playerOpen = true
  const cancel = vi.fn()
  render().dialog.onOpenChange(false, { cancel })
  expect(cancel).toHaveBeenCalledOnce()
  expect(render().dialog.open).toBe(true)
  state.navigate()
  expect(render().dialog.open).toBe(false)
  render().dialog.onOpenChangeComplete(false)
  expect(render().targets).toEqual([])
})
