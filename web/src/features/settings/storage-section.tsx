import {
  CaptionsIcon,
  ClapperboardIcon,
  DatabaseIcon,
  FileTextIcon,
  FolderIcon,
  HardDriveIcon,
  ImageIcon,
  ImagesIcon,
  RefreshCwIcon,
  ScrollTextIcon,
  Trash2Icon,
  UsersIcon,
  type LucideIcon
} from 'lucide-react'
import { useState } from 'react'
import { toast } from 'sonner'

import { describeApiError } from '@/api/client'
import { useClearCache, useDataInfo, useRefreshDataInfo } from '@/api/data'
import { ConfirmDialog } from '@/components/confirm-dialog'
import { InlineError } from '@/components/error-state'
import { StatList } from '@/components/stat-list'
import { Button } from '@/components/ui/button'
import { Spinner } from '@/components/ui/spinner'
import { formatSize } from '@/lib/format'
import { SettingRow, SettingsLoading, SettingsSection } from './shared'

const numberFormat = new Intl.NumberFormat('zh-CN')

type CategoryMeta = { label: string; description: string; icon: LucideIcon }

const CATEGORY_META: Record<string, CategoryMeta> = {
  database: { label: '数据库', description: '媒体库索引与应用设置', icon: DatabaseIcon },
  artwork: { label: '图片缓存', description: '封面、海报与原图缓存', icon: ImageIcon },
  thumbnails: {
    label: '缩略图缓存',
    description: '列表缩略图，按 7 天或 512 MB 自动清理',
    icon: ImagesIcon
  },
  logs: { label: '运行日志', description: '当前日志与轮转备份', icon: ScrollTextIcon },
  subtitles: { label: '字幕缓存', description: '下载与预览的字幕文件', icon: CaptionsIcon },
  actors: { label: '演员头像', description: '演员头像缓存与头像索引', icon: UsersIcon },
  emby: {
    label: '媒体导出',
    description: '导出目录中的海报、NFO 与 STRM（Emby / Jellyfin 共用）',
    icon: ClapperboardIcon
  },
  other: { label: '其他文件', description: '签名密钥及其他未分类文件', icon: FolderIcon }
}

export function StorageSection() {
  const info = useDataInfo()
  const refreshInfo = useRefreshDataInfo()
  const clearCache = useClearCache()
  const [confirmOpen, setConfirmOpen] = useState(false)
  const cache = info.data?.cache
  const storage = info.data?.storage
  const categories = (storage?.categories ?? []).filter(
    category => category.size_bytes > 0 || category.file_count > 0
  )

  function openConfirmation() {
    clearCache.reset()
    setConfirmOpen(true)
  }

  function clearUnusedCache() {
    clearCache.mutate(undefined, {
      onSuccess: () => {
        setConfirmOpen(false)
        toast.success('未使用的图片缓存已清理')
      }
    })
  }

  return (
    <SettingsSection icon={<HardDriveIcon />} title="磁盘占用">
      {info.isError ? (
        <InlineError onRetry={() => void info.refetch()} retrying={info.isFetching}>
          无法读取磁盘占用统计，请稍后重试。
        </InlineError>
      ) : null}
      <SettingRow
        title="数据目录"
        description={info.data?.data_directory ?? '无法读取数据目录'}
        descriptionLoading={info.isPending}
      >
        <Button
          type="button"
          variant="outline"
          size="icon"
          title="刷新统计"
          aria-label="刷新统计"
          disabled={info.isFetching || refreshInfo.isPending || clearCache.isPending}
          onClick={() => refreshInfo.mutate()}
        >
          {info.isFetching || refreshInfo.isPending ? <Spinner /> : <RefreshCwIcon />}
        </Button>
      </SettingRow>
      {info.isPending ? (
        <SettingsLoading rows={3} />
      ) : storage ? (
        <>
          <StatList
            stats={[
              { label: '总占用', value: formatSize(storage.total_size_bytes), icon: HardDriveIcon },
              { label: '图片', value: numberFormat.format(storage.image_count), icon: ImageIcon },
              { label: 'NFO', value: numberFormat.format(storage.nfo_count), icon: FileTextIcon },
              {
                label: '字幕',
                value: numberFormat.format(storage.subtitle_count),
                icon: CaptionsIcon
              }
            ]}
          />
          {categories.length > 0 ? (
            <ul className="divide-y divide-border/60 overflow-hidden rounded-xl border bg-muted/30">
              {categories.map(category => {
                const meta = CATEGORY_META[category.kind] ?? {
                  label: category.kind,
                  description: '未分类数据',
                  icon: FolderIcon
                }
                const Icon = meta.icon
                return (
                  <li
                    key={category.kind}
                    className="flex items-center justify-between gap-4 px-3 py-2.5 sm:px-4"
                  >
                    <div className="flex min-w-0 items-center gap-3">
                      <span className="flex size-8 shrink-0 items-center justify-center rounded-lg bg-background text-muted-foreground ring-1 ring-border/60 [&_svg]:size-4">
                        <Icon aria-hidden="true" />
                      </span>
                      <div className="min-w-0">
                        <p className="text-sm font-medium">{meta.label}</p>
                        <p className="text-xs text-muted-foreground">{meta.description}</p>
                      </div>
                    </div>
                    <div className="shrink-0 text-right">
                      <p className="text-sm font-medium tabular-nums">
                        {formatSize(category.size_bytes)}
                      </p>
                      <p className="text-xs text-muted-foreground tabular-nums">
                        {numberFormat.format(category.file_count)} 个文件
                      </p>
                    </div>
                  </li>
                )
              })}
            </ul>
          ) : null}
        </>
      ) : null}
      <SettingRow
        title="图片缓存清理"
        description={
          cache
            ? `可清理 ${numberFormat.format(cache.unused_entry_count)} 个（${formatSize(cache.unused_size_bytes)}）`
            : '统计可清理的图片缓存'
        }
      >
        <Button
          type="button"
          variant="destructive"
          disabled={
            clearCache.isPending ||
            refreshInfo.isPending ||
            info.isError ||
            !cache ||
            cache.unused_entry_count === 0
          }
          onClick={openConfirmation}
        >
          {clearCache.isPending ? (
            <Spinner data-icon="inline-start" />
          ) : (
            <Trash2Icon data-icon="inline-start" />
          )}
          清理未使用缓存
        </Button>
      </SettingRow>
      <ConfirmDialog
        open={confirmOpen}
        onOpenChange={setConfirmOpen}
        title="清理未使用的图片缓存？"
        description="仅删除未被影片或未完成任务引用的图片。媒体库封面和网盘文件会保留。"
        confirmLabel="确认清理"
        pending={clearCache.isPending}
        onConfirm={clearUnusedCache}
      >
        {clearCache.error ? <InlineError>{describeApiError(clearCache.error)}</InlineError> : null}
      </ConfirmDialog>
    </SettingsSection>
  )
}
