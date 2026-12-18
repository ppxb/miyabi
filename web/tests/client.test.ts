import assert from 'node:assert/strict'
import { test, onTestFinished, vi } from 'vitest'

import { ApiError, apiDelete, apiPost, notifyUnauthorized } from '@/api/client'

test('requests use cookies without reading or sending a stored JWT', async () => {
  const originalStorage = globalThis.localStorage
  vi.stubGlobal('localStorage', {
    getItem() {
      throw new Error('must not read credentials')
    }
  })
  onTestFinished(() => {
    globalThis.localStorage = originalStorage
  })
  vi.spyOn(globalThis, 'fetch').mockImplementation(async (_path, init) => {
    assert.ok(init)
    assert.equal(init.credentials, 'same-origin')
    assert.equal(new Headers(init.headers).has('Authorization'), false)
    assert.equal(new Headers(init.headers).get('Content-Type'), 'application/json')
    return new Response('{}')
  })
  await apiPost('/api/test', { value: 1 })
})

test('apiPost can keep a final request alive across page unload', async () => {
  vi.spyOn(globalThis, 'fetch').mockImplementation(async (_path, init) => {
    assert.equal(init?.keepalive, true)
    return new Response('{}')
  })
  await apiPost('/api/test', { value: 1 }, { keepalive: true })
})

test('apiDelete forwards keepalive for unload cleanup', async () => {
  vi.spyOn(globalThis, 'fetch').mockImplementation(async (_path, init) => {
    assert.equal(init?.method, 'DELETE')
    assert.equal(init?.keepalive, true)
    return new Response(null, { status: 204 })
  })
  await apiDelete('/api/play/session-1', { keepalive: true })
})

for (const scenario of [
  {
    name: 'JSON errors retain the server message and HTTP status',
    body: JSON.stringify({ error: '115 登录已失效' }),
    status: 401,
    statusText: 'Unauthorized',
    message: '115 登录已失效'
  },
  {
    name: 'HTML gateway errors retain their HTTP status',
    body: '<html>Bad Gateway</html>',
    status: 502,
    statusText: 'Bad Gateway',
    message: '请求失败（HTTP 502）'
  },
  {
    name: 'empty authorization errors retain their HTTP status',
    body: null,
    status: 401,
    statusText: 'Unauthorized',
    message: '请求失败（HTTP 401）'
  },
  ...['{', 'null', '{}', '{"error":42}', '{"error":"  "}'].map(body => ({
    name: `invalid error payload falls back to the HTTP status: ${body}`,
    body,
    status: 503,
    statusText: '',
    message: '请求失败（HTTP 503）'
  }))
]) {
  test(scenario.name, async () => {
    vi.spyOn(globalThis, 'fetch').mockImplementation(
      async () =>
        new Response(scenario.body, {
          status: scenario.status,
          statusText: scenario.statusText
        })
    )

    await assert.rejects(apiPost('/api/test'), error => {
      assert.ok(error instanceof ApiError)
      assert.equal(error.status, scenario.status)
      assert.equal(error.message, scenario.message)
      return true
    })
  })
}

for (const error of [
  new TypeError('Failed to fetch'),
  new DOMException('The request was aborted', 'AbortError')
]) {
  test(`fetch failures preserve the original ${error.name}`, async () => {
    vi.spyOn(globalThis, 'fetch').mockImplementation(async () => {
      throw error
    })

    await assert.rejects(apiPost('/api/test'), actual => actual === error)
  })
}

test('cancellation while reading an error body remains cancellation', async () => {
  const error = new DOMException('The request was aborted', 'AbortError')
  const body = new ReadableStream({
    start(controller) {
      controller.error(error)
    }
  })
  vi.spyOn(globalThis, 'fetch').mockImplementation(async () => new Response(body, { status: 401 }))

  await assert.rejects(apiPost('/api/test'), actual => actual === error)
})

test('401 with code UNAUTHORIZED dispatches miyabi:unauthorized', async () => {
  const events: string[] = []
  const originalWindow = globalThis.window

  vi.stubGlobal('window', {
    dispatchEvent: (event: Event) => {
      events.push(event.type)
      return true
    }
  })

  onTestFinished(() => {
    globalThis.window = originalWindow
  })

  vi.spyOn(globalThis, 'fetch').mockImplementation(
    async () =>
      new Response(JSON.stringify({ error: '认证令牌已过期', code: 'UNAUTHORIZED' }), {
        status: 401,
        statusText: 'Unauthorized'
      })
  )

  await assert.rejects(apiPost('/api/test'), error => {
    assert.ok(error instanceof ApiError)
    assert.equal(error.status, 401)
    assert.equal(error.code, 'UNAUTHORIZED')
    return true
  })
  assert.deepEqual(events, ['miyabi:unauthorized'])
})

test('401 on auth endpoints does not dispatch miyabi:unauthorized', async () => {
  const events: string[] = []
  const originalWindow = globalThis.window

  vi.stubGlobal('window', {
    dispatchEvent: (event: Event) => {
      events.push(event.type)
      return true
    }
  })

  onTestFinished(() => {
    globalThis.window = originalWindow
  })

  vi.spyOn(globalThis, 'fetch').mockImplementation(
    async () =>
      new Response(JSON.stringify({ error: '密码错误', code: 'UNAUTHORIZED' }), {
        status: 401,
        statusText: 'Unauthorized'
      })
  )

  await assert.rejects(apiPost('/api/auth/login', { password: 'wrong' }), ApiError)
  assert.deepEqual(events, [])
})

test('401 without code UNAUTHORIZED does not dispatch miyabi:unauthorized', async () => {
  const events: string[] = []
  const originalWindow = globalThis.window

  vi.stubGlobal('window', {
    dispatchEvent: (event: Event) => {
      events.push(event.type)
      return true
    }
  })

  onTestFinished(() => {
    globalThis.window = originalWindow
  })

  vi.spyOn(globalThis, 'fetch').mockImplementation(
    async () =>
      new Response(JSON.stringify({ error: '115 登录已失效' }), {
        status: 401,
        statusText: 'Unauthorized'
      })
  )

  await assert.rejects(apiPost('/api/test'), error => {
    assert.ok(error instanceof ApiError)
    assert.equal(error.status, 401)
    assert.equal(error.message, '115 登录已失效')
    return true
  })
  assert.deepEqual(events, [])
})

test('204 responses resolve without parsing a body', async () => {
  vi.spyOn(globalThis, 'fetch').mockImplementation(
    async () => new Response(null, { status: 204 })
  )

  const value = await apiPost('/api/test')
  assert.equal(value, undefined)
})

test('notifyUnauthorized dispatches miyabi:unauthorized', () => {
  const events: string[] = []
  const originalWindow = globalThis.window

  vi.stubGlobal('window', {
    dispatchEvent: (event: Event) => {
      events.push(event.type)
      return true
    }
  })

  try {
    notifyUnauthorized()
    assert.deepEqual(events, ['miyabi:unauthorized'])
  } finally {
    globalThis.window = originalWindow
  }
})
