import { Menu } from '@videojs/react'
import type { ComponentType, ReactNode } from 'react'

import { MenuChevron } from '@/components/videojs/ui/menu-chevron'
import { cn } from '@/lib/resolve-class-name'

const highlightScope = cn(
  '[anchor-scope:--media-menu-item-highlight-anchor]',
  'media-anchored:before:anchor-media-highlight',
  'media-transitioning:before:hidden',
  'media-transitioning:[&_*]:before:hidden',
  'media-anchored:has-data-[highlighted=]:before:duration-0'
)

export const menuContentClassName = cn(
  highlightScope,
  'not-data-submenu:flex not-data-submenu:flex-col not-data-submenu:gap-0.5',
  'not-data-submenu:data-child-open:blur-media-hidden',
  'not-data-submenu:data-child-open:before:hidden',
  'data-submenu:media-transitioning:pointer-events-none data-submenu:media-transitioning:overflow-hidden',
  'data-submenu:media-transitioning:blur-media-hidden',
  'absolute overflow-auto overscroll-none outline-hidden',
  'transition-[translate,filter] duration-media-menu ease-out',
  'not-data-submenu:inset-x-1 not-data-submenu:top-1',
  'not-data-submenu:max-h-[calc(min(var(--media-menu-available-height,--spacing(56)),--spacing(56))-(--spacing(2)))]',
  'not-data-submenu:data-child-open:-translate-x-full',
  'not-data-submenu:data-child-open:rtl:translate-x-full',
  'data-submenu:inset-x-0 data-submenu:top-0 data-submenu:z-10 data-submenu:max-h-[inherit] data-submenu:p-1',
  'data-submenu:media-transitioning:translate-x-full data-submenu:media-transitioning:rtl:-translate-x-full'
)

export const submenuOptionsClassName = cn('flex flex-col gap-0.5', highlightScope)
export const submenuValueClassName = 'max-w-24 truncate opacity-65'

const itemClassName = cn(
  'relative flex cursor-pointer items-center gap-1.5 rounded-media-menu-item px-2 py-1.5 text-start whitespace-nowrap select-none',
  'focus-ring-media',
  'media-highlighted:highlight-media',
  'focus-visible:outline-offset-2 focus-visible:outline-media-ring',
  'text-shadow-media',
  'transition-[background-color,color] duration-media-fast ease-in-out',
  'media-anchored:duration-media-instant media-anchored:media-highlighted:duration-media-slow'
)

const triggerClassName = cn(
  'group/menu-trigger-item',
  itemClassName,
  'justify-between text-inherit tabular-nums',
  'data-[availability=unavailable]:hidden data-[availability=unsupported]:hidden',
  'aria-disabled:pointer-events-none aria-disabled:cursor-not-allowed aria-disabled:opacity-50',
  'media-anchored:data-highlighted:[anchor-name:--media-menu-item-highlight-anchor]',
  'media-anchored:media-highlighted:bg-transparent'
)

interface SubmenuProps {
  icon: ComponentType<{ className?: string }>
  label: ReactNode
  value: ReactNode
  children: ReactNode
}

export function Submenu({ icon: Icon, label, value, children }: SubmenuProps) {
  return (
    <>
      <Menu.Trigger className={triggerClassName}>
        <Icon
          className={cn(
            'shrink-0 text-media-muted-foreground drop-shadow-media-icon',
            'size-media-icon',
            'group-media-highlighted/menu-trigger-item:text-inherit'
          )}
        />
        {label}
        <span className="ms-auto inline-flex min-w-0 items-center gap-1 ps-2">
          {value}
          <MenuChevron />
        </span>
      </Menu.Trigger>
      <Menu.Content className={menuContentClassName}>
        <Menu.Item className={cn('group/menu-back-item', itemClassName, 'mb-0.5 w-full')}>
          <MenuChevron back />
          {label}
        </Menu.Item>
        <Menu.Separator className="my-1 block border-b border-media-border media-high-contrast:border-media-foreground/25 shadow-media-separator" />
        {children}
      </Menu.Content>
    </>
  )
}
