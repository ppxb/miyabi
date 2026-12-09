import assert from 'node:assert/strict'
import { test } from 'vitest'

import { javdbStatusLabel, javdbStatusRefetchInterval } from '@/api/javdb'

test('JavDB status badge labels map the three account states', () => {
  assert.equal(javdbStatusLabel(undefined), 'JavDB 未启用')
  assert.equal(javdbStatusLabel({ configured: false, authenticated: false }), 'JavDB 未启用')
  assert.equal(javdbStatusLabel({ configured: true, authenticated: false }), 'JavDB 已失效')
  assert.equal(javdbStatusLabel({ configured: true, authenticated: true }), 'JavDB 已登录')
})

test('JavDB status polls only while authenticated', () => {
  assert.equal(javdbStatusRefetchInterval(undefined), false)
  assert.equal(javdbStatusRefetchInterval({ configured: false, authenticated: false }), false)
  assert.equal(javdbStatusRefetchInterval({ configured: true, authenticated: false }), false)
  assert.equal(javdbStatusRefetchInterval({ configured: true, authenticated: true }), 30_000)
})
