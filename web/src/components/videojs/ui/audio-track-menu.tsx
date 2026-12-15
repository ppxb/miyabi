import { audioText } from '@videojs/core/i18n/text/menu'
import { Menu, Text as TextPrimitive } from '@videojs/react'
import { SpeechIcon } from '@videojs/react/icons'
import { AudioTrackRadioGroup } from '@videojs/react/ui/audio-track-radio-group'

import { RadioItem } from '@/components/videojs/ui/radio-item'
import {
  Submenu,
  submenuOptionsClassName,
  submenuValueClassName,
} from '@/components/videojs/ui/submenu'

export type AudioTrackMenuProps = Omit<Menu.RootProps, 'children'>

export function AudioTrackMenu({ ...props }: AudioTrackMenuProps = {}) {
  return (
    <Menu.Root {...props}>
      <AudioTrackRadioGroup.Root>
        <Submenu
          icon={SpeechIcon}
          label={<TextPrimitive token={audioText.key}>{audioText.text}</TextPrimitive>}
          value={<AudioTrackRadioGroup.Value className={submenuValueClassName} />}
        >
          <AudioTrackRadioGroup.Options
            className={submenuOptionsClassName}
            renderItem={(props, item) => (
              <RadioItem {...props}>
                <span>{item.label}</span>
              </RadioItem>
            )}
          />
        </Submenu>
      </AudioTrackRadioGroup.Root>
    </Menu.Root>
  )
}
