import { Link } from '@tanstack/react-router'
import { CloudDownloadIcon } from 'lucide-react'
import { useState, type FormEvent } from 'react'
import { toast } from 'sonner'

import { describeApiError, isPanUnauthorized } from '@/api/client'
import { useAddOfflineLink } from '@/api/offline'
import { usePanAccounts } from '@/api/pan'
import { InlineError } from '@/components/error-state'
import { OptionSelect } from '@/components/option-select'
import { Button } from '@/components/ui/button'
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle
} from '@/components/ui/dialog'
import { Field, FieldDescription, FieldLabel } from '@/components/ui/field'
import { Spinner } from '@/components/ui/spinner'
import { Textarea } from '@/components/ui/textarea'
import { Tooltip, TooltipContent, TooltipTrigger } from '@/components/ui/tooltip'
import { providerLabel } from '@/lib/source'
import { offlineAccountKey, offlineAccounts } from './offline-accounts'

export function OfflineLinkDialog() {
  const [open, setOpen] = useState(false)
  const [link, setLink] = useState('')
  const [accountKey, setAccountKey] = useState('')
  const add = useAddOfflineLink()
  const panAccounts = usePanAccounts(open)
  const unauthorized = isPanUnauthorized(panAccounts.error)
  const accounts = unauthorized ? [] : offlineAccounts(panAccounts.data)
  const selected =
    accounts.find(account => offlineAccountKey(account) === accountKey) ?? accounts[0]
  const canSubmit =
    link.trim() !== '' &&
    selected !== undefined &&
    !unauthorized &&
    !panAccounts.isError &&
    !add.isPending

  function changeOpen(next: boolean) {
    if (!next && add.isPending) return
    setOpen(next)
    if (next) {
      setLink('')
      setAccountKey('')
      add.reset()
    }
  }

  function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    if (!canSubmit || !selected) return
    add.mutate(
      { accountID: selected.id, directoryID: selected.directoryID, link: link.trim() },
      {
        onSuccess: () => {
          toast.success('已提交到网盘下载', {
            description: `${selected.name} · ${selected.directory}`
          })
          setOpen(false)
        }
      }
    )
  }

  return (
    <>
      <Tooltip>
        <TooltipTrigger
          render={
            <Button
              variant="outline"
              size="icon-sm"
              aria-label="添加链接到网盘"
              onClick={() => changeOpen(true)}
            />
          }
        >
          <CloudDownloadIcon />
        </TooltipTrigger>
        <TooltipContent side="bottom" sideOffset={8}>
          添加链接到网盘
        </TooltipContent>
      </Tooltip>
      <Dialog open={open} onOpenChange={changeOpen}>
        <DialogContent className="sm:max-w-md">
          <DialogHeader>
            <DialogTitle>添加链接到网盘</DialogTitle>
            <DialogDescription>添加自定义的磁力链接到指定网盘</DialogDescription>
          </DialogHeader>
          <form className="flex flex-col gap-4" onSubmit={submit}>
            <Field>
              <FieldLabel htmlFor="offline-link">磁力链接</FieldLabel>
              <Textarea
                id="offline-link"
                value={link}
                rows={3}
                autoFocus
                disabled={add.isPending}
                placeholder="magnet:?xt=urn:btih:..."
                className="text-xs break-all"
                onChange={event => setLink(event.target.value)}
              />
              <FieldDescription>支持 magnet 磁力链接或 40 位 info hash</FieldDescription>
            </Field>

            {panAccounts.isPending ? (
              <p className="text-sm text-muted-foreground">正在读取网盘账号…</p>
            ) : unauthorized ? (
              <InlineError>网盘登录已失效，请前往设置重新登录。</InlineError>
            ) : panAccounts.isError ? (
              <InlineError
                onRetry={() => void panAccounts.refetch()}
                retrying={panAccounts.isFetching}
              >
                网盘账号读取失败
              </InlineError>
            ) : accounts.length > 0 && selected ? (
              <Field>
                <FieldLabel>保存到</FieldLabel>
                <OptionSelect
                  className="w-full"
                  value={offlineAccountKey(selected)}
                  disabled={add.isPending}
                  options={accounts.map(account => ({
                    value: offlineAccountKey(account),
                    label: `${account.name}（${providerLabel(account.provider)}）· ${account.directory}`
                  }))}
                  onChange={setAccountKey}
                />
              </Field>
            ) : (
              <p className="text-sm text-muted-foreground">
                请先到{' '}
                <Link
                  to="/settings/sources"
                  className="text-foreground underline underline-offset-4"
                  onClick={() => setOpen(false)}
                >
                  设置 → 存储源
                </Link>{' '}
                为网盘账号挂载媒体目录，再添加下载。
              </p>
            )}

            {add.error ? <InlineError>{describeApiError(add.error)}</InlineError> : null}
            <DialogFooter>
              <Button
                type="button"
                variant="outline"
                disabled={add.isPending}
                onClick={() => changeOpen(false)}
              >
                取消
              </Button>
              <Button type="submit" disabled={!canSubmit}>
                {add.isPending ? (
                  <Spinner data-icon="inline-start" />
                ) : (
                  <CloudDownloadIcon data-icon="inline-start" />
                )}
                {add.isPending ? '提交中' : '加入网盘'}
              </Button>
            </DialogFooter>
          </form>
        </DialogContent>
      </Dialog>
    </>
  )
}
