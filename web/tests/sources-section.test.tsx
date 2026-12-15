import { Children, isValidElement, type ReactElement, type ReactNode } from 'react'
import { beforeEach, expect, test, vi } from 'vitest'

import type { StorageSource } from '@/api/sources'
import { SourcesSection } from '@/features/sources/sources-section'

const state = vi.hoisted(() => ({
  data: undefined as StorageSource[] | undefined,
  isPending: false,
  isError: false,
  draft: null as StorageSource | null,
  open: false,
  calls: 0,
  mutate: vi.fn()
}))

// The section is called directly to inspect its element tree, so its useState
// is replaced by a no-op setter; draft/open can be pre-seeded per test.
vi.mock('react', async importOriginal => {
  const actual = await importOriginal<typeof import('react')>()
  return {
    ...actual,
    useState: (initialState: unknown) => {
      const index = state.calls++
      if (index === 0 && state.draft) return [state.draft, vi.fn()]
      if (index === 2 && state.open) return [state.open, vi.fn()]
      return [initialState, vi.fn()]
    }
  }
})

vi.mock('@/api/sources', () => ({
  useSources: () => ({
    data: state.data,
    isPending: state.isPending,
    isError: state.isError,
    isFetching: false,
    refetch: vi.fn()
  }),
  useSaveSources: () => ({ mutate: state.mutate, isPending: false })
}))

const existing: StorageSource = {
  id: 'src-1',
  kind: 'local',
  name: '已有源',
  enabled: true,
  config: { path: '/media' }
}
const created: StorageSource = {
  id: '',
  kind: 'local',
  name: '新源',
  enabled: true,
  config: { path: '/new' }
}

beforeEach(() => {
  vi.clearAllMocks()
  state.data = undefined
  state.isPending = false
  state.isError = false
  state.draft = null
  state.open = false
  state.calls = 0
})

function elements(node: ReactNode): ReactElement<Record<string, unknown>>[] {
  return Children.toArray(node).flatMap(child => {
    if (!isValidElement<Record<string, unknown>>(child)) return []
    return [child, ...elements(child.props.children as ReactNode)]
  })
}

function addButton() {
  state.calls = 0
  const found = elements(SourcesSection()).find(
    element =>
      typeof element.props.onClick === 'function' &&
      Children.toArray(element.props.children as ReactNode).includes('添加源')
  )
  if (!found) throw new Error('add button not rendered')
  return found
}

function sourceDialog() {
  state.calls = 0
  const found = elements(SourcesSection()).find(
    element => typeof element.props.onSubmit === 'function' && 'onDelete' in element.props
  )
  if (!found) throw new Error('source dialog not rendered')
  return found
}

test('disables adding while sources are loading or failed to load', () => {
  state.isPending = true
  expect(addButton().props.disabled).toBe(true)
  state.isPending = false
  state.isError = true
  expect(addButton().props.disabled).toBe(true)
  state.isError = false
  state.data = [existing]
  expect(addButton().props.disabled).toBe(false)
})

test('never persists when the current list is unavailable', () => {
  state.data = [existing]
  state.isError = true
  state.draft = created
  state.open = true
  ;(sourceDialog().props.onSubmit as (source: StorageSource) => void)(created)
  expect(state.mutate).not.toHaveBeenCalled()

  state.data = undefined
  state.isError = false
  state.calls = 0
  ;(sourceDialog().props.onSubmit as (source: StorageSource) => void)(created)
  expect(state.mutate).not.toHaveBeenCalled()
})

test('appends a new source to the loaded list', () => {
  state.data = [existing]
  state.draft = created
  state.open = true
  ;(sourceDialog().props.onSubmit as (source: StorageSource) => void)(created)
  expect(state.mutate).toHaveBeenCalledOnce()
  const [saved, callbacks] = state.mutate.mock.calls[0] as [
    StorageSource[],
    { onSuccess: () => void }
  ]
  expect(saved).toHaveLength(2)
  expect(saved[0]).toEqual(existing)
  expect(saved[1]).toMatchObject({ ...created, id: expect.any(String) })
  expect(saved[1]!.id).not.toBe('')
  expect(typeof callbacks.onSuccess).toBe('function')
})
