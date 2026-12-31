import { createFileRoute } from '@tanstack/react-router'

import { Separator } from '@/components/ui/separator'
import { BuiltinEmbySection } from '@/features/settings/builtin-emby-section'
import { EmbySection, JellyfinSection } from '@/features/settings/emby-section'
import { ExternalPlayerSection } from '@/features/settings/mpv-section'
import { ServerAddressSection } from '@/features/settings/server-address-section'
import { SettingsCard } from '@/features/settings/shared'

export const Route = createFileRoute('/settings/outputs')({
  component: SettingsOutputsPage
})

function SettingsOutputsPage() {
  return (
    <SettingsCard>
      <ServerAddressSection />
      <Separator />
      <BuiltinEmbySection />
      <Separator />
      <EmbySection />
      <Separator />
      <JellyfinSection />
      <Separator />
      <ExternalPlayerSection />
    </SettingsCard>
  )
}
