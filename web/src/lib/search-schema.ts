export const MAX_PAGE = 100_000_000

export function parseSearchText(raw: unknown): string | undefined {
  return typeof raw === 'string' ? raw.trim() || undefined : undefined
}

export function parsePositiveInteger(raw: unknown): number | undefined {
  const value = typeof raw === 'string' && /^\d+$/.test(raw) ? Number(raw) : raw
  return typeof value === 'number' && Number.isSafeInteger(value) && value > 0 ? value : undefined
}

export function parseSearchPage(raw: unknown): number | undefined {
  const page = parsePositiveInteger(raw)
  return page !== undefined && page > 1 && page <= MAX_PAGE ? page : undefined
}

export function validatePageSearch(search: Record<string, unknown>): { page?: number } {
  const page = parseSearchPage(search.page)
  return page ? { page } : {}
}
