import { useQueryClient } from '@tanstack/react-query'
import { CheckCircle2Icon, QrCodeIcon, RefreshCwIcon } from 'lucide-react'
import { QRCodeSVG } from 'qrcode.react'
import { useCallback, useEffect, useEffectEvent, useRef, useState, type ReactElement } from 'react'
import { toast } from 'sonner'
import { cn } from 'cn'

import {
  refreshPanAccounts,
  useBeginLogin,
  useLoginStatus,
  type LoginProvider,
  type LoginSession
} from '@/api/pan'
import { Button } from '@/components/ui/button'
import { Spinner } from '@/components/ui/spinner'
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogHeader,
  DialogTitle,
  DialogTrigger
} from '@/components/ui/dialog'

const loginConfig = {
  '115': {
    title: '登录 115 网盘',
    description: '请使用 115 手机客户端扫码，并在手机上确认登录。',
    expiredMessage: '二维码已过期，正在刷新。',
    canceledMessage: '已取消授权，可以重新扫码。',
    refreshExpired: true,
    qrImage: true
  },
  guangya: {
    title: '登录光鸭云盘',
    description: '请使用光鸭 App 扫码，并在手机上确认登录。',
    expiredMessage: '二维码已过期，请重新获取。',
    canceledMessage: '已取消授权或会话已被替换，请重新扫码。',
    refreshExpired: false,
    qrImage: false
  },
  pikpak: {
    title: '登录 PikPak',
    description: '请使用 PikPak App 扫码，并在手机上确认登录。',
    expiredMessage: '二维码已过期，请重新获取。',
    canceledMessage: '已取消授权或会话已被替换，请重新扫码。',
    refreshExpired: false,
    qrImage: false
  }
} as const

export function QrLoginDialog({
  provider,
  children,
  onAuthorized
}: {
  provider: LoginProvider
  children: ReactElement
  onAuthorized?: (accountID: string) => void
}) {
  const config = loginConfig[provider]
  const queryClient = useQueryClient()
  const [open, setOpen] = useState(false)
  const login = useBeginLogin(provider)
  const beginLogin = login.mutate
  const retryLogin = useCallback(() => beginLogin(), [beginLogin])
  // Binding an account switches the source card away from its login branch,
  // which unmounts this dialog. Report the account only after the exit
  // animation completes for every provider.
  const authorizedAccountID = useRef('')

  function changeOpen(next: boolean) {
    setOpen(next)
    if (next) {
      // Reset before starting a new session so the previous QR is not shown,
      // but keep it mounted while closing so the exit animation stays stable.
      login.reset()
      login.mutate()
    }
  }

  function completeLogin(accountID: string) {
    const trimmed = accountID.trim()
    if (!trimmed) return
    authorizedAccountID.current = trimmed
    void refreshPanAccounts(queryClient)
    changeOpen(false)
  }

  function finishClose(next: boolean) {
    if (next) return
    const accountID = authorizedAccountID.current
    authorizedAccountID.current = ''
    if (onAuthorized && accountID) {
      onAuthorized(accountID)
    }
  }

  return (
    <Dialog open={open} onOpenChange={changeOpen} onOpenChangeComplete={finishClose}>
      <DialogTrigger render={children} />
      <DialogContent>
        <DialogHeader>
          <DialogTitle>{config.title}</DialogTitle>
          <DialogDescription>{config.description}</DialogDescription>
        </DialogHeader>
        {/* Keep the login content mounted through DialogContent's exit animation. */}
        <LoginContent
          provider={provider}
          session={login.data}
          pending={login.isPending}
          failed={login.isError}
          onRetry={retryLogin}
          onAuthorized={completeLogin}
        />
      </DialogContent>
    </Dialog>
  )
}

