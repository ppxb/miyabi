import assert from 'node:assert/strict'
import { test } from 'vitest'

import { javdbStatusRefetchInterval } from '@/api/javdb'

test('JavDB status retries login while an account is configured but not authenticated', () => {
  assert.equal(javdbStatusRefetchInterval(undefined), false)
  assert.equal(javdbStatusRefetchInterval({ configured: false, authenticated: false }), false)
  assert.equal(
    javdbStatusRefetchInterval({ configured: true, authenticated: false, error: '登录失败' }),
    15_000
  )
  assert.equal(javdbStatusRefetchInterval({ configured: true, authenticated: true }), 30_000)
})
