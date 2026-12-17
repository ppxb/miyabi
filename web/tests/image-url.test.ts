import assert from 'node:assert/strict'
import { test } from 'vitest'

import { imageURL } from '@/api/client'

test('actor avatars carry the requested variant width', () => {
  assert.equal(imageURL('/api/actors/1/avatar', 128), '/api/actors/1/avatar?w=128')
  assert.equal(imageURL('/api/actors/abc/avatar', 256), '/api/actors/abc/avatar?w=256')
  assert.equal(imageURL('/api/actors/1/avatar'), '/api/actors/1/avatar')
  assert.equal(imageURL('/api/actors/1/image/2', 128), '/api/actors/1/image/2')
})

test('preview images carry the requested variant width', () => {
  assert.equal(
    imageURL('/api/library/movies/42/previews/0?v=123', 320),
    '/api/library/movies/42/previews/0?v=123&w=320'
  )
  assert.equal(
    imageURL('/api/library/movies/42/previews/0?v=123&thumb=1', 320),
    '/api/library/movies/42/previews/0?v=123&thumb=1&w=320'
  )
  assert.equal(imageURL('/api/library/movies/42/previews/0?v=123'), '/api/library/movies/42/previews/0?v=123')
  assert.equal(imageURL('/api/library/movies/42/previews/0', 320), '/api/library/movies/42/previews/0?w=320')
})

test('signed image URLs keep their token and add the requested width', () => {
  const signed = '/api/image?t=payload.signature'
  assert.equal(imageURL(signed), signed)
  assert.equal(imageURL(signed, 480), `${signed}&w=480`)
})

test('raw remote URLs are not wrapped into unsigned proxy requests', () => {
  const source = 'https://image.example/cover.jpg'
  assert.equal(imageURL(source), source)
  assert.equal(imageURL(source, 480), source)
})
