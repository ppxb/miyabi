import { ArrowUpRightIcon, DownloadIcon, PlayIcon } from 'lucide-react'
import { useState } from 'react'

import { OptionSelect } from '@/components/option-select'
import { Button } from '@/components/ui/button'
import {
  setWindowsExternalPlayer,
  windowsExternalPlayer,
  type WindowsExternalPlayer
} from '@/lib/external-player'
import { SettingRow, SettingsSection } from './shared'

const PLAYER_OPTIONS = [
  { value: 'MPV', label: 'MPV' },
  { value: 'PotPlayer', label: 'PotPlayer' }
] as const

function downloadScript(path: string, filename: string) {
  const link = document.createElement('a')
  link.href = path
  link.download = filename
  document.body.appendChild(link)
  link.click()
  link.remove()
}

/**
 * Outputs target for local Windows players. The browser cannot launch a local
 * executable, so the user installs a small per-user URL protocol bridge once;
 * afterwards "Play with …" on a movie card can start the chosen player together
 * with its subtitle.
 */
export function ExternalPlayerSection() {
  const [player, setPlayer] = useState<WindowsExternalPlayer>(() => windowsExternalPlayer())

  return (
    <SettingsSection icon={<PlayIcon />} title="外部播放器">
      <SettingRow
        title="Windows 默认外部播放器"
        description="卡片菜单、播放页与解码失败提示中的「使用 … 播放」会调用所选播放器"
      >
        <OptionSelect
          className="w-36"
          value={player}
          options={PLAYER_OPTIONS}
          onChange={next => {
            if (setWindowsExternalPlayer(next)) setPlayer(next)
          }}
        />
      </SettingRow>
      <SettingRow
        title="使用 MPV 播放（适用于 Windows）"
        description="安装 MPV 后，下载并运行安装脚本，即可调用本机 MPV 播放影片"
      >
        <div className="flex flex-wrap items-center gap-2">
          <Button
            variant="link"
            nativeButton={false}
            render={<a href="https://mpv.io/installation/" target="_blank" rel="noreferrer" />}
          >
            下载 MPV 播放器
            <ArrowUpRightIcon data-icon="inline-end" />
          </Button>
          <Button
            type="button"
            onClick={() => downloadScript('/api/mpv-bridge/install.ps1', 'install-mpv-bridge.ps1')}
          >
            <DownloadIcon data-icon="inline-start" />
            下载安装脚本
          </Button>
          <Button
            type="button"
            variant="outline"
            onClick={() =>
              downloadScript('/api/mpv-bridge/uninstall.ps1', 'uninstall-mpv-bridge.ps1')
            }
          >
            <DownloadIcon data-icon="inline-start" />
            下载卸载脚本
          </Button>
        </div>
      </SettingRow>
      <SettingRow
        title="使用 PotPlayer 播放（适用于 Windows）"
        description="安装 PotPlayer 后，下载并运行安装脚本，即可调用本机 PotPlayer 播放影片"
      >
        <div className="flex flex-wrap items-center gap-2">
          <Button
            variant="link"
            nativeButton={false}
            render={<a href="https://potplayer.tv/" target="_blank" rel="noreferrer" />}
          >
            下载 PotPlayer
            <ArrowUpRightIcon data-icon="inline-end" />
          </Button>
          <Button
            type="button"
            onClick={() =>
              downloadScript('/api/potplayer-bridge/install.ps1', 'install-potplayer-bridge.ps1')
            }
          >
            <DownloadIcon data-icon="inline-start" />
            下载安装脚本
          </Button>
          <Button
            type="button"
            variant="outline"
            onClick={() =>
              downloadScript(
                '/api/potplayer-bridge/uninstall.ps1',
                'uninstall-potplayer-bridge.ps1'
              )
            }
          >
            <DownloadIcon data-icon="inline-start" />
            下载卸载脚本
          </Button>
        </div>
      </SettingRow>
    </SettingsSection>
  )
}
