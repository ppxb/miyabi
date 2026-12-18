import { Children, isValidElement, type ReactElement, type ReactNode } from 'react'
import { beforeEach, expect, test, vi } from 'vitest'

import { PanDirectoryDialog } from '@/features/settings/pan-directory-dialog'

const state = vi.hoisted(() => ({
  navigate: vi.fn(),
  toast: { success: vi.fn() }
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
  usePanAccountFiles: () => ({}),
  useSelectPanAccountDirectory: () => ({
    mutate: vi.fn(),
    reset: vi.fn(),
    isPending: false,
    isError: false
  })
}))

function elements(node: ReactNode): ReactElement<Record<string, unknown>>[] {
  return Children.toArray(node).flatMap(child => {
    if (!isValidElement<Record<string, unknown>>(child)) return []
    return [child, ...elements(child.props.children as ReactNode)]
  })
}

beforeEach(() => {
  state.navigate.mockClear()
  state.toast.success.mockClear()
})

test('mounting a directory reports success with a scan shortcut', () => {
  const tree = PanDirectoryDialog({
    accountID: 'account-1',
    children: <button type="button">选择目录</button>
  })
  const picker = elements(tree).find(element => typeof element.props.onSelected === 'function')
  if (!picker) throw new Error('directory picker not rendered')
  ;(picker.props.onSelected as (directory: { id: string; name: string; path: string }) => void)({
    id: 'dir-1',
    name: 'Movies',
    path: '/Movies'
  })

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
