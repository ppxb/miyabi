import { QueryClient } from '@tanstack/react-query'
import { expect, test, vi } from 'vitest'

import { updateBuiltinEmbySettingsOptions } from '@/api/builtin-emby'
import { settingsKeys } from '@/api/keys'

test('built-in Emby settings use their own endpoint and update the cached settings', async () => {
  const client = new QueryClient()
  const saved = { enabled: true, username: 'admin', has_password: true }
  const fetchMock = vi.fn<typeof globalThis.fetch>().mockResolvedValue(Response.json(saved))
  vi.stubGlobal('fetch', fetchMock)
  const mutation = client.getMutationCache().build(client, updateBuiltinEmbySettingsOptions(client))
  const result = await mutation.execute({ enabled: true, username: 'admin', password: 'secret' })
  expect(result).toEqual(saved)
  const [url, init] = fetchMock.mock.calls[0]!
  expect(url).toBe('/api/settings/builtin-emby')
  expect(init?.method).toBe('PUT')
  expect(JSON.parse(String(init?.body))).toEqual({
    enabled: true,
    username: 'admin',
    password: 'secret'
  })
  expect(client.getQueryData(settingsKeys.builtinEmby)).toEqual(saved)
})
