import { useState } from 'react'
import { RefreshCwIcon, SaveIcon, TvMinimalIcon } from 'lucide-react'
import { toast } from 'sonner'

import {
  type EmbyConfig,
  type EmbyServerInfo,
  useEmbyConfig,
  useJellyfinConfig,
  useTestEmbyConfig,
  useTestJellyfinConfig,
  useUpdateEmbyConfig,
  useUpdateJellyfinConfig
} from '@/api/emby'
import { InlineError } from '@/components/error-state'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { Spinner } from '@/components/ui/spinner'
import { Switch } from '@/components/ui/switch'
import { SettingRow, SettingsActions, SettingsLoading, SettingsSection } from './shared'
import { useSettingsForm } from './use-settings-form'

interface MediaServerSpec {
  kind: 'emby' | 'jellyfin'
  label: string
  apiKeyHint: string
}

const EMBY_SPEC: MediaServerSpec = {
  kind: 'emby',
  label: 'Emby',
  apiKeyHint: '在 Emby 管理后台「高级」→「API 密钥」中生成'
}

const JELLYFIN_SPEC: MediaServerSpec = {
  kind: 'jellyfin',
  label: 'Jellyfin',
  apiKeyHint: '在 Jellyfin 管理后台「控制台」→「高级」→「API 密钥」中生成'
}

interface ConfigQuery {
  isError: boolean
  isPending: boolean
  isFetching: boolean
  data?: EmbyConfig
  refetch: () => unknown
}

interface UpdateMutation {
  isPending: boolean
  mutate: (config: EmbyConfig, options: { onSuccess: () => void }) => void
}

interface TestMutation {
  isPending: boolean
  mutate: (
    config: Partial<EmbyConfig>,
    options: { onSuccess: (data: EmbyServerInfo) => void }
  ) => void
}

interface EmbyFormData {
  enabled: boolean
  server_url: string
  api_key: string
  media_path: string
  sync_actors: boolean
  warm_media: boolean
}

export function configToFormData(config: EmbyConfig): EmbyFormData {
  return {
    enabled: config.enabled,
    server_url: config.server_url,
    api_key: config.api_key,
    media_path: config.media_path,
    sync_actors: config.sync_actors ?? true,
    warm_media: config.warm_media ?? false
  }
}

export function EmbySection() {
  const config = useEmbyConfig()
  const updateConfig = useUpdateEmbyConfig()
  const testConfig = useTestEmbyConfig()
  return (
    <MediaServerSection
      spec={EMBY_SPEC}
      config={config}
      updateConfig={updateConfig}
      testConfig={testConfig}
    />
  )
}

export function JellyfinSection() {
  const config = useJellyfinConfig()
  const updateConfig = useUpdateJellyfinConfig()
  const testConfig = useTestJellyfinConfig()
  return (
    <MediaServerSection
      spec={JELLYFIN_SPEC}
      config={config}
      updateConfig={updateConfig}
      testConfig={testConfig}
    />
  )
}

function MediaServerSection({
  spec,
  config,
  updateConfig,
  testConfig
}: {
  spec: MediaServerSpec
  config: ConfigQuery
  updateConfig: UpdateMutation
  testConfig: TestMutation
}) {
  return (
    <SettingsSection icon={<TvMinimalIcon />} title={spec.label}>
      {config.isError ? (
        <InlineError onRetry={() => void config.refetch()} retrying={config.isFetching}>
          后端服务暂不可用，无法读取 {spec.label} 配置。
        </InlineError>
      ) : null}
      {config.isPending ? <SettingsLoading rows={5} /> : null}
      {config.data ? (
        <MediaServerForm
          spec={spec}
          config={config.data}
          updateConfig={updateConfig}
          testConfig={testConfig}
        />
      ) : null}
    </SettingsSection>
  )
}

function MediaServerForm({
  spec,
  config,
  updateConfig,
  testConfig
}: {
  spec: MediaServerSpec
  config: EmbyConfig
  updateConfig: UpdateMutation
  testConfig: TestMutation
}) {
  const { initial, form, isDirty, updateFields, resetFields, reset } = useSettingsForm(
    config,
    configToFormData
  )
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
    if (checked) return updateFields({ enabled: true })

    resetFields('enabled')
    if (!config.enabled) return
    updateConfig.mutate({ ...config, enabled: false }, { onSuccess: reset })
  }

  function handleTest() {
    const values = validate()
    if (!values) return

    testConfig.mutate(values, {
      onSuccess: data => {
        toast.success(`${spec.label} 连接成功`, {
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
      warm_media: form.warm_media
    }

    updateConfig.mutate(payload, {
      onSuccess: () => {
        toast.success(config.enabled ? `${spec.label} 设置已保存` : `已开启 ${spec.label}`)
        reset()
      }
    })
  }

  return (
    <>
      <SettingRow title={`启用 ${spec.label}`} description={`连接和管理 ${spec.label}`} inline>
        <Switch
          checked={form.enabled}
          disabled={disabled}
          aria-label={`启用 ${spec.label}`}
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
            description={`自动匹配 GFriends 高清女优头像并同步至 ${spec.label}`}
            inline
          >
            <Switch
              checked={form.sync_actors}
              disabled={disabled}
              aria-label="同步演员头像"
              onCheckedChange={checked => updateFields({ sync_actors: checked })}
            />
          </SettingRow>

          <SettingRow
            title="预热媒体信息"
            description="后台预先探测缺失媒体信息的影片，适用于服务器部署拉取原始数据较慢的场景"
            inline
          >
            <Switch
              checked={form.warm_media}
              disabled={disabled}
              aria-label="预热媒体信息"
              onCheckedChange={checked => updateFields({ warm_media: checked })}
            />
          </SettingRow>

          <SettingRow
            title="服务器地址"
            description={`${spec.label} 服务的完整地址，含协议与端口`}
            error={errors.server_url}
          >
            <Input
              autoFocus={form.enabled && !initial.enabled}
              value={form.server_url}
              placeholder="http://192.168.1.100:8096"
              disabled={disabled}
              aria-invalid={Boolean(errors.server_url)}
              onChange={e => {
                updateFields({ server_url: e.target.value, api_key: form.api_key })
                clearError('server_url')
              }}
            />
          </SettingRow>

          <SettingRow title="API Key" description={spec.apiKeyHint} error={errors.api_key}>
            <Input
              type="password"
              value={form.api_key}
              placeholder={`填入 ${spec.label} API Key`}
              disabled={disabled}
              aria-invalid={Boolean(errors.api_key)}
              onChange={e => {
                updateFields({ server_url: form.server_url, api_key: e.target.value })
                clearError('api_key')
              }}
            />
          </SettingRow>

          <SettingRow
            title={`${spec.label} 媒体库路径`}
            description={`${spec.label} 容器内挂载的对应目录。留空则默认使用本地导出路径`}
          >
            <Input
              value={form.media_path}
              placeholder="/media"
              disabled={disabled}
              onChange={e => updateFields({ media_path: e.target.value })}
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
