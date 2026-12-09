import { useState } from 'react'
import { KeyRoundIcon, SaveIcon } from 'lucide-react'
import { toast } from 'sonner'

import { describeApiError } from '@/api/client'
import {
  type JavDBConfig,
  type JavDBStatus,
  useJavDBConfig,
  useJavDBStatus,
  useUpdateJavDBConfig
} from '@/api/javdb'
import { InlineError } from '@/components/error-state'
import { Button } from '@/components/ui/button'
import { FieldError } from '@/components/ui/field'
import { Input } from '@/components/ui/input'
import { Spinner } from '@/components/ui/spinner'
import { SettingRow, SettingsActions, SettingsLoading, SettingsSection } from './shared'
import { useSettingsForm } from './use-settings-form'

type JavDBForm = JavDBConfig

function configToForm(config: JavDBConfig): JavDBForm {
  return {
    username: config.username,
    password: config.password
  }
}

export function JavDBSection() {
  const query = useJavDBConfig()
  const [resetToken, setResetToken] = useState(0)

  return (
    <SettingsSection
      icon={<KeyRoundIcon />}
      title="JavDB 账号"
      description="用于「探索 → 分类浏览」获取分类与影片列表"
    >
      {query.isError ? (
        <InlineError onRetry={() => void query.refetch()} retrying={query.isFetching}>
          后端服务暂不可用，无法读取 JavDB 配置。
        </InlineError>
      ) : null}
      {query.isPending ? <SettingsLoading rows={2} /> : null}
      {query.data ? (
        <JavDBForm
          key={resetToken}
          config={query.data}
          onSaved={() => setResetToken(token => token + 1)}
        />
      ) : null}
    </SettingsSection>
  )
}

function JavDBForm({ config, onSaved }: { config: JavDBConfig; onSaved: () => void }) {
  const updateConfig = useUpdateJavDBConfig()
  const status = useJavDBStatus()
  const { form, isDirty, updateField } = useSettingsForm(config, configToForm)
  const [formError, setFormError] = useState<string | null>(null)
  const disabled = updateConfig.isPending

  function normalized(): JavDBConfig | null {
    const username = form.username.trim()
    const password = form.password.trim()
    if (!username !== !password) {
      setFormError('JavDB 用户名和密码需同时填写')
      return null
    }
    setFormError(null)
    return { username, password }
  }

  function handleSave() {
    const payload = normalized()
    if (!payload) return
    updateConfig.mutate(payload, {
      onSuccess: () => {
        onSaved()
        toast.success(
          payload.username ? 'JavDB 账号已保存，分类浏览需要时会自动登录' : '已清除 JavDB 账号'
        )
      },
      onError: error => toast.error(describeApiError(error))
    })
  }

  return (
    <>
      <SettingRow title="用户名" description="JavDB 注册时使用的用户名">
        <Input
          autoComplete="username"
          value={form.username}
          placeholder="请输入用户名"
          disabled={disabled}
          aria-invalid={Boolean(formError)}
          onChange={event => {
            updateField('username', event.target.value)
            setFormError(null)
          }}
        />
      </SettingRow>

      <SettingRow title="密码" description="JavDB 注册时使用的密码">
        <Input
          type="password"
          autoComplete="current-password"
          value={form.password}
          placeholder="请输入密码"
          disabled={disabled}
          aria-invalid={Boolean(formError)}
          onChange={event => {
            updateField('password', event.target.value)
            setFormError(null)
          }}
        />
      </SettingRow>

      {formError ? <FieldError>{formError}</FieldError> : null}

      <SettingsActions>
        <JavDBLoginStatus
          status={status.data}
          loading={status.isPending}
          failed={status.isError}
        />
        <Button type="button" disabled={disabled || !isDirty} onClick={handleSave}>
          {updateConfig.isPending ? (
            <Spinner data-icon="inline-start" />
          ) : (
            <SaveIcon data-icon="inline-start" />
          )}
          保存
        </Button>
      </SettingsActions>
    </>
  )
}

function JavDBLoginStatus({
  status,
  loading,
  failed
}: {
  status?: JavDBStatus
  loading: boolean
  failed: boolean
}) {
  if (loading) {
    return <span className="text-xs text-muted-foreground">登录状态检查中…</span>
  }
  if (failed) {
    return <span className="text-xs text-destructive">登录状态读取失败</span>
  }
  if (status?.authenticated) {
    return <span className="text-xs text-emerald-600">已登录</span>
  }
  if (status?.error) {
    return (
      <span className="max-w-64 truncate text-xs text-destructive" title={status.error}>
        登录失败：{status.error}
      </span>
    )
  }
  if (status?.configured) {
    return <span className="text-xs text-muted-foreground">未登录，自动重试中…</span>
  }
  return <span className="text-xs text-muted-foreground">未配置账号</span>
}
