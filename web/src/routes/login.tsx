import { createFileRoute, redirect, useRouter } from '@tanstack/react-router'
import { useEffect } from 'react'

import { accessGateConfigOptions, isAccessGateGranted, useAccessGateConfig } from '@/api/auth'
import { safeRedirectTarget } from '@/lib/redirect'

type LoginSearch = { redirect?: string }

export const Route = createFileRoute('/login')({
  validateSearch: (search: Record<string, unknown>): LoginSearch => {
    const redirect = safeRedirectTarget(search.redirect)
    return redirect ? { redirect } : {}
  },
  beforeLoad: async ({ context, search }) => {
    const config = await context.queryClient.ensureQueryData(accessGateConfigOptions())
    if (isAccessGateGranted(config)) {
      throw redirect({ href: safeRedirectTarget(search.redirect) ?? '/', replace: true })
    }
  },
  component: LoginRoute
})

function LoginRoute() {
  const search = Route.useSearch()
  const router = useRouter()
  const config = useAccessGateConfig()
  const granted = isAccessGateGranted(config.data)
  const target = safeRedirectTarget(search.redirect) ?? '/'

  useEffect(() => {
    if (!granted) return
    void router.navigate({ href: target, replace: true })
  }, [granted, router, target])

  return null
}
