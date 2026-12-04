import { useState } from 'react'
import { BookmarkCheckIcon, BookmarkPlusIcon } from 'lucide-react'

import { useAddSubscription, useRemoveSubscription, useSubscription } from '@/api/subscriptions'
import { Button } from '@/components/ui/button'
import { Spinner } from '@/components/ui/spinner'

// Follows a library actor so the daily check records their new works; a second
// click unfollows. Failures surface through the mutation error toast.
export function FollowButton({ actorKey }: { actorKey: string }) {
  const { subscription, isPending } = useSubscription('actor', actorKey)
  const follow = useAddSubscription()
  const unfollow = useRemoveSubscription()
  const [optimistic, setOptimistic] = useState<boolean | null>(null)
  const followed = optimistic ?? subscription !== undefined
  const busy = isPending || follow.isPending || unfollow.isPending
  const icon = isPending ? <Spinner /> : followed ? <BookmarkCheckIcon /> : <BookmarkPlusIcon />

  const toggle = () => {
    const next = !followed
    setOptimistic(next)
    if (next) {
      follow.mutate(actorKey, { onSettled: () => setOptimistic(null) })
    } else if (subscription) {
      unfollow.mutate(subscription, { onSettled: () => setOptimistic(null) })
    }
  }

  return (
    <Button
      type="button"
      size="icon"
      variant={followed ? 'secondary' : 'outline'}
      aria-label={followed ? '取消关注' : '关注'}
      aria-pressed={followed}
      disabled={busy}
      onClick={toggle}
    >
      {icon}
    </Button>
  )
}
