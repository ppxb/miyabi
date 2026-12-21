import { useId, useState } from 'react'
import { KeyRoundIcon } from 'lucide-react'
import { toast } from 'sonner'

import { describeApiError } from '@/api/client'
import {
  type JavDBConfig,
  type JavDBCaptcha,
  useJavDBCaptcha,
  useJavDBConfig,
  useJavDBLogin,
  useJavDBStatus,
  useUpdateJavDBConfig
} from '@/api/javdb'
import { ConfirmDialog } from '@/components/confirm-dialog'
import { InlineError } from '@/components/error-state'
import { Button } from '@/components/ui/button'
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle
} from '@/components/ui/dialog'
import { Field, FieldError, FieldLabel } from '@/components/ui/field'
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

  return (
    <SettingsSection
      icon={<KeyRoundIcon />}
      title="JavDB"
      description="用于「探索 → 分类浏览」获取分类与影片列表"
    >
      {query.isError ? (
        <InlineError onRetry={() => void query.refetch()} retrying={query.isFetching}>
          后端服务暂不可用，无法读取 JavDB 配置。
        </InlineError>
      ) : null}
      {query.isPending ? <SettingsLoading rows={2} /> : null}
      {query.data ? <JavDBForm config={query.data} /> : null}
    </SettingsSection>
  )
}

