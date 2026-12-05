# Miyabi 项目审计清单（2026-12-05）

- 审计基线：当前工作区 `master`，HEAD `69d1484`；`web/dist` 为 2026-12-05 18:13 构建产物。
- 审计范围：`web/src` 全部路由、页面、共享组件；`internal/api`、`internal/image`、`internal/library`、`internal/actors`、`internal/drive`、`internal/database`、`internal/tasks` 的相关性能路径。
- 数据基线：本机媒体库 8 部影片、8 位演员、8 个文件、0 条订阅、1 条观看历史；SQLite 约 0.56MB；后端 `127.0.0.1:8080`，前端 `127.0.0.1:5173`。
- 本清单整体替换 2026-11-30 旧版；旧版中已修复或已过时的条目不再保留。
- 严重度：**P0**＝明显破坏一致性、可用性或整体性能；**P1**＝明显不协调或明显浪费；**P2**＝细节、可维护性或规模隐患。
- 所有条目默认 `[ ]` 未处理；每条均附文件和行号证据。本地数据量很小，API 绝对耗时偏乐观，代码层面的规模风险单独标注。

---

## 0. 优先处理 Top 12

| 序 | ID | 级别 | 一句话 |
|---|---|---|---|
| 1 | UI-01 | P0 | 演员卡与影片卡是两套设计语言，5 列/24px 姓名/Spotlight 与 4 列/14px 标题/扁平卡片冲突 |
| 2 | UI-02 | P0 | 影片详情弹窗没有可见关闭按钮，移动端只能靠 Esc 或点弹窗外边缘 |
| 3 | FE-01 | P0 | 首屏 40 个 JS 请求/约 828KB，静态资源与 JSON 均未 gzip/brotli |
| 4 | FE-02 | P0 | 播放器 989KB 在 idle 时全站预加载，HLS 还静态打进播放器 chunk |
| 5 | FE-03 | P0 | 每张影片卡 4 层 backdrop-filter + 1 层模糊背景，首页约 144 个滤镜层 |
| 6 | FE-04 | P1 | Noto Sans SC 全量字体约 100 个分片/4.4MB，106 条 `@font-face` |
| 7 | FE-05 | P1 | 演员目录 40 张 SpotlightCard，每卡注册全局指针/滚动监听和 RAF |
| 8 | FE-06 | P1 | 演员详情一次渲染 100 张影片卡，约 3,000–4,000 个 DOM 节点 |
| 9 | BE-01 | P0 | 影片详情 10 张预览图无服务端缓存/缩放，串行实测约 6.5 秒 |
| 10 | BE-02 | P0 | `/api/image` 下载无 singleflight、无 ETag、部分路径永不缓存 |
| 11 | BE-03 | P1 | `/api/pan/accounts` 每次实时调用上游，未复用 6 小时账户状态缓存 |
| 12 | BE-05 | P1 | `movie_actors` 缺反向 `actor_id` 索引，演员列表全表扫描 |

---

## 1. UI 一致性与可用性（UI）

### UI-01｜P0｜演员卡与影片卡使用两套设计语言

