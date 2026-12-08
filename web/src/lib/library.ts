export const SCRAPE_STATUSES = ['pending', 'done', 'failed'] as const
export type ScrapeStatus = (typeof SCRAPE_STATUSES)[number]

export const SCRAPE_STATUS_LABELS: Record<ScrapeStatus, string> = {
  pending: '待刮削',
  done: '已入库',
  failed: '刮削失败'
}

export function isScrapeStatus(value: unknown): value is ScrapeStatus {
  return typeof value === 'string' && (SCRAPE_STATUSES as readonly string[]).includes(value)
}
