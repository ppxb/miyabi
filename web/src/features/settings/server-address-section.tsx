import { GlobeIcon, SaveIcon } from 'lucide-react'
import { toast } from 'sonner'

import { type ServerConfig, useServerConfig, useUpdateServerConfig } from '@/api/server-settings'
import { InlineError } from '@/components/error-state'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { Spinner } from '@/components/ui/spinner'
import { SettingRow, SettingsActions, SettingsLoading, SettingsSection } from './shared'
import { useSettingsForm } from './use-settings-form'

function configToFormData(config: ServerConfig): ServerConfig {
  return { public_url: config.public_url }
}

export function ServerAddressSection() {
  const server = useServerConfig()

  return (
    <SettingsSection icon={<GlobeIcon />} title="外部访问">
      {server.isError ? (
        <InlineError onRetry={() => void server.refetch()} retrying={server.isFetching}>
          后端服务暂不可用，无法读取对外服务地址。
        </InlineError>
      ) : null}
      {server.isPending ? <SettingsLoading rows={1} /> : null}
      {server.data ? <ServerForm config={server.data} /> : null}
    </SettingsSection>
  )
}

function ServerForm({ config }: { config: ServerConfig }) {
  const updateConfig = useUpdateServerConfig()
  const { form, isDirty, updateFields, reset } = useSettingsForm(config, configToFormData)
  const disabled = updateConfig.isPending

  function handleSave() {
    updateConfig.mutate(
      { public_url: form.public_url.trim() },
      {
        onSuccess: () => {
          toast.success('对外服务地址已保存')
          reset()
        }
      }
    )
  }

  return (
    <form
      className="space-y-5"
      onSubmit={event => {
        event.preventDefault()
        if (!disabled && isDirty) handleSave()
      }}
    >
      <SettingRow
        title="Miyabi 对外服务地址"
        description="提供对外的服务地址。留空自动使用局域网 IP"
      >
        <Input
          value={form.public_url}
          placeholder="http://<局域网IP>:8080"
          disabled={disabled}
          onChange={e => updateFields({ public_url: e.target.value })}
        />
      </SettingRow>
      <SettingsActions>
        <Button type="submit" disabled={disabled || !isDirty}>
          {updateConfig.isPending ? (
            <Spinner data-icon="inline-start" />
          ) : (
            <SaveIcon data-icon="inline-start" />
          )}
          保存
        </Button>
      </SettingsActions>
    </form>
  )
}
