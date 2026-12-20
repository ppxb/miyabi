import type { ComponentProps } from 'react'
import { renderToStaticMarkup } from 'react-dom/server'
import { beforeEach, expect, test, vi } from 'vitest'

import type { useDiscoverMagnets } from '@/api/discover'
import { Button } from '@/components/ui/button'
import { MovieMagnets } from '@/features/movie-detail/magnets'
import { notifyOfflineTask } from '@/features/tasks/task-toast'

const state = vi.hoisted(() => ({
  submit: vi.fn(), next: vi.fn(),
  tasks: [] as Array<{ hash: string; task_id: number; phase: string; can_switch: boolean }>
}))
vi.mock('@/api/pan', () => ({ usePanAccounts: () => ({ data: [{
  connected: true, account: { id: 'a', name: 'Account' }, directories: [{ id: 'dir-1', name: 'Media', path: '/Media' }], provider: '115'
}] }) }))
vi.mock('@/api/task-stream', () => ({ useTaskStreamConnected: () => true }))
vi.mock('@/api/offline', () => ({
  useAddOffline: () => ({ mutateAsync: state.submit }),
  useOfflineControl: () => ({ mutateAsync: state.next }),
  useMovieOfflineTasks: () => ({ data: { tasks: state.tasks }, isPending: false }),
  isOfflineTaskActive: () => false
}))
vi.mock('@/features/tasks/task-toast', () => ({ notifyOfflineTask: vi.fn(), notifyTaskError: vi.fn() }))
vi.mock('@/components/ui/button', () => ({
  Button: vi.fn(({ children, ...props }: ComponentProps<'button'>) => <button {...props}>{children}</button>)
}))

function buttons() {
  renderToStaticMarkup(<MovieMagnets code="ABP-123" query={{
    data: ['a', 'b'].map(hash => ({ hash, name: hash, uri: `magnet:${hash}`, size: 1 })),
    isPending: false, isError: false
  } as ReturnType<typeof useDiscoverMagnets>} />)
  return vi.mocked(Button).mock.calls.map(([props]) => props)
}

beforeEach(() => {
  vi.clearAllMocks()
  state.tasks = []
})

test('two different magnet clicks before a render start only one request and unlock after failure', async () => {
  let fail!: (error: Error) => void
  state.submit.mockImplementationOnce(() => new Promise((_resolve, reject) => { fail = reject }))
  const adds = buttons().filter(props => props.size === 'sm' && !props.variant)
  expect(adds).toHaveLength(2)
  adds[0]!.onClick?.({} as never)
  adds[1]!.onClick?.({} as never)
  expect(state.submit).toHaveBeenCalledTimes(1)
  expect(state.submit).toHaveBeenCalledWith({ accountID: 'a', directoryID: 'dir-1', hash: 'a' })
  fail(new Error('offline failed'))
  await Promise.resolve()
  state.submit.mockResolvedValueOnce({ task_id: 2 })
  adds[1]!.onClick?.({} as never)
  expect(state.submit).toHaveBeenCalledTimes(2)
  await Promise.resolve()
  expect(notifyOfflineTask).toHaveBeenCalledWith({ task_id: 2 })
})

test('next and add share the same lock and next acceptance produces task feedback', async () => {
  state.tasks = [{ hash: 'a', task_id: 1, phase: 'available', can_switch: true }]
  let done!: (submission: unknown) => void
  state.next.mockImplementationOnce(() => new Promise(resolve => { done = resolve }))
  const controls = buttons()
  const next = controls.find(props => props['aria-label'] === '尝试下一条磁力')!
  const add = controls.filter(props => props.size === 'sm' && !props.variant).at(-1)!
  next.onClick?.({} as never)
  add.onClick?.({} as never)
  expect(state.next).toHaveBeenCalledWith(1)
  expect(state.submit).not.toHaveBeenCalled()
  done({ task_id: 1, download_state: 'switching' })
  await Promise.resolve()
  expect(notifyOfflineTask).toHaveBeenCalledWith({ task_id: 1, download_state: 'switching' })
})
