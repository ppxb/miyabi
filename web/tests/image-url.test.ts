import assert from 'node:assert/strict'
import { test } from 'vitest'

import { imageURL } from '@/api/client'

test('actor avatars carry the requested variant width', () => {
  assert.equal(imageURL('/api/actors/1/avatar', 128), '/api/actors/1/avatar?w=128')
  assert.equal(imageURL('/api/actors/abc/avatar', 256), '/api/actors/abc/avatar?w=256')
  assert.equal(imageURL('/api/actors/1/avatar'), '/api/actors/1/avatar')
  assert.equal(imageURL('/api/actors/1/image/2', 128), '/api/actors/1/image/2')
})
