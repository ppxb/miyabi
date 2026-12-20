import { createFileRoute } from '@tanstack/react-router'

import { Separator } from '@/components/ui/separator'
import { AppearanceSection } from '@/features/settings/appearance-section'
import { PrivacySection } from '@/features/settings/privacy-section'
import { SettingsCard } from '@/features/settings/shared'
import { VersionSection } from '@/features/settings/version-section'

export const Route = createFileRoute('/settings/')({
  component: SettingsGeneralPage
})

function SettingsGeneralPage() {
  return (
    <SettingsCard>
      <AppearanceSection />
      <Separator />
      <PrivacySection />
      <Separator />
      <VersionSection />
    </SettingsCard>
  )
}
