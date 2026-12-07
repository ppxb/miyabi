import { createFileRoute } from '@tanstack/react-router'

import { JavDBSection } from '@/features/settings/javdb-section'
import { SettingsCard } from '@/features/settings/shared'

export const Route = createFileRoute('/settings/javdb')({
  component: SettingsJavDBPage
})

function SettingsJavDBPage() {
  return (
    <SettingsCard>
      <JavDBSection />
    </SettingsCard>
  )
}
