import { useState } from 'react'
import { SaveIcon, ServerIcon } from 'lucide-react'
import { toast } from 'sonner'

import {
  type BuiltinEmbySettings,
  useBuiltinEmbySettings,
  useUpdateBuiltinEmbySettings
} from '@/api/builtin-emby'
import { InlineError } from '@/components/error-state'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { Spinner } from '@/components/ui/spinner'
import { Switch } from '@/components/ui/switch'
import { SettingRow, SettingsActions, SettingsLoading, SettingsSection } from './shared'
import { useSettingsForm } from './use-settings-form'

type BuiltinEmbyFormData = {
  enabled: boolean
  username: string
  password: string
}

function configToFormData(config: BuiltinEmbySettings): BuiltinEmbyFormData {
  return { enabled: config.enabled, username: config.username, password: '' }
}

export function BuiltinEmbySection() {
  const config = useBuiltinEmbySettings()
  return (
    <SettingsSection
      icon={<ServerIcon />}
      title="内置 Emby"
      description="供 Emby 协议播放器直接连接 Miyabi"
    >
      {config.isError ? (
        <InlineError onRetry={() => void config.refetch()} retrying={config.isFetching}>
          后端服务暂不可用，无法读取内置 Emby 配置。
        </InlineError>
      ) : null}
      {config.isPending ? <SettingsLoading rows={3} /> : null}
      {config.data ? <BuiltinEmbyForm config={config.data} /> : null}
    </SettingsSection>
  )
}

function BuiltinEmbyForm({ config }: { config: BuiltinEmbySettings }) {
  const update = useUpdateBuiltinEmbySettings()
  const { initial, form, isDirty, updateFields, resetFields, reset } = useSettingsForm(
    config,
    configToFormData
  )
  const [errors, setErrors] = useState<{ username?: string; password?: string }>({})
  const disabled = update.isPending

  function clearError(field: 'username' | 'password') {
    setErrors(previous => (previous[field] ? { ...previous, [field]: undefined } : previous))
  }

  function handleToggle(checked: boolean) {
    setErrors({})
    if (checked) return updateFields({ enabled: true })
    resetFields('enabled', 'password')
    if (!config.enabled) return
    update.mutate(
      { enabled: false },
      {
        onSuccess: () => {
          reset()
          toast.success('内置 Emby 已关闭')
        }
      }
    )
  }

  function validate(): { username: string; password?: string } | null {
    const username = form.username.trim()
    const password = form.password
    const hasPassword = password.trim() !== '' || config.has_password
    const nextErrors = {
      username: username ? undefined : '请填写用户名',
      password: hasPassword ? undefined : '请设置登录密码'
    }
    setErrors(nextErrors)
    if (nextErrors.username || nextErrors.password) return null
    return { username, password: password.trim() !== '' ? password : undefined }
  }

  function handleSave() {
    const values = validate()
    if (!values) return
    update.mutate(
      { enabled: true, username: values.username, password: values.password },
      {
        onSuccess: () => {
          toast.success(config.enabled ? '内置 Emby 设置已保存' : '内置 Emby 已启用')
          reset()
        }
      }
    )
  }

  return (
    <>
      <SettingRow title="启用内置 Emby" description="开启后设置登录用户名和密码，保存即启用" inline>
        <Switch
          checked={form.enabled}
          disabled={disabled}
          aria-label="启用内置 Emby"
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
          <p className="text-sm text-muted-foreground">
            播放器连接 Miyabi 地址（端口与 Miyabi 相同），使用下面的用户名和密码登录。
          </p>

          <SettingRow title="用户名" description="内置 Emby 登录用户名" error={errors.username}>
            <Input
              autoFocus={form.enabled && !initial.enabled}
              value={form.username}
              placeholder="miyabi"
              maxLength={120}
              disabled={disabled}
              aria-invalid={Boolean(errors.username)}
              onChange={event => {
                updateFields({ username: event.target.value })
                clearError('username')
              }}
            />
          </SettingRow>

          <SettingRow
            title="密码"
            description={
              config.has_password ? '已设置密码，留空则保持不变' : '设置内置 Emby 登录密码'
            }
            error={errors.password}
          >
            <Input
              type="password"
              value={form.password}
              placeholder={config.has_password ? '已设置，留空保持不变' : '请输入密码'}
              maxLength={256}
              autoComplete="new-password"
              disabled={disabled}
              aria-invalid={Boolean(errors.password)}
              onChange={event => {
                updateFields({ password: event.target.value })
                clearError('password')
              }}
            />
          </SettingRow>

          <SettingsActions>
            <Button type="submit" disabled={disabled || !isDirty}>
              {update.isPending ? (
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
