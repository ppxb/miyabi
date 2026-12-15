import { speedText } from '@videojs/core/i18n/text/menu'
import { Menu, Text as TextPrimitive } from '@videojs/react'
import { SpeedIcon } from '@videojs/react/icons'
import { PlaybackRateRadioGroup } from '@videojs/react/ui/playback-rate-radio-group'

import { RadioItem } from '@/components/videojs/ui/radio-item'
import {
  Submenu,
  submenuOptionsClassName,
  submenuValueClassName,
} from '@/components/videojs/ui/submenu'

export type PlaybackRateSubmenuProps = Omit<Menu.RootProps, 'children'>

export function PlaybackRateSubmenu({ ...props }: PlaybackRateSubmenuProps = {}) {
  return (
    <Menu.Root {...props}>
      <PlaybackRateRadioGroup.Root>
        <Submenu
          icon={SpeedIcon}
          label={<TextPrimitive token={speedText.key}>{speedText.text}</TextPrimitive>}
          value={<PlaybackRateRadioGroup.Value className={submenuValueClassName} />}
        >
          <PlaybackRateRadioGroup.Options
            className={submenuOptionsClassName}
            renderItem={(props, item) => (
              <RadioItem {...props}>
                <span>{item.label}</span>
              </RadioItem>
            )}
          />
        </Submenu>
      </PlaybackRateRadioGroup.Root>
    </Menu.Root>
  )
}