function JavDBForm({ config }: { config: JavDBConfig }) {
  const updateConfig = useUpdateJavDBConfig()
  const captchaRequest = useJavDBCaptcha()
  const login = useJavDBLogin()
  const status = useJavDBStatus()
  const { form, isDirty, updateFields, reset } = useSettingsForm(config, configToForm)
  const [formError, setFormError] = useState<string | null>(null)
  const [confirmClear, setConfirmClear] = useState(false)
  const [captcha, setCaptcha] = useState<JavDBCaptcha | null>(null)
  const captchaId = useId()
  const [captchaCode, setCaptchaCode] = useState('')
  const [captchaError, setCaptchaError] = useState<string | null>(null)
  const [loginCredentials, setLoginCredentials] = useState<JavDBConfig | null>(null)
  const authenticated = status.data?.authenticated === true
  const busy = updateConfig.isPending || captchaRequest.isPending || login.isPending
  const loginDisabled =
    busy ||
    status.isPending ||
    (authenticated && !isDirty) ||
    (!form.username.trim() && !form.password.trim())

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

  function handleLogin() {
    if (loginDisabled) return
    const payload = normalized()
    if (!payload) return
    setLoginCredentials(payload)
    refreshCaptcha()
  }

  function refreshCaptcha(clearError = true) {
    if (clearError) setCaptchaError(null)
    setCaptchaCode('')
    setCaptcha(null)
    captchaRequest.mutate(undefined, {
      onSuccess: challenge => setCaptcha(challenge),
      onError: error => setCaptchaError(describeApiError(error))
    })
  }

  function handleClear() {
    updateConfig.mutate(
      { username: '', password: '' },
      {
        onSuccess: () => {
          reset()
          setConfirmClear(false)
          setFormError(null)
          toast.success('已清除 JavDB 账号')
        }
      }
    )
  }

  function handleCaptchaSubmit() {
    if (busy || !loginCredentials || !captcha) return
    const code = captchaCode.trim()
    if (!code) {
      setCaptchaError('请输入验证码')
      return
    }
    login.mutate(
      {
        ...loginCredentials,
        captcha_key: captcha.captcha_key,
        captcha: code
      },
      {
        onSuccess: result => {
          setCaptcha(null)
          setCaptchaCode('')
          setCaptchaError(null)
          setLoginCredentials(null)
          reset()
          if (result.authenticated) toast.success('JavDB 登录成功')
          else toast.warning('JavDB 登录未完成')
        },
        onError: error => {
          setCaptchaError(describeApiError(error))
          refreshCaptcha(false)
        }
      }
    )
  }

  return (
    <>
      <form
        className="space-y-5"
        onSubmit={event => {
          event.preventDefault()
          handleLogin()
        }}
      >
        <SettingRow title="用户名" description="JavDB 注册时使用的用户名">
          <Input
            autoComplete="username"
            value={form.username}
            placeholder="请输入用户名"
            disabled={busy}
            aria-invalid={Boolean(formError)}
            onChange={event => {
              updateFields({ ...form, username: event.target.value })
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
            disabled={busy}
            aria-invalid={Boolean(formError)}
            onChange={event => {
              updateFields({ ...form, password: event.target.value })
              setFormError(null)
            }}
          />
        </SettingRow>

        {formError ? <FieldError>{formError}</FieldError> : null}

        <SettingsActions>
          {config.username || authenticated ? (
            <Button
              type="button"
              variant="outline"
              disabled={busy}
              onClick={() => setConfirmClear(true)}
            >
              清除账号
            </Button>
          ) : null}
          <Button type="submit" disabled={loginDisabled}>
            登录
          </Button>
        </SettingsActions>
      </form>

      <ConfirmDialog
        open={confirmClear}
        onOpenChange={setConfirmClear}
        title="清除 JavDB 账号"
        description="清除后需要重新登录才能使用分类浏览和搜索。"
        confirmLabel="清除账号"
        pending={updateConfig.isPending}
        onConfirm={handleClear}
      />

      <Dialog
        open={loginCredentials !== null}
        onOpenChange={open => {
          if (!open && !login.isPending) setLoginCredentials(null)
        }}
      >
        <DialogContent>
          <DialogHeader>
            <DialogTitle>JavDB 登录验证</DialogTitle>
            <DialogDescription>
              请输入图片中的验证码。验证通过后才会保存账号并完成登录。
            </DialogDescription>
          </DialogHeader>
          <form
            className="space-y-6"
            onSubmit={event => {
              event.preventDefault()
              handleCaptchaSubmit()
            }}
          >
            <div className="flex items-center gap-3">
              {captcha ? (
                <img
                  src={`data:image/gif;base64,${captcha.image}`}
                  alt="JavDB 验证码"
                  className="h-[70px] w-auto rounded border bg-white select-none"
                />
              ) : captchaRequest.isPending ? (
                <div className="flex h-[70px] w-[200px] items-center justify-center rounded border">
                  <Spinner />
                </div>
              ) : (
                <div className="flex h-[70px] w-[200px] items-center justify-center rounded border px-2 text-center text-xs text-destructive">
                  验证码加载失败，请点击「换一张」
                </div>
              )}
              <Button
                type="button"
                variant="outline"
                size="sm"
                disabled={captchaRequest.isPending || login.isPending}
                onClick={() => refreshCaptcha()}
              >
                换一张
              </Button>
            </div>
            <Field data-invalid={Boolean(captchaError)}>
              <FieldLabel htmlFor={captchaId} className="sr-only">
                验证码
              </FieldLabel>
              <Input
                id={captchaId}
                value={captchaCode}
                onChange={event => {
                  setCaptchaCode(event.target.value)
                  setCaptchaError(null)
                }}
                placeholder="请输入验证码"
                maxLength={16}
                autoComplete="off"
                autoFocus
                disabled={login.isPending}
                aria-invalid={Boolean(captchaError)}
                aria-describedby={captchaError ? `${captchaId}-error` : undefined}
              />
              {captchaError ? (
                <FieldError id={`${captchaId}-error`}>{captchaError}</FieldError>
              ) : null}
            </Field>
            <DialogFooter>
              <Button
                type="button"
                variant="outline"
                disabled={login.isPending}
                onClick={() => setLoginCredentials(null)}
              >
                取消
              </Button>
              <Button
                type="submit"
                disabled={login.isPending || captchaRequest.isPending || !captcha}
              >
                {login.isPending ? <Spinner data-icon="inline-start" /> : null}
                登录
              </Button>
            </DialogFooter>
          </form>
        </DialogContent>
      </Dialog>
    </>
  )
}
