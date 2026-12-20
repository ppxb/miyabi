import { Children, isValidElement, type ReactElement, type ReactNode } from 'react'
import { beforeEach, expect, test, vi } from 'vitest'

import { Button } from '@/components/ui/button'
import { PanDirectoryDialog } from '@/features/settings/pan-directory-dialog'

const state = vi.hoisted(() => ({
  navigate: vi.fn(),
  toast: { success: vi.fn(), warning: vi.fn() },
  mutate: vi.fn(),
  reset: vi.fn()
}))

vi.mock('react', async importOriginal => {
  const actual = await importOriginal<typeof import('react')>()
  return {
    ...actual,
    useState: (initial: unknown) => [initial, vi.fn()]
  }
})

vi.mock('@tanstack/react-router', () => ({ useNavigate: () => state.navigate }))
vi.mock('sonner', () => ({ toast: state.toast }))
vi.mock('@/api/pan', () => ({
  usePanAccountFiles: () => ({
    data: {
      files: [],
      path: [
        { id: '0', name: 'Root' },
        { id: 'dir-1', name: 'Movies' }
      ],
      total: 0
    },
    isFetching: false,
    isPending: false,
    isError: false
  }),
  useSetPanAccountMounts: () => ({
    mutate: (
      ids: string[],
      options?: { onSuccess?: (directories: { id: string; name: string; path: string }[]) => void }
    ) => {
      state.mutate(ids, options)
      options?.onSuccess?.([{ id: ids.at(-1) ?? '', name: 'Movies', path: '/Movies' }])
    },
    isPending: false,
    isError: false,
    reset: state.reset
  })
}))

function elements(node: ReactNode): ReactElement<Record<string, unknown>>[] {
  return Children.toArray(node).flatMap(child => {
    if (!isValidElement<Record<string, unknown>>(child)) return []
    return [child, ...elements(child.props.children as ReactNode)]
  })
}

function renderPicker(directories: { id: string; name: string; path: string }[]) {
  const tree = PanDirectoryDialog({
    accountID: 'account-1',
    directories,
    children: <button type="button">选择目录</button>
  })
  const picker = elements(tree).find(
    element =>
      typeof element.type === 'function' &&
      element.props.accountID === 'account-1' &&
      Array.isArray(element.props.directories)
  )
  if (!picker) throw new Error('directory picker not rendered')
  return elements((picker.type as (props: Record<string, unknown>) => ReactNode)(picker.props))
}

beforeEach(() => {
  state.navigate.mockClear()
  state.toast.success.mockClear()
  state.toast.warning.mockClear()
  state.mutate.mockClear()
  state.reset.mockClear()
})

test('mounting the current directory reports success with a scan shortcut', () => {
  const rendered = renderPicker([])
  const toggle = rendered.filter(element => element.type === Button).at(-1)
  if (!toggle) throw new Error('mount button not rendered')
  ;(toggle.props.onClick as () => void)()

  expect(state.mutate).toHaveBeenCalledWith(['0'], expect.anything())
  expect(state.toast.success).toHaveBeenCalledOnce()
  const [title, options] = state.toast.success.mock.calls[0] as [
    string,
    { description: string; action: { label: string; onClick: () => void } }
  ]
  expect(title).toBe('媒体目录已挂载')
  expect(options.description).toContain('/Movies')
  expect(options.action.label).toBe('查看扫描')
  options.action.onClick()
  expect(state.navigate).toHaveBeenCalledWith({ to: '/settings/data' })
})

test('mounting the root directory is blocked while subdirectories are mounted', () => {
  const rendered = renderPicker([{ id: 'dir-1', name: 'Movies', path: '/Movies' }])
  const toggle = rendered.filter(element => element.type === Button).at(-1)
  if (!toggle) throw new Error('mount button not rendered')
  ;(toggle.props.onClick as () => void)()

  expect(state.mutate).not.toHaveBeenCalled()
  expect(state.toast.warning).toHaveBeenCalledWith(
    '已挂载子目录，不能再挂载根目录',
    expect.objectContaining({ description: expect.stringContaining('根目录') })
  )
})

test('navigating to another directory clears the previous mount error', () => {
  const rendered = renderPicker([])
  const list = rendered.find(
    element => typeof element.props.onNavigate === 'function' && element.props.files
  )
  if (!list) throw new Error('directory list not rendered')
  ;(list.props.onNavigate as (id: string) => void)('dir-1')

  expect(state.reset).toHaveBeenCalledOnce()
})

test('removing a mounted directory chip unmounts only that directory', () => {
  const movies = { id: 'dir-1', name: 'Movies', path: '/Movies' }
  const shows = { id: 'dir-2', name: 'Shows', path: '/Shows' }
  const rendered = renderPicker([movies, shows])
  const chip = rendered.find(element => typeof element.props.onRemove === 'function')
  if (!chip) throw new Error('directory chip not rendered')
  ;(chip.props.onRemove as (directory: typeof movies) => void)(movies)

  expect(state.mutate).toHaveBeenCalledWith(['dir-2'], expect.anything())
  expect(state.toast.success).toHaveBeenCalledWith('已取消挂载目录', { description: '/Movies' })
})