function LoginContent({
  provider,
  session,
  pending,
  failed,
  onRetry,
  onAuthorized
}: {
  provider: LoginProvider
  session?: LoginSession
  pending: boolean
  failed: boolean
  onRetry: () => void
  onAuthorized: (accountID: string) => void
}) {
  const config = loginConfig[provider]
  const status = useLoginStatus(provider, session?.id ?? '')
  const state = status.data?.state
  const accountID = status.data?.account_id?.trim() ?? ''
  // A failing poll retries on its own budget before it reports an error, so an
  // error is a run of failures long enough to mean the backend is unreachable.
  // Until then the last answer stays on screen and the retries only show as such.
  const exhausted = status.isError
  const retrying = !exhausted && status.failureCount > 0
  const missingAccount = state === 'authorized' && accountID === ''
  const deadCode = failed || state === 'expired' || state === 'canceled' || missingAccount
  const failedState = failed || exhausted || missingAccount
  // A failing poll keeps the QR code on screen: it is the one the user is aiming
  // at, and it may still be live once the connection recovers.
  const showQR = session !== undefined && !deadCode
  const needsRetry = exhausted || deadCode
  const refreshedSessionId = useRef<string | null>(null)
  // Callbacks can change identity on parent renders; effect events read the
  // latest ones without re-running effects. The status query stops polling
  // once authorized, so this runs once per login session.
  const onAuthorizedEvent = useEffectEvent(onAuthorized)
  const onRetryEvent = useEffectEvent(onRetry)

  useEffect(() => {
    if (state !== 'authorized' || !session?.id || accountID === '') return
    onAuthorizedEvent(accountID)
  }, [state, accountID, session?.id])

  // An expired code is the provider saying this QR is dead, so replacing it
  // costs the user nothing. Only the 115 flow refreshes automatically; a
  // cancellation is always the user's own doing.
  useEffect(() => {
    if (!config.refreshExpired || state !== 'expired' || !session?.id) return
    if (refreshedSessionId.current === session.id) return
    refreshedSessionId.current = session.id
    toast.info('二维码已过期，已刷新')
    onRetryEvent()
  }, [config.refreshExpired, state, session?.id])

  let message = '等待扫码'
  if (pending) {
    message = '正在获取二维码…'
  } else if (failed) {
    message = '二维码获取失败，请检查后端服务和网络后重试。'
  } else if (exhausted) {
    message = '登录未完成，请重新获取二维码。'
  } else if (state === 'expired') {
    message = config.expiredMessage
  } else if (state === 'canceled') {
    message = config.canceledMessage
  } else if (state === 'scanned') {
    message = '已扫码，请在手机上确认登录'
  } else if (missingAccount) {
    message = '登录已完成，但未返回账号信息，请重新获取二维码。'
  } else if (state === 'authorized') {
    message = '登录成功'
  } else if (retrying) {
    message = '网络异常，正在重试…'
  }

  return (
    <div className="flex flex-col items-center gap-5">
      <div className="flex aspect-square w-full max-w-64 items-center justify-center overflow-hidden rounded-2xl border bg-muted">
        {pending ? (
          <Spinner className="size-8 text-muted-foreground" />
        ) : showQR ? (
          config.qrImage ? (
            <img
              src={session.qr_code_url}
              width={256}
              height={256}
              alt="登录二维码"
              className="size-full bg-white object-contain p-3"
            />
          ) : (
            <div className="size-full bg-white p-3">
              <QRCodeSVG
                value={session.qr_code_url}
                size={256}
                level="M"
                bgColor="#ffffff"
                fgColor="#000000"
                title="登录二维码"
                className="size-full"
              />
            </div>
          )
        ) : (
          <QrCodeIcon className="size-12 text-muted-foreground" />
        )}
      </div>
      <p
        role={failedState ? 'alert' : undefined}
        className={cn(
          'flex items-center gap-2 text-center text-sm',
          failedState ? 'text-destructive' : 'text-muted-foreground'
        )}
      >
        {state === 'scanned' ? <CheckCircle2Icon className="size-4 shrink-0 text-success" /> : null}
        {message}
      </p>
      {needsRetry && !pending ? (
        <Button type="button" variant="outline" onClick={onRetry}>
          <RefreshCwIcon data-icon="inline-start" />
          重新获取二维码
        </Button>
      ) : null}
    </div>
  )
}
