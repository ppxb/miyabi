export const PAN_PROVIDERS = ['115', 'guangya', 'pikpak'] as const
export type PanProvider = (typeof PAN_PROVIDERS)[number]

export const SOURCE_KINDS = ['local', ...PAN_PROVIDERS] as const
export type SourceKind = (typeof SOURCE_KINDS)[number]

const providerInfo: Record<PanProvider, { label: string; name: string }> = {
  '115': { label: '115', name: '115 网盘' },
  guangya: { label: '光鸭', name: '光鸭云盘' },
  pikpak: { label: 'PikPak', name: 'PikPak' }
} as const

/** Normalizes the backend's provider string to a known pan provider. */
export function panProvider(provider?: string): PanProvider {
  if (provider === 'guangya') return 'guangya'
  if (provider === 'pikpak') return 'pikpak'
  return '115'
}

export function isPanProvider(value: unknown): value is PanProvider {
  return typeof value === 'string' && (PAN_PROVIDERS as readonly string[]).includes(value)
}

export function isSourceKind(value: unknown): value is SourceKind {
  return typeof value === 'string' && (SOURCE_KINDS as readonly string[]).includes(value)
}

export function providerLabel(provider: PanProvider): string {
  return providerInfo[provider].label
}

export function providerName(provider: PanProvider): string {
  return providerInfo[provider].name
}

export type SourceScope =
  | { account_id: string; directory_id: string }
  | { account_id: string; directory: { id: string } }

function dirOf(source: SourceScope): string {
  return 'directory_id' in source ? source.directory_id : source.directory.id
}

export function sameSource(a?: SourceScope | null, b?: SourceScope | null): boolean {
  if (!a || !b) return false
  return a.account_id === b.account_id && dirOf(a) === dirOf(b)
}

export function sourceKey(source?: SourceScope | null): string {
  if (!source) return ''
  return `${source.account_id}:${dirOf(source)}`
}
