import { Children, isValidElement, type ReactElement, type ReactNode } from 'react'
import { beforeEach, expect, test, vi } from 'vitest'

import { ApiError } from '@/api/client'
import { OptionSelect } from '@/components/option-select'
import { OfflineLinkDialog } from '@/features/tasks/offline-link-dialog'

const state = vi.hoisted(() => ({
  values: [] as unknown[],
  pan: {
    data: [] as Array<{
      connected: boolean
      provider?: string
      account?: { id: string; name?: string }
      directories?: { id: string; name: string; path?: string }[]
    }>,
    error: undefined as unknown,
    isPending: false,
    isError: false,
    isFetching: false,
    refetch: vi.fn()
  },
  add: {
    error: undefined as unknown,
    isPending: false,
    reset: vi.fn(),
    mutate: vi.fn()
  },
  toast: { success: vi.fn() }
}))

vi.mock('react', async importOriginal => {
  const actual = await importOriginal<typeof import('react')>()
  return {
    ...actual,
    useState: (initial: unknown) => [
      state.values.length > 0 ? state.values.shift() : initial,
      vi.fn()
    ]
  }
})

vi.mock('@/api/pan', () => ({ usePanAccounts: () => state.pan }))
vi.mock('@/api/offline', () => ({ useAddOfflineLink: () => state.add }))
vi.mock('sonner', () => ({ toast: state.toast }))

function elements(node: ReactNode): ReactElement<Record<string, unknown>>[] {
  return Children.toArray(node).flatMap(child => {
    if (!isValidElement<Record<string, unknown>>(child)) return []
    return [child, ...elements(child.props.children as ReactNode)]
  })
}

function text(node: ReactNode): string {
  if (typeof node === 'string' || typeof node === 'number') return String(node)
  if (Array.isArray(node)) return node.map(text).join('')
  if (isValidElement<Record<string, unknown>>(node)) return text(node.props.children as ReactNode)
  return ''
}

function mounted(overrides: Partial<typeof state.pan> = {}) {
  state.pan = {
    ...state.pan,
    data: [
      {
        connected: true,
        provider: '115',
        account: { id: 'acc-1', name: '115' },
        directories: [
          { id: 'dir-1', name: 'Movies', path: '/Movies' },
          { id: 'dir-2', name: 'Shows', path: '/Shows' }
        ]
      }
    ],
    ...overrides
  }
}

function submitLink() {
  const form = elements(OfflineLinkDialog()).find(element => element.type === 'form')
  if (!form) throw new Error('offline link form not rendered')
  ;(form.props.onSubmit as (event: { preventDefault: () => void }) => void)({
    preventDefault: vi.fn()
  })
}

beforeEach(() => {
  vi.clearAllMocks()
  state.values = []
  state.add = {
    error: undefined,
    isPending: false,
    reset: vi.fn(),
    mutate: vi.fn()
  }
  state.toast.success.mockReset()
  mounted()
})

test('submitting a pasted link sends the trimmed link to the selected directory', () => {
  state.values = [
    false,
    '  magnet:?xt=urn:btih:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa  ',
    'acc-1:dir-2'
  ]
  state.add.mutate.mockImplementationOnce((_vars: unknown, options: { onSuccess?: () => void }) =>
    options.onSuccess?.()
  )
  const tree = OfflineLinkDialog()
  const select = elements(tree).find(element => element.type === OptionSelect)
  if (!select) throw new Error('account selector not rendered')
  expect(select.props.value).toBe('acc-1:dir-2')
  expect((select.props.options as { label: string }[]).map(option => option.label)).toEqual([
    '115（115）· /Movies',
    '115（115）· /Shows'
  ])

  const form = elements(tree).find(element => element.type === 'form')
  if (!form) throw new Error('offline link form not rendered')
  ;(form.props.onSubmit as (event: { preventDefault: () => void }) => void)({
    preventDefault: vi.fn()
  })
  expect(state.add.mutate).toHaveBeenCalledWith(
    {
      accountID: 'acc-1',
      directoryID: 'dir-2',
      link: 'magnet:?xt=urn:btih:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa'
    },
    expect.anything()
  )
  expect(state.toast.success).toHaveBeenCalledWith('已提交到网盘下载', {
    description: '115 · /Shows'
  })
})

test('an empty link cannot be submitted', () => {
  submitLink()
  expect(state.add.mutate).not.toHaveBeenCalled()
})

test('accounts without mounted directories point to storage settings', () => {
  mounted({ data: [] })
  expect(text(OfflineLinkDialog())).toContain('设置 → 存储源')
  expect(elements(OfflineLinkDialog()).some(element => element.type === OptionSelect)).toBe(false)
})

test('cached accounts cannot be submitted while the account query is failing', () => {
  mounted({ isError: true })
  state.values = [
    false,
    'magnet:?xt=urn:btih:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa',
    'acc-1:dir-1'
  ]
  submitLink()
  expect(state.add.mutate).not.toHaveBeenCalled()
})

test('pan authorization and submission errors stay visible in the dialog', () => {
  mounted({ error: new ApiError('unauthorized', 401, 'PAN_UNAUTHORIZED') })
  expect(text(OfflineLinkDialog())).toContain('网盘登录已失效')

  mounted()
  state.values = [false, 'magnet:?xt=urn:btih:short', '']
  state.add.error = new ApiError('不是有效的磁力链', 400, 'INVALID')
  expect(text(OfflineLinkDialog())).toContain('不是有效的磁力链')
})
