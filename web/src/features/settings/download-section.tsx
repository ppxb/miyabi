import { Link } from '@tanstack/react-router'
import { DownloadIcon, SaveIcon } from 'lucide-react'
import { toast } from 'sonner'

import { usePanAccounts } from '@/api/pan'
import {
  type AutoDownloadMode,
  type PreferenceLevel,
  type SubscriptionConfig,
  type UncensoredFilter,
  useSubscriptionSettings,
  useUpdateSubscriptionSettings
} from '@/api/subscription-settings'
import { InlineError } from '@/components/error-state'
import { OptionSelect } from '@/components/option-select'
import { Button } from '@/components/ui/button'
import { Spinner } from '@/components/ui/spinner'
import { Switch } from '@/components/ui/switch'
import { SettingRow, SettingsActions, SettingsLoading, SettingsSection } from './shared'
import { useSettingsForm } from './use-settings-form'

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

const autoDownloadOptions = [
  { value: 'off', label: '关闭' },
  { value: 'new', label: '只下载新作' },
  { value: 'all', label: '下载全量作品' }
] as const

const emptyConfig: SubscriptionConfig = {
  check_time: '00:00',
  preferences: { subtitle: 'preferred', hd: 'preferred', uncensored: 'any' },
  download: { auto_switch: true },
  auto_download: { mode: 'off', account_id: '' }
}

interface DownloadFormData {
  autoMode: AutoDownloadMode
  accountID: string
  autoSwitch: boolean
  subtitle: PreferenceLevel
  hd: PreferenceLevel
  uncensored: UncensoredFilter
}

function configToFormData(config: SubscriptionConfig): DownloadFormData {
  return {
    autoMode: config.auto_download.mode,
    accountID: config.auto_download.account_id,
    autoSwitch: config.download.auto_switch,
    subtitle: config.preferences.subtitle,
    hd: config.preferences.hd,
    uncensored: config.preferences.uncensored
  }
}

export function DownloadSection() {
  const settings = useSubscriptionSettings()
  const update = useUpdateSubscriptionSettings()
  const panAccounts = usePanAccounts()
  const config = settings.data
  const { form, isDirty, updateFields, reset } = useSettingsForm(
    config ?? emptyConfig,
    configToFormData
  )
  const disabled = settings.isLoading || settings.isError || update.isPending
  const accounts = (panAccounts.data ?? []).filter(
    status => status.connected && status.account && status.directory
  )
  const accountOptions = accounts.map(status => ({
    value: status.account!.id,
    label: `${status.account!.name || status.account!.id} · ${status.directory!.name}`
  }))
  const selectedAccountID = accountOptions.some(option => option.value === form.accountID)
    ? form.accountID
    : ''

  function changeAutoDownloadMode(mode: AutoDownloadMode) {
    if (mode === 'off') {
      updateFields({ autoMode: mode })
      return
    }
    const accountID = selectedAccountID || (accounts.length > 0 ? accounts[0]!.account!.id : '')
    if (!accountID) {
      toast.error('请先在「设置 → 源管理」挂载网盘媒体目录')
      return
    }
    updateFields({ autoMode: mode, accountID })
  }

  function handleSave() {
    if (!config) return
    if (form.autoMode !== 'off' && !selectedAccountID) {
      toast.error(
        accounts.length === 0
          ? '请先在「设置 → 源管理」挂载网盘媒体目录'
          : '请选择自动下载使用的网盘账号'
      )
      return
    }
    const payload: SubscriptionConfig = {
      ...config,
      preferences: {
        subtitle: form.subtitle,
        hd: form.hd,
        uncensored: form.uncensored
      },
      download: { auto_switch: form.autoSwitch },
      auto_download: {
        mode: form.autoMode,
        account_id: form.autoMode === 'off' ? form.accountID : selectedAccountID
      }
    }
    update.mutate(payload, {
      onSuccess: () => {
        toast.success('下载设置已保存')
        reset()
      }
    })
  }

  return (
    <SettingsSection icon={<DownloadIcon />} title="下载">
      {settings.isError ? (
        <InlineError onRetry={() => void settings.refetch()} retrying={settings.isFetching}>
          后端服务暂不可用，无法读取下载设置。
        </InlineError>
      ) : null}
      {settings.isPending ? <SettingsLoading rows={5} /> : null}
      {config ? (
        <form
          className="space-y-5"
          onSubmit={event => {
            event.preventDefault()
            if (!disabled && isDirty) handleSave()
          }}
        >
          <SettingRow title="关注" description="针对关注的订阅采取的策略">
            <OptionSelect
              className="w-36"
              value={form.autoMode}
              options={autoDownloadOptions}
              disabled={disabled}
              onChange={changeAutoDownloadMode}
            />
          </SettingRow>

          {form.autoMode !== 'off' ? (
            <SettingRow
              title="自动下载到"
              description={
                accounts.length === 0 ? (
                  <>
                    请先在{' '}
                    <Link
                      to="/settings/sources"
                      className="text-foreground underline underline-offset-4"
                    >
                      设置 → 源管理
                    </Link>{' '}
                    挂载网盘媒体目录
                  </>
                ) : (
                  '自动下载使用的网盘账号及其挂载目录'
                )
              }
            >
              {accounts.length > 0 ? (
                <OptionSelect
                  className="w-64"
                  value={selectedAccountID}
                  options={accountOptions}
                  placeholder="选择网盘账号"
                  disabled={disabled || panAccounts.isPending}
                  onChange={accountID => updateFields({ accountID })}
                />
              ) : (
                <span className="text-xs text-muted-foreground">暂无可用网盘账号</span>
              )}
            </SettingRow>
          ) : null}

          <SettingRow
            title="自动切换磁力"
            description="下载长时间没有进展时，取消当前下载并尝试下一条符合偏好的磁力"
            inline
          >
            <Switch
              checked={form.autoSwitch}
              disabled={disabled}
              aria-label="自动切换磁力"
              onCheckedChange={checked => updateFields({ autoSwitch: checked })}
            />
          </SettingRow>

          <SettingRow
            title="字幕"
            description="自动切换磁力时按此挑选；「必须」时只选择符合字幕条件的磁力"
          >
            <OptionSelect
              className="w-32"
              value={form.subtitle}
              options={levelOptions}
              disabled={disabled}
              onChange={value => updateFields({ subtitle: value })}
            />
          </SettingRow>

          <SettingRow title="高清" description="「必须」时只接受站方标注高清或名称含 4K 的磁力">
            <OptionSelect
              className="w-32"
              value={form.hd}
              options={levelOptions}
              disabled={disabled}
              onChange={value => updateFields({ hd: value })}
            />
          </SettingRow>

          <SettingRow title="无码 / 破解" description="「排除」时过滤掉无码、破解、流出资源">
            <OptionSelect
              className="w-32"
              value={form.uncensored}
              options={uncensoredOptions}
              disabled={disabled}
              onChange={value => updateFields({ uncensored: value })}
            />
          </SettingRow>

          <SettingsActions>
            <Button type="submit" disabled={disabled || !isDirty}>
              {update.isPending ? (
                <Spinner data-icon="inline-start" />
              ) : (
                <SaveIcon data-icon="inline-start" />
              )}
              保存
            </Button>
          </SettingsActions>
        </form>
      ) : null}
    </SettingsSection>
  )
}
