import { useCanGoBack, useRouter } from '@tanstack/react-router'
import { ArrowLeftIcon } from 'lucide-react'

import { Button } from '@/components/ui/button'
import type { FileRouteTypes } from '@/routeTree.gen'

/** Page-level back affordance; `fallback` is used when there is no history to go back to. */
export function PageBackButton({ fallback }: { fallback: FileRouteTypes['to'] }) {
  const router = useRouter()
  const canGoBack = useCanGoBack()

  return (
    <Button
      type="button"
      variant="ghost"
      // Larger than the Button scale on purpose: the page-level back affordance.
      className="h-11 gap-2 self-start px-3 text-base"
      onClick={() => {
        // Going back through history preserves the previous page's search and state.
        if (canGoBack) router.history.back()
        else void router.navigate({ to: fallback, replace: true })
      }}
    >
      <ArrowLeftIcon className="size-5" />
      返回
    </Button>
  )
}
