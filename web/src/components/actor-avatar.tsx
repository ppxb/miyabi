import type { ReactNode } from 'react'

import { imageURL } from '@/api/client'
import { Avatar, AvatarFallback, AvatarImage } from '@/components/ui/avatar'

/** Actor avatar; remote images go through the backend proxy. */
export function ActorAvatar({
  name,
  avatar,
  className,
  fallback
}: {
  name: string
  avatar?: string
  className?: string
  fallback?: ReactNode
}) {
  return (
    <Avatar className={className}>
      <AvatarFallback>{fallback ?? name.slice(0, 1)}</AvatarFallback>
      <AvatarImage
        keepMounted
        src={avatar ? imageURL(avatar, 128) : undefined}
        alt={name}
        loading="lazy"
        className="absolute inset-0 data-error:invisible data-loading:invisible"
      />
    </Avatar>
  )
}
