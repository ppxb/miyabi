import { QualityIcon } from '@videojs/react/icons'
import { TimerIcon } from 'lucide-react'
import type { ComponentProps } from 'react'

import { AudioTrackMenu } from '@/components/videojs/ui/audio-track-menu'
import { CaptionsSubmenu } from '@/components/videojs/ui/captions-submenu'
import { ChoiceSubmenu, type Choice } from '@/components/videojs/ui/choice-submenu'
import { PlaybackRateSubmenu } from '@/components/videojs/ui/playback-rate-submenu'
import { SettingsMenu } from '@/components/videojs/ui/settings-menu'

/** Choices of an app-defined settings submenu. */
export type ChoiceMenu = {
  options: Choice[]
  value: string
  onValueChange: (value: string) => void
}

export type VideoSettingsMenuProps = Omit<
  NonNullable<ComponentProps<typeof SettingsMenu>>,
  'children'
> & {
  qualityOptions: Choice[]
  qualityValue: string
  onQualityChange: (value: string) => void
  /** Shown only when the media has subtitles to shift. */
  subtitleOffsetMenu?: ChoiceMenu
}

export function VideoSettingsMenu({
  qualityOptions,
  qualityValue,
  onQualityChange,
  subtitleOffsetMenu,
  ...props
}: VideoSettingsMenuProps) {
  return (
    <SettingsMenu {...props}>
      <ChoiceSubmenu
        title="清晰度"
        icon={QualityIcon}
        fallbackLabel="原画"
        options={qualityOptions}
        value={qualityValue}
        onValueChange={onQualityChange}
      />
      <AudioTrackMenu />
      <PlaybackRateSubmenu />
      <CaptionsSubmenu />
      {subtitleOffsetMenu ? (
        <ChoiceSubmenu
          title="字幕偏移"
          icon={TimerIcon}
          fallbackLabel="不偏移"
          {...subtitleOffsetMenu}
        />
      ) : null}
    </SettingsMenu>
  )
}
