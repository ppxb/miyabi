import { LayoutGridIcon, ListIcon } from 'lucide-react'
import { cn } from 'cn'

import { Button } from '@/components/ui/button'
import { Tooltip, TooltipContent, TooltipTrigger } from '@/components/ui/tooltip'
import type { MoviesView } from './view-mode'

const VIEW_OPTIONS = [
  { value: 'grid', label: '卡片视图', Icon: LayoutGridIcon },
  { value: 'list', label: '列表视图', Icon: ListIcon }
] as const

export function MoviesViewToggle({
  value,
  onChange
}: {
  value: MoviesView
  onChange: (view: MoviesView) => void
}) {
  return (
    <div
      role="group"
      aria-label="影片展示方式"
      className="inline-flex shrink-0 items-center gap-0.5 rounded-lg border bg-muted/40 p-0.5"
    >
      {VIEW_OPTIONS.map(option => {
        const active = value === option.value
        return (
          <Tooltip key={option.value}>
            <TooltipTrigger
              render={
                <Button
                  type="button"
                  size="icon-sm"
                  variant="ghost"
                  aria-label={option.label}
                  aria-pressed={active}
                  className={cn(
                    active &&
                      'bg-background text-foreground shadow-sm hover:bg-background dark:bg-input/60 dark:hover:bg-input/60'
                  )}
                  onClick={() => onChange(option.value)}
                />
              }
            >
              <option.Icon />
            </TooltipTrigger>
            <TooltipContent side="bottom" sideOffset={8}>
              {option.label}
            </TooltipContent>
          </Tooltip>
        )
      })}
    </div>
  )
}
