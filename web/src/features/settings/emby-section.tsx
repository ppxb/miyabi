import { useState } from 'react'
import { RefreshCwIcon, SaveIcon, TvMinimalIcon } from 'lucide-react'
import { toast } from 'sonner'

import { type EmbyConfig, useEmbyConfig, useTestEmbyConfig, useUpdateEmbyConfig } from '@/api/emby'
import { InlineError } from '@/components/error-state'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { Spinner } from '@/components/ui/spinner'
import { Switch } from '@/components/ui/switch'
import { SettingRow, SettingsActions, SettingsLoading, SettingsSection } from './shared'
import { useSettingsForm } from './use-settings-form'

interface EmbyFormData {
  enabled: boolean
  server_url: string
  api_key: string
  media_path: string
  sync_actors: boolean
  public_url: string
}

function configToFormData(config: EmbyConfig): EmbyFormData {
  return {
    enabled: config.enabled,
    server_url: config.server_url,
    api_key: config.api_key,
    media_path: config.media_path,
    sync_actors: config.sync_actors ?? true,
    public_url: config.public_url ?? ''
  }
}

export function EmbySection() {
  const emby = useEmbyConfig()
  const [resetToken, setResetToken] = useState(0)

  return (
    <SettingsSection icon={<TvMinimalIcon />} title="Emby">
      {emby.isError ? (
        <InlineError onRetry={() => void emby.refetch()} retrying={emby.isFetching}>
          后端服务暂不可用，无法读取 Emby 配置。
        </InlineError>
      ) : null}
      {emby.isPending ? <SettingsLoading rows={6} /> : null}
      {emby.data ? (
        <EmbyForm
          key={resetToken}
          config={emby.data}
          onSaved={() => setResetToken(token => token + 1)}
        />
      ) : null}
    </SettingsSection>
  )
}

function EmbyForm({ config, onSaved }: { config: EmbyConfig; onSaved: () => void }) {
  const updateConfig = useUpdateEmbyConfig()
  const testConfig = useTestEmbyConfig()

  const { initial, form, isDirty, updateField } = useSettingsForm(config, configToFormData)
  const [errors, setErrors] = useState<{ server_url?: string; api_key?: string }>({})

  const disabled = updateConfig.isPending

  function validate(): { server_url: string; api_key: string } | null {
    const serverUrl = form.server_url.trim()
    const apiKey = form.api_key.trim()
    const nextErrors = {
      server_url: serverUrl ? undefined : '请填写服务器地址',
      api_key: apiKey ? undefined : '请填写 API Key'
    }
    setErrors(nextErrors)
    if (nextErrors.server_url || nextErrors.api_key) return null
    return { server_url: serverUrl, api_key: apiKey }
  }

  function clearError(field: 'server_url' | 'api_key') {
    setErrors(previous => (previous[field] ? { ...previous, [field]: undefined } : previous))
  }

  function handleToggle(checked: boolean) {
    setErrors({})
    updateField('enabled', checked)
    if (checked || !config.enabled) return

    updateConfig.mutate(
      { ...config, enabled: false },
      {
        onSuccess: onSaved,
        onError: () => updateField('enabled', true)
      }
    )
  }

  function handleTest() {
    const values = validate()
    if (!values) return

    testConfig.mutate(values, {
      onSuccess: data => {
        toast.success('Emby 连接成功', {
          description: `${data.server_name} (v${data.version})`
        })
      }
    })
  }

  function handleSave() {
    const values = validate()
    if (!values) return

    const payload: EmbyConfig = {
      enabled: form.enabled,
      server_url: values.server_url,
      api_key: values.api_key,
      media_path: form.media_path.trim(),
      sync_actors: form.sync_actors,
      public_url: form.public_url.trim()
    }

    updateConfig.mutate(payload, {
      onSuccess: () => {
        toast.success(config.enabled ? 'Emby 设置已保存' : '已开启 Emby')
        onSaved()
      }
    })
  }

  return (
    <>
      <SettingRow title="启用 Emby" description="连接和管理 Emby" inline>
        <Switch
          checked={form.enabled}
          disabled={disabled}
          aria-label="启用 Emby"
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
            title="同步演员头像"
            description="自动匹配 GFriends 高清女优头像并同步至 Emby"
            inline
          >
            <Switch
              checked={form.sync_actors}
              disabled={disabled}
              aria-label="同步演员头像"
              onCheckedChange={checked => updateField('sync_actors', checked)}
            />
          </SettingRow>

          <SettingRow
            title="服务器地址"
            description="Emby 服务的完整地址，含协议与端口"
            error={errors.server_url}
          >
            <Input
              autoFocus={form.enabled && !initial.enabled}
              value={form.server_url}
              placeholder="http://192.168.1.100:8096"
              disabled={disabled}
              aria-invalid={Boolean(errors.server_url)}
              onChange={e => {
                updateField('server_url', e.target.value)
                clearError('server_url')
              }}
            />
          </SettingRow>

          <SettingRow
            title="Miyabi 对外服务地址"
            description="生成 STRM 播放文件时写入的对外地址，供播放器直接访问。留空自动使用局域网 IP"
          >
            <Input
              value={form.public_url}
              placeholder="http://<局域网IP>:8080"
              disabled={disabled}
              onChange={e => updateField('public_url', e.target.value)}
            />
          </SettingRow>

          <SettingRow
            title="API Key"
            description="在 Emby 管理后台「高级」→「API 密钥」中生成"
            error={errors.api_key}
          >
            <Input
              type="password"
              value={form.api_key}
              placeholder="填入 Emby API Key"
              disabled={disabled}
              aria-invalid={Boolean(errors.api_key)}
              onChange={e => {
                updateField('api_key', e.target.value)
                clearError('api_key')
              }}
            />
          </SettingRow>

          <SettingRow
            title="Emby 媒体库路径"
            description="Emby 容器内挂载的对应目录。留空则默认使用本地导出路径"
          >
            <Input
              value={form.media_path}
              placeholder="/media"
              disabled={disabled}
              onChange={e => updateField('media_path', e.target.value)}
            />
          </SettingRow>

          <SettingsActions>
            <Button
              type="button"
              variant="outline"
              disabled={disabled || testConfig.isPending}
              onClick={handleTest}
            >
              {testConfig.isPending ? (
                <Spinner data-icon="inline-start" />
              ) : (
                <RefreshCwIcon data-icon="inline-start" />
              )}
              测试连接
            </Button>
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
