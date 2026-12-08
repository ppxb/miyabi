import { ZONES, type Zone } from '@/api/discover'

export const DISCOVER_PAGE_SIZE = 20

const ZONE_LABELS: Record<Zone, string> = {
  censored: '有码',
  uncensored: '无码',
  fc2: 'FC2',
  western: '欧美',
  anime: '动漫'
}

export const DISCOVER_ZONES = ZONES.map(value => ({ value, label: ZONE_LABELS[value] }))
