import { useRouter, type ErrorComponentProps } from '@tanstack/react-router'

import { ApiError, describeApiError } from '@/api/client'
import { AppPage } from '@/components/app-page'
import { ErrorState } from '@/components/error-state'
import { Button } from '@/components/ui/button'

export function RouteErrorComponent({ error, reset }: ErrorComponentProps) {
  const router = useRouter()
  return (
    <AppPage>
      <ErrorState
        message={error instanceof ApiError ? describeApiError(error) : '页面加载失败，请稍后重试'}
        onRetry={() => {
          reset()
          void router.invalidate()
        }}
        actions={
          <Button
            variant="outline"
            size="sm"
            onClick={() => {
              reset()
              void router.navigate({ to: '/', replace: true })
            }}
          >
            返回首页
          </Button>
        }
      />
    </AppPage>
  )
}

export function RouteNotFoundComponent() {
  const router = useRouter()
  return (
    <AppPage>
      <ErrorState
        message="页面不存在或已被移除"
        actions={
          <Button
            variant="outline"
            size="sm"
            onClick={() => void router.navigate({ to: '/', replace: true })}
          >
            返回首页
          </Button>
        }
      />
    </AppPage>
  )
}
