import { Children, isValidElement, type ReactElement, type ReactNode } from 'react'
import { renderToStaticMarkup } from 'react-dom/server'
import { toast } from 'sonner'
import { beforeEach, expect, test, vi } from 'vitest'

import { ConfirmDialog } from '@/components/confirm-dialog'
import { LibraryScanButton } from '@/features/library/scan-button'
import { MediaSyncSection } from '@/features/settings/media-sync-section'
import { notifyTaskError } from '@/features/tasks/task-toast'

// The section is called directly to inspect its element tree, so its useState
// is replaced by a no-op setter.
vi.mock('react', async importOriginal => {
  const actual = await importOriginal<typeof import('react')>()
  return {
    ...actual,
    useState: (initialState: unknown) => [initialState, vi.fn()]
  }
})

const state = vi.hoisted(() => ({
  failedCount: 3,
  scanPending: false,
  scanVariables: undefined as boolean | undefined,
  actorPending: false,
  scanMutate: vi.fn(),
  rescrapeMutate: vi.fn(),
  actorMutate: vi.fn(),
  scans: [] as Array<Record<string, unknown>>,
  scanActive: null as Record<string, unknown> | null
}))

vi.mock('@/api/library', () => ({
  useLibraryPending: () => ({ data: { count: 1 } }),
  useFailedRescrapeCount: () => ({ data: { count: state.failedCount }, isPending: false }),
  useRescrapeFailedMovies: () => ({ mutate: state.rescrapeMutate, isPending: false }),
  useStartLibraryScan: () => ({
    mutate: state.scanMutate,
    isPending: state.scanPending,
    variables: state.scanVariables
  })
}))
vi.mock('@/api/actors', () => ({
  useRebuildActorIdentities: () => ({ mutate: state.actorMutate, isPending: state.actorPending })
}))
vi.mock('@/features/tasks/use-active-scan', () => ({
  useActiveScan: () => ({
    tasks: { isPending: false },
    scans: state.scans,
    active: state.scanActive
  })
}))
vi.mock('@/features/tasks/task-events', () => ({
  useTaskConnection: () => ({ status: 'connected' })
}))
vi.mock('@/features/tasks/task-toast', () => ({
  useNotifyScanTask: () => vi.fn(),
  notifyTaskError: vi.fn()
}))
vi.mock('sonner', () => ({ toast: { success: vi.fn(), error: vi.fn() } }))

beforeEach(() => {
  vi.clearAllMocks()
  state.failedCount = 3
  state.scanPending = false
  state.scanVariables = undefined
  state.actorPending = false
  state.scans = []
  state.scanActive = null
})

function elements(node: ReactNode): ReactElement<Record<string, unknown>>[] {
  return Children.toArray(node).flatMap(child => {
    if (!isValidElement<Record<string, unknown>>(child)) return []
    // Expand the presentational scan control so its button is clickable here.
    const children =
      child.type === LibraryScanButton
        ? (child.type as unknown as (props: Record<string, unknown>) => ReactNode)(child.props)
        : (child.props.children as ReactNode)
    // Base UI renders triggers and closes through their render prop.
    const rendered = isValidElement<Record<string, unknown>>(child.props.render)
      ? (child.props.render as ReactElement<Record<string, unknown>>)
      : null
    return [child, ...(rendered ? [rendered] : []), ...elements(children)]
  })
}

function buttons(): ReactElement<Record<string, unknown>>[] {
  return elements(MediaSyncSection()).filter(element => typeof element.props.onClick === 'function')
}

function labelOf(button: ReactElement<Record<string, unknown>>): ReactNode {
  return Children.toArray(button.props.children as ReactNode).at(-1)
}

function button(label: string): ReactElement<Record<string, unknown>> {
  const found = buttons().find(item => labelOf(item) === label)
  if (!found) throw new Error(`button ${label} not rendered`)
  return found
}

// Dialog triggers render a button through a prop and have no onClick of their
// own; find the rendered button rather than the trigger wrapper.
function findButton(label: string): ReactElement<Record<string, unknown>> {
  const found = elements(MediaSyncSection()).find(
    item => typeof item.props.disabled === 'boolean' && labelOf(item) === label
  )
  if (!found) throw new Error(`element ${label} not rendered`)
  return found
}

