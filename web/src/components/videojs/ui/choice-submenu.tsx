import { Menu } from '@videojs/react'
import type { ComponentType } from 'react'

import { RadioItem } from '@/components/videojs/ui/radio-item'
import {
  Submenu,
  submenuOptionsClassName,
  submenuValueClassName,
} from '@/components/videojs/ui/submenu'

export type Choice = { value: string; label: string }

/** A settings submenu of app-defined choices, such as quality or subtitle offset. */
export interface ChoiceSubmenuProps extends Omit<Menu.RootProps, 'children'> {
  options: Choice[]
  value: string
  onValueChange: (value: string) => void
  /** Shown when no option matches the current value. */
  fallbackLabel: string
  title: string
  icon: ComponentType<{ className?: string }>
}

export function ChoiceSubmenu({
  options,
  value,
  onValueChange,
  fallbackLabel,
  title,
  icon,
  ...props
}: ChoiceSubmenuProps) {
  const selected = options.find(option => option.value === value)?.label ?? fallbackLabel
  return (
    <Menu.Root {...props}>
      <Submenu
        icon={icon}
        label={<span>{title}</span>}
        value={<span className={submenuValueClassName}>{selected}</span>}
      >
        <Menu.RadioGroup
          value={value}
          onValueChange={onValueChange}
          className={submenuOptionsClassName}
        >
          {options.map(option => (
            <RadioItem key={option.value} value={option.value}>
              {option.label}
            </RadioItem>
          ))}
        </Menu.RadioGroup>
      </Submenu>
    </Menu.Root>
  )
}
