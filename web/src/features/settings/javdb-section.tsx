import { useMemo, useState } from 'react'
import { KeyRoundIcon, SaveIcon } from 'lucide-react'
import { toast } from 'sonner'

import { describeApiError } from '@/api/client'
import { type JavDBConfig, useJavDBConfig, useUpdateJavDBConfig } from '@/api/javdb'
import { InlineError } from '@/components/error-state'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { Spinner } from '@/components/ui/spinner'
import { SettingRow, SettingsActions, SettingsSection } from './shared'

type JavDBForm = JavDBConfig

function configToForm(config?: JavDBConfig | null): JavDBForm {
  return {
    username: config?.username ?? '',
    password: config?.password ?? ''
  }
}

export function JavDBSection() {
  const query = useJavDBConfig()
  const updateConfig = useUpdateJavDBConfig()

  const config = query.data
  const initial = useMemo(() => configToForm(config), [config])
  const [form, setForm] = useState<JavDBForm | null>(null)
  const current = form ?? initial

  const isDirty =
    form !== null &&
    (current.username !== initial.username || current.password !== initial.password)

  const disabled = query.isLoading || query.isError || updateConfig.isPending

  function updateField<K extends keyof JavDBForm>(key: K, value: JavDBForm[K]) {
    setForm(prev => ({ ...(prev ?? initial), [key]: value }))
  }

  function normalized(): JavDBConfig | null {
    const username = current.username.trim()
    const password = current.password.trim()
    if (!username !== !password) {
      toast.error('JavDB 用户名和密码需同时填写')
      return null
    }
    return { username, password }
  }

  function handleSave() {
    const payload = normalized()
    if (!payload) return
    updateConfig.mutate(payload, {
      onSuccess: () => {
        setForm(null)
        toast.success(
          payload.username ? 'JavDB 账号已保存，分类浏览需要时会自动登录' : '已清除 JavDB 账号'
        )
      },
      onError: error => toast.error(describeApiError(error))
    })
  }

  return (
    <SettingsSection
      icon={<KeyRoundIcon />}
      title="JavDB 账号"
      description="用于「探索 → 分类浏览」获取分类与影片列表"
    >
      <SettingRow title="用户名" description="JavDB 注册时使用的用户名">
        <Input
          autoComplete="username"
          value={current.username}
          placeholder="请输入用户名"
          disabled={disabled}
          onChange={event => updateField('username', event.target.value)}
        />
      </SettingRow>

      <SettingRow title="密码" description="JavDB 注册时使用的密码">
        <Input
          type="password"
          autoComplete="current-password"
          value={current.password}
          placeholder="请输入密码"
          disabled={disabled}
          onChange={event => updateField('password', event.target.value)}
        />
      </SettingRow>

      <SettingsActions>
        <Button type="button" disabled={disabled || !isDirty} onClick={handleSave}>
          {updateConfig.isPending ? (
            <Spinner data-icon="inline-start" />
          ) : (
            <SaveIcon data-icon="inline-start" />
          )}
          保存
        </Button>
      </SettingsActions>

      {query.isError ? <InlineError>后端服务暂不可用，无法读取 JavDB 配置。</InlineError> : null}
    </SettingsSection>
  )
}
