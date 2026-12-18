const REDIRECT_BASE = 'http://miyabi.local'

function normalizedPathname(pathname: string) {
  return pathname.replace(/\/+$/, '') || '/'
}

export function isLoginPath(pathname: string): boolean {
  return normalizedPathname(pathname) === '/login'
}

// safeRedirectTarget only admits internal paths so a crafted redirect query
// cannot send the user to another origin or loop back to the login screen.
export function safeRedirectTarget(raw: unknown): string | undefined {
  if (
    typeof raw !== 'string' ||
    !raw.startsWith('/') ||
    raw.startsWith('//') ||
    raw.includes('\\')
  ) {
    return undefined
  }
  let url: URL
  try {
    url = new URL(raw, REDIRECT_BASE)
  } catch {
    return undefined
  }
  // Dot segments can normalize a single-slash path into a protocol-relative one.
  if (url.origin !== REDIRECT_BASE || url.pathname.startsWith('//') || isLoginPath(url.pathname)) {
    return undefined
  }
  return url.pathname + url.search + url.hash
}
