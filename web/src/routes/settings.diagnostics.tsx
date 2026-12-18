import { createFileRoute } from '@tanstack/react-router'

import { Separator } from '@/components/ui/separator'
import { LogsSection } from '@/features/settings/logs-section'
import { StorageSection } from '@/features/settings/storage-section'
import { SettingsCard } from '@/features/settings/shared'

export const Route = createFileRoute('/settings/diagnostics')({
  component: SettingsDiagnosticsPage
})

function SettingsDiagnosticsPage() {
  return (
    <SettingsCard>
      <StorageSection />
      <Separator />
      <LogsSection />
    </SettingsCard>
  )
}
