import assert from 'node:assert/strict'
import { renderToStaticMarkup } from 'react-dom/server'
import { test, vi } from 'vitest'

import { HistoryPage } from '@/features/history/page'
import { LibraryPlayerDialogProvider } from '@/features/library/player-dialog-lazy'

const state = vi.hoisted(() => ({
  confirm: undefined as { onConfirm: () => void } | undefined
}))

vi.mock('@/api/history', () => ({
  HISTORY_PAGE_SIZE: 20,
  useHistory: () => ({
    isPending: false,
    isError: false,
    isFetching: false,
    data: { items: [], total: 0, page: 2, limit: 20 }
  }),
  useClearHistory: () => ({
    isPending: false,
    mutate: (_input: unknown, options?: { onSuccess?: () => void }) => options?.onSuccess?.()
  }),
  useDeleteHistory: () => ({ mutate: vi.fn() })
}))

vi.mock('@/components/confirm-dialog', () => ({
  ConfirmDialog: (props: { onConfirm: () => void }) => {
    state.confirm = props
    return null
  }
}))

function renderClear(page: number) {
  const onPageChange = vi.fn()
  renderToStaticMarkup(
    <LibraryPlayerDialogProvider>
      <HistoryPage page={page} onPageChange={onPageChange} />
    </LibraryPlayerDialogProvider>
  )
  assert.ok(state.confirm)
  state.confirm.onConfirm()
  return onPageChange
}

test('clearing history on a later page returns to the first page', () => {
  assert.deepEqual(renderClear(2).mock.calls, [[1, { replace: true }]])
})

test('clearing history on the first page stays there', () => {
  assert.equal(renderClear(1).mock.calls.length, 0)
})
