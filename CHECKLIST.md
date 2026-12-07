# Miyabi 项目审计清单（2026-12-05）

- 审计基线：当前工作区 `master`，HEAD `69d1484`；`web/dist` 为 2026-12-05 18:13 构建产物。
- 审计范围：`web/src` 全部路由、页面、共享组件；`internal/api`、`internal/image`、`internal/library`、`internal/actors`、`internal/drive`、`internal/database`、`internal/tasks` 的相关性能路径。
- 数据基线：本机媒体库 8 部影片、8 位演员、8 个文件、0 条订阅、1 条观看历史；SQLite 约 0.56MB；后端 `127.0.0.1:8080`，前端 `127.0.0.1:5173`。
- 本清单整体替换 2026-11-30 旧版；旧版中已修复或已过时的条目不再保留。
- 严重度：**P0**＝明显破坏一致性、可用性或整体性能；**P1**＝明显不协调或明显浪费；**P2**＝细节、可维护性或规模隐患。
- 条目默认 `[ ]` 未处理，已处理项标记 `[x]` 并注明日期；每条均附文件和行号证据。本地数据量很小，API 绝对耗时偏乐观，代码层面的规模风险单独标注。

---

## 0. 优先处理 Top 10

| 序 | ID | 级别 | 一句话 |
|---|---|---|---|
| 1 | FE-01 | P0 | 首屏 40 个 JS 请求/约 828KB，静态资源与 JSON 均未 gzip/brotli |
| 2 | FE-02 | P0 | 播放器 989KB 在 idle 时全站预加载，HLS 还静态打进播放器 chunk |
| 3 | FE-03 | P0 | 每张影片卡 4 层 backdrop-filter + 1 层模糊背景，首页约 144 个滤镜层 |
| 4 | FE-04 | P1 | Noto Sans SC 全量字体约 100 个分片/4.4MB，106 条 `@font-face` |
| 5 | FE-05 | P1 | 演员目录 40 张 SpotlightCard，每卡注册全局指针/滚动监听和 RAF |
| 6 | FE-06 | P1 | 演员详情一次渲染 100 张影片卡，约 3,000–4,000 个 DOM 节点 |
| 7 | BE-01 | P0 | 影片详情 10 张预览图无服务端缓存/缩放，串行实测约 6.5 秒 |
| 8 | BE-02 | P0 | `/api/image` 下载无 singleflight、无 ETag、部分路径永不缓存 |
| 9 | BE-03 | P1 | `/api/pan/accounts` 每次实时调用上游，未复用 6 小时账户状态缓存 |
| 10 | BE-05 | P1 | `movie_actors` 缺反向 `actor_id` 索引，演员列表全表扫描 |

---

## 1. UI 一致性与可用性（UI）

### UI-01｜已决策/已处理｜演员卡保留 SpotlightCard，Badge 尺寸已统一

