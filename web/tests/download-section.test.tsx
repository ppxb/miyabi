import { Children, isValidElement, type ReactElement, type ReactNode } from 'react'
import { beforeEach, expect, test, vi } from 'vitest'

import { OptionSelect } from '@/components/option-select'
import { DownloadSection } from '@/features/settings/download-section'

type Config = {
  check_time: string
  preferences: { subtitle: string; hd: string; uncensored: string }
  download: { auto_switch: boolean }
  auto_download: { mode: string; account_id: string; directory_id: string }
}

const state = vi.hoisted(() => ({
  config: {
    check_time: '00:00',
    preferences: { subtitle: 'preferred', hd: 'preferred', uncensored: 'any' },
    download: { auto_switch: true },
    auto_download: { mode: 'off', account_id: '', directory_id: '' }
  } as Config,
  accounts: [] as Array<{
    connected: boolean
    account?: { id: string; name?: string }
    directories?: { id: string; name: string; path?: string }[]
  }>,
  draft: {} as Record<string, unknown>,
  dirty: true,
  mutate: vi.fn(),
  reset: vi.fn(),
  updateFields: vi.fn((values: Record<string, unknown>) => {
    state.draft = { ...state.draft, ...values }
  }),
  toastSuccess: vi.fn(),
  toastError: vi.fn()
}))

vi.mock('@/api/subscription-settings', () => ({
  useSubscriptionSettings: () => ({
    data: state.config,
    isPending: false,
    isError: false,
    isFetching: false,
    refetch: vi.fn()
  }),
  useUpdateSubscriptionSettings: () => ({
    mutate: state.mutate,
    isPending: false,
    variables: undefined
  })
}))
vi.mock('@/api/pan', () => ({
  usePanAccounts: () => ({ data: state.accounts, isPending: false })
}))
vi.mock('@/features/settings/use-settings-form', () => ({
  useSettingsForm: (config: Config, configToFormData: (value: Config) => Record<string, unknown>) => ({
    initial: configToFormData(config),
    form: { ...configToFormData(config), ...state.draft },
    isDirty: state.dirty,
    updateFields: state.updateFields,
    reset: state.reset
  })
}))
vi.mock('sonner', () => ({
  toast: {
    error: (...args: unknown[]) => state.toastError(...args),
    success: (...args: unknown[]) => state.toastSuccess(...args)
  }
}))
vi.mock('@tanstack/react-router', () => ({ Link: () => null }))

beforeEach(() => {
  vi.clearAllMocks()
  state.config = {
    check_time: '00:00',
    preferences: { subtitle: 'preferred', hd: 'preferred', uncensored: 'any' },
    download: { auto_switch: true },
    auto_download: { mode: 'off', account_id: '', directory_id: '' }
  }
  state.accounts = []
  state.draft = {}
  state.dirty = true
})

function findElements(
  node: ReactNode,
  predicate: (element: ReactElement<Record<string, unknown>>) => boolean
): ReactElement<Record<string, unknown>>[] {
  const result: ReactElement<Record<string, unknown>>[] = []
  for (const child of Children.toArray(node)) {
    if (!isValidElement<Record<string, unknown>>(child)) continue
    if (predicate(child)) result.push(child)
    result.push(...findElements(child.props.children as ReactNode, predicate))
  }
  return result
}

function selects() {
  return findElements(DownloadSection(), element => element.type === OptionSelect)
}

function autoDownloadSelect() {
  return selects().find(element =>
    (element.props.options as Array<{ value: string }>).some(option => option.value === 'off')
  )!
}

function changeSelect(element: ReactElement<Record<string, unknown>>, value: string) {
  ;(element.props.onChange as (next: string) => void)(value)
}

function submitForm() {
  const form = findElements(DownloadSection(), element => element.type === 'form')[0]!
  ;(form.props.onSubmit as (event: { preventDefault: () => void }) => void)({
    preventDefault: vi.fn()
  })
}

test('selecting auto download drafts the mode with the first mounted account', () => {
  state.accounts = [
    {
      connected: true,
      account: { id: 'acc-1', name: '115' },
      directories: [{ id: '10', name: 'Movies', path: '/Movies' }]
    }
  ]
  changeSelect(autoDownloadSelect(), 'new')
  expect(state.updateFields).toHaveBeenCalledWith({
    autoMode: 'new',
    accountID: 'acc-1',
    directoryID: '10'
  })
  expect(state.mutate).not.toHaveBeenCalled()
})

test('auto download account selector drafts the target account', () => {
  state.config.auto_download = { mode: 'all', account_id: 'acc-1', directory_id: '10' }
  state.accounts = [
    {
      connected: true,
      account: { id: 'acc-1', name: '115' },
      directories: [
        { id: '10', name: 'Movies', path: '/Movies' },
        { id: '11', name: 'Shows', path: '/Shows' }
      ]
    },
    {
      connected: true,
      account: { id: 'acc-2', name: 'PikPak' },
      directories: [{ id: '20', name: 'Videos', path: '/Videos' }]
    }
  ]
  const accountSelect = selects().find(element =>
    (element.props.options as Array<{ value: string }>).some(
      option => option.value === 'acc-2\u000020'
    )
  )!
  changeSelect(accountSelect, 'acc-2\u000020')
  expect(state.updateFields).toHaveBeenCalledWith({ accountID: 'acc-2', directoryID: '20' })
  expect(state.mutate).not.toHaveBeenCalled()
})

test('save submits the whole draft once', () => {
  state.draft = {
    autoMode: 'all',
    accountID: 'acc-2',
    directoryID: '20',
    autoSwitch: false,
    subtitle: 'required',
    hd: 'any',
    uncensored: 'exclude'
  }
  state.accounts = [
    {
      connected: true,
      account: { id: 'acc-2', name: 'PikPak' },
      directories: [{ id: '20', name: 'Videos', path: '/Videos' }]
    }
  ]
  submitForm()
  expect(state.mutate).toHaveBeenCalledWith(
    {
      check_time: '00:00',
      preferences: { subtitle: 'required', hd: 'any', uncensored: 'exclude' },
      download: { auto_switch: false },
      auto_download: { mode: 'all', account_id: 'acc-2', directory_id: '20' }
    },
    expect.objectContaining({ onSuccess: expect.any(Function) })
  )
  const options = state.mutate.mock.calls[0]![1] as { onSuccess: () => void }
  options.onSuccess()
  expect(state.toastSuccess).toHaveBeenCalledWith('下载设置已保存')
  expect(state.reset).toHaveBeenCalled()
})

test('save is blocked without a mounted account when auto download is enabled', () => {
  state.draft = { autoMode: 'new', accountID: '', directoryID: '' }
  submitForm()
  expect(state.toastError).toHaveBeenCalledWith('请先在「设置 → 存储源」挂载网盘媒体目录')
  expect(state.mutate).not.toHaveBeenCalled()
})

test('auto download cannot be enabled without a mounted account', () => {
  changeSelect(autoDownloadSelect(), 'new')
  expect(state.toastError).toHaveBeenCalledWith('请先在「设置 → 存储源」挂载网盘媒体目录')
  expect(state.updateFields).not.toHaveBeenCalled()
})

test('save button is disabled until the draft changes', () => {
  state.dirty = false
  submitForm()
  expect(state.mutate).not.toHaveBeenCalled()
})
