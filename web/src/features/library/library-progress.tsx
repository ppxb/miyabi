import { Tooltip, TooltipContent, TooltipTrigger } from '@/components/ui/tooltip'
import { useActiveScan } from '@/features/tasks/use-active-scan'

export function LibraryProgress() {
  // Any active scan task, including a single-movie rescrape, shows as the ring.
  const { active: task } = useActiveScan()
  if (!task) return null
  const { scan } = task
  const total = scan.metadata_total
  const done = scan.metadata_completed
  const failed = scan.metadata_failed ?? 0
  const skipped = scan.directories_skipped ?? 0
  const percent =
    total > 0
      ? ((done + failed) / total) * 100
      : scan.directories_discovered > 0
        ? ((scan.directories_scanned + skipped) / scan.directories_discovered) * 100
        : task.progress
  const bounded = Math.max(0, Math.min(100, Math.round(percent)))
  const label =
    total > 0
      ? `刮削 ${done}/${total}${failed > 0 ? ` · 失败 ${failed}` : ''}`
      : `扫描中：${scan.movies} 部影片 / ${scan.files_scanned} 个文件${skipped > 0 ? ` · 跳过 ${skipped} 个已索引目录` : ''}`
  const radius = 18
  const circumference = 2 * Math.PI * radius
  const offset = circumference * (1 - bounded / 100)

  return (
    <Tooltip>
      <TooltipTrigger
        render={
          <div
            role="status"
            aria-label={label}
            className="relative inline-flex size-11 shrink-0 items-center justify-center"
          />
        }
      >
        <svg viewBox="0 0 44 44" className="size-11 -rotate-90" shapeRendering="geometricPrecision">
          <circle cx="22" cy="22" r={radius} fill="none" strokeWidth="4" className="stroke-muted" />
          <circle
            cx="22"
            cy="22"
            r={radius}
            fill="none"
            strokeWidth="4"
            strokeLinecap="round"
            strokeDasharray={circumference}
            strokeDashoffset={offset}
            className="stroke-success transition-[stroke-dashoffset] duration-500"
          />
        </svg>
        <span className="absolute text-[10px] font-medium tabular-nums">{bounded}%</span>
      </TooltipTrigger>
      <TooltipContent>{label}</TooltipContent>
    </Tooltip>
  )
}
