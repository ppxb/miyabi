import { captionsText } from '@videojs/core/i18n/text/menu'
import { Menu, Text as TextPrimitive } from '@videojs/react'
import { CaptionsOffIcon } from '@videojs/react/icons'
import { CaptionsRadioGroup } from '@videojs/react/ui/captions-radio-group'

import { RadioItem } from '@/components/videojs/ui/radio-item'
import {
  Submenu,
  submenuOptionsClassName,
  submenuValueClassName,
} from '@/components/videojs/ui/submenu'

export type CaptionsSubmenuProps = Omit<Menu.RootProps, 'children'>

export function CaptionsSubmenu({ ...props }: CaptionsSubmenuProps = {}) {
  return (
    <Menu.Root {...props}>
      <CaptionsRadioGroup.Root>
        <Submenu
          icon={CaptionsOffIcon}
          label={<TextPrimitive token={captionsText.key}>{captionsText.text}</TextPrimitive>}
          value={<CaptionsRadioGroup.Value className={submenuValueClassName} />}
        >
          <CaptionsRadioGroup.Options
            className={submenuOptionsClassName}
            renderItem={(props, item) => (
              <RadioItem {...props}>
                <span>{item.label}</span>
                {item.badge ? (
                  <span
                    className={
                      'rounded-media-control bg-media-accent px-1.5 text-media-xs font-semibold'
                    }
                  >
                    {item.badge}
                  </span>
                ) : null}
              </RadioItem>
            )}
          />
        </Submenu>
      </CaptionsRadioGroup.Root>
    </Menu.Root>
  )
}
