import { useQuery } from '@tanstack/react-query'
import { renderToStaticMarkup } from 'react-dom/server'
import { expect, test, vi } from 'vitest'

import { TaskConnectionContext, type ConnectionState } from '@/api/task-stream'
import { useTasks } from '@/api/tasks'

vi.mock('@tanstack/react-query', async importOriginal => ({
  ...(await importOriginal<typeof import('@tanstack/react-query')>()),
  useQuery: vi.fn(() => ({ data: [] }))
}))

function CaptureTasks() {
  useTasks()
  return null
}

function taskQueryOptions(status?: ConnectionState) {
  const capture = <CaptureTasks />
  renderToStaticMarkup(
    status === undefined ? (
      capture
    ) : (
      <TaskConnectionContext.Provider value={{ status, reconnect: () => {} }}>
        {capture}
      </TaskConnectionContext.Provider>
    )
  )
  return vi.mocked(useQuery).mock.calls.at(-1)![0]
}

test('task queries skip the HTTP first read until the stream is unavailable', () => {
  // Connecting and connected both mean the SSE snapshot is on its way.
  expect(taskQueryOptions('connecting').enabled).toBe(false)
  expect(taskQueryOptions('connected').enabled).toBe(false)
  // Only a known disconnect, or no provider at all, falls back to HTTP.
  expect(taskQueryOptions('disconnected')).toMatchObject({ enabled: true, refetchOnMount: 'always' })
  expect(taskQueryOptions()).toMatchObject({ enabled: true, refetchOnMount: 'always' })
})
