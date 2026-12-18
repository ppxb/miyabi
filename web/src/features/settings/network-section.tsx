import { useRef, useState } from 'react'
import { GlobeIcon, SaveIcon } from 'lucide-react'
import { toast } from 'sonner'

import { type NetworkConfig, useNetworkConfig, useUpdateNetworkConfig } from '@/api/network'
import { InlineError } from '@/components/error-state'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { Spinner } from '@/components/ui/spinner'
import { Switch } from '@/components/ui/switch'
import { SettingRow, SettingsActions, SettingsLoading, SettingsSection } from './shared'
import { useSettingsForm } from './use-settings-form'

interface NetworkFormData {
  enabled: boolean
  url: string
}

function configToFormData(config: NetworkConfig): NetworkFormData {
  return { enabled: config.enabled, url: config.url }
}

export function NetworkSection() {
  const network = useNetworkConfig()

  return (
    <SettingsSection icon={<GlobeIcon />} title="网络代理">
      {network.isError ? (
        <InlineError onRetry={() => void network.refetch()} retrying={network.isFetching}>
          后端服务暂不可用，无法读取网络设置。请检查后端服务状态后刷新重试。
        </InlineError>
      ) : null}
      {network.isPending ? <SettingsLoading rows={2} /> : null}
      {network.data ? <NetworkForm config={network.data} /> : null}
    </SettingsSection>
  )
}

function NetworkForm({ config }: { config: NetworkConfig }) {
  const updateConfig = useUpdateNetworkConfig()
  const inputRef = useRef<HTMLInputElement>(null)

  const { initial, form, isDirty, updateFields, resetFields, reset } = useSettingsForm(
    config,
    configToFormData
  )
  const [urlError, setUrlError] = useState<string | null>(null)

  const disabled = updateConfig.isPending

  function handleToggle(checked: boolean) {
    setUrlError(null)
    if (checked) return updateFields({ enabled: true })

    resetFields('enabled')
    if (!config.enabled) return
    updateConfig.mutate({ ...config, enabled: false }, { onSuccess: reset })
  }

  function handleSave() {
    const normalized = normalizeProxyInput(form.url)
    if (!normalized) {
      setUrlError('请填写代理地址以开启服务')
      inputRef.current?.focus()
      return
    }
    setUrlError(null)

    updateConfig.mutate(
      { enabled: form.enabled, url: normalized },
      {
        onSuccess: () => {
          toast.success(config.enabled ? '代理地址已保存' : '已开启网络代理')
          reset()
        }
      }
    )
  }

  return (
    <>
      <SettingRow title="启用代理服务" description="将代理除 115、光鸭以外的所有网络请求" inline>
        <Switch
          checked={form.enabled}
          disabled={disabled}
          aria-label="启用代理服务"
          onCheckedChange={handleToggle}
        />
      </SettingRow>

      {form.enabled ? (
        <form
          className="space-y-5"
          onSubmit={event => {
            event.preventDefault()
            if (!disabled && isDirty) handleSave()
          }}
        >
          <SettingRow
            title="代理地址"
            description="支持 HTTP、HTTPS 与 SOCKS5 代理协议"
            error={urlError}
          >
            <Input
              ref={inputRef}
              autoFocus={!initial.enabled}
              value={form.url}
              placeholder="http://127.0.0.1:7890"
              disabled={disabled}
              aria-invalid={Boolean(urlError)}
              onChange={e => {
                updateFields({ url: e.target.value })
                setUrlError(null)
              }}
            />
          </SettingRow>

          <SettingsActions>
            <Button type="submit" disabled={disabled || !isDirty}>
              {updateConfig.isPending ? (
                <Spinner data-icon="inline-start" />
              ) : (
                <SaveIcon data-icon="inline-start" />
              )}
              {initial.enabled ? '保存' : '保存并启用'}
            </Button>
          </SettingsActions>
        </form>
      ) : null}
    </>
  )
}

function normalizeProxyInput(input: string): string {
  const trimmed = input.trim()
  if (!trimmed || /^[a-zA-Z][a-zA-Z0-9+.-]*:\/\//.test(trimmed)) return trimmed
  return `http://${trimmed}`
}
