import { DownloadIcon } from 'lucide-react'
import { toast } from 'sonner'

import {
  type MagnetPreferences,
  type SubscriptionConfig,
  useSubscriptionSettings,
  useUpdateSubscriptionSettings
} from '@/api/subscription-settings'
import { InlineError } from '@/components/error-state'
import { OptionSelect } from '@/components/option-select'
import { Switch } from '@/components/ui/switch'
import { SettingRow, SettingsLoading, SettingsSection } from './shared'

const levelOptions = [
  { value: 'preferred', label: '优先' },
  { value: 'required', label: '必须' },
  { value: 'any', label: '不限' }
] as const

const uncensoredOptions = [
  { value: 'any', label: '不限' },
  { value: 'preferred', label: '优先' },
  { value: 'required', label: '必须' },
  { value: 'exclude', label: '排除' }
] as const

export function DownloadSection() {
  const settings = useSubscriptionSettings()
  const update = useUpdateSubscriptionSettings()
  const config = settings.data
  const disabled = settings.isLoading || settings.isError || update.isPending

  function save(patch: Partial<SubscriptionConfig>, preferences?: Partial<MagnetPreferences>) {
    if (!config) return
    update.mutate(
      { ...config, ...patch, preferences: { ...config.preferences, ...preferences } },
      {
        onSuccess: () => toast.success('下载设置已保存')
      }
    )
  }

  return (
    <SettingsSection icon={<DownloadIcon />} title="下载">
      {settings.isError ? (
        <InlineError onRetry={() => void settings.refetch()} retrying={settings.isFetching}>
          后端服务暂不可用，无法读取下载设置。
        </InlineError>
      ) : null}
      {settings.isPending ? <SettingsLoading rows={4} /> : null}
      {config ? (
        <>
          <SettingRow
            title="自动切换磁力"
            description="下载长时间没有进展时，取消当前下载并尝试下一条符合偏好的磁力"
            inline
          >
            <Switch
              checked={config.download.auto_switch}
              disabled={disabled}
              aria-label="自动切换磁力"
              onCheckedChange={checked => save({ download: { auto_switch: checked } })}
            />
          </SettingRow>

          <SettingRow
            title="字幕"
            description="自动切换磁力时按此挑选；「必须」时只选择符合字幕条件的磁力"
          >
            <OptionSelect
              className="w-32"
              value={config.preferences.subtitle}
              options={levelOptions}
              disabled={disabled}
              onChange={value => save({}, { subtitle: value })}
            />
          </SettingRow>

          <SettingRow title="高清" description="「必须」时只接受站方标注高清或名称含 4K 的磁力">
            <OptionSelect
              className="w-32"
              value={config.preferences.hd}
              options={levelOptions}
              disabled={disabled}
              onChange={value => save({}, { hd: value })}
            />
          </SettingRow>

          <SettingRow title="无码 / 破解" description="「排除」时过滤掉无码、破解、流出资源">
            <OptionSelect
              className="w-32"
              value={config.preferences.uncensored}
              options={uncensoredOptions}
              disabled={disabled}
              onChange={value => save({}, { uncensored: value })}
            />
          </SettingRow>
        </>
      ) : null}
    </SettingsSection>
  )
}
