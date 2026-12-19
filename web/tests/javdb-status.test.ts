import assert from 'node:assert/strict'
import { test } from 'vitest'

import { javdbStatusLabel, javdbStatusOptions, javdbStatusVariant } from '@/api/javdb'

test('JavDB status badge labels map the three account states', () => {
  assert.equal(javdbStatusLabel(undefined), 'JavDB 未启用')
  assert.equal(javdbStatusLabel({ configured: false, authenticated: false }), 'JavDB 未启用')
  assert.equal(javdbStatusLabel({ configured: true, authenticated: false }), 'JavDB 已失效')
  assert.equal(javdbStatusLabel({ configured: true, authenticated: true }), 'JavDB 已登录')
  assert.equal(javdbStatusVariant(undefined), 'secondary')
  assert.equal(javdbStatusVariant({ configured: false, authenticated: false }), 'secondary')
  assert.equal(javdbStatusVariant({ configured: true, authenticated: false }), 'destructive')
  assert.equal(javdbStatusVariant({ configured: true, authenticated: true }), 'success')
})

test('JavDB status refreshes on mount and focus without background polling', () => {
  const options = javdbStatusOptions()
  assert.equal(options.refetchOnMount, 'always')
  assert.equal(options.refetchOnWindowFocus, true)
  assert.equal(options.refetchInterval, false)
})
