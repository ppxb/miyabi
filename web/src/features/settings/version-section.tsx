import { ExternalLinkIcon, InfoIcon } from 'lucide-react'

import { useLatestRelease } from '@/api/release'
import { Button } from '@/components/ui/button'
import { version as currentVersion } from '../../../package.json'
import { SettingRow, SettingsSection } from './shared'

export function compareVersions(left: string, right: string): number {
  const parse = (value: string) =>
    value
      .replace(/^v/i, '')
      .split('.')
      .map(part => Number.parseInt(part, 10) || 0)
  const leftParts = parse(left)
  const rightParts = parse(right)
  for (let index = 0; index < Math.max(leftParts.length, rightParts.length); index += 1) {
    const diff = (leftParts[index] ?? 0) - (rightParts[index] ?? 0)
    if (diff !== 0) return diff
  }
  return 0
}

export function VersionSection() {
  const { data, isPending, isError } = useLatestRelease()
  const latest = !isPending && !isError && data?.tag_name ? data : null
  const hasUpdate = latest !== null && compareVersions(latest.tag_name, currentVersion) > 0

  let status: string
  if (isPending) {
    status = '正在检查更新…'
  } else if (!latest) {
    status = '暂时无法检查更新'
  } else if (hasUpdate) {
    status = `发现新版本 ${latest.tag_name}`
  } else {
    status = '已是最新版本'
  }

  return (
    <SettingsSection icon={<InfoIcon />} title="关于">
      <SettingRow title={`当前版本 v${currentVersion}`} description={status} inline>
        {hasUpdate ? (
          <Button
            variant="link"
            nativeButton={false}
            render={<a href={latest.html_url} target="_blank" rel="noreferrer" />}
          >
            查看更新
            <ExternalLinkIcon data-icon="inline-end" />
          </Button>
        ) : null}
      </SettingRow>
    </SettingsSection>
  )
}