test('renders only the failed movies that can be rescraped', () => {
  expect(renderToStaticMarkup(MediaSyncSection())).toContain('共 3 部刮削失败，可批量提交')
  state.failedCount = 0
  expect(renderToStaticMarkup(MediaSyncSection())).toContain('当前没有可重新刮削的失败影片')
  expect(button('重新刮削失败影片').props.disabled).toBe(true)
})

test('bulk rescrape reports created, reused and skipped movies separately', () => {
  ;(button('重新刮削失败影片').props.onClick as () => void)()
  expect(state.rescrapeMutate).toHaveBeenCalledOnce()
  const callbacks = state.rescrapeMutate.mock.calls[0]![1] as {
    onSuccess: (result: { created: number; reused: number; skipped: number }) => void
  }
  callbacks.onSuccess({ created: 2, reused: 1, skipped: 1 })
  expect(toast.success).toHaveBeenCalledWith('已提交 2 部，1 部已在队列中，1 部无法匹配来源已跳过')
})

test('both scan controls disable while a submission is pending, and only the submitted action spins', () => {
  state.scanPending = true
  state.scanVariables = false
  const scanButtons = elements(MediaSyncSection()).filter(item => item.type === LibraryScanButton)
  expect(scanButtons.find(item => item.props.rebuild === false)?.props.pending).toBe(true)
  expect(scanButtons.find(item => item.props.rebuild === true)?.props.pending).toBe(false)
  for (const label of ['扫描并修复', '重建媒体库']) {
    expect(button(label).props.disabled).toBe(true)
  }
  expect(findButton('重建演员数据').props.disabled).toBe(true)
})

test('a running bulk rescrape disables every action without showing a scan spinner', () => {
  const bulk = { type: 'scan', status: 'running', rebuild: false, bulk_rescrape: true }
  state.scans = [bulk]
  state.scanActive = bulk
  expect(button('扫描并修复').props.disabled).toBe(true)
  expect(button('重建媒体库').props.disabled).toBe(true)
  expect(button('正在重新刮削').props.disabled).toBe(true)
  expect(findButton('重建演员数据').props.disabled).toBe(true)
})

test('a running library scan disables the bulk rescrape action', () => {
  const scan = { type: 'scan', status: 'running', rebuild: false }
  state.scans = [scan]
  state.scanActive = scan
  expect(button('正在扫描').props.disabled).toBe(true)
  expect(button('重建媒体库').props.disabled).toBe(true)
  expect(button('重新刮削失败影片').props.disabled).toBe(true)
  expect(findButton('重建演员数据').props.disabled).toBe(true)
})

test('rebuilding the library requires confirmation before submitting', () => {
  ;(button('重建媒体库').props.onClick as () => void)()
  expect(state.scanMutate).not.toHaveBeenCalled()

  const confirm = elements(MediaSyncSection()).find(
    item => item.type === ConfirmDialog && item.props.title === '重建媒体库？'
  )
  if (!confirm) throw new Error('library rebuild confirm dialog not rendered')
  ;(confirm.props.onConfirm as () => void)()
  expect(state.scanMutate).toHaveBeenCalledOnce()
  expect(state.scanMutate.mock.calls[0]![0]).toBe(true)
})

test('rebuilding actor identities submits and reports the profile count', () => {
  const confirm = elements(MediaSyncSection()).find(
    item => item.type === ConfirmDialog && item.props.title === '重建演员数据？'
  )
  if (!confirm) throw new Error('confirm dialog not rendered')
  ;(confirm.props.onConfirm as () => void)()
  expect(state.actorMutate).toHaveBeenCalledOnce()
  const callbacks = state.actorMutate.mock.calls[0]![1] as {
    onSuccess: (task: unknown) => void
  }
  callbacks.onSuccess({ profiles: 2 })
  expect(toast.success).toHaveBeenCalledWith('已重建 2 个演员档案')
})

test('the rebuild-actors action disables while it is pending', () => {
  state.actorPending = true
  expect(findButton('重建演员数据').props.disabled).toBe(true)
})

test('scan submission reports its own failure message', () => {
  ;(button('扫描并修复').props.onClick as () => void)()
  expect(state.scanMutate.mock.calls[0]![0]).toBe(false)
  const callbacks = state.scanMutate.mock.calls[0]![1] as { onError: (error: Error) => void }
  callbacks.onError(new Error('request failed'))
  expect(notifyTaskError).toHaveBeenCalledWith(
    'scan:submit-error',
    '无法创建扫描任务',
    '请检查后端服务和网络后重试。'
  )
})
