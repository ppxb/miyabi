import { useEffect, useState, type CSSProperties, type PropsWithChildren } from 'react'
import { MonitorIcon, MoonIcon, SunIcon } from 'lucide-react'

import { javdbStatusLabel, javdbStatusVariant, useJavDBStatus } from '@/api/javdb'
import { AppSidebar } from '@/components/app-sidebar'
import { SearchDialog, SearchTrigger } from '@/components/app-search'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Separator } from '@/components/ui/separator'
import { SidebarInset, SidebarProvider, SidebarTrigger } from '@/components/ui/sidebar'
import { Toaster } from '@/components/ui/sonner'
import { Tooltip, TooltipContent, TooltipTrigger } from '@/components/ui/tooltip'
import { usePlayMovie } from '@/features/library/player-dialog-lazy'
import { HeaderTaskProgress } from '@/features/tasks/header-task-progress'
import { OfflineLinkDialog } from '@/features/tasks/offline-link-dialog'
import { TaskEventsProvider } from '@/features/tasks/task-events'
import { TaskNotifications } from '@/features/tasks/task-notifications'
import { useTheme } from '@/stores/theme'

const THEME_CYCLE = ['light', 'dark', 'system'] as const
const SIDEBAR_OPEN_KEY = 'miyabi-sidebar-open'

function readSidebarOpen() {
  try {
    return localStorage.getItem(SIDEBAR_OPEN_KEY) !== 'false'
  } catch {
    return true
  }
}

export function AppShell({ children }: PropsWithChildren) {
  const [sidebarOpen, setSidebarOpen] = useState(readSidebarOpen)
  const [searchOpen, setSearchOpen] = useState(false)
  const playMovie = usePlayMovie()

  function handleSidebarOpenChange(open: boolean) {
    setSidebarOpen(open)
    try {
      localStorage.setItem(SIDEBAR_OPEN_KEY, String(open))
    } catch {
      return
    }
  }

  useEffect(() => {
    const handleKeyDown = (event: KeyboardEvent) => {
      if (!(event.metaKey || event.ctrlKey) || event.altKey || event.shiftKey) return
      if (event.key.toLowerCase() !== 'j') return
      event.preventDefault()
      setSearchOpen(true)
    }
    window.addEventListener('keydown', handleKeyDown)
    return () => window.removeEventListener('keydown', handleKeyDown)
  }, [])

  return (
    <TaskEventsProvider>
      <SidebarProvider
        open={sidebarOpen}
        onOpenChange={handleSidebarOpenChange}
        className="flex-row"
        style={{ '--sidebar-width': '272px' } as CSSProperties}
      >
        <div className="flex min-h-0 w-full flex-1">
          <AppSidebar variant="inset" collapsible="icon" />
          <SidebarInset className="peer-data-[variant=inset]:border">
            <AppHeader onOpenSearch={() => setSearchOpen(true)} />
            <div className="flex min-h-0 min-w-0 flex-1 flex-col overflow-x-hidden p-4">
              {children}
            </div>
          </SidebarInset>
        </div>
      </SidebarProvider>

      <SearchDialog open={searchOpen} onOpenChange={setSearchOpen} onPlay={playMovie} />
      <Toaster position="top-right" closeButton duration={6000} />
      <TaskNotifications />
    </TaskEventsProvider>
  )
}

function AppHeader({ onOpenSearch }: { onOpenSearch: () => void }) {
  return (
    <header className="sticky top-0 z-50 flex h-12 shrink-0 items-center gap-2 overflow-hidden rounded-t-[inherit] border-b bg-background/50 px-4 backdrop-blur-md lg:px-6">
      <div className="flex shrink-0 items-center gap-1 lg:gap-2">
        <SidebarTrigger className="-ml-1" />
        <Separator
          orientation="vertical"
          className="mx-1 data-[orientation=vertical]:h-4 data-[orientation=vertical]:self-center lg:mx-2"
        />
        <SearchTrigger onOpen={onOpenSearch} />
      </div>

      <div className="flex min-w-0 flex-1 items-center" />

      <div className="flex shrink-0 items-center gap-3">
        <HeaderTaskProgress />
        <JavDBStatusBadge />
        <OfflineLinkDialog />
        <ThemeSwitcher />
      </div>
    </header>
  )
}

function JavDBStatusBadge() {
  const status = useJavDBStatus()
  if (!status.data) return null

  const label = javdbStatusLabel(status.data)
  return (
    <Tooltip>
      <TooltipTrigger
        render={
          <span
            className="inline-flex rounded-4xl outline-hidden focus-visible:ring-2 focus-visible:ring-ring/50"
            role="status"
            aria-label={label}
            tabIndex={0}
          />
        }
      >
        <Badge variant={javdbStatusVariant(status.data)}>JavDB</Badge>
      </TooltipTrigger>
      <TooltipContent side="bottom" sideOffset={8}>
        {label}
      </TooltipContent>
    </Tooltip>
  )
}

function ThemeSwitcher() {
  const { theme, setTheme } = useTheme()
  const nextTheme = THEME_CYCLE[(THEME_CYCLE.indexOf(theme) + 1) % THEME_CYCLE.length] ?? 'system'

  return (
    <Tooltip>
      <TooltipTrigger
        render={
          <Button
            variant="outline"
            size="icon-sm"
            aria-label="切换主题"
            onClick={() => setTheme(nextTheme)}
          />
        }
      >
        {theme === 'system' ? <MonitorIcon /> : theme === 'dark' ? <SunIcon /> : <MoonIcon />}
      </TooltipTrigger>
      <TooltipContent side="bottom" sideOffset={8}>
        切换主题
      </TooltipContent>
    </Tooltip>
  )
}