- [ ] 未处理
- 位置：[web/src/features/actors/actor-card.tsx](web/src/features/actors/actor-card.tsx#L17-L25)、[web/src/features/actors/actor-card.tsx](web/src/features/actors/actor-card.tsx#L42-L47)、[web/src/components/movie/movie-card.tsx](web/src/components/movie/movie-card.tsx#L17-L18)、[web/src/components/movie/movie-grid-layout.tsx](web/src/components/movie/movie-grid-layout.tsx#L5)、[web/src/features/actors/catalog-page.tsx](web/src/features/actors/catalog-page.tsx#L92)
- 现状/影响：演员页 5 列、卡片 `p-4`、姓名 24px/600、作品数 15px、来源徽章 11px、使用 SpotlightCard 光斑/阴影/focus-within ring；影片页 4 列、封面标题 14px、使用扁平 `Card` + `ring-1 ring-foreground/10`。同为“内容卡”但密度、字重、hover、焦点反馈和徽章都不同，是当前“UI 不和谐”的最大来源。
- 建议：演员卡回到与影片卡同一级别的卡片规格：姓名 18px/600、作品数 13px、`p-3`；来源徽章统一 12px；Spotlight 只作为可选增强，不能改变基础边框、圆角和焦点样式。若保留 5 列，只在 2xl 断点出现。

### UI-02｜P0｜影片详情弹窗没有可见关闭按钮

- [ ] 未处理
- 位置：[web/src/features/movie-detail/dialog.tsx](web/src/features/movie-detail/dialog.tsx#L36-L39)、[web/src/features/movie-detail/content.tsx](web/src/features/movie-detail/content.tsx#L79-L89)
- 现状/影响：`DialogContent` 明确设置 `showCloseButton={false}`，内容区没有其他关闭入口；弹窗接近全屏，只能按 Esc 或点击弹窗外 16px 边缘关闭。移动端没有 Esc，关闭路径不可发现。
- 建议：在 `DialogContent` 内增加 sticky 右上角 `DialogClose`，使用 `Button variant="ghost" size="icon" aria-label="关闭影片详情"`；错误态同样保留。

### UI-03｜P1｜标题层级断层，36px 页面标题与 14px section 标题缺少中间层

- [ ] 未处理
- 位置：[web/src/components/page-header.tsx](web/src/components/page-header.tsx#L26-L27)、[web/src/features/settings/shared.tsx](web/src/features/settings/shared.tsx#L42)、[web/src/components/ui/field.tsx](web/src/components/ui/field.tsx#L107-L113)、[web/src/features/movie-detail/hero.tsx](web/src/features/movie-detail/hero.tsx#L40)
- 现状/影响：7 个一级页 h1 统一 36px/700，描述 16px；设置 section 标题 14px/600，与表单字段标题 14px/500 几乎同级；影片详情 hero 标题只有 20–24px。页面标题过重、section 层级塌陷。
- 建议：统一为页面标题 30px/700、section 18px/600、Card 16px/600、表单字段 14px/500、正文 14px、辅助信息 13px；新增 `SectionHeading`，页面禁止直接写 `text-4xl`。

### UI-04｜P1｜顶栏/内容 gutter 不一致，内容区无最大宽度，侧栏 272px 是孤立魔数

- [ ] 未处理
- 位置：[web/src/components/app-shell.tsx](web/src/components/app-shell.tsx#L48-L53)、[web/src/components/app-shell.tsx](web/src/components/app-shell.tsx#L70)、[web/src/components/app-page.tsx](web/src/components/app-page.tsx#L13)、[web/src/components/ui/sidebar.tsx](web/src/components/ui/sidebar.tsx#L24)
- 现状/影响：顶栏 `px-4 lg:px-6`（桌面 24px），内容区固定 `p-4`（16px），左边缘错位 8px；`AppPage` 只有 `w-full` 没有 `max-w`；侧栏 UI 默认 `16rem`，AppShell 内联覆盖为 `272px`。1920px 下影片卡约 384px，2560px 下约 546px。
- 建议：定义 `--page-gutter`（移动 16px、桌面 24px）由顶栏和内容区共用；内容区 `max-w-[1440px] mx-auto`；侧栏统一 256/264px token，删除内联 `--sidebar-width`。

### UI-05｜P1｜浮层圆角不统一，DropdownMenu 缺少进出场动画

- [ ] 未处理
- 位置：[web/src/components/ui/card.tsx](web/src/components/ui/card.tsx#L14)、[web/src/components/ui/dialog.tsx](web/src/components/ui/dialog.tsx#L44)、[web/src/components/ui/popover.tsx](web/src/components/ui/popover.tsx#L34)、[web/src/components/ui/select.tsx](web/src/components/ui/select.tsx#L41)、[web/src/components/ui/tooltip.tsx](web/src/components/ui/tooltip.tsx#L39)、[web/src/components/ui/dropdown-menu.tsx](web/src/components/ui/dropdown-menu.tsx#L36-L43)
- 现状/影响：Card 18px、Dialog 14px、Popover/Select/Dropdown 10px、Tooltip 18px；Popover/Select/Tooltip 有 `data-open:animate-in … zoom-in-95`，DropdownMenu 只有静态样式，视觉上“硬切”。
- 建议：定义 `--radius-card`、`--radius-media`、`--radius-control` 语义变量；Dropdown 恢复 `data-open:animate-in data-open:fade-in-0 data-open:zoom-in-95 duration-100` 和对应关闭动画。

### UI-06｜P1｜按钮高度 24/28/32/36px 四档混用

- [ ] 未处理
- 位置：[web/src/components/ui/button.tsx](web/src/components/ui/button.tsx#L22-L32)、[web/src/components/page-back-button.tsx](web/src/components/page-back-button.tsx#L16)、[web/src/features/library/movie-shelf.tsx](web/src/features/library/movie-shelf.tsx#L107)、[web/src/features/movie-detail/magnets.tsx](web/src/features/movie-detail/magnets.tsx#L258-L264)、[web/src/features/tasks/scan-progress.tsx](web/src/features/tasks/scan-progress.tsx#L30)
- 现状/影响：`xs h-6`、`sm h-7`、`default h-8`、`lg h-9`；页面主操作 32px、返回 36px、卡片操作 28px、任务重试 24px 同时存在，同一“行内操作”跨页面呈现四种高度。
- 建议：只保留三档：28px 密集工具条、32px 默认、36px 页面主操作；纯图标统一 32px，触控热区用伪元素扩展到 44px。

### UI-07｜P1｜同一语义的 Badge 换 variant/字号

- [ ] 未处理
- 位置：[web/src/features/actors/actor-card.tsx](web/src/features/actors/actor-card.tsx#L47)、[web/src/features/actors/detail-page.tsx](web/src/features/actors/detail-page.tsx#L117)、[web/src/components/movie/movie-badges.tsx](web/src/components/movie/movie-badges.tsx#L43-L50)、[web/src/features/movie-detail/hero.tsx](web/src/features/movie-detail/hero.tsx#L25-L35)、[web/src/components/ui/badge.tsx](web/src/components/ui/badge.tsx#L13-L25)
- 现状/影响：演员卡来源徽章 `secondary` + 强制 11px；演员详情同来源用默认 `outline` + 12px；影片卡来源/中文字幕用 `frosted`，详情 hero 又把“中文/无码”改成 `outline`，用户无法建立颜色/字号与语义的稳定认知。
- 建议：固定语义组件：来源 `secondary`、媒体状态 `success/library/downloading`、元数据 `outline`、封面浮层 `frosted`；全部 h-5、px-2、12px/500，禁止调用点覆盖字号。

### UI-08｜P1｜设置页同时存在“即时保存”和“底部保存”两套模型

- [ ] 未处理
- 位置：[web/src/features/settings/download-section.tsx](web/src/features/settings/download-section.tsx#L34-L41)、[web/src/features/settings/source-toggle-list.tsx](web/src/features/settings/source-toggle-list.tsx#L50-L54)、[web/src/features/settings/emby-section.tsx](web/src/features/settings/emby-section.tsx#L213-L235)、[web/src/features/settings/network-section.tsx](web/src/features/settings/network-section.tsx#L122-L131)
- 现状/影响：下载设置和来源开关变更即提交；Emby、网络代理必须点右下角“保存”；外观设置又是即时生效。外观相同的 `SettingRow` 行为不同，用户无法预判改动何时生效。
- 建议：全站统一一套；若保留混合，在 section 标题旁明确标注“即时保存/需保存”，并提供保存成功状态。

### UI-09｜P1｜源管理页 Card 套 Card

- [ ] 未处理
- 位置：[web/src/routes/settings.sources.tsx](web/src/routes/settings.sources.tsx#L12-L14)、[web/src/features/sources/sources-section.tsx](web/src/features/sources/sources-section.tsx#L153)、[web/src/features/sources/sources-section.tsx](web/src/features/sources/sources-section.tsx#L229-L240)
- 现状/影响：外层 `SettingsCard` 是 18px 圆角大卡，内部列表又用 `Card size="sm"`，形成双层 ring、双层 padding；源卡片标题 16px 甚至比 section 标题 14px 更大，层级反转。
- 建议：`SettingsCard` 增加 `bare` 变体，源管理页只用 section 标题 + 平铺卡片；或把源卡片改成无边框的 Row。

### UI-10｜P2｜骨架屏数量与真实分页大小不一致

- [ ] 未处理
- 位置：[web/src/features/subscriptions/page.tsx](web/src/features/subscriptions/page.tsx#L54-L55)、[web/src/components/movie/movie-grid-skeleton.tsx](web/src/components/movie/movie-grid-skeleton.tsx#L6)、[web/src/api/keys.ts](web/src/api/keys.ts#L99)、[web/src/features/actors/catalog-page.tsx](web/src/features/actors/catalog-page.tsx#L65)、[web/src/api/actors.ts](web/src/api/actors.ts#L35)、[web/src/features/settings/shared.tsx](web/src/features/settings/shared.tsx#L25-L26)
- 现状/影响：关注页骨架默认 8 个但页大小 20；演员页骨架 10 个但页大小 40；设置页 `SettingsLoading` 只有一行 `h-4 w-40`，加载完成后高度大幅跳变。
- 建议：骨架按“首屏可见行数 × 列数”生成；`SettingsLoading` 接收 `rows`，按 `SettingRow` 形状渲染。

### UI-11｜P2｜空态/错误态规格不统一

- [ ] 未处理
- 位置：[web/src/components/empty-state.tsx](web/src/components/empty-state.tsx#L18-L24)、[web/src/features/history/page.tsx](web/src/features/history/page.tsx#L51)、[web/src/features/library/movie-shelf-section.tsx](web/src/features/library/movie-shelf-section.tsx#L51-L59)、[web/src/features/subscriptions/page.tsx](web/src/features/subscriptions/page.tsx#L39-L44)
- 现状/影响：`EmptyState` 默认 `min-h-80` + 60px emoji + 14px 文案；历史页用 `fill`，影片/演员/关注不用；媒体库模块失败用 `InlineError`，关注页模块失败却用整页 `ErrorState`。
- 建议：EmptyState 明确 `page`（最小 240px、居中、40px 图形）和 `inline`（无最小高度、左对齐、16px 图标）两种规格；页面级不可用才用 ErrorState，模块失败用 InlineError。空态尽量提供可点击的下一步 action。

### UI-12｜P2｜`PageHeader` 的 `inlineActions` 输出冲突的 flex 类

- [ ] 未处理
- 位置：[web/src/components/page-header.tsx](web/src/components/page-header.tsx#L20-L22)、[web/src/features/library/page.tsx](web/src/features/library/page.tsx#L24)、[web/src/features/history/page.tsx](web/src/features/history/page.tsx#L33)
- 现状/影响：基础类含 `flex-col`，`inlineActions` 追加 `flex-row`；`cn` 合并后 `flex-col` 被移除，移动端也被强制成横向。长标题/描述 + 进度环或“清空历史”按钮在窄屏容易挤压。
- 建议：删除布尔值，改 `layout="stacked|inline"`；移动端统一纵向，`sm` 以上再横向。

### UI-13｜P2｜分页 `hasMore` 判定在页面之间不一致

- [ ] 未处理
- 位置：[web/src/features/discover/browse-results.tsx](web/src/features/discover/browse-results.tsx#L38-L43)、[web/src/features/subscriptions/page.tsx](web/src/features/subscriptions/page.tsx#L83-L88)、[web/src/features/movies/page.tsx](web/src/features/movies/page.tsx#L71-L77)、[web/src/features/history/page.tsx](web/src/features/history/page.tsx#L67-L73)
- 现状/影响：影片/历史/演员使用服务端 `has_more`；探索/关注用 `items.length === PAGE_SIZE` 推断。最后一页刚好满页时会显示“下一页”，进入后得到空网格。
- 建议：API 统一返回 `has_more`；前端 `ListPagination` 只接收服务端值，禁止用条数推断。

### UI-14｜P2｜媒体库横向 shelf 的宽度计算与实际 gap 不一致

- [ ] 未处理
- 位置：[web/src/features/library/movie-shelf-section.tsx](web/src/features/library/movie-shelf-section.tsx#L14)、[web/src/features/library/movie-shelf.tsx](web/src/features/library/movie-shelf.tsx#L115)
- 现状/影响：卡片宽度在 lg/xl 按 24px gap 计算（`calc((100%-3rem)/3)`、`calc((100%-4.5rem)/4)`），但滚动容器只有 `sm:gap-4`（16px），没有 `lg:gap-6`，最后一张卡无法与右侧对齐。
- 建议：gap 与 calc 共用 `--shelf-gap` 变量，或补 `lg:gap-6`。

### UI-15｜P2｜演员详情加载/错误态丢失页内返回入口

- [ ] 未处理
- 位置：[web/src/features/actors/detail-page.tsx](web/src/features/actors/detail-page.tsx#L52-L88)、[web/src/features/actors/detail-page.tsx](web/src/features/actors/detail-page.tsx#L100-L101)
- 现状/影响：成功态有 `PageBackButton`，加载态和错误态直接返回 `AppPage`，没有返回按钮；详情请求失败时用户只能依赖侧边栏返回。
- 建议：把 `PageBackButton` 提到三个分支之前；错误态在 `ErrorState.actions` 增加“返回演员列表”。

### UI-16｜P2｜暗色主题下 Dialog/Sheet 遮罩过淡

- [ ] 未处理
- 位置：[web/src/components/ui/dialog.tsx](web/src/components/ui/dialog.tsx#L30)、[web/src/components/ui/sheet.tsx](web/src/components/ui/sheet.tsx#L29)
- 现状/影响：遮罩固定 `bg-black/10`，暗色背景上几乎看不出压暗，弹窗层级不明确。
- 建议：增加 `--overlay` 语义变量，Dialog/Sheet/CommandDialog 共用；建议 `bg-black/40 dark:bg-black/60`。

### UI-17｜P2｜无障碍文案与空值文案中英/符号混用

- [ ] 未处理
- 位置：[web/src/components/ui/spinner.tsx](web/src/components/ui/spinner.tsx#L9)、[web/src/components/ui/dialog.tsx](web/src/components/ui/dialog.tsx#L79)、[web/src/features/library/movie-card.tsx](web/src/features/library/movie-card.tsx#L64)、[web/src/features/movie-detail/metadata.tsx](web/src/features/movie-detail/metadata.tsx#L23-L50)、[web/src/features/settings/data-section.tsx](web/src/features/settings/data-section.tsx#L81)
- 现状/影响：视觉全中文，但 Spinner `aria-label="Loading"`、Dialog 关闭按钮 `sr-only Close`；空值同时存在 `N/A` 与 `—`。
- 建议：统一中文无障碍文案（“加载中”“关闭”）；文本空值统一“暂无”，数值空值统一“—”。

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

- [ ] 未处理
- 位置：[web/src/components/ui/spotlight-card.tsx](web/src/components/ui/spotlight-card.tsx#L202-L245)、[web/src/components/ui/spotlight-card.tsx](web/src/components/ui/spotlight-card.tsx#L299-L312)、[web/src/features/actors/catalog-page.tsx](web/src/features/actors/catalog-page.tsx#L92)、[web/src/api/actors.ts](web/src/api/actors.ts#L35)
- 现状/影响：演员页每页 40 张 `SpotlightCard`；每张卡创建 IntersectionObserver，并注册 window `pointermove`、`pointerup`、`pointercancel`、`scroll`，document `pointerout`，以及 root 的 `pointerdown/focusin/focusout`；每帧还要执行 `getBoundingClientRect` 并重绘渐变。40 张卡约 300+ 个事件监听和 40 个 observer。
- 建议：父容器共享一个指针/滚动监听，或改用纯 CSS `:hover` 渐变；删除组件每次 render 都调用 `wake()` 的 effect。

### FE-06｜P1｜演员详情一次渲染 100 张影片卡

- [ ] 未处理
- 位置：[internal/api/actors.go](internal/api/actors.go#L101-L106)、[web/src/features/actors/detail-page.tsx](web/src/features/actors/detail-page.tsx#L168-L172)、[web/src/features/library/movie-card.tsx](web/src/features/library/movie-card.tsx#L43-L85)
- 现状/影响：后端演员详情固定 `Limit: 100`，前端 `films.movies.map` 全部渲染；每张卡都带 ContextMenu、Actions 和两个 Dialog 状态。约 3,000–4,000 个 DOM 节点、100 个右键菜单、400 层 blur。
- 建议：后端限制 20–40 并分页；或前端使用 `@tanstack/react-virtual` 窗口化；右键操作 Dialog 打开后再 lazy 挂载。

### FE-07｜P1｜关注页最多 100 个演员头像全量请求原图、无 lazy

- [ ] 未处理
- 位置：[web/src/features/subscriptions/page.tsx](web/src/features/subscriptions/page.tsx#L16-L27)、[web/src/features/subscriptions/actor-strip.tsx](web/src/features/subscriptions/actor-strip.tsx#L45-L77)、[web/src/components/actor-avatar.tsx](web/src/components/actor-avatar.tsx#L19-L26)、[web/src/api/client.ts](web/src/api/client.ts#L60-L66)
- 现状/影响：关注页 `ACTOR_LIMIT = 100` 并一次渲染；`ActorAvatar` 没有 `width`、`loading`、`decoding`；`/api/actors/*` 直接返回原图；NSFW 模式只覆盖 `MediaImage`。本机 8 个头像实测共 828KB（均值约 103KB），100 个头像约 10MB。
- 建议：`ActorAvatar` 增加 `width={128}`、`loading="lazy"`、`decoding="async"`；只渲染视口附近 20 个；把 `nsfwMode` 接入 `ActorAvatar`；后端支持头像 `w` 参数并生成 128/256px 变体。

### FE-08｜P1｜motion、cmdk、SearchDialog、Toaster 常驻首屏

- [ ] 未处理
- 位置：[web/src/components/app-sidebar.tsx](web/src/components/app-sidebar.tsx#L1)、[web/src/components/app-sidebar.tsx](web/src/components/app-sidebar.tsx#L21)、[web/src/features/library/subtitle-dialog.tsx](web/src/features/library/subtitle-dialog.tsx#L2)、[web/src/features/library/movie-actions.tsx](web/src/features/library/movie-actions.tsx#L20)、[web/src/components/app-search.tsx](web/src/components/app-search.tsx#L14-L22)、[web/src/components/app-shell.tsx](web/src/components/app-shell.tsx#L5-L16)
- 现状/影响：`useScrollFade` 依赖 `motion/react`，被 AppSidebar、SubtitleDialog 使用；ContextMenu 的 `@animate-ui` 菜单也依赖 motion；`SearchDialog`/`Toaster`/`TaskNotifications` 在 AppShell 常驻。主包约 502KB，包含 motion/cmdk/Base UI 等非首屏必需代码。
- 建议：侧栏 `useScrollFade` 改 CSS `scroll-fade-y`；`SubtitleDialog`/`SearchDialog`/`Toaster` 懒加载；搜索触发 hover 时再预加载；ContextMenu 可换 Base UI 原生实现以去掉 motion 依赖。

### FE-09｜P1｜设置→数据和任务页每 5 秒拉 500 行日志，且日志 ETag 永远失效

- [ ] 未处理
- 位置：[web/src/api/data.ts](web/src/api/data.ts#L31-L37)、[internal/api/data.go](internal/api/data.go#L23-L51)、[internal/api/logging.go](internal/api/logging.go#L15-L26)、[internal/logging/file.go](internal/logging/file.go#L40-L52)
- 现状/影响：`useLogs` 每 5 秒请求 `/api/settings/logs?limit=500`；实测约 175KB、164ms。访问日志会把本次请求本身写入同一 `miyabi.log`，导致 ETag 每次不同，条件请求永远命中不了。页面打开约 2.1MB/分钟、约 126MB/小时，5MB 轮转持续被触发。
- 建议：轮询改为 15–30 秒且仅页面可见时执行；把 `/api/settings/logs` 从访问日志中排除；或提供增量日志接口/只返回元信息。

### FE-10｜P1｜`defaultPreload: 'intent'` 下演员卡 hover 预取 100 部作品详情

- [ ] 未处理
- 位置：[web/src/router.tsx](web/src/router.tsx#L8-L12)、[web/src/features/actors/actor-card.tsx](web/src/features/actors/actor-card.tsx#L28-L33)、[web/src/routes/actors.$key.tsx](web/src/routes/actors.$key.tsx#L8-L10)、[internal/api/actors.go](internal/api/actors.go#L101-L106)
- 现状/影响：演员卡每张都是 Link；全局 intent 预加载会在 hover 时执行 `actorDetailOptions`，而详情固定返回 100 部 films。鼠标扫过 5–10 张演员卡会触发 5–10 个大响应。
- 建议：演员卡 `preload={false}`；设置 `defaultPreloadDelay: 250`；actor loader 只预取摘要。

### FE-11｜P2｜影片筛选器一次性渲染全库演员/制片商/系列

- [ ] 未处理
- 位置：[web/src/features/movies/filter-multi-select.tsx](web/src/features/movies/filter-multi-select.tsx#L44-L60)、[web/src/features/movies/filter-bar.tsx](web/src/features/movies/filter-bar.tsx#L94-L111)、[internal/library/library.go](internal/library/library.go#L890-L921)
- 现状/影响：三个 `FilterMultiSelect` 都把 API 返回的全部 distinct 名称渲染成 `CommandItem`；后端也返回全部值，无 limit。库大时一次创建数千 DOM 节点。
- 建议：服务端支持 `q/limit` 搜索，或前端只渲染前 100 项并虚拟化。

### FE-12｜P2｜`MovieShelfSection` 的 memo 被内联空数组破坏，每卡内联回调导致整页重渲染

- [ ] 未处理
- 位置：[web/src/features/library/page.tsx](web/src/features/library/page.tsx#L41-L50)、[web/src/features/library/movie-shelf-section.tsx](web/src/features/library/movie-shelf-section.tsx#L21-L39)、[web/src/features/movies/page.tsx](web/src/features/movies/page.tsx#L63-L68)、[web/src/features/history/page.tsx](web/src/features/history/page.tsx#L55-L63)
- 现状/影响：`recent.data?.movies ?? []` 每次父渲染生成新数组，`memo(MovieShelfSection)` 无法命中；`movies`/`history` 每次 `playingId` 变化都会重建 20 个 `onPlay` 闭包，导致全部卡片重渲染。
- 建议：模块级 `EMPTY_MOVIES`；`memo(LibraryMovieCard)` + 稳定 `useCallback(id => setPlayingId(id))`。

### FE-13｜P2｜每张影片卡挂载两个 Dialog 和 SubtitleDialog

- [ ] 未处理
- 位置：[web/src/features/library/movie-actions.tsx](web/src/features/library/movie-actions.tsx#L20)、[web/src/features/library/movie-actions.tsx](web/src/features/library/movie-actions.tsx#L93-L143)、[web/src/features/library/movie-card.tsx](web/src/features/library/movie-card.tsx#L84)
- 现状/影响：每张 LibraryMovieCard 都渲染 `LibraryMovieActions`，其中包含字幕/离线等 Dialog 状态；20/100 张卡产生 20/100 套 Dialog 状态与 portal 组件树。
- 建议：右键菜单打开后再 lazy 挂载操作 Dialog；把共享状态提升到页面级单例。

### FE-14｜P2｜`useTasks` 在 SSE 已连接时仍 `refetchOnMount: 'always'`

- [ ] 未处理
- 位置：[web/src/api/tasks.ts](web/src/api/tasks.ts#L68-L74)、[web/src/features/tasks/task-notifications.tsx](web/src/features/tasks/task-notifications.tsx#L11-L14)
- 现状/影响：每个挂载 `useTasks` 的组件都会额外发起一次 GET，可能与 SSE 首帧 snapshot 重复。
- 建议：根据 `useTaskStreamConnected()` 条件化 `refetchOnMount`；SSE 已连接时只依赖 snapshot。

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

- [ ] 未处理
- 位置：[internal/api/movie.go](internal/api/movie.go#L157-L171)、[internal/metadata/service.go](internal/metadata/service.go#L488-L500)、[internal/library/detail.go](internal/library/detail.go#L80-L88)
- 现状/影响：`libraryPreviewHandler` 每次直接 `metadata.Image()` 后 `c.Data`；只有 `Cache-Control: private, max-age=3600`，没有服务端缓存、缩放、singleflight 或 ETag。10 张预览按顺序加载，实测单张 0.45–1.16 秒、41–79KB，合计约 6.5 秒；同一 URL 重复请求仍慢。
- 建议：新增 preview 缩略图缓存，key=`source+width`；默认 320/480px 服务端缩放；singleflight 合并并发；响应 ETag/304；前端列表只请求缩略图。

### BE-02｜P0｜`/api/image` 下载无 singleflight、无 ETag、部分路径永不缓存

- [ ] 未处理
- 位置：[internal/image/cache.go](internal/image/cache.go#L225-L246)、[internal/image/cache.go](internal/image/cache.go#L24-L25)、[internal/image/cache.go](internal/image/cache.go#L159-L165)、[internal/image/resize.go](internal/image/resize.go#L12-L22)、[internal/api/discover.go](internal/api/discover.go#L171-L184)
- 现状/影响：缓存 miss 后直接 `fetch()`，没有按 `(source,width)` 的 singleflight；`width<=0` 直接返回原图不缓存；“原图宽度已小于请求宽度”也直接返回原图不缓存；`imageWrites` 只包住文件写入。实测同一封面 `w=960` 每次约 0.28–0.34 秒/192KB；带 `If-None-Match` 仍返回 200，无 ETag/Last-Modified；不存在图片连续 3 次 502，失败不缓存。
- 建议：按 `(url,width)` 做取图 singleflight；所有路径统一缓存，包括 `width<=0` 和未缩放原图；404/5xx 加 30–60 秒负缓存；响应体哈希生成 ETag 并处理 304；认证接口用 `private`。

### BE-03｜P1｜`/api/pan/accounts` 每次实时调用上游，未复用已有 6 小时缓存

- [ ] 未处理
- 位置：[internal/drive/accounts.go](internal/drive/accounts.go#L273-L309)、[internal/drive/account_ops.go](internal/drive/account_ops.go#L12-L14)、[internal/drive/account_ops.go](internal/drive/account_ops.go#L34-L56)
- 现状/影响：`Accounts` 对每个账号直接 `client.Account()`；`AccountStatusFor` 有 6 小时缓存但列表接口没有使用。实测连续请求 0.29–0.37 秒/次，响应仅 447B。
- 建议：`Accounts` 复用 `cachedAccountStatus`，先返回缓存再后台刷新；账号变更时主动失效。

### BE-04｜P1｜SQLite 未设置 `MaxOpenConns`，连接数无上限

- [ ] 未处理
- 位置：[internal/database/sqlite.go](internal/database/sqlite.go#L34-L45)
- 现状/影响：只设置 `SetMaxIdleConns(8)`、`SetConnMaxIdleTime(0)`，没有 `SetMaxOpenConns`；`database/sql` 默认即无限连接。扫描任务与前端请求并发时连接数无界，单写者 + 5 秒 busy_timeout 容易产生等待和偶发卡顿。
- 建议：设置 `SetMaxOpenConns(8–16)`、`SetConnMaxLifetime`；写任务单独连接/队列，读写连接分离。

### BE-05｜P1｜`movie_actors` 缺反向 `actor_id` 索引，演员列表全表扫描

- [ ] 未处理
- 位置：[internal/ent/migrate/schema.go](internal/ent/migrate/schema.go#L578-L602)、[internal/actors/catalog.go](internal/actors/catalog.go#L228-L232)
- 现状/影响：只有 `PRIMARY KEY (movie_id, actor_id)`；`movieCounts` 按 `movie_actors.actor_id` JOIN。查询计划为 `SCAN movie_actors` + 临时 B-Tree GROUP BY + 临时 B-Tree count(DISTINCT)，数据量增大后线性恶化。
- 建议：迁移增加 `movie_actors(actor_id, movie_id)` 复合索引；用 `EXPLAIN QUERY PLAN` 回归验证。

### BE-06｜P1｜媒体库每次全表 `Count` + `OFFSET` 分页，count 缓存仅 10 秒/64 个 key

- [ ] 未处理
- 位置：[internal/library/library.go](internal/library/library.go#L836-L868)、[internal/library/library.go](internal/library/library.go#L536-L555)
- 现状/影响：每次先 `Count()`，再 `Offset((page-1)*limit).Limit(limit)`；`cachedListingCount` 只有 10 秒、64 个 key，超过上限直接清空。当前 8 部影片下稳定 2.4ms，大库/深页会放大全表 Count 和 OFFSET 成本。
- 建议：改 keyset 分页（`created_at,id`、`release_date,id`、`rating10,id` 已有索引）；`total` 独立短缓存或只返回 `has_more`；筛选缓存不要 64 个就全清。

### BE-07｜P1｜`/api/library/filter-options` 每次 3 个 DISTINCT 全量查询且无缓存

- [ ] 未处理
- 位置：[internal/library/library.go](internal/library/library.go#L890-L921)、[internal/library/library.go](internal/library/library.go#L926-L937)
- 现状/影响：先查演员 `HasMoviesWith`，再分别查 maker、series；没有缓存，查询计划含 `SCAN actor_profiles`、`SCAN actors`、临时 DISTINCT B-Tree。
- 建议：结果按 5–10 分钟缓存，任务版本变更时失效；补 `actor_profiles(name,id)` 索引；极端规模用独立 filter 值表。

### BE-08｜P1｜演员头像原图直出，无服务端缩放和 ETag

- [ ] 未处理
- 位置：[internal/actors/images.go](internal/actors/images.go#L266-L309)、[internal/api/actors.go](internal/api/actors.go#L140-L153)
- 现状/影响：`loadImage` 读取完整字节直接返回；接口只设置 `Cache-Control: private, max-age=86400`，无 resize/ETag。实测 `/api/actors/1/avatar` 151,762B、`/api/actors/2/avatar` 39,241B、`/api/actors/6/avatar` 78,762B。64px 头像显示却下载原图。
- 建议：生成 128/256px 缩略图并缓存变体；接口支持 `w`；增加 ETag；前端 `ActorAvatar` 传 `width={128}` + `loading="lazy"`。

### BE-09｜P1｜图片缓存无 TTL/容量上限，清理未使用缓存会删掉 `/api/image` 缩略图

- [ ] 未处理
- 位置：[internal/image/cache.go](internal/image/cache.go#L44-L50)、[internal/image/maintenance.go](internal/image/maintenance.go#L44-L60)、[internal/image/cache.go](internal/image/cache.go#L255-L266)
- 现状/影响：缓存目录没有容量/TTL；`Prune` 只保留 artwork 引用，URL 派生 key 会被当 unused 删除。实测 8 部影片产生 26 个文件/8.21MB（约 315KB/部）；1 万部约 3GB 且无上限。
- 建议：LRU/最大容量（如 2GB）+ TTL；`/api/image` 缩略图独立 namespace，Prune 不碰；定时低优先级清理。

### BE-10｜P2｜扫描 checkpoint 每 25 个目录重写完整 JSON payload

- [ ] 未处理
- 位置：[internal/library/scan/walker.go](internal/library/scan/walker.go#L274-L288)、[internal/library/scan/persist.go](internal/library/scan/persist.go#L251-L260)、[internal/library/workflow.go](internal/library/workflow.go#L85-L92)
- 现状/影响：每 25 个目录把剩余目录数组写入 `ScanPayload.Checkpoint`，整行 JSON 重写；任务列表每次也解码 checkpoint。1 万目录的 checkpoint 可达数百 KB，扫描过程反复大字段写入，WAL/磁盘写放大。
- 建议：checkpoint 拆独立表/列；任务列表只返回进度字段；按时间或大小压缩写入。

### BE-11｜P2｜历史接口每次全表 `Count` + `OFFSET`

- [ ] 未处理
- 位置：[internal/playback/history.go](internal/playback/history.go#L137-L149)
- 现状/影响：每次 `Count()` 后 `Offset((page-1)*20).Limit(20)`，无缓存；当前 1 条历史下 1.9–2.4ms，数据量增大后深页和全表 Count 线性增长。
- 建议：`limit+1` 判断 `has_more`；或加 30 秒计数缓存。

### BE-12｜P2｜订阅 feed 缺 `(kind, release_date, id)` 索引，演员搜索/排序无索引

- [ ] 未处理
- 位置：[internal/monitor/service.go](internal/monitor/service.go#L203-L217)、[internal/ent/schema/subscription.go](internal/ent/schema/subscription.go#L62-L66)、[internal/actors/catalog.go](internal/actors/catalog.go#L41-L69)、[internal/ent/migrate/schema.go](internal/ent/migrate/schema.go#L131-L135)
- 现状/影响：订阅 feed 查询计划为 `SEARCH subscriptions USING INDEX subscription_kind_target_id` + 临时 B-Tree ORDER BY；演员搜索使用 `MatchKeyContains`/`NormalizedContains` 模糊匹配，`actor_profiles` 只有主键无 name 索引。
- 建议：增加 `(kind, release_date, id)` 和 `(origin_id, release_date, id)`；增加 `actor_profiles(name,id)`；搜索改 FTS5/前缀索引。

### BE-13｜P2｜发现页缓存过期同步阻塞，无 stale-while-revalidate

- [ ] 未处理
- 位置：[internal/catalogue/service.go](internal/catalogue/service.go#L108-L115)、[internal/catalogue/cache.go](internal/catalogue/cache.go#L49-L84)
- 现状/影响：列表 TTL 1 分钟、详情 5 分钟，未命中同步加载。实测 `/api/discover/movies` 冷 811ms → 热 11ms；详情冷 1.586s → 热 4ms。
- 建议：过期后先返回 stale，后台刷新；热门列表启动预取。

### BE-14｜P2｜图片密集页面访问日志同步写同一文件

- [ ] 未处理
- 位置：[internal/api/logging.go](internal/api/logging.go#L15-L26)、[internal/logging/file.go](internal/logging/file.go#L40-L52)
- 现状/影响：每个请求都走 slog-gin；`Writer.Write` 互斥锁 + 同步 `file.Write`。详情页 10 张预览 + 20 张封面 + 头像可产生 30–50 条 access log，慢盘上增加请求尾延迟。
- 建议：对 `/api/image`、`/api/library/artwork`、`/api/actors/*/avatar` 关闭成功访问日志或采样；日志改异步缓冲。

### BE-15｜P2｜`/api/play` 整个分组 `noStore()`，HLS 分片无法浏览器缓存

- [ ] 未处理
- 位置：[internal/api/router.go](internal/api/router.go#L151)、[internal/playback/proxy.go](internal/playback/proxy.go#L96-L121)
- 现状/影响：`playAPI := protected.Group("/play", noStore())`，分片也继承 no-store；HLS 分片每次 seek/重连可能重新回源。
- 建议：只对 start/qualities/playlist 设置 `no-store`；分片透传上游 `Cache-Control`/ETag，或设置 `private, max-age=60`。

### BE-16｜P2｜`/api/library/pending` 计数每次全表扫描

- [ ] 未处理
- 位置：[internal/library/library.go](internal/library/library.go#L383-L391)、[web/src/api/library.ts](web/src/api/library.ts#L202-L207)
- 现状/影响：`PendingCount` 用 `movie.HasFilesWith(scope) + scrape_status` 做 `Count`；前端 `staleTime: 15_000`，任务徽标会周期性触发；影片量大后每 15 秒一次全表/索引扫描。
- 建议：30–60 秒缓存，任务版本变更时失效；或从任务快照读取增量计数。

### BE-17｜P2｜启动时同步执行演员别名回填与身份合并

- [ ] 未处理
- 位置：[internal/app/app.go](internal/app/app.go#L213-L224)、[internal/database/sqlite.go](internal/database/sqlite.go#L58-L73)
- 现状/影响：`New` 返回前同步调用 `BackfillActorAliases` 和 `ReconcileIdentities`，同期还有 schema 迁移、冲突清理、索引初始化；演员/别名表大时会延迟端口监听和首屏可用。
- 建议：改为启动后的低优先级后台任务，或加一次性设置标记；启动步骤增加耗时日志。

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
- 同步修复 UI-02、UI-03、UI-04、UI-05、UI-06、UI-07、UI-08、UI-09。

### 第三梯队：大库扩展性（3–5 天）

- SQLite `MaxOpenConns`、`movie_actors(actor_id, movie_id)`、订阅/演员索引。
- 媒体库/历史 keyset 分页、filter-options 缓存、图片缓存容量上限。
- `pan/accounts` 复用状态缓存；日志轮询降频并排除自身访问日志。
- 任务 checkpoint 拆列，避免扫描期间大 JSON 反复写入与解码。

---

## 7. 审计边界与说明

- 本清单为只读审计结果，未修改任何代码；所有修复项仍待执行。
- 本机媒体库只有 8 部影片、8 位演员、8 个文件，API 绝对耗时不能代表真实大库；涉及大库的结论已标为“规模风险”。
- 前端构建产物体积来自当前 `web/dist`；源码改动后需重新构建再复核体积。
- 旧版 CHECKLIST 已备份到 `backups/checklist-replace-20261205-202810/CHECKLIST.md`。
