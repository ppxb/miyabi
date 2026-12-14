import { BookmarkCheckIcon, BookmarkPlusIcon } from 'lucide-react'
import { toast } from 'sonner'

import { useAddSubscription, useRemoveSubscription, useSubscription } from '@/api/subscriptions'
import { Button } from '@/components/ui/button'
import { Spinner } from '@/components/ui/spinner'
import { Tooltip, TooltipContent, TooltipTrigger } from '@/components/ui/tooltip'

// Follows a library actor so the daily check records their new works; a second
// click unfollows. Mutations optimistically update the shared subscription
// cache and surface failures through the mutation error toast.
export function FollowButton({ actorKey }: { actorKey: string }) {
  const { subscription, isPending } = useSubscription('actor', actorKey)
  const follow = useAddSubscription()
  const unfollow = useRemoveSubscription()
  const followed = subscription !== undefined
  // An optimistic insert uses id -1 until the server returns the real record.
  const busy = isPending || follow.isPending || unfollow.isPending || subscription?.id === -1
  const label = followed ? '取消关注' : '关注'
  const icon = isPending ? <Spinner /> : followed ? <BookmarkCheckIcon /> : <BookmarkPlusIcon />

  const toggle = () => {
    if (busy) return
    if (followed) {
      if (subscription) unfollow.mutate(subscription)
    } else {
      follow.mutate(actorKey, {
        onSuccess: item => {
          toast.success(`已关注 ${item.title}`, {
            description: '正在后台检查作品；之后每天检查一次。'
          })
        }
      })
    }
  }

  return (
    <Tooltip>
      <TooltipTrigger
        render={
          <Button
            type="button"
            size="icon"
            variant={followed ? 'secondary' : 'outline'}
            aria-label={label}
            aria-pressed={followed}
            disabled={busy}
            onClick={toggle}
          />
        }
      >
        {icon}
      </TooltipTrigger>
      <TooltipContent>{label}</TooltipContent>
    </Tooltip>
  )
}
