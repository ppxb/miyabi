export class ApiError extends Error {
  constructor(
    message: string,
    public readonly status: number,
    public readonly code?: string
  ) {
    super(message)
    this.name = 'ApiError'
  }
}

export function isUnauthorizedResponse(status: number, code?: string): boolean {
  return status === 401 && code === 'UNAUTHORIZED'
}

export function isPanUnauthorized(error: unknown): boolean {
  return error instanceof ApiError && error.code === 'PAN_UNAUTHORIZED'
}

export function describeApiError(error: unknown): string {
  if (isPanUnauthorized(error)) return '网盘登录已失效，请前往设置重新登录。'
  return error instanceof ApiError ? error.message : '请检查后端服务和网络后重试。'
}

type QueryValue = string | number | readonly string[] | undefined
type RequestOptions = Pick<RequestInit, 'keepalive' | 'signal'>

export async function apiGet<T>(
  path: string,
  query?: Record<string, QueryValue>,
  signal?: AbortSignal
): Promise<T> {
  const url = new URL(path, window.location.origin)
  for (const [key, value] of Object.entries(query ?? {})) {
    if (value === undefined || value === '') continue
    if (Array.isArray(value)) {
      for (const item of value) url.searchParams.append(key, item)
    } else {
      url.searchParams.set(key, String(value))
    }
  }
  return request<T>(url.pathname + url.search, { signal })
}

export function apiPost<T>(path: string, body?: unknown, options?: RequestOptions): Promise<T> {
  return requestJSON<T>(path, 'POST', body, options)
}

export function apiDelete<T>(path: string, options?: RequestOptions): Promise<T> {
  return request<T>(path, { method: 'DELETE', ...options })
}

export function apiPut<T>(path: string, body: unknown): Promise<T> {
  return requestJSON<T>(path, 'PUT', body)
}

export function notifyUnauthorized(): void {
  window.dispatchEvent(new CustomEvent('miyabi:unauthorized'))
}

// Remote image sources are signed by the backend into /api/image?t=...; the
// frontend only adds the requested width and never invents proxy URLs.
const PREVIEW_PATH = /^\/api\/library\/movies\/\d+\/previews\/\d+(?:\?v=\d+(?:&thumb=1)?)?$/

function withWidth(source: string, width?: number) {
  if (!width) return source
  return `${source}${source.includes('?') ? '&' : '?'}w=${width}`
}

export function imageURL(source: string, width?: number) {
  if (!source) return source
  if (source.startsWith('/api/library/artwork/')) return source
  if (source.startsWith('/api/actors/')) {
    return width && source.endsWith('/avatar') ? withWidth(source, width) : source
  }
  if (PREVIEW_PATH.test(source)) return withWidth(source, width)
  if (source.startsWith('/api/image?')) return withWidth(source, width)
  return source
}

function requestJSON<T>(
  path: string,
  method: 'POST' | 'PUT',
  body: unknown,
  options?: RequestOptions
): Promise<T> {
  return request<T>(path, {
    method,
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify(body),
    ...options
  })
}

async function request<T>(path: string, init?: RequestInit): Promise<T> {
  const response = await fetch(path, {
    ...init,
    credentials: 'same-origin'
  })

  if (!response.ok) {
    let message = `请求失败（HTTP ${response.status}）`
    let code: string | undefined
    try {
      const payload: unknown = await response.json()
      if (payload !== null && typeof payload === 'object') {
        if ('error' in payload && typeof payload.error === 'string' && payload.error.trim()) {
          message = payload.error.trim()
        }
        if ('code' in payload && typeof payload.code === 'string' && payload.code.trim()) {
          code = payload.code.trim()
        }
      }
    } catch (error) {
      if (init?.signal?.aborted || (error instanceof Error && error.name === 'AbortError')) {
        throw error
      }
    }

    if (isUnauthorizedResponse(response.status, code) && !path.startsWith('/api/auth/')) {
      notifyUnauthorized()
    }

    throw new ApiError(message, response.status, code)
  }
  if (response.status === 204) return undefined as T
  return response.json() as Promise<T>
}