- [x] 设计决策（2026-12-05）：演员页表达人物档案、影片页表达作品，语义不同，允许保留不同的卡片语言；SpotlightCard、5 列、姓名 24px/600、作品数 15px、`p-4` 均保留，不再要求向影片卡统一。
- [x] 已处理（2026-12-05）：删除演员卡来源 Badge 的 `px-1.5 text-[11px]` 覆盖，保留 `max-w-full`；现在继承全站默认 `h-5 px-2 text-xs`。涉及 [web/src/features/actors/actor-card.tsx](web/src/features/actors/actor-card.tsx#L47)。
- 位置：[web/src/features/actors/actor-card.tsx](web/src/features/actors/actor-card.tsx#L47)、[web/src/components/ui/badge.tsx](web/src/components/ui/badge.tsx#L7)

### UI-02｜P0｜影片详情弹窗没有可见关闭按钮

- [x] 已处理（2026-12-05）：将 `showCloseButton={false}` 改为 `showCloseButton={true}`，复用 `DialogContent` 默认的右上角关闭按钮（`Button variant="ghost" size="icon-sm"`，绝对定位 top-2/right-2）。
- 位置：[web/src/features/movie-detail/dialog.tsx](web/src/features/movie-detail/dialog.tsx#L36-L39)、[web/src/components/ui/dialog.tsx](web/src/components/ui/dialog.tsx#L73-L81)
- 备注：通用关闭按钮的屏幕阅读器文案仍是 `Close`，已记录在 UI-17 的无障碍文案项中。

### UI-03｜P1｜标题层级已调整（原 36px 页面标题与 14px section 标题断层）

- [x] 已处理（2026-12-05）：页面标题 36→30px、页面描述 16→14px；设置 section 标题 14→18px、section 描述 16→14px；Card 标题 16/500→16/600；演员详情姓名 36→30px。
- 位置：[web/src/components/page-header.tsx](web/src/components/page-header.tsx#L26-L27)、[web/src/features/settings/shared.tsx](web/src/features/settings/shared.tsx#L42-L46)、[web/src/components/ui/card.tsx](web/src/components/ui/card.tsx#L39)、[web/src/features/actors/detail-page.tsx](web/src/features/actors/detail-page.tsx#L107)
- 备注：页面级 `text-4xl` 已移除；后续新增页面继续使用 `PageHeader`，不再直接写 `text-4xl`。

### UI-04｜P1｜顶栏/内容 gutter 不一致，内容区无最大宽度，侧栏 272px 是孤立魔数

- [ ] 未处理
- 位置：[web/src/components/app-shell.tsx](web/src/components/app-shell.tsx#L48-L53)、[web/src/components/app-shell.tsx](web/src/components/app-shell.tsx#L70)、[web/src/components/app-page.tsx](web/src/components/app-page.tsx#L13)、[web/src/components/ui/sidebar.tsx](web/src/components/ui/sidebar.tsx#L24)
- 现状/影响：顶栏 `px-4 lg:px-6`（桌面 24px），内容区固定 `p-4`（16px），左边缘错位 8px；`AppPage` 只有 `w-full` 没有 `max-w`；侧栏 UI 默认 `16rem`，AppShell 内联覆盖为 `272px`。1920px 下影片卡约 384px，2560px 下约 546px。
- 建议：定义 `--page-gutter`（移动 16px、桌面 24px）由顶栏和内容区共用；内容区 `max-w-[1440px] mx-auto`；侧栏统一 256/264px token，删除内联 `--sidebar-width`。

### UI-05｜P1｜浮层圆角已统一，DropdownMenu 动画已恢复

- [x] 已处理（2026-12-05）：Dialog/Popover/Select/Tooltip/DropdownMenu/ContextMenu/Sonner 统一为 `rounded-xl`（14px，沿用现有 `--radius-xl` token）；DropdownMenuContent/SubContent 恢复 `data-open`/`data-closed` 进出场与 side slide 动画。Card 仍保留 18px，Sheet 全高抽屉不设圆角。
- 位置：[web/src/components/ui/popover.tsx](web/src/components/ui/popover.tsx#L34)、[web/src/components/ui/select.tsx](web/src/components/ui/select.tsx#L82)、[web/src/components/ui/tooltip.tsx](web/src/components/ui/tooltip.tsx#L39)、[web/src/components/ui/dropdown-menu.tsx](web/src/components/ui/dropdown-menu.tsx#L36-L43)、[web/src/components/ui/context-menu.tsx](web/src/components/ui/context-menu.tsx#L23)、[web/src/components/ui/sonner.tsx](web/src/components/ui/sonner.tsx#L32-L37)

### UI-06｜P1｜按钮高度已收敛为三档

- [x] 已处理（2026-12-05）：删除 Button 的 `xs h-6` 与 `icon-xs size-6` 两个 24px 变体；保留 `sm h-7`（28px）、`default h-8`（32px）、`lg h-9`（36px），纯图标保留 `icon-sm`/`icon`/`icon-lg` 对应三档。唯一 `size="xs"` 调用（任务“重新连接”）改为 `size="sm"`，并保留 `h-5 px-0 text-xs` 的原紧凑外观。
- 位置：[web/src/components/ui/button.tsx](web/src/components/ui/button.tsx#L21-L30)、[web/src/features/tasks/scan-progress.tsx](web/src/features/tasks/scan-progress.tsx#L30)
- 备注：按“不扩展”要求，未把所有纯图标统一到 32px，也未增加 44px 触控热区。

### UI-07｜P1｜Badge 尺寸不统一，演员卡来源标签小一档

- [x] 已处理（2026-12-05）：演员卡来源 Badge 已移除 `px-1.5 text-[11px]`，统一继承 `h-5 px-2 text-xs`；variant 的页面语义差异保留。
- 位置：[web/src/features/actors/actor-card.tsx](web/src/features/actors/actor-card.tsx#L47)、[web/src/components/ui/badge.tsx](web/src/components/ui/badge.tsx#L7)、[web/src/features/actors/detail-page.tsx](web/src/features/actors/detail-page.tsx#L117)、[web/src/components/movie/movie-badges.tsx](web/src/components/movie/movie-badges.tsx#L43-L50)
- 现状/影响：全站 Badge 基础为 `h-5 px-2 text-xs`（20px 高、12px 字）；演员卡来源 Badge 覆盖为 `px-1.5 text-[11px]`，比同页及影片卡低一档。variant 的语义差异（演员来源 `secondary`、影片来源 `frosted`、详情 `outline`）可保留，不强行跨页面统一。
- 建议：只删除演员卡上的 `px-1.5 text-[11px]`，保留 `max-w-full`；统一 h-5、px-2、12px/500。该修复与 UI-01 的剩余项是同一处改动。

### UI-08｜P1｜设置页同时存在“即时保存”和“底部保存”两套模型

- [ ] 未处理
- 位置：[web/src/features/settings/download-section.tsx](web/src/features/settings/download-section.tsx#L34-L41)、[web/src/features/settings/source-toggle-list.tsx](web/src/features/settings/source-toggle-list.tsx#L50-L54)、[web/src/features/settings/emby-section.tsx](web/src/features/settings/emby-section.tsx#L213-L235)、[web/src/features/settings/network-section.tsx](web/src/features/settings/network-section.tsx#L122-L131)
- 现状/影响：下载设置和来源开关变更即提交；Emby、网络代理必须点右下角“保存”；外观设置又是即时生效。外观相同的 `SettingRow` 行为不同，用户无法预判改动何时生效。
- 建议：全站统一一套；若保留混合，在 section 标题旁明确标注“即时保存/需保存”，并提供保存成功状态。

### UI-09｜P1｜源管理页已改为 SpotlightCard，外层 SettingsCard 保留

- [x] 已处理（2026-12-05）：保留外层 `SettingsCard` 以与其他设置 section 保持一致；`PlainSourceCard` / `PanSourceCard` 改用 `SourceSpotlight`（SpotlightCard，18px 圆角、bg-card、p-4），空态改为虚线平铺提示，不再使用内层 `Card`。
- 位置：[web/src/features/sources/sources-section.tsx](web/src/features/sources/sources-section.tsx#L208-L225)、[web/src/features/sources/sources-section.tsx](web/src/features/sources/sources-section.tsx#L235-L255)、[web/src/features/sources/sources-section.tsx](web/src/features/sources/sources-section.tsx#L282-L351)
- 备注：未改 `SettingsCard` 和路由；用户已回退 bare 方案，本次只调整源卡片与空态。

### UI-10｜P2｜骨架屏已与分页/内容规模对齐

- [x] 已处理（2026-12-05）：关注页 `MovieGridSkeleton` 传入 `SUBSCRIPTION_PAGE_SIZE`（20）；演员页骨架改用 `ACTOR_PAGE_SIZE`（40）；`SettingsLoading` 支持 `rows` 并按 `SettingRow` 形状渲染，下载 4 行、Emby 6 行、网络 2 行、任务 1 行，其余默认 3 行。
- 位置：[web/src/features/subscriptions/page.tsx](web/src/features/subscriptions/page.tsx#L54-L55)、[web/src/features/actors/catalog-page.tsx](web/src/features/actors/catalog-page.tsx#L63-L81)、[web/src/features/settings/shared.tsx](web/src/features/settings/shared.tsx#L24-L43)、[web/src/features/settings/download-section.tsx](web/src/features/settings/download-section.tsx#L51)、[web/src/features/settings/emby-section.tsx](web/src/features/settings/emby-section.tsx#L45)、[web/src/features/settings/network-section.tsx](web/src/features/settings/network-section.tsx#L34)、[web/src/features/settings/tasks-section.tsx](web/src/features/settings/tasks-section.tsx#L28)
- 备注：源管理页仍使用 `SettingsLoading` 默认 3 行（该页主体是源卡片而非 `SettingRow`），未额外新增源卡片骨架。

### UI-11｜P2｜空态/错误态规格已统一

- [x] 已处理（2026-12-05）：`EmptyState` 增加 `page`（最小 240px、居中、40px 图形）和 `inline`（无最小高度、左对齐、紧凑 emoji）两种规格；`ErrorState` 固定 page 规格；关注页的演员加载、作品流加载改为 `InlineError`；媒体库无源和关注页无关注空态增加“去源管理/去演员页”按钮；演员详情「暂无参演作品」改为 inline。
- 位置：[web/src/components/empty-state.tsx](web/src/components/empty-state.tsx#L5-L43)、[web/src/components/error-state.tsx](web/src/components/error-state.tsx#L27-L41)、[web/src/features/subscriptions/page.tsx](web/src/features/subscriptions/page.tsx#L40-L75)、[web/src/features/library/page.tsx](web/src/features/library/page.tsx#L83-L115)、[web/src/features/actors/detail-page.tsx](web/src/features/actors/detail-page.tsx#L164-L166)

### UI-12｜P2｜`PageHeader` 的 `inlineActions` 输出冲突的 flex 类

- [ ] 未处理
- 位置：[web/src/components/page-header.tsx](web/src/components/page-header.tsx#L20-L22)、[web/src/features/library/page.tsx](web/src/features/library/page.tsx#L24)、[web/src/features/history/page.tsx](web/src/features/history/page.tsx#L33)
- 现状/影响：基础类含 `flex-col`，`inlineActions` 追加 `flex-row`；`cn` 合并后 `flex-col` 被移除，移动端也被强制成横向。长标题/描述 + 进度环或“清空历史”按钮在窄屏容易挤压。
- 建议：删除布尔值，改 `layout="stacked|inline"`；移动端统一纵向，`sm` 以上再横向。

### UI-13｜P2｜分页契约已统一为 `total + page + limit`（探索页 `has_more` 例外）

- [x] 已处理（2026-12-07）：媒体库/影片、演员、观看历史、关注 feed、网盘目录的响应统一带 `total + page + limit`，前端用 `total/limit` 计算总页数并渲染数字页码；上述接口删除 `has_more`。观看历史与关注 feed 恢复同一过滤条件下的 `Count()`，历史用 `watchhistory.HasMovie()` 让 total 与列表一致。JavDB 探索页因上游 App API 不返回总数，继续返回 `{ movies, has_more }`，`ListPagination` 只在 `totalPages` 缺省时读取 `hasMore`。
- 位置：[internal/library/library.go](internal/library/library.go#L97-L103)、[internal/actors/catalog.go](internal/actors/catalog.go#L32-L85)、[internal/playback/history.go](internal/playback/history.go#L136-L150)、[internal/monitor/service.go](internal/monitor/service.go#L65-L69)、[internal/api/pan_response.go](internal/api/pan_response.go#L71-L80)、[internal/drive/account_ops.go](internal/drive/account_ops.go#L120-L132)、[web/src/components/list-pagination.tsx](web/src/components/list-pagination.tsx#L12-L80)、[web/src/features/movies/page.tsx](web/src/features/movies/page.tsx#L32-L75)、[web/src/features/actors/catalog-page.tsx](web/src/features/actors/catalog-page.tsx#L34-L101)、[web/src/features/history/page.tsx](web/src/features/history/page.tsx#L25-L71)、[web/src/features/subscriptions/page.tsx](web/src/features/subscriptions/page.tsx#L30-L95)、[web/src/features/settings/pan-directory-dialog.tsx](web/src/features/settings/pan-directory-dialog.tsx#L60-L105)、[web/src/components/app-search.tsx](web/src/components/app-search.tsx#L219-L258)
- 备注：`go test ./...`、`go vet ./internal/library ./internal/actors ./internal/playback ./internal/monitor ./internal/api ./internal/drive`、`pnpm --dir web typecheck`、`pnpm --dir web lint`、`pnpm --dir web test`（34 文件 195 测试）通过；同步更新 `library_movies.json`、`subscription_test.go`、`pan_response_test.go`。遗留：历史/关注 feed 每次列表多一次 `COUNT(*)`；total 仍是快照，offset 分页在并发增删下可能漂移；JavDB 探索页是唯一保留 `has_more` 的接口。

### UI-14｜P2｜媒体库横向 shelf 的宽度计算已与实际 gap 对齐

- [x] 已处理（2026-12-06）：滚动容器补充 `lg:gap-6`，使 `lg` 三等分与 `xl` 四等分的 calc（按 24px gap）与实际间距一致；`sm:gap-4`（16px）继续对应 `sm` 两列 calc。
- 位置：[web/src/features/library/movie-shelf-section.tsx](web/src/features/library/movie-shelf-section.tsx#L14)、[web/src/features/library/movie-shelf.tsx](web/src/features/library/movie-shelf.tsx#L115)

### UI-15｜P2｜演员详情加载/错误态恢复页内返回入口

- [x] 已处理（2026-12-06）：加载态和错误态均渲染 `PageBackButton fallback="/actors"`；`ErrorState` 增加可选 `actions`，错误态在重试按钮旁增加“返回演员列表”入口。
- 位置：[web/src/features/actors/detail-page.tsx](web/src/features/actors/detail-page.tsx#L50-L98)、[web/src/components/error-state.tsx](web/src/components/error-state.tsx#L27-L49)

### UI-16｜P2｜暗色主题下 Dialog/Sheet 遮罩过淡

- [ ] 未处理
- 位置：[web/src/components/ui/dialog.tsx](web/src/components/ui/dialog.tsx#L30)、[web/src/components/ui/sheet.tsx](web/src/components/ui/sheet.tsx#L29)
- 现状/影响：遮罩固定 `bg-black/10`，暗色背景上几乎看不出压暗，弹窗层级不明确。
- 建议：增加 `--overlay` 语义变量，Dialog/Sheet/CommandDialog 共用；建议 `bg-black/40 dark:bg-black/60`。

### UI-17｜P2｜无障碍文案与空值文案中英/符号已统一

- [x] 已处理（2026-12-06）：Spinner `aria-label` 改为“加载中”；Dialog/Sheet 关闭按钮 `sr-only` 与 DialogFooter `Close` 改为“关闭”；Breadcrumb 省略号 `More`、Sidebar toggle `Toggle Sidebar` 一并改为中文。
- [x] 空值：影片卡演员、影片详情厂牌/系列/导演、播放器厂商/系列/演员/标签统一为“暂无”；演员资料文本空值为“暂无”、身高数值空值为“—”；`data-section` 数据库数值保持“—”。
- 位置：[web/src/components/ui/spinner.tsx](web/src/components/ui/spinner.tsx#L9)、[web/src/components/ui/dialog.tsx](web/src/components/ui/dialog.tsx#L79-L112)、[web/src/components/ui/sheet.tsx](web/src/components/ui/sheet.tsx#L66)、[web/src/components/ui/breadcrumb.tsx](web/src/components/ui/breadcrumb.tsx#L87)、[web/src/components/ui/sidebar.tsx](web/src/components/ui/sidebar.tsx#L261-L276)、[web/src/features/library/movie-card.tsx](web/src/features/library/movie-card.tsx#L64)、[web/src/features/movie-detail/metadata.tsx](web/src/features/movie-detail/metadata.tsx#L23-L50)、[web/src/features/library/player-dialog.tsx](web/src/features/library/player-dialog.tsx#L444-L475)、[web/src/features/actors/detail-page.tsx](web/src/features/actors/detail-page.tsx#L34-L45)、[web/src/features/settings/data-section.tsx](web/src/features/settings/data-section.tsx#L81)

---

## 2. 前端性能（FE）

### FE-01｜P0｜首屏 40 个 JS 请求/约 828KB，静态资源与 API JSON 均未压缩

- [ ] 未处理
- 位置：[web/dist/index.html](web/dist/index.html#L33-L73)、[web/src/main.tsx](web/src/main.tsx#L6-L9)、[web/src/router.tsx](web/src/router.tsx#L3-L4)、[web/src/routeTree.gen.ts](web/src/routeTree.gen.ts#L11-L26)、[web/src/components/app-shell.tsx](web/src/components/app-shell.tsx#L4-L16)、[internal/api/router.go](internal/api/router.go#L54-L61)、[internal/api/router.go](internal/api/router.go#L214-L253)
- 现状/影响：`index.html` 有 39 个 modulepreload，加上入口共 40 个 JS 请求；入口约 502KB，预加载 JS 合计约 346KB，总计约 828KB；加上 CSS（约 285KB）首屏原始资源约 1.11MB。服务端中间件没有 gzip/br，静态文件直接 `http.FileServer`；全量资源按 gzip 实测约 352KB。
- 建议：首屏只保留必需入口；`SearchDialog`、`Toaster`、`TaskNotifications` 懒加载；路由 loader 的 API/search-schema 改动态 import；后端增加 gzip/br 中间件（仅 JSON/文本且 >1KB，跳过 SSE/图片/播放流），并设置 `Vary: Accept-Encoding`。

### FE-02｜P0｜播放器 989KB 在 idle 时全站预加载，HLS 还静态打包

- [ ] 未处理
- 位置：[web/src/components/app-shell.tsx](web/src/components/app-shell.tsx#L36-L44)、[web/src/features/library/player-dialog-lazy.tsx](web/src/features/library/player-dialog-lazy.tsx#L8-L13)、[web/src/features/library/player-dialog.tsx](web/src/features/library/player-dialog.tsx#L3-L5)、[web/src/features/library/movie-card.tsx](web/src/features/library/movie-card.tsx#L49)
- 现状/影响：`requestIdleCallback` 在 1.5–3 秒后无条件预加载播放器；每张影片卡的 `onFocus` 也会触发预加载；播放器 chunk 为 1,012,488B（约 989KB，gzip 285KB），`HlsJsVideo` 顶层静态导入。用户从不播放也会下载约 285KB gzip。
- 建议：删除全局 idle preload；只在播放按钮 `pointerenter/mousedown/click` 后加载；HLS 使用 `@videojs/react/media/lazy/hlsjs-video` 或 `React.lazy` 按需加载，MP4 走原生播放。

### FE-03｜P0｜每张影片卡 4 层 backdrop-filter + 1 层模糊背景

- [ ] 未处理
- 位置：[web/src/components/movie/movie-cover-overlay.tsx](web/src/components/movie/movie-cover-overlay.tsx#L30-L36)、[web/src/components/movie/gradual-blur.tsx](web/src/components/movie/gradual-blur.tsx#L52-L69)、[web/src/components/media-image.tsx](web/src/components/media-image.tsx#L62-L69)、[web/src/features/library/page.tsx](web/src/features/library/page.tsx#L39-L56)
- 现状/影响：`MovieCoverCaption` 传入 `layers={4}`，每层 `backdrop-filter: blur()`；`MediaImage` 又生成一份 `scale-125 blur-md` 背景。封面实际是 480×323（3:2），与卡片比例一致，这层模糊背景几乎不可见。首页三个 shelf 最多约 36 张卡，即 144 个 backdrop-filter 层 + 36 个 blur 层；NSFW 隐藏封面时这些层仍然渲染。
- 建议：网格卡改回单层 `linear-gradient`；删除 `blurredBackground`；`prefers-reduced-motion` 下禁用；首屏外卡片加 `content-visibility: auto`。

### FE-04｜P1｜Noto Sans SC 全量字体约 100 个分片、4.4MB

- [ ] 未处理
- 位置：[web/src/styles/globals.css](web/src/styles/globals.css#L4-L5)、[web/dist](web/dist)
- 现状/影响：全局 `@import '@fontsource-variable/noto-sans-sc'`；`web/dist` 实测 103 个 woff2、合计约 4.46MB；index CSS 中 106 条 `@font-face`，字体 CSS 约 107KB。中文页面通常命中多个 20–76KB 分片。
- 建议：优先使用系统 CJK 字体栈（PingFang SC/Microsoft YaHei/Noto Sans CJK SC）；或只保留 400/500/700 的少量子集；字体 CSS 独立按需加载。

### FE-05｜P1｜演员目录每卡注册全局监听/RAF

- [x] 已处理（2026-12-07）：改为模块级共享 `SpotlightManager`：全局 window 5 + document 4 个委托监听、1 个共享 IntersectionObserver、单 RAF 且只调度指针附近或仍在衰减的卡片；卡片矩形在注册/滚动/resize 后批量刷新，指针移动帧不再逐卡 `getBoundingClientRect`。保留聚光外观、press/focus/ambient/reduced-motion 行为与组件 API；“每次 render 都 wake”的 effect 改为仅在视觉参数变化时唤醒。
- 位置：[web/src/components/ui/spotlight-card.tsx](web/src/components/ui/spotlight-card.tsx#L96-L255)、[web/src/components/ui/spotlight-card.tsx](web/src/components/ui/spotlight-card.tsx#L320-L336)
- 验证：`pnpm --dir web typecheck`、`lint`、`test`（34 files/195 tests）通过。headless Edge 158 基准（40 卡、90 次 pointermove、3 次有效运行中位数；生产调用点 `proximity=0`）：监听 320→9（同口径不含新增 resize 为 320→8），IntersectionObserver 40→1，RAF 回调 1524→128（-91.6%），RAF 耗时 69.2ms→33.2ms（-52.0%），扫描期 `getBoundingClientRect` 1524→18（-98.8%）。默认 `proximity=80` 的最坏路径：RAF 回调 5157→129（-97.5%），耗时 173.7ms→40.5ms（-76.7%），矩形读取 5157→27（-99.5%）。
- 备注：`proximity=0`（生产调用点）时只有指针进入卡片才唤醒；缓存矩形在每次唤醒及注册/注销/滚动/resize 后刷新，过滤等非滚动/resize 布局位移会在下一次悬停/聚焦或指针移动时纠正。未做截图级视觉回归。前后基准脚本与 baseline 副本已归档到 backups/2026-12-07-fe05/（bench-src/、bench-prod-src/、bench-prod/），数据在 bench/results/。

### FE-06｜P1｜演员详情一次渲染 100 张影片卡

- [x] 已处理（2026-12-07）：`GET /api/actors/:key` 新增 `page`（默认 1）与 `limit`（默认 20，上限 100），`films` 返回 `total/page/limit`；前端演员详情路由增加 `page` search，复用 `ListPagination` 按 `films.limit` 计算总页数，并用后端钳制后的 `films.page` 回正越界 URL。同演员翻页保留上一页数据，跨演员不复用；演员卡与全局搜索入口显式清空 page。
- 位置：[internal/api/actors.go](internal/api/actors.go#L94-L124)、[internal/api/actors_test.go](internal/api/actors_test.go#L175-L235)、[web/src/features/actors/detail-page.tsx](web/src/features/actors/detail-page.tsx#L51-L220)、[web/src/routes/actors.$key.tsx](web/src/routes/actors.$key.tsx#L7-L38)、[web/src/api/actors.ts](web/src/api/actors.ts#L103-L118)、[web/src/api/keys.ts](web/src/api/keys.ts#L8)
- 现状/影响：后端演员详情固定 `Limit: 100`，前端 `films.movies.map` 全部渲染；每张卡都带 ContextMenu、Actions 和两个 Dialog 状态。约 3,000–4,000 个 DOM 节点、100 个右键菜单、400 层 blur。
- 建议：后端限制 20–40 并分页；或前端使用 `@tanstack/react-virtual` 窗口化；右键操作 Dialog 打开后再 lazy 挂载。
- 验证：`go test ./...` 通过；`pnpm --dir web typecheck`、`lint`、`test`（34 files/195 tests）通过。
- 备注：演员资料与作品仍由同一接口返回，翻页会重新读取资料；未做浏览器级 UI 测试，分页沿用 `ListPagination` 默认回顶。

### FE-07｜P1｜关注页最多 100 个演员头像全量请求原图、无 lazy

- [ ] 未处理
- 位置：[web/src/features/subscriptions/page.tsx](web/src/features/subscriptions/page.tsx#L16-L27)、[web/src/features/subscriptions/actor-strip.tsx](web/src/features/subscriptions/actor-strip.tsx#L45-L77)、[web/src/components/actor-avatar.tsx](web/src/components/actor-avatar.tsx#L19-L26)、[web/src/api/client.ts](web/src/api/client.ts#L60-L66)
- 现状/影响：关注页 `ACTOR_LIMIT = 100` 并一次渲染；`ActorAvatar` 没有 `width`、`loading`、`decoding`；`/api/actors/*` 直接返回原图；NSFW 模式只覆盖 `MediaImage`。本机 8 个头像实测共 828KB（均值约 103KB），100 个头像约 10MB。
- 建议：`ActorAvatar` 增加 `width={128}`、`loading="lazy"`、`decoding="async"`；只渲染视口附近 20 个；把 `nsfwMode` 接入 `ActorAvatar`；后端支持头像 `w` 参数并生成 128/256px 变体。

### FE-08｜P1｜cmdk、SearchDialog、Toaster 常驻首屏

- [ ] 未处理
- 进展（2026-12-06）：AppSidebar、ActorStrip、SubtitleDialog、PlayerDialog 的 `useScrollFade` 已移除并改用 shadcn `scroll-fade-y`/`scroll-fade-x`；ContextMenu 已改用 `@base-ui/react/context-menu`；`@animate-ui/react` 与 `motion` 依赖均已删除。剩余 `SearchDialog`/`Toaster`/`TaskNotifications` 的懒加载未处理。
- 位置：[web/src/components/app-shell.tsx](web/src/components/app-shell.tsx#L5-L16)、[web/src/components/app-search.tsx](web/src/components/app-search.tsx#L14-L22)、[web/src/components/ui/context-menu.tsx](web/src/components/ui/context-menu.tsx#L2)、[web/src/components/app-sidebar.tsx](web/src/components/app-sidebar.tsx#L18-L27)
- 现状/影响：`SearchDialog`/`Toaster`/`TaskNotifications` 在 AppShell 常驻。主包约 502KB，包含 cmdk/Base UI 等非首屏必需代码。
- 建议：`SearchDialog`/`Toaster`/`TaskNotifications` 懒加载；搜索触发 hover 时再预加载。

### FE-09｜P1｜设置→数据和任务页每 5 秒拉 500 行日志，且日志 ETag 永远失效

- [x] 已处理（2026-12-07）：`useLogs` 轮询由 5 秒改为 30 秒，并保持 React Query 默认 `refetchIntervalInBackground: false`，后台标签页不发起日志请求、恢复可见后继续；`/api/settings/logs` 加入成功访问日志的跳过名单，该接口自身不再写入 `miyabi.log`，未变化时 ETag 可正常返回 304 并跳过日志读取与响应体；失败请求仍会记录访问日志。
- 位置：[web/src/api/data.ts](web/src/api/data.ts#L31-L40)、[internal/api/logging.go](internal/api/logging.go#L15-L43)、[internal/api/data.go](internal/api/data.go#L23-L51)、[internal/logging/file.go](internal/logging/file.go#L40-L52)
- 验证：`go vet ./internal/... ./cmd/...`、`go test ./internal/... ./cmd/...` 通过；`web` 下 `npm run typecheck`、`npm run lint`、`npm test`（34 files/195 tests）通过。

### FE-10｜P1｜`defaultPreload: 'intent'` 下演员卡 hover 预取演员详情第一页

- [x] 已处理（2026-12-07）：给 `ActorCard` 的整卡 `Link` 增加 `preload={false}`，hover/focus 不再触发 `/actors/$key` 的 loader 预取，只在点击进入详情时请求。演员详情当前已分页（`ListPagination`，后端 `limit` 默认 20），原条目“100 部作品详情”的描述与现状不符，实际预取的是第一页。
- 位置：[web/src/features/actors/actor-card.tsx](web/src/features/actors/actor-card.tsx#L28-L35)、[web/src/routes/actors.$key.tsx](web/src/routes/actors.$key.tsx#L7-L15)、[web/src/features/actors/detail-page.tsx](web/src/features/actors/detail-page.tsx#L206-L211)、[internal/api/actors.go](internal/api/actors.go#L100-L103)
- 验证：`web` 下 `npm run typecheck`、`npm run lint`、`npm test` 通过。

### FE-11｜P2｜影片筛选器一次性渲染全库演员/制片商/系列

- [ ] 未处理
- 位置：[web/src/features/movies/filter-multi-select.tsx](web/src/features/movies/filter-multi-select.tsx#L44-L60)、[web/src/features/movies/filter-bar.tsx](web/src/features/movies/filter-bar.tsx#L94-L111)、[internal/library/library.go](internal/library/library.go#L890-L921)
- 现状/影响：三个 `FilterMultiSelect` 都把 API 返回的全部 distinct 名称渲染成 `CommandItem`；后端也返回全部值，无 limit。库大时一次创建数千 DOM 节点。
- 建议：服务端支持 `q/limit` 搜索，或前端只渲染前 100 项并虚拟化。

### FE-12｜P2｜`MovieShelfSection` 的 memo 被内联空数组破坏，每卡内联回调导致整页重渲染

- [x] 已处理（2026-12-07）：`LibraryMovieCard` 拆出可直调的 `LibraryMovieCardView`，用 `memo` 导出为 `LibraryMovieCard`；`onPlay` 改为 `(movieID: number) => void`，卡片激活时传 `movie.id`。媒体库、影片、观看历史、演员详情统一传稳定 `useCallback` 的 `playMovie`，shelf 与“正在观看”直接透传，不再逐卡创建闭包。媒体库页改用模块级 `EMPTY_MOVIES` 和稳定的 `retryRecent`/`retryTopRated`，`memo(MovieShelfSection)` 可命中；观看历史页用 `useMemo` 缓存 `historyToCard` 结果，`playingId` 变化不再重建卡片对象。
- 位置：[web/src/features/library/movie-card.tsx](web/src/features/library/movie-card.tsx#L28-L92)、[web/src/features/library/page.tsx](web/src/features/library/page.tsx#L24-L64)、[web/src/features/history/page.tsx](web/src/features/history/page.tsx#L33-L74)、[web/src/features/library/movie-shelf-section.tsx](web/src/features/library/movie-shelf-section.tsx#L65)、[web/src/features/library/continue-watching.tsx](web/src/features/library/continue-watching.tsx#L25)、[web/src/features/movies/page.tsx](web/src/features/movies/page.tsx#L28-L68)、[web/src/features/actors/detail-page.tsx](web/src/features/actors/detail-page.tsx#L61-L202)
- 验证：`web` 下 `npm run typecheck`、`npm run lint`、`npm test`（34 files/195 tests）通过；[web/tests/movie-detail-trigger.test.tsx](web/tests/movie-detail-trigger.test.tsx#L9) 改为调用 `LibraryMovieCardView` 并断言 `onPlay(42)`。
- 备注：未做浏览器级渲染计数基准；memo 命中依赖 TanStack Query 的 `data` 与 `refetch` 引用稳定，数据变化仍正常重渲染。`EMPTY_MOVIES` 仅作空态占位，消费方只读遍历。只读 review 未发现正确性缺陷；残余：`ContinueWatching` 在历史数据整体变化时仍会为 12 个条目重建 `movie` 对象，未变化的兄弟卡片无法跳过（非正确性问题）；`EMPTY_MOVIES` 类型仍是可变数组，当前无修改方。

### FE-13｜P2｜每张影片卡挂载两个 Dialog 和 SubtitleDialog

- [ ] 未处理
- 位置：[web/src/features/library/movie-actions.tsx](web/src/features/library/movie-actions.tsx#L20)、[web/src/features/library/movie-actions.tsx](web/src/features/library/movie-actions.tsx#L93-L143)、[web/src/features/library/movie-card.tsx](web/src/features/library/movie-card.tsx#L84)
- 现状/影响：每张 LibraryMovieCard 都渲染 `LibraryMovieActions`，其中包含字幕/离线等 Dialog 状态；20/100 张卡产生 20/100 套 Dialog 状态与 portal 组件树。
- 建议：右键菜单打开后再 lazy 挂载操作 Dialog；把共享状态提升到页面级单例。

### FE-14｜P2｜`useTasks` 在 SSE 已连接时不再强制 `refetchOnMount`

- [x] 已处理（2026-12-06）：`useTasks` 读取 `useTaskStreamConnected()`；SSE 已连接时 `refetchOnMount: false`，未连接或缺少 Provider 时保持 `always`，避免重复 GET 同时保留降级刷新。
- 位置：[web/src/api/tasks.ts](web/src/api/tasks.ts#L68-L79)、[web/src/features/tasks/task-notifications.tsx](web/src/features/tasks/task-notifications.tsx#L11-L14)

### FE-15｜P2｜首页“正在观看”取完整 20 条历史再截 12 条；窗口 focus 拉最多 5000 个已浏览 ID

- [ ] 未处理
- 位置：[web/src/features/library/continue-watching.tsx](web/src/features/library/continue-watching.tsx#L14-L17)、[web/src/api/history.ts](web/src/api/history.ts#L16)、[web/src/api/browse-history.ts](web/src/api/browse-history.ts#L23-L38)
- 现状/影响：`useHistory(1)` 固定 20 条，前端过滤/截断到 12；已浏览列表 `refetchOnWindowFocus: true`，最多返回 5000 个 ID。
- 建议：提供 `limit=12` 的专用接口或服务端过滤；已浏览列表去掉窗口聚焦刷新或改为 5 分钟后刷新。

### FE-16｜P2｜进度条用 width 动画，固定 header 叠加 backdrop-blur

- [ ] 未处理
- 位置：[web/src/components/ui/progress.tsx](web/src/components/ui/progress.tsx#L25-L38)、[web/src/components/app-shell.tsx](web/src/components/app-shell.tsx#L70)
- 现状/影响：Progress 使用 `transition-all` 改 width；固定 header 带 `backdrop-blur-md`，滚动时持续合成。和卡片 blur 叠加时 GPU 压力更大。
- 建议：改为 `transform: scaleX()` + `transition-transform`；header 改不透明背景，或只在桌面端启用 blur。

---

## 3. 后端与 API 性能（BE）

### BE-01｜P0｜影片详情预览图无服务端缓存/缩放，10 张串行约 6.5 秒

- [x] 已处理（2026-12-07）：预览接口支持 `w=320|480`（其他值 400），`thumb=1` 先切换为上游缩略图；沿用 `image.Cache.Thumbnail` 的磁盘缓存（与 BE-09 的 7 天/512MiB 清理共用），singleflight 按 `provider+url+width` 合并并发，响应体 SHA-256 生成 ETag 并处理 `If-None-Match`/304；不传 `w` 仍返回原图以兼容旧调用。前端预览网格与查看器缩略图条请求 320px，全屏查看保持原图；`imageURL` 为预览 URL（含 `?v=...&thumb=1`）追加 `w`。涉及 [internal/api/movie.go](internal/api/movie.go#L154-L222)、[internal/api/router.go](internal/api/router.go)、[web/src/api/client.ts](web/src/api/client.ts#L60-L75)、[web/src/features/movie-detail/previews.tsx](web/src/features/movie-detail/previews.tsx#L34)、[web/src/features/movie-detail/preview-viewer.tsx](web/src/features/movie-detail/preview-viewer.tsx#L132)。
- 测试：`go test ./internal/api/` 覆盖非法宽度 400、320 缩放与磁盘命中、`thumb=1&w=320` 取缩略图、320/480 缓存隔离、缩放与原图两条路径的 ETag/304；`go vet ./...`、`go test ./...`、`pnpm --dir web typecheck/lint/test`（195 项）全部通过。
- 遗留：singleflight 使用 `context.WithoutCancel` 防止首个请求取消连带其他等待者，但上游若长时间不返回会占用该次共享取图直到上游结束。

### BE-02｜P0｜`/api/image` 下载无 singleflight、无 ETag、部分路径永不缓存

- [x] 已处理（2026-12-07）：`image.Cache.Thumbnail` 统一缓存所有路径（`width<=0` 原图、源图窄于请求宽度的未缩放图），key 仍为 `thumbnail:v1:<width>:<source>`；按同一 key 做 singleflight 合并并发取图（`context.WithoutCancel` 防止首个调用取消连带其他等待者）；`KindNotFound`/`KindUpstream` 失败进入 30 秒内存负缓存（上限 256，插入前清理过期），其他错误立即重试；无法解码的上游响应（错误页、截断图）不落盘，避免污染 7 天磁盘缓存。`/api/image` 增加响应体 SHA-256 ETag 与 `If-None-Match`/304，`Cache-Control` 改为 `private, max-age=86400`。涉及 [internal/image/cache.go](internal/image/cache.go#L222-L335)、[internal/image/resize.go](internal/image/resize.go#L9-L27)、[internal/api/discover.go](internal/api/discover.go#L174-L194)。
- 测试：`internal/image` 覆盖并发取图合并、窄图/无宽度原图落盘、不可解码响应跳过缓存、404/502 负缓存、未分类错误重试；`internal/api` 覆盖 ETag/304、原图缓存、404 负缓存；`go vet ./...`、`go test ./...` 全部通过。
- 遗留：singleflight 与负缓存只按 `(url,width)` 共享，不区分调用入口（`/api/image` 与预览使用不同 fetch 实现），同一 URL 经两个入口请求时一方的 404/502 会在 30 秒内影响另一方；原图与缩略图共用 512MiB/7 天的清理预算，原图落盘较多时可能加速淘汰缩略图。

### BE-03｜P1｜`/api/pan/accounts` 每次实时调用上游，未复用已有 6 小时缓存

- [x] 已处理（2026-12-07）：`Accounts` 在读取账号列表前捕获缓存 generation；命中 6 小时 `accountStatusTTL` 缓存时直接返回，不再调用上游；过期条目先返回旧状态并触发后台刷新（复用 `accountRefresh` singleflight，key 为 `status:<accountID>`，`StartWork` 纳入 `Drive.Close` 等待，45 秒超时）；冷启动或无缓存时保留原有同步 token 刷新与 `client.Account` 路径，成功后写回缓存。挂载变更与账号删除仍通过 `invalidateAccountStatus` 主动失效，列表读取前捕获 generation 可防止旧行快照覆盖并发失效。涉及 [internal/drive/accounts.go](internal/drive/accounts.go#L272-L322)、[internal/drive/account_ops.go](internal/drive/account_ops.go#L59-L118)。
- 测试：新增 `TestAccountsReusesCachedStatus`（6 小时内仅一次 provider 调用）、`TestAccountsServesStaleStatusWhileRefreshing`（过期先返回 v1，后台刷新后返回 v2）；`go vet ./...`、`go test ./...` 通过，drive 相关测试重复 5 次通过。
- 遗留：后台刷新失败时，后续每个列表请求仍会各自触发一次重试（仅并发请求被 singleflight 合并），没有失败退避；缓存 TTL 内 provider 侧的非挂载状态变化只能等 6 小时后刷新。

### BE-04｜P1｜SQLite 未设置 `MaxOpenConns`，连接数无上限

- [x] 已处理（2026-12-07）：连接池增加 `SetMaxOpenConns(8)`、`SetConnMaxLifetime(time.Hour)`，`SetMaxIdleConns(8)` 与 `SetConnMaxIdleTime(0)` 保持不变；WAL 下读并发、单写者，连接数有界后 busy_timeout 等待可控，同时保留热连接池。涉及 [internal/database/sqlite.go](internal/database/sqlite.go#L34-L46)。
- 测试：新增 `TestSQLiteBoundsConnectionPool` 断言 `Stats().MaxOpenConnections == 8`；`go vet ./...`、`go test ./...` 通过。
- 遗留：未实现“写任务单独连接/队列、读写连接分离”；当前仍为单一 ent client 共享池，写事务继续通过 `_txlock=immediate` + 5 秒 busy_timeout 串行，若后续扫描并发度提升再评估独立写连接或队列。

### BE-05｜P1｜`movie_actors` 缺反向 `actor_id` 索引，演员列表全表扫描

- [x] 已处理（2026-12-07）：启动迁移新增 `movie_actors(actor_id, movie_id)` 反向复合索引（`CREATE INDEX IF NOT EXISTS movie_actors_actor_id`），覆盖演员侧 JOIN 与 `COUNT(DISTINCT movie_id)`，并加速按 actor 级联删除时的引用查找；ent 只为 M2M 联表生成 `(movie_id, actor_id)` 主键，edge 上无法声明索引，故沿用启动时原生 SQL 迁移模式。涉及 [internal/database/movie_actor_index.go](internal/database/movie_actor_index.go)、[internal/database/sqlite.go](internal/database/sqlite.go#L74-L82)。
- 测试：新增 `TestMovieActorReverseIndex`，用实际 `movieCounts` 查询做 `EXPLAIN QUERY PLAN`，断言使用 `movie_actors_actor_id` 且不再全表 `SCAN movie_actors`；`go vet ./...`、`go test ./...` 通过。
- 遗留：索引在首次升级启动时构建，大库会一次性占用启动时间；测试数据量小，未用生产规模数据做压测。

### BE-06｜P1｜媒体库每次全表 `Count` + `OFFSET` 分页，count 缓存仅 10 秒/64 个 key

- [x] 已处理（2026-12-07）：按“仅缓存优化”范围保留页码翻页与 OFFSET。`listingCountTTL` 10 秒→1 分钟（任务版本变化仍立即失效）；`cachedListingCount` 按 `(key, version)` 用 singleflight 合并并发 Count，共享查询使用 `context.WithoutCancel`，避免首个请求取消连带其他等待者；缓存满 64 个 key 时先清理过期项，再逐个淘汰最早过期项，不再整表清空；写入前复核任务版本以减少旧版本计数写入。涉及 [internal/library/library.go](internal/library/library.go#L42-L50)、[internal/library/library.go](internal/library/library.go#L554-L617)、[internal/library/library_test.go](internal/library/library_test.go#L205-L292)。
- 测试：新增 `TestLibraryListingCountCacheEvictsInsteadOfClearing`（满 64 个只淘汰最旧一条并保留其余）、`TestLibraryListingCountMergesConcurrentMisses`（并发 miss 只执行一次 Count）；`go vet ./...`、`go test ./...` 通过，相关测试重复 10 次通过。
- 遗留：深页 OFFSET 与首次/过期时的全表 Count 未改（keyset 需改为游标/上下页并调整前端 URL 状态，已确认不在本次范围）；共享 Count 使用 `WithoutCancel` 且无独立超时，DB 查询卡住时同 key 的等待者需等其结束；版本复核与写入非原子，旧版本条目可能短暂占用一个缓存槽，但读取方按当前版本比对，不会返回错误 total。

### BE-07｜P1｜`/api/library/filter-options` 每次 3 个 DISTINCT 全量查询且无缓存

- [x] 已处理（2026-12-07）：`FilterOptions` 增加单条内存缓存（TTL 10 分钟，按 sources scope 区分），复用 `tasks.Version()` 在任务活动（云扫描逐页索引、刮削发布、手动操作等）后立即失效；查询失败不缓存。查询逻辑抽到 `loadFilterOptions`，3 个 DISTINCT 查询原样保留。`actor_profiles(name,id)` 索引已由 BE-12 补上。
- 位置：[internal/library/library.go](internal/library/library.go#L42-L64)、[internal/library/library.go](internal/library/library.go#L121-L143)、[internal/library/library.go](internal/library/library.go#L902-L965)、[internal/library/library_test.go](internal/library/library_test.go#L602-L649)、[internal/ent/schema/actorprofile.go](internal/ent/schema/actorprofile.go#L63-L68)
- 备注：`go test ./...`、`go vet ./internal/library/...`、`go build ./...` 通过；新增测试先直接写库验证缓存命中，再 `NotifyLibraryChanged` 验证立即刷新。遗留：本地/Emby 扫描执行过程中不会逐批 bump version，过滤器选项最多滞后到扫描结束或 TTL（10 分钟）后自愈；单条缓存只保留最近一次 scope，source 频繁切换时会重查；未改 keyset 分页或独立 filter 值表。

### BE-08｜P1｜演员头像原图直出，无服务端缩放和 ETag

- [x] 已处理（2026-12-07）：头像接口支持 `?w=128|256`，服务端按比例缩放（透明底合成白色）并缓存为 `data/actors/<sha1>-w<width>-v1.jpg`；命中变体缓存时不再读取原图或回源。响应新增内容 sha256 `ETag`，支持 `If-None-Match`（弱比较、多值、`*`）返回 304。前端 `ActorAvatar` 请求 128px 变体并 `loading="lazy"`。
- 位置：[internal/actors/images.go](internal/actors/images.go#L171-L287)、[internal/actors/images_variant_test.go](internal/actors/images_variant_test.go#L35-L120)、[internal/api/actors.go](internal/api/actors.go#L133-L197)、[internal/api/actors_test.go](internal/api/actors_test.go#L34-L126)、[web/src/api/client.ts](web/src/api/client.ts#L61-L70)、[web/src/components/actor-avatar.tsx](web/src/components/actor-avatar.tsx#L18-L30)、[web/tests/image-url.test.ts](web/tests/image-url.test.ts#L1-L10)
- 备注：`go test ./internal/actors ./internal/api ./internal/emby -count=1`、`go vet ./internal/actors ./internal/api`、`go build ./...` 通过；`pnpm --dir web typecheck`、`lint`、`test`（34 文件 194 测试）通过。新增测试覆盖缩放比例、小图不放大、变体独立缓存（删除原图后仍命中）、`w` 只允许 128/256、ETag 弱比较/逗号多值/多行头/304、前端头像 URL 宽度拼接。遗留：变体文件无 TTL/容量清理（与原有原图缓存一致）；非法 `w` 返回 400。Emby 同步复用 256px 变体（Web 头像为 128px）。

### BE-09｜P1｜图片缓存无 TTL/容量上限，清理未使用缓存会删掉 `/api/image` 缩略图

- [x] 已处理（2026-12-07）：缩略图移入 `data/images/thumbnails/` 独立 namespace，artwork 的 `Stats`/`Prune` 只扫描顶层目录，不再删除缩略图；缩略图写入后惰性清理（最多每小时一次），删除超过 7 天的条目，并在总大小超过 512 MiB 时从最旧开始淘汰。artwork 仍只按引用保留。
- 位置：[internal/image/cache.go](internal/image/cache.go#L27-L53)、[internal/image/cache.go](internal/image/cache.go#L264-L300)、[internal/image/maintenance.go](internal/image/maintenance.go#L15-L20)、[internal/image/maintenance.go](internal/image/maintenance.go#L79-L153)、[internal/image/cache_test.go](internal/image/cache_test.go#L191-L282)、[internal/image/maintenance_test.go](internal/image/maintenance_test.go#L105-L222)
- 备注：`go test ./...`、`go vet ./internal/image`、`go build ./...` 通过；新增测试覆盖 Prune 不删缩略图、Stats 不计缩略图、TTL 过期淘汰、容量超限淘汰顺序、sweep 触发节流。遗留：artwork 目录仍无硬容量上限（引用型用户数据，硬删会破坏封面）；维护页缓存统计只反映 artwork，不含缩略图；缩略图清理在写入请求路径上同步执行（每小时最多一次）。

### BE-10｜P2｜扫描 checkpoint 每 25 个目录重写完整 JSON payload

- [x] 已处理（2026-12-07）：checkpoint 从 `ScanPayload` 拆到独立 `scan_checkpoints` 表（`task_id` 唯一、随 Task 级联删除），目录队列 gzip 压缩；`SaveScanCheckpoint` 在同一事务写入进度 payload 与 checkpoint，`FinishScanTraversal` 在同一事务切到 reconciling 并删除 checkpoint；全新扫描、模式切换或遍历完成后清理旧行；`ScanPayload.Checkpoint` 字段移除，任务列表不再解码大字段。
- 位置：[internal/library/scan/checkpoint.go](internal/library/scan/checkpoint.go#L20-L145)、[internal/library/scan/walker.go](internal/library/scan/walker.go#L99)、[internal/library/scan/walker.go](internal/library/scan/walker.go#L268)、[internal/library/scan/walker.go](internal/library/scan/walker.go#L412)、[internal/library/scan/catalog.go](internal/library/scan/catalog.go#L29-L82)、[internal/ent/schema/scancheckpoint.go](internal/ent/schema/scancheckpoint.go#L1-L31)、[internal/ent/schema/task.go](internal/ent/schema/task.go#L43-L48)、[internal/domain/scan.go](internal/domain/scan.go#L1-L36)
- 备注：`go test ./...`、`go vet ./internal/library/... ./internal/database ./internal/domain ./internal/ent/...`、`go build ./...` 通过；新增/更新测试覆盖 gzip 损坏回退、暂停/恢复计数器一致、chunk 中断不重复计数、全量扫描丢弃旧 checkpoint、`RetryTask` 保留 checkpoint 行、Task 删除级联。遗留：升级前已中断任务的旧 payload 内 `checkpoint` 字段会被忽略并从根目录重扫（不丢数据，仅多扫一次）；checkpoint 仍每 25 个目录写一次（已压缩并独立于任务行）。

### BE-11｜P2｜历史接口每次全表 `Count` + `OFFSET`

- [x] 已处理（2026-12-07，统一分页方案）：按用户要求恢复显式分页，`History` 对 `watchhistory.HasMovie()` 的同一过滤条件先 `Count()`，再以 `Limit(HistoryPageSize)` 取页，响应改为 `{ items, total, page, limit }`；前端按 `total/limit` 计算总页数，历史路由用 totalPages 判断越界并重定向到第 1 页。此前“多取一行 + has_more、无 total”的方案已撤销。
- 位置：[internal/playback/history.go](internal/playback/history.go#L136-L150)、[internal/domain/playback.go](internal/domain/playback.go#L53-L58)、[internal/playback/history_test.go](internal/playback/history_test.go#L106-L142)、[web/src/api/history.ts](web/src/api/history.ts#L33-L38)、[web/src/features/history/page.tsx](web/src/features/history/page.tsx#L25-L74)、[web/src/routes/history.tsx](web/src/routes/history.tsx#L20-L27)
- 备注：测试覆盖 21 条历史（第 1 页 20 条、第 2 页 1 条，两页 total 均为 21）及删除最新影片后 total 收缩为 20；`go test ./...`、`go vet ./internal/playback`、`pnpm --dir web typecheck`、`pnpm --dir web lint`、`pnpm --dir web test`（34 文件 195 测试）通过。遗留：深页 `OFFSET` 未改 keyset 分页；每次列表多一次 `COUNT(*)`；total 与列表分两次查询，并发变化时可能短暂不一致（已用 `HasMovie()` 对齐孤儿历史记录）。

### BE-12｜P2｜订阅 feed 缺 `(kind, release_date, id)` 索引，演员搜索/排序无索引

- [x] 已处理（2026-12-07，索引部分）：`Subscription` 增加 `(kind, release_date, id)` 与 `(origin_id, release_date, id)`；`ActorProfile` 增加 `(name, id)`。已重新生成 `internal/ent/migrate/schema.go`，启动时 `Schema.Create` 自动创建。
- [ ] 未处理：演员模糊搜索仍使用 `MatchKeyContains`/`NormalizedContains` 的 `%q%` 匹配，B-Tree 索引无法生效，需 FTS5 或前缀索引。
- 位置：[internal/ent/schema/subscription.go](internal/ent/schema/subscription.go#L62-L70)、[internal/ent/schema/actorprofile.go](internal/ent/schema/actorprofile.go#L63-L68)、[internal/ent/migrate/schema.go](internal/ent/migrate/schema.go#L133-L142)、[internal/monitor/service.go](internal/monitor/service.go#L217-L235)、[internal/actors/catalog.go](internal/actors/catalog.go#L40-L69)
- 备注：`go test ./internal/monitor ./internal/actors ./internal/library ./internal/database ./internal/app`、`go vet ./internal/monitor ./internal/actors ./internal/ent/...`、`go build ./...` 通过；未新增查询计划测试；FTS5/前缀搜索保留为后续项。

### BE-13｜P2｜发现页缓存过期同步阻塞，无 stale-while-revalidate

- [x] 已处理（2026-12-07）：`responseCache.get` 对过期条目改为 stale-while-revalidate：保留旧值并立即返回，同一 key 只启动一次后台刷新；刷新成功时原地更新 LRU 条目，失败后继续返回 stale 并对该 key 退避 5 秒再重试。冷未命中仍同步加载，`RefreshCatalogueDetail` 依旧先 invalidate 再强制刷新。
- 位置：[internal/catalogue/cache.go](internal/catalogue/cache.go#L15-L139)、[internal/catalogue/cache_test.go](internal/catalogue/cache_test.go)、[internal/catalogue/magnets_cache_test.go](internal/catalogue/magnets_cache_test.go)
- 备注：`go test ./internal/catalogue ./internal/api ./internal/app`、`go vet ./internal/catalogue`、`go build ./...` 通过；只读 review 未发现竞争、错值或 waiter/pending 计数问题。未做“热门列表启动预取”：会增加每次启动的 JavDB 请求，且不解决过期阻塞；遗留：invalidate/reset 不取消在途 load（原有语义，旧结果不会写回），上游持续失败时 stale 无最大陈旧上限（每 5 秒最多重试一次）。

### BE-14｜P2｜图片密集页面访问日志同步写同一文件

- [x] 已处理（2026-12-07）：新增 `skipSuccessfulImageRequests`，对 `/api/image`、`/api/library/artwork/:key`、`/api/actors/:key/avatar` 的成功响应（<400 且无 `c.Errors`）跳过访问日志，失败仍照常记录；`logging.Writer` 改为 256 条有界队列 + 后台单协程写入，`Close` 先排空队列再关闭文件，请求路径不再同步等待磁盘 I/O。
- 位置：[internal/api/logging.go](internal/api/logging.go#L15-L43)、[internal/logging/file.go](internal/logging/file.go#L13-L136)、[internal/logging/file_test.go](internal/logging/file_test.go)
- 备注：新增测试覆盖关闭排空、关闭后写入、并发写入、rotate 与图片过滤；`go test ./internal/logging ./internal/api`、`go vet ./internal/logging ./internal/api`、`go build ./...` 通过；`-race` 因环境缺少 gcc 未执行。只读 review 未发现竞争/死锁；遗留风险：队列满时 `Write` 阻塞形成背压（上限 256 条），进程被强杀时队列内记录会丢失，rotate 在 Windows 上有读句柄时可能因共享冲突失败（原有风险，未扩大修复）。

### BE-15｜P2｜播放控制接口与 HLS 分片已分别设置缓存策略

- [x] 已处理（2026-12-06）：`/play` 组不再统一 `noStore()`；`/play/start`、`/play/qualities`、`/play/:id` DELETE、`/play/progress` 单独保留 `no-store`。`playStreamHandler` 对播放列表和直链 302 使用 `no-store`，对 HLS 分片使用 `private, max-age=60`，并透传 `ETag`/`Last-Modified`。
- 位置：[internal/api/router.go](internal/api/router.go#L151-L157)、[internal/api/playback.go](internal/api/playback.go#L92-L127)

### BE-16｜P2｜`/api/library/pending` 计数已加服务端缓存

- [x] 已处理（2026-12-06）：`PendingCount` 复用 `cachedListingCount`，缓存 key 包含来源范围，TTL 30 秒；`tasks.Version()` 变化时立即失效。前端 `useLibraryPending` 的 `staleTime` 同步改为 30 秒。
- 位置：[internal/library/library.go](internal/library/library.go#L42-L48)、[internal/library/library.go](internal/library/library.go#L382-L397)、[internal/library/library.go](internal/library/library.go#L536-L558)、[web/src/api/library.ts](web/src/api/library.ts#L200-L205)

### BE-17｜P2｜演员别名回填与身份合并已移至启动后后台任务

- [x] 已处理（2026-12-06）：`app.New` 不再同步调用 `BackfillActorAliases`/`ReconcileIdentities`；`Run` 在 HTTP server 启动后通过 `workers` 启动 `runActorIdentityMaintenance`，依次执行回填与合并，并用 `duration` 记录耗时。`BackfillActorAliases` 原有一次性设置标记保留。
- 位置：[internal/app/app.go](internal/app/app.go#L300-L405)、[internal/database/sqlite.go](internal/database/sqlite.go#L58-L73)

### BE-18｜P2｜`/api/image` 接受任意 HTTPS URL，缓存 key 含完整 URL

- [ ] 未处理
- 位置：[internal/javdb/media.go](internal/javdb/media.go#L31-L35)、[internal/image/cache.go](internal/image/cache.go#L250-L253)
- 现状/影响：只校验 https 且 host 非空，无域名白名单；缓存 key 以完整 source 字符串做 SHA-256；认证用户可让服务端代理任意 HTTPS 图片并写盘，带随机 query 的 URL 会产生无限缓存项。
- 建议：域名白名单；缓存 key 规范化为 `host+path+width`；限制全局缓存条数和大小。

---

## 4. 已复核正常的部分

- `internal/library/library.go` 的 `markFileFlags`、`markWatchState` 都是按页批量查询，没有 N+1。
- `internal/api/router.go` 对 hashed frontend asset 设置了 `public, max-age=31536000, immutable`；`/api/library/artwork` 也是 immutable。
- 播放链路没有整文件缓冲：直链 mp4 返回 302，HLS playlist 最多读 2MB，分片用 `io.Copy` 流式转发并透传 `Range`/`If-Range`。
- 任务 SSE 有 300ms 合并；空闲 `/api/tasks` 约 549B、1–3ms；任务 worker 用唤醒 channel + retry 到期时间等待，没有轮询风暴。
- SQLite 已开启 WAL、`busy_timeout(5000)`、`foreign_keys` 和 `_txlock=immediate`，`synchronous=NORMAL` 合理。
- `image.Cache.write` 有写入 singleflight；图片 artwork 首次 114ms、二次 37ms，缓存头正确。
- zustand 只存 UI 偏好，使用单字段 selector；列表页都按 20–40 条分页，当前数据量不需要虚拟化（演员详情 100 条除外）。

---

## 5. 统一规范建议

### 5.1 标题与字号

- 页面标题：桌面 30px/700、移动 28px/700，行高 1.2，标题—描述间距 8px。
- 页面描述：14px/400，`text-muted-foreground`，行高 1.6。
- section 标题：18px/600；Card 标题 16px/600；表单字段 14px/500；正文 14px；辅助信息 13px；caption 12px。
- 详情页：hero 标题 24–28px/700；section 18–20px/600；禁止页面直接写 `text-4xl`。

### 5.2 间距与容器

- 4px 基准；页面横向 gutter：移动 16px、桌面 24px，顶栏/内容区共用。
- 页面 section 间距 24px；大详情区块 32px；Card 内边距 16px；密集列表 12px；grid gap 12/16/24 三档。
- 侧栏统一 256/264px token；内容区 `max-w-[1440px] mx-auto`。
- `AppPage` 成为唯一页面骨架，页面不允许自定义根级 `p-*`/`gap-*`。

### 5.3 栅格与卡片

- 共用 `ContentGrid`：基础 1 列 → sm 2 列 → lg 3 列 → xl 4 列；演员 5 列只在 2xl 出现。
- 使用容器查询（项目已有 `@container` 能力）而不是纯 viewport 断点，避免侧栏折叠后列数不响应。
- 统一 Card：圆角 18px、`ring-1 ring-foreground/10`、无额外阴影、`bg-card`。
- 交互卡统一 hover：`ring-foreground/20` + `bg-card/95` + 200ms；所有可点击卡统一 `focus-visible:ring-2 focus-visible:ring-ring`。
- 影片封面比例固定 3:2；演员卡头像 64px、姓名 18/600、作品数 13px、内边距 12px。

### 5.4 按钮、徽章、筛选栏

- 按钮只保留三档：28px 密集工具条、32px 默认、36px 页面主操作；纯图标 32px，触控热区 44px。
- 圆角统一 10px；图标 16px；禁止文字按钮 h-6 和页面返回 h-9。
- Badge 统一 h-5、px-2、12px/500、胶囊圆角；语义固定：来源 `secondary`、成功 `success`、媒体库 `library`、下载中 `downloading`、元数据 `outline`、封面浮层 `frosted`。
- 筛选栏抽 `FilterBar`：搜索固定 240px，Select/多选固定 144px，gap 8px，控件 32px 高，图标 16px；移动端搜索整行，其余两列等宽。

### 5.5 空态、加载态、错误态

- `EmptyState` 分 `page`（最小 240px、居中、40px 图形、14px 标题）和 `inline`（无最小高度、左对齐、16px 图标）。
- 页面级不可用用 `ErrorState`（可带图标和重试）；模块失败用 `InlineError`，保留页面其余内容。
- 骨架按真实内容结构渲染：列表用 PAGE_SIZE 或首屏可见行数；设置页按 SettingRow 形状渲染 3–7 行。
- 空态优先提供下一步 action；文案中的路径应可点击。

### 5.6 设置页

- 每个 section 标题 18px/600，与字段标题拉开层级；每个设置子页只保留一个外层 Card。
- 保存策略二选一：全站表单统一底部保存，或统一即时保存并显示「已保存」状态；混合必须在 section 级明确标注。
- 保存按钮固定 section 右下；移动端占满整行；测试连接等次操作保持 outline。

---

## 6. 建议整改顺序

### 第一梯队：先消掉最明显的观感与卡顿（1–2 天）

1. 删除网格卡的 `GradualBlur` 与 `blurredBackground`，改回单层渐变；预计首页 144 层 backdrop-filter 直接降到 0。
2. 删除播放器全局 idle preload，只在播放意图触发时加载；非播放页面少下载约 285KB gzip。
3. 加 gzip/brotli：首屏 1.11MB 原始资源可降到约 352KB；同时覆盖 JSON。
4. 新增预览图缓存 + `/api/image` singleflight/ETag/统一尺寸缓存；详情预览从约 6.5s 降到缓存热加载 <0.5s。
5. 收敛演员卡：回退到紧凑行卡片或统一 18px 姓名/13px 副文本/32px 头像；演员详情 100 张卡改为 20–40 张分页。

### 第二梯队：建立统一设计规范（2–4 天）

- 按第 5 节落地标题、间距、栅格、圆角、按钮、Badge、空态、设置页规范。
- 先改全局组件与 `PageHeader`/`Card`/`Button`/`Badge`，再逐页删除调用点覆盖。
- 同步修复 UI-04、UI-07、UI-08。

### 第三梯队：大库扩展性（3–5 天）

- SQLite `MaxOpenConns`、`movie_actors(actor_id, movie_id)`、订阅/演员索引。
- 媒体库/历史 keyset 分页、filter-options 缓存、图片缓存容量上限。
- `pan/accounts` 复用状态缓存；日志轮询降频并排除自身访问日志。
- 任务 checkpoint 拆列，避免扫描期间大 JSON 反复写入与解码。

---

## 7. 审计边界与说明

- 本清单为审计结果；已处理项在各条目标注，其余修复项仍待执行。
- 本机媒体库只有 8 部影片、8 位演员、8 个文件，API 绝对耗时不能代表真实大库；涉及大库的结论已标为“规模风险”。
- 前端构建产物体积来自当前 `web/dist`；源码改动后需重新构建再复核体积。
- 旧版 CHECKLIST 已备份到 `backups/checklist-replace-20261205-202810/CHECKLIST.md`。
