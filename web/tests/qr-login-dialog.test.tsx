import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import type { ReactNode } from 'react'
import { renderToStaticMarkup } from 'react-dom/server'
import { beforeEach, expect, test, vi } from 'vitest'

import { QrLoginDialog } from '@/features/settings/qr-login-dialog'

const state = vi.hoisted(() => ({
  login: {
    data: undefined as { id: string; qr_code_url: string } | undefined,
    isPending: false,
    isError: false,
    reset: vi.fn(),
    mutate: vi.fn()
  },
  status: {
    data: undefined as { state: string; account_id?: string } | undefined,
    isError: false,
    failureCount: 0
  },
  refreshPanAccounts: vi.fn()
}))

vi.mock('@/api/pan', () => ({
  useBeginLogin: () => state.login,
  useLoginStatus: () => state.status,
  refreshPanAccounts: state.refreshPanAccounts
}))

vi.mock('@/components/ui/dialog', () => ({
  Dialog: ({ children }: { children: ReactNode }) => <>{children}</>,
  DialogTrigger: () => null,
  DialogContent: ({ children }: { children: ReactNode }) => <div>{children}</div>,
  DialogHeader: ({ children }: { children: ReactNode }) => <>{children}</>,
  DialogTitle: ({ children }: { children: ReactNode }) => <>{children}</>,
  DialogDescription: ({ children }: { children: ReactNode }) => <>{children}</>
}))

function renderDialog(provider: '115' | 'guangya' | 'pikpak' = '115') {
  const client = new QueryClient()
  return renderToStaticMarkup(
    <QueryClientProvider client={client}>
      <QrLoginDialog provider={provider} onAuthorized={() => {}}>
        <button type="button">登录</button>
      </QrLoginDialog>
    </QueryClientProvider>
  )
}

beforeEach(() => {
  state.login = {
    data: { id: 'session-1', qr_code_url: 'https://example.test/qr' },
    isPending: false,
    isError: false,
    reset: vi.fn(),
    mutate: vi.fn()
  }
  state.status = { data: { state: 'waiting' }, isError: false, failureCount: 0 }
  state.refreshPanAccounts.mockClear()
})

test('authorized status without an account id shows an error and retry action', () => {
  state.status.data = { state: 'authorized' }
  const html = renderDialog()
  expect(html).toContain('未返回账号信息')
  expect(html).toContain('重新获取二维码')
  expect(html).toContain('role="alert"')
})

test('authorized status with an account id reports success', () => {
  state.status.data = { state: 'authorized', account_id: ' account-1 ' }
  const html = renderDialog('guangya')
  expect(html).toContain('登录成功')
  expect(html).not.toContain('未返回账号信息')
  expect(html).not.toContain('重新获取二维码')
})

test('scanned and pageless states retain their prompts', () => {
  state.status.data = { state: 'scanned' }
  expect(renderDialog('pikpak')).toContain('已扫码，请在手机上确认登录')
  state.status = { data: undefined, isError: true, failureCount: 5 }
  expect(renderDialog()).toContain('登录未完成，请重新获取二维码')
})
