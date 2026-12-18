# Miyabi 项目全面审计清单（CHECKLIST）

> **审计范围**：全仓 Go 后端（`cmd/`、`internal/` 非生成/非测试源码）、React + TypeScript 前端（`web/src/`、`web/index.html`、`web/vite.config.ts`、`web/package.json`）与构建/桥接脚本（`Dockerfile`、`internal/api/mpvbridge/*.ps1`）。所有条目均基于源码实证与全栈交叉核验，拒绝猜测与风格吹毛求疵。
>
> **严重级别定义**：
> - **P0（阻断级）**：安全漏洞、数据丢失/损坏、死锁/永久 500、核心功能完全失效或架构级并发阻塞。
> - **P1（高优级）**：明确逻辑/竞态 Bug、严重性能瓶颈、关键交互/可访问性缺陷、跨模块流程或状态严重分裂。
> - **P2（中优级）**：局部性能浪费、视觉/术语/协议不一致、死代码与冗余封装、可维护性退化。

---

## 审计总览

| 维度 | 编号前缀 | P0 | P1 | P2 | 合计 |
| :--- | :--- | :---: | :---: | :---: | :---: |
| 一、UI（界面、交互、响应式、无障碍、视觉） | `UI-*` | 1 | 5 | 5 | **11** |
| 二、性能（并发、锁、查询、缓存、渲染、网络） | `PERF-*` | 6 | 11 | 1 | **18** |
| 三、一致性（契约、多源语义、API、交互规范） | `CONS-*` | 4 | 8 | 2 | **14** |
| 四、无效冗余（死代码、重复实现、未清理脚手架） | `RED-*` | 0 | 4 | 4 | **8** |
| 五、过度设计（过重抽象、接口污染、微文件碎片） | `OVER-*` | 0 | 4 | 3 | **7** |
| 六、过度兜底（吞错、宽泛降级、僵尸重试、错配） | `FALL-*` | 4 | 8 | 0 | **12** |
| 七、流程统一性（全链路闭环、状态机、基础设施收口） | `FLOW-*` | 3 | 10 | 0 | **13** |
| **总计（有效待办/已完成）** | — | **18** | **50** | **15** | **83** |

### 优先修复路线（P0 速览）

1. **安全与数据完整性** ~~`FLOW-001`（`/api/image` SSRF）~~（已完成）、`CONS-004`（部分完成，MPV 的 UA 截断已修复，参数注入风险待复核）、~~`CONS-001`（`File.file_id` 跨账号全局唯一碰撞）~~（已完成）、`FALL-001`（存储源加载失败保存清空全量源）、~~`FLOW-002`（`Drive.commit` 全局锁契约失效，且 `refreshAccountTokens` 脱离 `Close()` 生命周期）~~（已完成）。
2. **线上定时炸弹与核心可用性**：~~`FALL-004`（30 天 `PruneTasks` 击穿离线投影 500）~~（已完成）、~~`FLOW-003`（`panKeys.account` 孤儿键致掉线刷新断链）~~（已完成）、~~`CONS-002`（PikPak 404/200/403 错分）~~（已完成）、~~`FALL-002`（离线提交无限重试）~~（已完成）、~~`FALL-003`（`FileID==""` 阻塞换源）~~（已完成）。
3. **重度并发与性能卡顿**：~~`PERF-001`（`metadata.Service` 8 槽饿死与假取消）~~（已完成）、~~`PERF-002`（`image.Cache.artwork` 独占锁串联全库）~~（已完成）、~~`PERF-003`（云盘目录模式逐文件夹写事务）~~（已完成）、~~`PERF-004`（`publishMovie` 令 `dirCache` 失效并双倍拉目录）~~（已完成）、~~`PERF-005`（PikPak 单例污染与缓存无界泄漏）~~（已完成）、~~`PERF-006`（`offline.updateTask` 事务内独立查库与 `advance` 锁后竞态）~~（已完成）。
4. **阻断性界面交互**：~~`UI-002`（播放器小屏竖排侧栏压扁视频区）~~（已完成）。

---

## 一、UI（界面交互、视觉对比度、响应式、无障碍）

### `[UI-001]` [P2] [已完成] 媒体库卡片播放遮罩缺少键盘聚焦显隐样式
- **定位**：`web/src/features/library/movie-card.tsx:81`（`LibraryMovieCardView`）
- **问题**：
  - `movie-card.tsx:81` 播放图标遮罩仅设置了 `group-hover:opacity-100`，缺少 `group-focus-visible:opacity-100`，键盘 Tab 聚焦卡片时无对应的播放遮罩反馈（注：PC 端右键菜单与移动端长按菜单为刻意交互设计，保持现状不变）。
- **解决方案**：
  - 为播放遮罩补充 `group-focus-visible:opacity-100`。

### `[UI-002]` [P0] [已完成] 播放器弹窗在小屏垂直布局下侧栏挤压甚至压扁视频区域
- **定位**：`web/src/features/library/player-dialog.tsx:168-172, 245-249`、`web/src/features/library/player-dialog-lazy.tsx:46-49, 68`（`LibraryPlayerBody`、`LibraryPlayerDialogShell`）
- **问题**：
  - 外层 `DialogContent` 在 `< lg` 下为 `flex flex-col` 固定视口高度，视频容器（`player-dialog.tsx:171`）缺失 `min-h-0`（同模块骨架屏 `player-dialog-lazy.tsx:68` 已加）。
  - 信息侧栏 `<aside>`（`player-dialog.tsx:246`）设置了 `shrink-0` 且在 `< lg` 无高度上限；影片简介/演员/标签较多时，侧栏撑满高度将上方视频压成窄条或挤出可视区。
- **解决方案**：
  - 小屏下让视频区固定宽高比且 `shrink-0`（`shrink-0 lg:min-h-0 lg:flex-1`），侧栏承担剩余滚动空间（`min-h-0 flex-1 lg:flex-none lg:w-[26rem]`）。

### `[UI-003]` [已忽略 / 设计如此] 预览图全屏查看器交互与状态处理
- **定位**：`web/src/features/movie-detail/preview-viewer.tsx:52, 87-97, 183-191, 202-215, 276`（`MoviePreviewViewer`、`PreviewStage`）
- **结论**：用户确认当前预览图全屏查看器的实现符合预期设计，保持现状，无需修改（保留编号以避免后续编号漂移）。

### `[UI-004]` [P1] [部分完成] 影片卡片徽章与评分胶囊重叠（暗色徽章对比度已修复）
- **定位**：`web/src/components/movie/movie-card.tsx:23-29`、`web/src/components/movie/movie-cover-overlay.tsx:7-15`（`globals.css` 对比度与 `--library-accent` 已修复）
- **问题**：
  - ~~`.dark` 将 `--destructive` 提亮至 `oklch(0.704 0.191 22.216)`，但 `--destructive-foreground` 仍为纯白，导致顶栏「JavDB 已失效」等 `Badge variant="destructive"` 对比度仅约 **2.9:1**；同时 `--library-accent` 未在 `.dark` 同步覆写。~~（已修复：`destructive` 暗色前景改深色达 6.84:1，`success` 改 `emerald-700` 达 5.37:1，`library` 统一 `violet-600` 达 5.88:1）
  - `movie-card.tsx:23` 左侧徽章区 `left-2 max-w-[calc(100%-3.5rem)]` 距右缘仅留 48px，而右侧 `MovieRatingPill` 距右缘 `right-2` 且宽约 54–62px，长番号或「入库处理中」徽章会直接遮挡评分胶囊。
- **解决方案**：
  - 影片卡片顶部角标改用 `inset-x-2 top-2 flex items-start justify-between gap-2` 弹性布局，杜绝绝对定位重叠。

### `[UI-005]` [P1] `ThemeSwitcher` 图标语义与状态循环冲突，`CommandDialog` A11y 结构错位
- **定位**：`web/src/components/app-shell.tsx:21, 104-126`、`web/src/components/ui/command.tsx:42-55, 151`
- **问题**：
  - `ThemeSwitcher` 循环顺序为 `light → dark → system`，但在 `dark` 状态却显示 `<SunIcon />`，用户以为点按切浅色，实际切到 `system`（系统为暗色时界面毫无变化）；Tooltip 与 `aria-label` 也未标明当前模式。
  - `CommandDialog`（`command.tsx:44-47`）将 `DialogHeader`/`DialogTitle`/`DialogDescription` 置于 `<DialogContent>` 外部，未被渲染进 Portal 弹窗内；`CommandItem:151` 无条件渲染占位 `<CheckIcon className="ml-auto opacity-0" />`，每条搜索结果右侧白占 24px 宽度。
- **解决方案**：
  - `ThemeSwitcher` 图标改为展示当前模式，Tooltip 明确提示“当前：深色，点击切换为跟随系统”；
  - 将 `DialogHeader` 移入 `DialogContent` 内部，并仅在选中态或实际需要勾选图标时渲染 `CheckIcon`。

### `[UI-006]` [P1] [已完成] 「重建媒体库」破坏性操作缺少二次确认，且与「扫描并修复」共享加载态
- **定位**：`web/src/features/settings/media-sync-section.tsx:83, 112-147`（`MediaSyncSection`）
- **问题**：
  - L112-123「重建媒体库」（红色 `destructive` 按钮，重新刮削全库并重建索引）点击立即执行，**无任何确认弹窗**；紧邻的「重建演员数据」（L124-147）却有 `ConfirmDialog`，保护级别倒挂。
  - L83 与 L119 两个 `LibraryScanButton` 均绑定 `pending={startScan.isPending}`，点任一按钮时另一个也会同步转圈。
- **解决方案**：
  - 为「重建媒体库」增加 `ConfirmDialog`；使用 `startScan.variables === true/false` 区分两个按钮各自的 `pending` 态。

### `[UI-007]` [P1] [已完成] `FollowButton` 乐观状态冗余与潜在锁死分支
- **定位**：`web/src/features/actors/follow-button.tsx:14-27`（`FollowButton`）
- **问题**：
  - 组件内额外维护本地 `optimistic` state 与底层 `useAddSubscription`/`useRemoveSubscription` 已有的 `onMutate` 乐观缓存更新重复，既存在 `onSettled` 闪回风险，也在 `else if (subscription)` 未命中时导致 `optimistic` 永久锁死；此外裸书签图标缺少 `Tooltip` 说明。
- **解决方案**：
  - 移除冗余本地 `optimistic` state，直接以共享订阅缓存 `subscription !== undefined` 为唯一事实来源，并将乐观占位 `subscription?.id === -1` 纳入 `busy` 禁用态；不切换 `Spinner` 以避免快响应图标闪变，仅通过乐观切换 + `disabled` 防连点，并补充 `Tooltip`。

### `[UI-008]` [P1] [已完成] Discover 分类页直达/刷新闪烁并多发请求；空库首页先闪 3 排骨架屏再塌陷（CLS）
- **定位**：`web/src/features/discover/page.tsx:17-29, 35`、`web/src/features/library/page.tsx:20, 46-68`、`web/src/features/library/movie-shelf.tsx:107`
- **问题**：
  - 刷新 `/discover?view=category` 时，`useJavDBStatus()` 处于 `isPending`，`categoryAvailable` 初始为 `false`，L20 立即降级为 `'released'` 并发出无用的“最新发行”请求和渲染骨架屏；状态返回 `authenticated: true` 后又突然跳回 `'category'` 重新拉取。且未登录时副标题仍写“和分类内容”。
  - 空库打开首页时，三个货架（L46-64）先各自渲染 4 张大卡片骨架（共 12 张），加载完全部返回 `null` 塌陷成单个 `EmptyState`，产生剧烈 CLS；`movie-shelf.tsx:107`「查看全部」按钮用实心主按钮 `variant="default"` 视觉权重过重（注：「最近加入」「高分影片」按产品设计不提供二级入口）。
- **解决方案**：
  - `requestedView === 'category' && javdb.isPending` 时暂缓渲染 `BrowseResults` 并展示网格骨架，同时根据 `categoryAvailable` 调整页面副标题；
  - 首页在 `library.isPending` 时展示紧凑加载态，待确认 `total > 0` 后再挂载货架（空库直接呈现 `LibraryEmptyState`），并将「查看全部」降级为默认大小的 `variant="outline"`、左右滚动箭头按钮统一为默认 `size="icon"` 与其高度对齐。

### `[UI-009]` [P2] [已完成] 演员卡片骨架屏高度失配、详情页多余骨架行、来源名未映射与图集 URL 未编码
- **定位**：`web/src/features/actors/actor-grid-skeleton.tsx:15-31`、`web/src/features/actors/detail-page.tsx:81, 150, 162, 187`
- **问题**：
  - 演员卡片骨架屏姓名占位仅 `h-4`、副标题 `h-3` 且关注按钮占位偏宽，与真实卡片（`text-2xl` 姓名、`text-[15px]` 作品数、正方形图标按钮）高度与布局失配引起跳动；`detail-page.tsx:81` 骨架屏多渲染了一行真实页面不存在的占位条。
  - `detail-page.tsx:187` `/api/actors/${actor.key}/image/${index}` 未对 `actor.key` 做 `encodeURIComponent`；L150/162 直接显示原始 `provider` 字符串未做名称映射（注：图集按产品需求不提供点击放大查看）。
- **解决方案**：
  - 将 `ActorCardSkeleton` 高度与间距对齐真实 `ActorCard`，删除详情页 L81 多余骨架行；详情页用 `actorSourceNames`/`sourceNames` 映射来源名，并给 `actor.key` 补充 `encodeURIComponent`。

### `[UI-010]` [P2] [部分完成] 表单无障碍、移动端分页与 JavDB 搜索
- **已完成**
  - `access-gate.tsx`、`movie-actions.tsx`、`javdb-section.tsx` 使用 shadcn `Label` 或 `FieldLabel` 关联输入框。「新番号」标签可见，访问密码和验证码标签仅供读屏。修改访问密码时清除旧登录错误，番号和验证码输入框关联各自的校验提示。
  - `data-section.tsx` 为「刷新统计」和「刷新日志」两个图标按钮补充 `aria-label`。
  - `list-pagination.tsx` 让页码按钮随数字宽度伸展，小屏最多显示三个连续页码，桌面端保留原有页码范围。
  - `javdb-search-page.tsx` 在首次读取登录状态时显示骨架占位，后台刷新失败时保留搜索草稿。输入框增加 `enterKeyHint="search"`，设置跳转链接补充 `nativeButton={false}`。
- **暂缓** `overflow-tooltip.tsx` 的截断文本仍无法通过键盘触发提示。为避免给列表中的普通文本逐项增加 Tab 停靠点，暂不添加 `tabIndex={0}`。
- **保留现状** JavDB 搜索沿用回车提交，不增加独立按钮。shadcn 原生组件的 ARIA 属性与英文读屏文案保持不变。

### `[UI-011]` [P2] [部分完成] 设置反馈、播放器交互与详情页展示
- **已完成**
  - `javdb-section.tsx` 在登录成功时使用 `toast.success`，登录未完成时使用 `toast.warning`。
  - `data-section.tsx` 在首次读取日志失败时显示「无法读取日志路径」，刷新失败时保留已有路径和日志内容。日志继续使用 `font-sans`。
  - `mpv-section.tsx` 说明脚本仅适用于 Windows，并明确安装顺序。「下载卸载脚本」按钮改用 `outline`。
  - `player-dialog.tsx` 每次打开弹窗后，待播放器就绪再自动聚焦一次，切换画质时不再重复抢占焦点。
  - `player-subtitles.tsx` 将提前到零点之前的字幕起点裁至零，过滤偏移后 `endTime <= startTime` 的字幕，保留仍有有效时长的片段。
  - `actor-strip.tsx` 使用 `no-scrollbar` 隐藏滚动条，保留边缘渐隐和横向滚动。
- **已核实** 清理缓存与删除存储源共用 `ConfirmDialog`，操作进行中已阻止关闭，无需在业务层重复处理。
- **待处理**
  - `javdb-section.tsx` 的「登录」与「清除账号」仍共用 `SaveIcon`，需按操作区分图标。
  - `tasks-section.tsx` 的标题和说明需明确仅展示最近 3 条媒体库扫描任务。
  - `sources-section.tsx` 的卡片需标注已停用的存储源，保存期间需禁用存储类型和刮削模式两个 `Select`。
  - `magnets.tsx` 需缩短含长 tracker 参数的磁力链接展示，同时保留完整链接的复制能力。

### `[UI-012]` [P2] [已完成] `globals.css` 全局通配滚动条规则冲突并覆写播放器皮肤，字体回退引用未安装字体
- **定位**：`web/src/styles/globals.css:234-252, 284-293`
- **问题**：
  - L234-252 在 `*` 上同时声明标准 `scrollbar-width: thin; scrollbar-color: ...` 与 `*::-webkit-scrollbar`：现代 Chromium(121+)/Firefox 中标准属性会使整个 `::-webkit-scrollbar` 块失效，且 `*` 会覆盖 VideoJS `.media-skin` 内部滚动菜单的 `--media-scrollbar-thumb-color`。
  - L284-293 `@utility font-media` 指定了未安装的 `'Inter Variable', Inter`，而项目实际引入的是 `@fontsource-variable/geist`（`'Geist Variable'`）。
- **解决方案**：
  - 移除相互冲突的滚动条双声明并将通配范围排除 `.media-skin`（或将滚动条样式收敛到 `:root` 与显式滚动容器）；`font-media` 改用 `var(--font-sans)`。

---

## 二、性能（并发、锁竞争、SQLite/Ent、缓存、网络与前端渲染）

### `[PERF-001]` [P0] [已完成] `metadata.Service` 全局 8 槽被假放弃的补充源占满致权威源饿死，且预取未命中重复查库
- **定位**：`internal/metadata/service.go:54, 132-201, 317-330, 407-470, 494-539`（`Service.capacity`、`resolve`、`fetch`、`prefetchLayer`）
- **问题**：
  - 24+ 个 metadata provider 抓取与 `Image`/`ImageHeader` 图片下载共享同一个 8 槽通道；`resolve` 对单部影片并发启动所有已启用源，`fetch:419-420` 在**抢占槽位之前**就启动 `queryCtx`（默认 25s，部分源 8s/12s），慢补充源排满槽位后直接饿死权威源（`FANZA`/`JavDB`）。
  - `resolve:194-198` 在权威源齐全后调用 `cancelWork()`，但 `fetch:420` 内部 `singleflight.DoChan` 绑定的是长生命周期 `s.ctx` 而非 `workCtx`，被“放弃”的十几个补充源 goroutine 仍持续持有槽位、跑完在途网络 I/O 并写 SQLite `MetadataCache`。
  - `prefetchLayer:317-330` 已批量查完整层缓存，但未命中时 `fetch:422` 仍对每个源再发一次单条 SELECT（冷番号单层 1 + ~20 次查库）；非 `ErrNotFound` 错误无服务级熔断，每次请求反复占槽；L195 在权威源全部返回后每回一个补充源即全量 `merge()` 一次。
- **解决方案**：
  - 图片下载与元数据抓取拆槽，权威源保留独立配额或先于补充源并发；
  - 将 `queryCtx` 计时移至拿到槽位**之后**；为补充源 `singleflight` 引入 waiter 计数（无等待者即取消底层 HTTP 请求）使 `cancelWork()` 真正中止在途工作；
  - 向 `fetch` 传递 `prefetchedReady bool` 跳过二次单条查库，并为连续超时/5xx 补充源增加轻量熔断冷却。

### `[PERF-002]` [P0] [已完成] `image.Cache.artwork` 独占锁串联全库对账、本地批导入与全部封面刮削
- **定位**：`internal/image/cache.go:35-52`、`internal/library/scrape/artwork.go:67-93`、`internal/library/scan/walker.go:146-196`、`internal/library/scan/local_ingest.go:232-242`、`internal/image/maintenance.go:57-74`
- **问题**：
  - `Cache.artwork` 是容量 1 的独占锁（本意仅防 `Prune` 与写入竞态），但写入方之间也在互相阻塞：
    - `reconcile`（`walker.go:149-195`）在删除旧导出、全库分页磁盘校验、重导出与事务提交全程持锁；
    - `checkpointArtwork`（`artwork.go:68-93`）在图像解码 + 9 轮人脸检测 + Lanczos 缩放 + 3 次 JPEG 编码 + 落盘全程持锁；
    - `LocalScanner.ingestBatch`（`local_ingest.go:235-410`）在整批 32 部影片读写与事务期间全程持锁。
  - 结果：多 worker 刮削池在封面阶段退化为单线程，大库对账期间所有刮削任务全部冻结。
- **解决方案**：
  - 将 `Cache.artwork` 改为支持 context 取消的读写锁语义：写入/对账持共享读锁，仅 `Prune` 持独占写锁；
  - 将 `checkpointArtwork` 中纯 CPU 图像解码/裁剪/编码移出锁外（仅落盘至任务 payload 更新持共享锁），缩短 `reconcile` 持锁区间。

### `[PERF-003]` [P0] [已完成] 云盘目录模式 `catalogFolder` 逐文件夹开独立 SQLite 写事务与 SSE 广播
- **定位**：`internal/library/scan/catalog.go:164-171, 228-255`（`scanRun.catalogDirectory`、`scanRun.catalogFolder`）
- **问题**：
  - 每发现一个番号目录就立即调 `catalogFolder` 执行一次完整 `r.withCommit`（源锁 + `Queue.Lock` + SQLite `BEGIN IMMEDIATE` 事务：单查 `Movie.Exist` + 单条 `indexMovies` + 单条 `CreateFolderPlaceholder`）并立刻发布 `ChangeLibrary` SSE（对比同文件 L208-224 散落视频已按每 100 条分批提交）。
  - 5,000 部影片目录会触发 5,000 次独立写事务、15,000+ 条 SQL、5,000 次 `counts`/`filterCache` 失效与 SSE 广播风暴。
- **解决方案**：
  - 在 `catalogDirectory` 中收集 `(entry, code)` 切片，按每 100 条为一批合并提交（批量 `indexMovies` + `CreateBulk` 文件夹占位符），每批仅发布一次 `ChangeLibrary`。

### `[PERF-004]` [P0] [已完成] `publishMovie` 硬编码 `refresh=true` 令 `dirCache` 完全失效，且目录模式双倍拉取同一云盘目录
- **定位**：`internal/library/scrape/publish.go:34`、`internal/library/scrape/scrape.go:95-96, 321-390, 419-421`（`publishMovie`、`movieDirectories`、`loadDirectoryEntries`）
- **问题**：
  - `scrape.Service` 专门维护了约 75 行 `dirCache`，但包内唯一运行时入口 `publishMovie:34` 固定传 `refresh = true`，导致每次先删缓存再强拉远端。
  - 对目录模式产生的 `is_folder=true` 占位记录，`movieDirectories:334-342` 先调 `drive.ResolveFolder` 请求云盘 API 列出该目录写库，紧接着 L369 又带 `refresh=true` 调 `drive.DirectoryEntries` 再次列出**同一个目录**，使云盘 API 调用翻倍并加剧风控限流。
- **解决方案**：
  - `publishMovie:34` 改为 `refresh = false`（`scrape.go:373-378` 已具备缺目标文件时自动 `refresh=true` 回源机制）；对刚由 `ResolveFolder` 解析出的目录直接复用文件列表，跳过第二次远端列目录。

### `[PERF-005]` [P0] [已完成] `PikPak` 单例跨账号状态污染、`lists`/`dirNames` 无界泄漏过期 token，且 `List(0,1)` 爬取全目录
- **定位**：`internal/drive/drive.go:104-109`、`internal/pikpak/client.go:41-56, 212-277, 623-650, 679-770`、`internal/drive/account_ops.go:135-145`
- **问题**：
  - 全局共享单一 `*pikpak.Client`，却持有单账号字段 `userID string` 且 `captchas` 仅按 `action` 键缓存，多 PikPak 账号并存时会互发对方 `user_id` 和 `x-captcha-token`。
  - `lists` 缓存以 `accessToken + "|" + directoryID` 为键且**从未做过期清理或容量淘汰**，每次 token 刷新都会永久滞留旧 token 与整目录 `[]pan.File` 切片直至 OOM；`dirNames`/`dirParents` 同样无界、跨账号共享且永不失效，目录移动/改名后永久返回旧路径。
  - `captchaToken` 与 `listFiles` 均无 `singleflight`，冷启动/过期瞬间并发请求重复轰炸上游；`SelectDirectoryForAccount` 调 `List(dirID, 0, 1)` 仅验证目录，却触发 `listFiles` 爬完多达 1,000 页（50 万条）再切 1 条。
- **解决方案**：
  - 移除单例 `userID`，从 token `sub` 或显式 `accountID` 隔离维度；`captchas`/`lists` 均加 `singleflight` 与按账号隔离的有界 LRU/TTL 淘汰；`SelectDirectoryForAccount` 改为调 `Info`（或 `pikpak.List` 在 `offset==0 && limit==1` 时只拉 1 页）。

### `[PERF-006]` [P0] [已完成] `offline.updateTask` 在写事务内发独立 DB 查询（死锁/快照破坏）且 `advance` 锁后状态覆盖竞态
- **定位**：`internal/offline/sync.go:171-202`（`updateTask`）、`internal/offline/control.go:103-135, 309-333`（`advance`、`recordSubmission`）
- **问题**：
  - `updateTask` 在 `sess.CommitAccount` 已开启写事务（`_txlock=immediate`）并持有 `d.commit` 锁的回调内，第 197 行调 `service.currentMountFor` -> `service.drive.Mount` 在独立连接上查 `d.database`，破坏事务快照隔离，在单连接或连接池紧张时直接自死锁。
  - `advance` 在 L98 拿到 `operations.Lock` 并 L103 重读 `current` 后，仅在 `actionCancel` 时重建 `state`，其余动作沿用锁前陈旧 `state` 且未重检 `RetryAt`，可能把刚写入的 `RetryAt`/`Failures` 覆盖清零立刻重打。
  - `advance:131` 无条件将 `Status` 改为 `StatusRunning`（取消 `StatusFailed` 遇错时会倒退回 `Running`）；`recordSubmission:309, 323` 接收 `sess` 却调 `s.drive.Commit` 绕过 `checkSource()`。
- **解决方案**：
  - `updateTask` 改为在事务内用 `tx.PanAccount` 查询当前挂载（或提前在事务外查询再在事务内复核）；
  - `advance` 拿锁重读 `current` 后统一重建 `state` 并检查 `RetryAt`，禁止 `actionCancel` 将 `StatusFailed` 改回 `Running`；`recordSubmission` 统一改用 `sess.Commit`。

### `[PERF-007]` [P1] [已完成] 26+ 个外部客户端各自建独立 `http.Transport` 连接池；`gfriends` 6.5MB JSON 全量常驻并在头像热路径同步加载
- **定位**：`internal/metadata/providers/http.go:71-73`、`internal/metadata/providers/{avwho,codeav,r18,javbus}.go`、`internal/actors/avleague.go:57-58`、`internal/freejavbt/client.go:72`、`internal/gfriends/client.go:78-109, 222-253, 272-309`、`internal/actors/images.go:171-189, 330-348`
- **问题**：
  - 23 个 metadata provider + `AVLeague`(2 个) + `FreeJavBT` 各自克隆独立 `http.Transport`，同域（如 `pics.dmm.co.jp`）无法复用连接；且 `Avwho`/`CodeAV`/`R18`/`JavBus` 未暴露 `Close()` 致关闭时连接池泄漏。
  - `gfriends` 将 6.5MB `Filetree.json` 全量反序列化常驻内存，刷新时原始 `body`、临时 `fileTree` 与 `allImages` 同时驻留数倍膨胀，每次 `Images()` 仍重复分配 map/slice 去重排序，且 L246 非原子写盘。
  - `actors/images.go:177, 342` 在 Web 头像 HTTP 热路径 `FetchAvatar` 中同步触发 `gfriends.Images()`，阻塞用户页面加载。
- **解决方案**：
  - 所有 `providers` 共享单一 `netx.NewSafeDownloadClient` 实例，各源仅保留独立限流/冷却/白名单/Cookie 并统一实现 `Close()`；
  - `gfriends` 在构建索引时一次性去重排序、流式解码并用 `atomicfile.WriteFile` 写盘；`FetchAvatar` 仅读已就绪本地索引或 DB，不在 HTTP 热路径同步拉取 6.5MB 索引。

### `[PERF-008]` [P1] [已完成] `actors.Service` 快/慢富化队列共用游标互相重置，且 64 分片锁被 8 分钟慢源请求长占
- **定位**：`internal/actors/enrich.go:211-220, 262-335, 378-416`、`internal/actors/service.go:92-98`
- **问题**：
  - `EnrichPending`（快源 `minnano-av`）与 `EnrichSlowProviders`（慢源 `av-league`，1 req/min）共享同一对 `enrichCursor`/`enrichRest`；快队列追平后每次 tick 都执行 `enrichRest=false; enrichCursor=0`，持续把慢队列重置回起点，并发时还互相推跳跳过演员。
  - `enrichPendingProfile:389-415` 持有 `enrichLocks[pid%64]` 执行长达 `8m` 的慢源网络请求，同余 64 的其他演员在快队列全被 `TryLock` 跳过。
- **解决方案**：
  - 为快/慢队列各持独立游标结构体；将 64 分片锁替换为精确 `inFlight map[int]struct{}` + 短锁，仅互斥同一 `pid`。

### `[PERF-009]` [P1] [已完成] 封面重复解码、人脸检测固定跑满 9 轮、原图代理全量解码
- **封面选择与缓存**　`internal/library/scrape/artwork.go` 的 `selectCover` 将原始字节和经 EXIF 校正的图像一起传给 `checkpointArtwork`。`internal/image/cache.go` 直接复用像素生成海报和缩略图。来源提供的 JPEG 海报保留原始字节，海报和背景共用同一缓存地址。
- **人脸检测**　`internal/image/poster.go` 用 `Linear` 缩小检测图，只转一次灰度。正向 3 个角度并行检测，聚类得分 `Q ≥ 10` 时结束。否则复用一块灰度缓冲区搜索 90° 和 270°，合并全部 9 轮结果后按 `Q ≥ 5` 筛选。裁剪使用原图像素，`PosterVersion` 升至 3。
- **原图代理**　`internal/image/resize.go` 的 `Thumbnail` 通过 `image.DecodeConfig` 获取尺寸。原图请求和宽度达标的图片直接返回原始字节。若 JPEG 含 EXIF 且旋转可能使宽度超限，则完整解码确认方向。缓存前检查常见格式的文件尾或声明长度，可拦截常见截断，头尾完整的像素损坏仍可能漏检，带额外尾部数据的 JPEG 可能跳过缓存。
- **验证**　`go test ./internal/image ./internal/library/scrape` 通过，覆盖候选损坏回退、检查点重试、EXIF、3/9 轮分支与侧向坐标映射。两项真人样本测试需设置 `MIYABI_TEST_FACE_IMAGE`，本次跳过。
- **本机基准**　Go 1.27.1，Windows amd64，`-benchmem -count=3 -benchtime=500ms` 的中位数。`BenchmarkThumbnailPassthrough`（1200×1800 PNG 等宽直返）从 8.12 ms、8.71 MB 降至 1.04 µs、5.28 KB。`BenchmarkPosterFaceFallback`（1800×1200 纯色图，9 轮）从 84.73 ms、8.04 MB 变为 87.37 ms、5.27 MB。内存数据为每次调用分配量。

### `[PERF-010]` [P1] [已完成] `ListTasks` 反复解析历史扫描任务，5 处暂停检查绕过队列缓存
- **任务列表**　`internal/library/workflow.go` 的 `ListTasks` 在同一条查询中合并活跃扫描、刮削所属扫描以及复用该刮削的扫描。SQLite 按排队或运行中的刮削 ID 查询 `task_reuse_child` 索引。空闲时刮削子查询返回零行，活跃时仍能找回最近 20 条历史记录以外的关联扫描。`loadReusedTaskEntries` 和 `queryMetadataGroups` 直接读取所需字段，省去两处 `tasks` 自连接。
- **首次升级**　`internal/database/task_indexes.go` 在一个事务内创建 `task_reuse` 关联表、索引和触发器，并一次性读取已完成或失败扫描的 `reused_tasks`。之后由 SQLite 在扫描结束、重试或修改复用关系时同步维护。运行中的扫描直接按状态列出。
- **暂停检查**　`internal/tasks/pause.go` 新增 `Service.LibraryPaused`。工作流汇总、目录编目、目录遍历和刮削的两个检查点共用队列缓存。首次读取加载持久化设置，`SetLibraryPaused` 保存成功后更新缓存。
- **验证**　`database`、`tasks`、`library`、`library/scan`、`library/scrape` 五个包测试通过。覆盖旧库回填、重新打开数据库、查询计划、历史页外关联、重复引用、重试与暂停恢复。
- **本机基准**　`BenchmarkListTasksHistory` 使用 10,000 条历史扫描作为背景数据，另有一个所属扫描和一个复用扫描。Windows amd64，`-benchmem -benchtime=500ms -count=3`，取三次中位数。空闲时 `ListTasks` 返回 20 条，耗时从 21.45 ms 降至 0.410 ms。一个刮削运行时返回 22 条，耗时从 22.16 ms 降至 0.647 ms。

### `[PERF-011]` [P1] [已完成] Emby 重复探测全库演员头像，配置更新等待旧 STRM 重写
- **头像探测**　`internal/emby/actors.go` 和 `client.go` 每轮从 `/Persons` 获取演员列表，按演员 ID 和 `PrimaryImageTag`（兼容 `ImageTags.Primary`）复用已验证的头像。只有主图宽高均有效才记入内存缓存。全部命中时跳过图片详情请求和本地演员目录加载。服务重启后重新验证，切换 Emby 服务器地址时清空缓存。
- **限流和失效**　4 个工作协程共用图片详情限流器，平均每 50 ms 放行一次，头像来源查询间隔为 200 ms。每次成功获取列表后清理过期的 24 小时缺失记录和已离开列表的头像标记。标记变化立即解除旧缺失记录，图片详情接口临时失败时下轮重试。
- **STRM 重写**　`internal/emby/service.go` 在配置持久化成功后比较导出配置。配置相同时跳过导出锁，变化时先取消旧重写再更新导出管理器。旧任务在目录遍历的下一项退出，保存操作仍可能等待当前文件读写完成。启动重写和后续配置更新共用取消机制。
- **验证**　`go test -mod=readonly -count=3 ./internal/emby ./internal/export` 通过。模拟两位演员时，首次探测 2 次，标记相同的下一轮探测 0 次，单人标记变化时探测 1 次。持锁测试覆盖重复保存和新配置取消旧重写的顺序。

### `[PERF-012]` [P1] [已完成] `logging.Writer` 队列饱和时阻塞请求，日志轮转失败后持续丢失记录
- **队列饱和**　`internal/logging/file.go` 的 `Write` 在锁内检查 256 条队列的剩余容量。队满时丢弃新记录并计数，直接返回 `len(p), nil`。`Close` 等待已入队记录写完，返回首个后台错误和队满丢弃总数。磁盘操作持续阻塞时，关闭仍需等待。
- **轮转恢复**　日志超过 5 MiB 时尝试轮转到 `miyabi.log.1`。重命名失败后尝试重新打开原文件，追加触发轮转的记录。30 秒后由下一次超限写入重试轮转，期间文件可暂时超过阈值。若重开失败，当前记录会丢失，下一条记录到来时重新尝试打开文件。
- **验证**　`go test -mod=readonly -count=10 ./internal/logging` 通过，覆盖满队列立即返回、丢弃计数、关闭排空、并发写入、替换已有备份、轮转失败后继续追加和重开失败后的恢复。

### `[PERF-013]` [P1] [已完成] 字幕操作共用全局锁，导出时重复读取文件和影片数据
- **并发控制**　`internal/subtitle/service.go` 的 `Save`、`Delete` 和 `SyncExport` 按影片 ID 互斥。不同影片可以并行处理，等待同一影片时支持请求取消。三条路径都在取得影片锁后读取当前编号并确定导出路径，释放锁后通知 Emby。
- **文件读写**　`Save` 直接用下载内容写入数据目录和导出目录。`SyncExport` 每条字幕只读一次源文件，先比较目标文件大小，等长时按 32 KiB 分块比对。内容有变化时复用源数据原子写入，内容相同时跳过写入和通知。
- **影片查询**　`Save` 在下载前检查影片是否存在，下载完成后读取最新编号。`Delete` 和 `SyncExport` 只查询影片编号。`Preview` 用 SQLite 提取 `metadata.runtime`，缺失时返回 0。只有 `Search` 关联查询影片文件名以判断版本。
- **验证**　`go test -mod=readonly -count=5 ./internal/subtitle` 通过。覆盖同影片重复保存、跨影片并行、通知前释放锁、下载期间改号、等长文件末块差异、重复同步和缺失元数据时的预览。

### `[PERF-014]` [P1] [已完成] 离线恢复反复扫描失败历史，订阅回填逐条写库，大型订阅删除参数超限
- **离线恢复**　`internal/offline/sync.go` 每轮同步读取一次下载配置和偏好，轮询期间的配置修改从下一轮生效。不同 `Hash` 对应同一 `InfoHash` 时，每条记录都接收远端状态。网盘报告失败时，同时保存自动换源资格 `switch_pending`。`recoverSource` 通过 SQLite 部分索引 `offline_pending_recovery` 查找运行中及有待处理动作的失败任务。
- **升级行为**　关闭自动换源期间已失败的任务保留手动换源入口。旧版失败记录中已登记的取消、换源和提交动作继续按原条件恢复。仅有 `RetryAt`、尚未登记动作的旧版失败记录需要手动换源。
- **订阅检查**　`internal/monitor/check.go` 在服务首次检查时清理失去归属的记录，清理失败时下轮重试。日常检查在写入事务中确认订阅仍活跃，避免远程查询期间取消订阅后又写回作品。
- **历史回填**　`internal/monitor/backfill.go` 按页预查作品键和来源 ID，合并同页重复记录，批量新增作品与演员关联，逐条处理需要 FANZA 补充字段的已有作品。作品、关联和页码在同一事务内提交，失败时整页回滚。成功提交非空页后发送一次监控变更通知。
- **取消订阅**　`internal/monitor/subscribe.go` 每批最多查询 500 个作品键。共享作品按新归属分组，每批最多转移 500 条，其余仍归原订阅的作品一次清理。
- **验证**　`internal/database`、`internal/offline`、`internal/monitor` 三个包测试通过。覆盖索引执行计划、历史失败任务手动换源、共用 `InfoHash`、首次清理、重复来源 ID、整页失败回滚和重试，以及 1,001 条共享作品跨批转移。

### `[PERF-015]` [P1] [已完成] 光鸭目录路径重复查询、直链获取、元数据下载与离线任务分页
- **目录路径**　`internal/guangya/client.go` 的 `List` 和 `Info` 按访问会话复用目录名和父目录 ID 链。LRU 缓存容量为 1,024 项，有效期 5 分钟。首次访问陌生路径时仍需逐层查询缺失的祖先名称。同一会话中并发查询同一目录会共享请求，超时为 30 秒，各调用者可独立取消等待。空目录缺少父目录链时补查详情，失败后保留已知名称，下次访问重试。
- **直链与元数据**　`DownloadURL` 直接通过 `detail` 取得文件 GCID，缺失时按视频资源选择规则回退，跳过祖先路径解析。`ReadMetadata` 通过 API 获取直链后使用 `c.media` 下载 CDN 内容，继续处理 Range、读取大小限制和 `Retry-After`。
- **离线分页**　`walkCloudTasks` 在游标重复或第 1,000 页仍需继续时返回上游错误。空页、空游标及调用方提前结束均正常退出。列表聚合失败时丢弃本轮不完整结果。
- **验证**　`go test -mod=readonly ./internal/guangya -count=1` 通过。模拟服务中，视频直链只查询 1 次文件详情，已知完整路径的空目录产生 0 次额外详情查询。首个调用者取消后，另外 12 个调用者通过同一次目录查询取得名称。测试还覆盖缓存过期与隔离、父目录链补查重试、媒体通道及分页循环和上限。

### `[PERF-016]` [P1] [已完成] 封面多层模糊、卡片逐帧重绘和高分屏图片重复加载
- **影片封面**　`web/src/components/movie/movie-cover-overlay.tsx` 和同名 CSS 在封面底部 4rem 内使用单层 `blur(15px)` 和渐变遮罩，沿用原版的 45% 黑色底色和透明度曲线。
- **演员与来源卡片**　`web/src/components/ui/spotlight-card.tsx` 和同名 CSS 用固定渐变绘制光晕与边缘高光。指针移动时只测量当前卡片，通过 `transform` 平移光斑。键盘聚焦时光斑移到焦点元素中心。深浅主题分别沿用原版强度，过渡动画遵循系统的减少动态效果设置。
- **图片加载**　`web/src/components/media-image.tsx` 在前景图加载成功后复用浏览器选中的 `currentSrc` 作为模糊背景。图片来源或请求宽度变化时重置加载状态。
- **验证**　`tsc --noEmit`、改动文件的 Oxlint 检查和 `tests/image-url.test.ts` 两项测试通过。Edge 隔离组件测试中，将宽度从 128 切换到 160 像素，1× 屏请求 128、160 两个版本，2× 屏仅请求 256、320 两个版本。每个宽度均只请求一次，背景地址与 `currentSrc` 一致。视觉修正后，用同一张高对比度样图比较封面效果，并检查深浅主题下光斑位置、透明度和键盘焦点。

### `[PERF-017]` [P1] [已完成] 卡片级弹窗重复挂载、SSE 批量刮削引发请求风暴、首屏 `useTasks()` 废请求与 401 探测双开流
- **卡片操作**。`LibraryMovieCardView` 在打开右键菜单时挂载 `LibraryMovieActions`，选中「纠正番号」或「字幕下载」时才挂载对应弹窗。菜单关闭后，待弹窗退出、刮削提交和 MPV 启动请求结束，卡片即释放操作组件。
- **批量刮削**。`TaskEventsProvider` 将媒体库列表、卡片状态和离线列表的刷新合并到同一个 2 秒窗口。首次变更立即刷新，窗口内后续变更合并到窗口末尾。窗口外的独立离线变更立即刷新。演员数据在媒体库变更停止后刷新一次，重连时补齐待处理的刷新。
- **任务快照**。`useTasks()` 在 SSE 连接中和已连接时跳过首屏 `GET /api/tasks`。连接不可用时回退到 HTTP。首次连接和原生重连均在 15 秒内等待有效任务快照，心跳和版本事件无法延长该期限。鉴权探测使用 `/api/auth/config`，会话过期时停止重试。
- **回归验证**。`web/tests/task-events.test.tsx` 模拟 1 秒内 40 组分开发送的媒体库与离线变更，卡片状态和离线列表各读取 2 次（首次和窗口末尾）。该测试与 `web/tests/task-stream-availability.test.tsx` 同时覆盖首屏查询开关、断线回退、重连和鉴权探测。

### `[PERF-018]` [P2] [已完成] 全栈高频查询、缓存淘汰与前端订阅开销

- **缓存与预热**。`ttlcache` 在读取时移除过期项，写入时按 TTL 周期清理，容量满时优先回收过期项，再淘汰最早到期项。`offline.warmMetadata` 在启动协程前按标准化番号去重，最多并行预热 2 部，满载时跳过。服务关闭时取消并等待在途工作。
- **演员归并与详情**。`actors.ReconcileIdentities` 每批读取 500 份档案的身份字段，保留跨批次的别名和来源 ID 关联。别名合并使用集合查重，历史补录使用一条条件更新。`Detail` 在一次查询中统计去重影片数和图库数，同时识别并发合并。`FetchAvatar` 批量查询已启用来源的头像，按原有来源优先级和图片顺序回退。
- **FANZA**。同次刮削跨分页和关键词复用已查过的候选 ID，发现两个不同商品精确匹配时提前返回冲突。每个关键词最多查 3 页，每页 40 条。第三页仍有后续结果时保留冲突判定，防止尚未读取的同番号商品造成误配，并省去最后一批身份请求。候选完全不重复且两个关键词均需翻满三页时，含详情的最坏情况仍为 13 次请求。
- **任务与列表**。媒体库按实际入队类型唤醒扫描或刮削池，暂停时只通知界面，恢复时唤醒两个池。`BrowseMovies` 使用一个文件来源条件。媒体库和播放历史总数为零时直接返回空列表。`FilterOptions` 按来源和媒体库版本合并并发查询，共享读取限时 30 秒。
- **目录解析**。`drive.ResolveFolder` 在同一云盘实例内按账号、授权版本、根目录、影片、目录和扫描批次合并并发请求，调用方可独立取消等待。共享解析限时 2 分钟，提交前核对占位记录。确认没有可播放文件的结果缓存 30 秒，最多 256 项。新扫描和授权变化会绕过旧结果，远端错误可立即重试。
- **API 与 SSE**。预览图共享读取限时 30 秒，断开的客户端立即结束等待。预览图和演员图库成功请求跳过访问日志，失败仍记录。`app.taskViews.List` 已按任务通知版本共享快照。`api.taskEventsHandler` 另按订阅版本合并同时进行的关注目标查询，限时 5 秒。后续连接重新读取，覆盖演员合并直接迁移关注的场景。
- **前端**。搜索复用 `ActorAvatar` 的 128 像素缩略图。浏览徽章仅在有有效 ID、状态已返回且需要展示时订阅。批量影片状态请求在最后一个消费者取消时中止。可播放卡片悬停或聚焦时预加载播放器。`ThemeSync` 仅在实际明暗切换时同步刷新样式。JavDB 状态在挂载、回焦和账号变更时刷新，验证码错误即时更新状态，移除 30 秒轮询。
- **回归验证**。12 个 Go 包的定向测试通过，覆盖跨批次合并、候选去重与冲突、预热并发、空目录重扫、任务池唤醒、SSE 共享读取及独立取消。前端 `browse-history`、`movie-state`、`javdb-status` 共 17 项测试通过，定向 TypeScript 与 Oxlint 检查通过。

---

## 三、一致性（前后端契约、多源语义、API 与交互规范）

### `[CONS-001]` [P0] [已完成] 按账号隔离文件 ID，防止同号文件覆盖和目录占位符误删

- **数据库升级**。`internal/ent/schema/file.go` 使用 `(account_id, file_id)` 复合唯一索引。`database.Open` 先建立新索引，再移除旧版 `files_file_id_key`，保留已有行、影片关联和按裸 ID 查询旧链接的普通索引。升级可重复执行。
- **扫描与目录解析**。扫描按账号读取旧记录、写入文件并更新未变化文件的扫描标记。目录占位符和展开后的视频按复合键写入。解析时先限定账号、核对根目录和扫描批次，再按已确认的行主键移除占位符。
- **播放与导出**。新云盘 STRM、MPV、播放清晰度切换和续播使用带账号的文件引用。访问网盘时传回原始文件 ID。旧链接在唯一匹配时继续可用。多账号同号时，中继返回冲突，回导跳过歧义记录，播放器跳过无法确定归属的旧进度。
- **旧数据恢复**。若旧版已经覆盖索引，升级后需对受影响的账号执行完整扫描以重新发现文件。旧 STRM 出现歧义时，完整扫描或重新导出可生成带账号的链接。增量扫描会跳过已有导出目录。
- **回归验证**。9 个 Go 包的定向测试通过，覆盖旧库升级与重开、同账号唯一性、跨账号同号重扫、目录解析、STRM 导出与回导、中继和本地及云盘续播。

### `[CONS-002]` [P0] [已完成] 统一三家网盘的授权错误与续期处理，修复 PikPak 换源、限流和播放回退

- **文件缺失与换源**。`internal/pikpak/client.go` 的 `getFile` 将目标文件的 HTTP 404 映射为 `pan.ErrNotFound`，供 `offline.remoteHasVideo` 判断是否换源。父目录、账号和验证码接口的 404 保留为上游故障，避免误清仍存在的离线结果。
- **限流与重试**。PikPak 仅在失败响应中识别限流，正常列表中的“限流”和“rate limit”文件名可以正常读取。429 和限流消息触发冷却，5xx 通过 `domain.HTTPError` 保留状态码和 `Retry-After`。
- **账号授权**。`internal/pan/http.go` 的 `IsAuthRejection` 识别 HTTP 401，以及 400、403 响应中明确的 OAuth `error` 值 `invalid_grant` 和 `invalid_token`。普通 403 与 PikPak 验证码初始化失败保留账号凭证。
- **令牌续期**。PikPak 与光鸭先检查 HTTP 状态，再通过 `pan.RefreshResponse` 处理成功响应。缺少访问令牌且没有明确授权错误时，返回上游错误。三家网盘续期时优先使用新刷新令牌，省略时沿用旧值。115 首次授权仍要求完整凭证。
- **播放与离线任务**。PikPak `DownloadURL` 仅返回原文件直链。缺少直链时返回 `pan.ErrDownloadUnavailable`，由 `drive` 调用 `PlayURL` 获取转码清晰度。三家网盘统一输出小写磁力哈希，既有大写哈希仍可匹配。
- **回归验证**。`go test -mod=readonly -count=1 -p 1 ./internal/pan ./internal/pikpak ./internal/guangya ./internal/drive ./internal/offline` 通过。使用本地模拟响应覆盖目标文件与父目录 404、验证码拒绝、限流关键词、续期失败与令牌轮换、转码回退和哈希大小写。

### `[CONS-003]` [P3] JavDB 搜索页直接打开 `?q=1234567` 时丢失数字关键词
- **定位** `web/src/features/discover/javdb-search.ts:8` 的 `validateJavDBSearch`。
- **触发条件** 直接打开 `?q=1234567` 时，TanStack Router 将 `q` 解析为数字。校验函数只接受字符串，因此丢弃该关键词。
- **影响范围** 搜索框提交字符串 `1234567` 时，TanStack Router 默认生成 `?q=%221234567%22`，解析后仍为字符串，可通过校验。
- **待修复** 将 `q` 中的有限数字转换为字符串，再沿用现有的 `trim()` 和空值校验。

### `[CONS-004]` [P0] [部分完成] Windows MPV 桥接脚本的 UA 截断与参数注入风险
- **定位** `internal/api/mpvbridge/install-mpv-bridge.ps1`、`internal/api/mpv_link.go`、`internal/strm/relay.go` 的 `MPVTargets`。
- **已修复** 桥接脚本完整传递含空格的 User-Agent（UA），按后端 `url.QueryEscape` 的规则解码链接，跳过格式不完整的查询参数，并正确处理 MPV 安装路径中的单引号。
- **本机回归** Windows PowerShell 5.1 下，修复前 MPV 实际发出的 UA 只有 11 个字符。修复后媒体和外挂字幕请求均携带完整的 111 个字符，与后端定义一致。本地测试媒体播放完成，MPV 正常退出。
- **115 实测** 通过 `/api/mpv-link` 获取中转地址，仅请求媒体的首个字节。
  - 对同一条以完整 UA 获取的 CDN 直链，完整 UA 返回 `206`，截断 UA 返回 `403`。
  - 分别使用两种 UA 从 `/api/strm/play/` 发起请求，均经 `302` 跳转后返回 `206`。在本次样本中，即使 UA 被截断，经中转仍能读取首个字节。
- **待复核** 已收紧媒体和字幕链接的输入校验。参数注入风险尚未独立验证，保留 P0 跟踪。
- **生效方式** 已安装桥接程序的用户需重新运行新版 `install-mpv-bridge.ps1`，以更新本机的 `mpv-open.ps1`。

### `[CONS-005]` [P1] [已完成] 修复元数据 Provider 的图床、标题、番号、标签本地化与页面编码问题
- **R18 图床** `internal/metadata/providers/r18.go` 将 `https://pics.r18.com/` 下的封面和预览图映射到白名单中的 `pics.dmm.co.jp`，保留路径和查询参数。`Media` 与 `MediaHeader` 同时兼容旧缓存地址。
- **标题与标签** CodeAV 将日文原题写入 `OriginTitle`，`Title` 保留英文译名，缺失时回退到原题。合并时优先使用原题。CodeAV 用 `errors.Is` 判断未找到错误。`internal/javdb/tag.go` 优先采用繁体分类名，缺失时回退到原名。
- **番号与媒体** OnePondo 接受 `050826_001` 和 `050826-001`。FC2、HEYZO、Pacopacomama 在 `Fetch` 入口调用 `codeid.Normalize`。JavBooks 和 JavBus 用 `IsFormatEquivalent` 核对详情页番号。JavBus 支持无代理直连，并通过 `Close()` 释放媒体客户端的空闲连接。
- **页面编码** `internal/netx/polite.go` 保留响应头。`internal/metadata/providers/http.go` 的 `getHTML` 将 `Content-Type` 传给 `charset.go`，依次检查 BOM、HTTP 字符集和页面声明。无可用声明时保留有效 UTF-8，否则按 EUC-JP 解码。
- **验证** `metadata/providers`、`metadata`、`netx` 和 `javdb` 四个包的非 Live 测试通过。经本机代理实测，`SSIS-001` 的旧图床 TLS 握手失败，映射后的封面和首张预览均可下载并解码为 JPEG。线上验证仅覆盖该样例。

### `[CONS-006]` [P1] [已完成] `openFile` 查询已包含 HLS 播放所需的文件 ID
- **源码核对** `internal/playback/files.go:55` 的 `openFile` 已选取 `file.FieldFileID`，与 `StartMovie`、`PrimaryFile` 一致。
- **文件 ID 传递** `openFileRecord` 将包含文件 ID 的记录传给 `ResolveFolder`，解析后改用实际视频的 ID。旧记录缺少 `PickCode` 时，`sess.Info` 使用当前文件 ID 补查。`StartHLS` 通过 `domain.FileReference` 返回带账号信息的文件引用。
- **验证范围** 已核对上述代码路径，未运行播放回归测试。

### `[CONS-007]` [P1] [已完成] 统一内嵌中字与影片徽章判定，按字幕语言和有效挂载计算标记
- **字幕识别** `internal/domain/subtitle/label.go` 的 `HasChineseSubtitle` 复用 `HasHardSubtitle`。`-UC` 同时标记无修正和中字，`-U` 仅标记无修正。紧接至少两位数字的 `C`、`CH` 也识别为内嵌中字，避免将 `.2CH` 声道标记误判为中字。
- **字幕语言** `internal/movieflags/flags.go` 优先读取字幕表的 `language`。`zh-CN`、`zh-TW` 均显示中字徽章，仅在语言为空时按文件名判断。
- **挂载范围** 仅本地文件和当前挂载的账号与目录组合贡献文件级中字、无修正和破解标记。影片关联的在线字幕独立判断。
- **验证** `domain/subtitle`、`movieflags`、`library`、`playback` 和 `subtitle` 五个包的非 Live 测试通过，覆盖字幕后缀、语言冲突、同账号切换目录和本地文件保留。

### `[CONS-008]` [P1] [已完成] 按启用源隔离媒体库，统一本地和云盘重刮削

- **源作用域**。`Service.enabledSources` 按账号和根目录限定列表、详情、筛选及计数。停用或删除源后，仅属于该源的影片不再显示。仍有其他启用源提供文件的影片继续显示。
- **旧索引迁移**。本地文件的 `RootID` 使用实际根目录。升级后，各目录首次成功遍历时，`migrateLocalRoot` 按路径边界迁移旧的 `RootID = "local"` 记录，无需手动修改数据库。迁移前，旧索引对应的影片可能暂时不可见。
- **扫描清理**。`removeStaleLocalFiles` 按账号和根目录查询索引，复用本次遍历的媒体路径集合，每批最多清理 500 条失效索引。扫描未发现任何媒体时保留现有索引，防止存储未挂载时误清空媒体库。
- **重刮削**。单部重刮削、改番号和批量重试共用 `rescrapeSource`，覆盖本地、115、光鸭和 PikPak。仅使用本地元数据的目录不参与在线重刮削。跨目录 STRM 引用不会触发其他目录影片的自动刮削或状态更新。
- **回归验证**。`internal/library` 和 `internal/library/scan` 定向测试通过，覆盖停用源、旧索引迁移、分批清理、跨目录隔离和无云盘时的本地改番号。光鸭和 PikPak 已验证任务入队及来源归属，尚未使用真实云盘账号联调。

### `[CONS-009]` [P1] [已完成] 统一订阅作品来源优先级，避免每日重复写入和取关误删共享作品

- **作品来源**。订阅表新增 `source` 字段。迁移、新作检查和历史回填按 `WorkKey` 识别同一作品，优先保留 FANZA 的 `TargetID` 和非空元数据，缺失的标题、封面、发行日期可沿用 JavDB 数据。
- **旧库升级**。启动时，`MigrateWorkKeys` 在事务内回填来源、合并重复作品、保留演员关联，并将能匹配的旧游标 ID 转成 `WorkKey`。已执行过旧版迁移的数据库也会执行此次升级。仅迁移旧记录时需要根据番号和常见前缀 CID 格式推断来源。
- **每日检查**。`promoteSeenFanza` 按 `WorkKey` 和 `TargetID` 一次批量查询已见作品，只升级尚未采用 FANZA 数据的已有记录。已移除的作品不会因此重新创建。
- **取关转移**。`Remove` 优先查询演员作品索引，再依次按 `WorkKey` 和 `TargetID` 匹配其他演员的已见游标。仍有关联的作品转给其他已关注演员。
- **回归验证**。`go test -mod=readonly ./internal/monitor` 通过。40 部已见作品的用例中，首次检查只写入 1 条需要升级的记录，重复检查执行 1 次批量查询、0 次作品写入。另覆盖旧库迁移、元数据补齐和来源升级后的取关转移。

### `[CONS-010]` [P1] [已完成] 统一前端列表页的分页越界处理、URL 校验、搜索历史、错误提示与滚动行为

- **分页越界**。影片、演员列表与参演作品、观看历史、订阅作品共用 `useListPagination`。页码越界时保留筛选条件，回到最后有效页，无记录时回到首页。占位数据、刷新中的数据和失败的请求不会触发回退。探索与 JavDB 搜索只返回 `has_more`，非首页没有结果时仍可通过分页器返回上一页。
- **URL 校验**。非法页码回退到首页，非法筛选项单独恢复默认值，其他有效参数保留。影片、演员和 JavDB 搜索统一去除关键词首尾空白。
- **导航与滚动**。影片和演员的防抖搜索、自动页码纠正均用 `replace: true` 替换当前历史记录。列表路由更新查询参数时使用 `resetScroll: false`，用户主动翻页时由 `ListPagination` 平滑回顶。
- **错误提示**。列表、媒体库各分区和 JavDB 搜索登录状态的错误提示使用 `describeApiError` 展示接口错误详情，保留原有重试入口。
- **回归验证**。10 个测试文件中的 38 个用例全部通过，覆盖非法参数、越界回退、占位数据和请求失败等场景。改动文件通过 Oxlint 和 `git diff --check`。全量类型检查仍受 `web/tests/task-submission-notification.test.tsx:89` 缺少 `menuOpen` 和 `onIdle` 两个属性影响。

### `[CONS-011]` [P1] [已完成] 修复影片页含逗号名称的多选筛选，补充选项加载提示与失败重试

- **多选参数**。影片页使用 TanStack Router 原生数组保存 `actors`、`makers` 和 `series`。重新打开链接时，名称中的逗号和引号会完整保留。解析时去除首尾空白，过滤空值、非字符串和重复项。
- **旧链接兼容**。旧版字符串参数仍按逗号拆分，下次更新筛选条件或翻页时改用数组。旧链接无法区分名称内的逗号与分隔符，遇到这类名称需重新勾选并保存新链接。
- **加载与重试**。`MovieFilterBar` 首次加载选项时显示骨架屏，搜索和清除操作仍可用。加载失败时展示接口错误详情和「重试筛选项」按钮，后台刷新失败时保留已有选项。
- **回归验证**。`movies-search.test.ts` 和 `movies-filter.test.tsx` 共 8 个用例通过，覆盖特殊字符往返、旧链接解析、去重及加载失败时的界面状态。改动文件通过 Oxlint 和 `git diff --check`。全量类型检查仍受 `web/tests/task-submission-notification.test.tsx:89` 缺少 `menuOpen` 和 `onIdle` 两个属性影响。

### `[CONS-012]` [P1] [已完成] 明确设置开关的生效时机，统一表单提交和操作反馈

- **配置型开关**。Emby 和网络代理打开后展开输入区，点击「保存并启用」或按回车后生效。已启用时按钮显示「保存」。同步演员头像随 Emby 配置保存，测试连接独立执行。关闭已启用的服务会立即提交停用请求，失败时恢复开关并保留输入草稿。
- **独立设置**。数据源和下载偏好继续即时保存。下载偏好在提交期间显示所选值并禁用控件，成功后不再弹出通知，失败时恢复原值并提示原因。
- **账号操作**。JavDB 登录表单支持回车进入验证码流程，验证码获取和登录错误在弹窗内显示。清除账号需单独点击并确认。各配置区沿用原有输入校验，未新增 URL 校验。
- **操作反馈**。清除 JavDB 账号、退出网盘登录失败时由 `meta.errorTitle` 触发全局提示。关注成功提示由关注按钮发出。普通通知与任务通知共用 Sonner 关闭按钮，任务取消和重试仍为独立操作。
- **回归验证**。8 个测试文件共 34 个用例通过，覆盖表单按钮语义、配置缓存恢复、通知关闭与任务操作等。Oxlint 和 `git diff --check` 通过。全量类型检查仍受 `web/tests/task-submission-notification.test.tsx:89` 缺少 `menuOpen` 和 `onIdle` 两个属性影响。

### `[CONS-013]` [P2] [已完成] 统一 API 错误响应、缓存策略、播放鉴权与配置校验

- **错误响应**统一由 `errorCode()` 映射业务错误码，保留 `errors.Is` 的自定义匹配语义和 `codedError` 接口。请求绑定失败、头像及预览图宽度无效时返回中文提示。请求体超限返回 413，跨来源修改请求被拒绝时保留 403 和 `CROSS_ORIGIN_DENIED`，并记录错误诊断。
- **缓存策略**以 `/api` 路由组的 `no-store` 为默认值。媒体库封面改为 `private, max-age=31536000, immutable`，其他图片、播放流、事件流和日志沿用各自的缓存策略。日志查询先校验 `limit`，再读取元数据，复用 `etagMatches()` 匹配弱标签、多个候选值和通配符，命中时返回 304。
- **播放与登录**共用一致的请求协议判断。登录 Cookie 和 MPV 链接仅在直连 TLS 或可信代理转发 HTTPS 时按 HTTPS 处理。JWT 校验签发方和主体。STRM、本地播放与字幕文件路由统一在绑定路径参数前执行播放鉴权。
- **接口兼容性**方面，批量重刮入队后返回 202，保留 `created`、`reused` 和 `skipped` 三项计数。`GET /api/subscriptions` 继续按 `page` 和 `limit` 分页，返回前端约定的 `SubscriptionItem[]`，无需额外查询总数。
- **地址校验**由 Emby 启用保存和测试连接共用，服务器地址须使用 HTTP 或 HTTPS 且包含主机名。禁用时仍可保存未填完整的配置。默认 `PublicURL` 使用 `net.JoinHostPort` 拼接主机和端口。
- **回归验证**已通过 `go test -mod=readonly ./internal/api ./internal/emby ./internal/config` 和 `git diff --check`。

### `[CONS-014]` [P2] [已完成] 统一网盘来源、存储约束、分页与界面术语
- **网盘来源** 挂载和会话显式返回 `115`，兼容旧记录的空来源。光鸭客户端提供根目录信息，并声明离线任务缺少目标目录。手动重刮按账号与目录 ID 判断是否复用任务。
- **媒体请求** 三家网盘共用 `pan.OpenMedia` 和 `netx.NewTransport`。仅转发播放所需的请求头，使用 `identity` 编码，保留各自的默认 UA。请求失败和重定向异常不在错误文案中显示签名地址。
- **存储约束** 演员图片必须归属档案，随档案级联清理。升级时将旧库中归属为空的图片记录移至 `actor_images_recycle`。清空评分时同步将 `rating10` 归零。
- **分页和显示** 非正页码从第一页开始。光鸭按远端页号推进，扫描和选目录按累计收到的条数判断是否继续。影片详情、播放器和筛选统一使用「制片商」，缺失字段显示「暂无」。演员卡片与详情共用来源名称映射。
- **验证** 网盘、网络、数据库和订阅相关包，以及媒体库来源、重刮去重定向测试通过。扩大检查时仍有两个本地扫描用例失败，前端类型检查在 `task-submission-notification.test.tsx:89` 报缺少 `menuOpen` 和 `onIdle`。

---

## 四、无效冗余（死代码、重复实现与未清理脚手架）

### `[RED-001]` [P1] [已完成] 关注页演员单选、完整头像列表与详情按需解析 JavDB 影片 ID
- **演员选择**。`/api/subscriptions/targets?kind=actor` 按订阅 ID 倒序返回全部演员和头像。默认选中首位，重复点击保留页码，切换演员回到第一页，失效链接回退首位并清理 URL。选中演员后才加载其作品，同一演员翻页时保留上一页数据。
- **头像横条**。鼠标悬停或键盘聚焦时显示姓名，窄屏副标题显示当前演员。选中头像滚入可视区域，缺图时显示姓名首字。
- **影片详情**。关注卡片缺少评分时隐藏徽章。打开详情时优先复用已知 ID 和本地元数据缓存。JavDB 已登录且来源已启用时，缺少 ID 的请求可按番号搜索。仅采用唯一匹配的 ID，核对详情后写入 `MetadataCache`，首次磁链查询使用解析结果。
- **验证**。`monitor`、`catalogue`、`metadata`、`metadata/providers` 四个 Go 包非 Live 测试、前端 21 项定向测试、定向 Oxlint 和全量 TypeScript 检查通过。JavDB 使用模拟响应验证。

### `[RED-002]` [P1] [已完成] 云盘扫描统一遍历，修复目录与散落视频混扫计数覆盖
- **扫描流程**。`internal/library/scan/walker.go` 统一普通与目录模式的分页、暂停、续扫和对账。`catalog.go` 对番号目录保留已有文件或每 100 个目录批量写入占位符。目录遍历移除重复的 `applyKnownCodes` 预查，单文件目标扫描仍在读取 NFO 前检查已有身份。
- **统计口径**。`Movies` 按当前账号、挂载根目录及 `ScanID` 关联的唯一 Movie ID 统计，含新增、已有及增量保留的影片。`persist.go` 在提交成功后计入影片，续扫时从数据库恢复。`VideoFiles` 只计本轮实际列出的视频，等于匹配与未匹配之和。目录和视频 ID 在本次遍历内去重，辅助文件在单目录内去重。
- **目录保留**。父目录 ID 合并为 `IN`，子路径与 `reconcile.go` 共用带目录分隔符的 `substr` 精确匹配。`UPDATE … RETURNING` 同时取回保留的影片 ID，计入检查点。
- **2026-12-14 线上实测**。通过本机 Miyabi 的网盘列表接口读取三个已挂载目录，工作区 `scanRun.walk` 在隔离 SQLite 库执行扫描和对账。三家各跑目录全量、目录增量、普通全量中断恢复、普通增量，另在 115 补测两种恢复场景。14 组均到达 `done`，任务影片数与库中实际关联的唯一影片数一致。

| 网盘 | 目录全量占位符 | 目录全量视频 | 普通全量视频（匹配 / 未匹配） | 四组各自的影片数 |
| --- | ---: | ---: | ---: | ---: |
| 115 | 21 | 1 | 53（21 / 32） | 21 |
| 光鸭 | 12 | 0 | 31（12 / 19） | 12 |
| PikPak | 2 | 1 | 5（3 / 2） | 3 |

- **混扫与恢复**。PikPak 同层的 2 个番号目录与 1 个散落视频共计 3 部。115 目录模式提交 21 个占位符后中断，从根检查点重放仍为 21 部。普通模式从第 25 个目录检查点恢复，完成 30 个目录后仍为 53 个视频、21 部影片。
- **覆盖边界**。线上样本均为单页目录，跨页去重由本地回归测试覆盖。暂停期间将已扫描视频移动到待扫目录的情形尚未实测，续扫时文件级计数可能重复，最终影片数按数据库关联去重。

### `[RED-003]` [P1] [已完成] 网盘与元数据来源复用公共逻辑，统一简单 TTL 缓存和图片原子写盘
- **网盘**。光鸭和 PikPak 复用 `pan` 的设备登录、磁力解析、容量换算、错误映射、媒体请求和限长读取逻辑。115、光鸭和 PikPak 统一用 `ClampProgress` 将离线进度限制在 0–100%，保留来源提供的小数精度和进度未知标记。
- **元数据与爬虫**。`hostMatches` 统一匹配域名及子域名，FC2、FC2DB 和 H0930 的图片地址拒绝显式端口。各来源复用 `metaContent`、`htmlx.RawText` 和日语日期解析函数。磁链和推荐查询通过 `storedJavDBID` 仅读取影片的 `Metadata` 字段。
- **1pondo 系列**。Pacopacomama、10musume、OnePondo 和 Muramura 共用 `decodePondoMovie` 解码响应并核对 `MovieID` 和 `SiteID`，通过 `pondoDetails` 组装公共字段。身份不符时，Pacopacomama 报告响应错误，其余三站返回 `metadata.ErrNotFound`。
- **TTL 缓存**。媒体库列表计数、筛选项和图片请求失败记录复用 `ttlcache`。列表计数支持按条目设置有效期，图片失败缓存满时拒绝写入。`scrape.dirCache` 独立管理目录数和文件总数两项上限，支持主动失效与强制刷新。
- **图片写盘**。原图和缩略图通过 `atomicfile.WriteFile` 写入，临时文件同步到磁盘后再替换目标文件。零字节文件按缓存未命中处理，原图可在下次保存时重写，缩略图在下次请求时重新获取。
- **验证**。`atomicfile`、`image`、`metadata/providers`、`pan`、`guangya`、`pikpak` 六个 Go 包的定向测试通过，覆盖替换失败清理、写入失败后重试、零字节图片恢复、影片身份校验、字符串数值解析和进度边界。

### `[RED-004]` [P1] [已完成] 精简后端接口和冗余分支，复用播放候选解析与字幕解码
- **播放与字幕**。`StartMovie` 和 `PrimaryFile` 共用文件查询、目录展开及候选排序。播放保留续播优先和副本回退，识别 STRM 时复用已定位的路径。MPV 直接使用打开文件时取得的网盘来源。HLS 代理移除不可达的转发分支。`Cues` 和 `Text` 共用读盘和解码逻辑，`Cues` 按影片和字幕 ID 查询。
- **API 与订阅**。`CatalogueManager` 直接声明 `Tags` 和 `SearchPage`，移除未消费的 `Browse`、`MovieDetail`。详情和磁链共用查询参数。`LibraryManager` 移除 `StartIncrementalSync` 声明，存储源 `Replace` 在内部判断是否触发增量扫描。空订阅更新直接返回已有记录，显式恢复订阅仍重新调度并清除错误。
- **目录与缓存**。发布流程和跨包测试共用 `scrape.Directories`，命中目录缓存时核验视频的实时位置。Emby 路径映射只计算一次相对路径。切换服务器时通过 `clearCache` 清空头像缓存，并发任务执行时再次检查期间新增的未命中记录。
- **代码清理**。移除 `exportConfig`、`directoryEntries`、`DefaultPacing`、`Candidate.Kind`、旧版 `Drive.OpenMedia` 和 `pan.requestGap`。`ActorFeed` 移入测试，光鸭的 `videoResourceInfo` 改为私有类型。演员全量合并仍使用分组循环，多个包的测试通过 `nfo.Movie.Poster` 读取海报路径。
- **验证**。`api`、`source`、`playback`、`monitor`、`subtitle`、`emby`、`library/scrape`、`library/scan`、`guangya`、`drive`、`pan` 共 11 个包的测试通过（跳过 `Live` 和 `Integration`）。`app` 定向测试覆盖视频移动或删除、保存存储源触发扫描和启动时按来源增量同步。

### `[RED-005]` [P2] [已完成] 统一 VideoJS 样式入口，复用子菜单结构并清理未使用的样式
- **样式入口**。`video/skin.tsx` 统一引入 `styles/video/base.css`，由该文件加载基础样式、字幕样式和视频主题。移除 25 个 UI 组件中的 100 行重复导入及 27 处 `'use client'` 指令。
- **主题与响应式布局**。保留 `default` 视频主题、小尺寸播放器的字幕定位和浏览器兼容规则。移除独立音频主题、直播预设、`neutral`、`compat`、`scaffold` 主题及未使用的 Web Component 选择器。`web/src/styles/globals.css` 移除 12 个媒体断点变体和 `mask-media-volume`、`mask-media-volume-open` 两个工具类。
- **设置菜单**。音轨、字幕、倍速和自定义选项共用 `ui/submenu.tsx` 的触发器、返回项和内容布局。各菜单保留自己的选项来源和状态管理，主菜单与子菜单共用 `Menu.Content` 样式。
- **验证**。TypeScript 类型检查、Oxlint、CSS 解析和 `git diff --check` 均通过。使用模拟的底层组件对比主菜单和四个子菜单，重构前后的 JSX 结构与类名一致。未执行生产构建和浏览器交互测试。

### `[RED-006]` [P2] 前端零引用导出、未裁剪 UI 样板与只写不读的侧边栏 Cookie
- **定位**：`web/src/components/ui/sidebar.tsx:67-84`、`web/src/components/ui/tooltip.tsx:39`、`web/src/components/ui/{dropdown-menu,input-group,select,field,popover,sheet,dialog,textarea}.tsx`、`web/src/api/client.ts:49`、`web/src/api/subscriptions.ts:84,109`、`web/src/api/tasks.ts:129`、`web/src/components/movie/movie-card.tsx:12`、`web/src/features/movie-detail/metadata.tsx:13`、`web/src/features/{settings/emby-section.tsx:124, settings/network-section.tsx:93, discover/browse-params.ts:8-10}`
- **问题**：
  - `sidebar.tsx:81` 切换侧栏时写入 `document.cookie = 'sidebar_state=...'` 却**从未读取**，刷新页面折叠态必定丢失；`tooltip.tsx:39` 残留 Radix 死属性 `data-[state=delayed-open]:*`（本项目使用 Base UI）。
  - `textarea.tsx` 仅被 `input-group.tsx` 引用，而全仓未在任何地方渲染 textarea；`sidebar`/`dropdown-menu`/`input-group`/`select` 等保留约一半零引用样板导出。
  - 零引用导出/属性/死分支：`apiPatch`、`subscriptionListOptions`、`actorFeedOptions`、`isTaskStatus`、`movie-card` 的 `movie.title`、`metadata.tsx` 的 `zone` prop，以及 `emby-section:124`/`network-section:93`/`browse-params:8-10` 的不可达分支。
- **解决方案**：
  - 侧边栏改用 `localStorage` 真实持久化（或移除无用 cookie 写入）；按需清理零引用导出、死属性与死分支。

### `[RED-007]` [P2] [已完成] 前端跨页面重复粘贴与冗余数据请求
- `LibraryPlayerDialogProvider` 统一管理媒体库、影片列表、演员详情、历史记录和顶栏搜索的播放入口。媒体库详情与已入库的发现页详情均可通过 `library_id` 播放。
- 首页预取和最近加入共用 `recentMoviesOptions()`，从 `/api/library/browse` 取 12 条并复用 `total`、`source`。旧列表地址 `/api/library/movies` 保留为同一处理函数的兼容入口。
- `MovieInfo` 复用父组件的详情查询。`MovieHero` 与 `LibraryMovieBadges` 共用 `MovieQualityBadges`，各自保留原样式。存储源卡片与演员卡片已使用 `SpotlightCard` 默认属性，无需修改。

### `[RED-008]` [P2] [已完成] 网盘响应重复拷贝与 SQLite 启动时重复清理历史数据
- **网盘响应** `internal/api/pan.go` 直接返回 `drive.AccountStatus`。无账号时，列表接口返回 HTTP 200 和 `[]`。文件分页响应复用文件与路径切片，保留 `null` 与 `[]` 的区别，并排除内部字段 `GCID` 和 `UploadTime`。
- **SQLite 迁移** `internal/database/sqlite.go` 启动时读取 `PRAGMA user_version`。版本低于 1 时，Ent 建表前在一个事务中清理冲突别名并回收孤儿图片，建表后在另一个事务中清理旧文件索引和 `name_zht` 列并写入版本 1。每次启动仍执行 Ent 结构和业务索引维护。
- **并发与重试** 两个阶段各自在取得写锁后复核版本。若其他连接已提交版本 1 或更高版本，当前阶段直接跳过。后置事务失败时，旧索引、旧列和版本号一起回滚。多进程同时首次升级时，版本写入前的清理仍可能重复执行，因此前置操作保持幂等。
- **回归测试** `pan_response_test.go` 使用真实网盘服务和临时空库验证空账号响应。`sqlite_test.go` 通过列状态和版本号验证重复启动、另一连接先提交版本、迁移失败回滚与重试，未模拟多进程同时启动。

---

## 五、过度设计（不必要抽象、接口污染、微文件碎片化）

### `[OVER-001]` [P1] [已完成] `netx.ThrottleTransport` 默认限流策略重复，等待占用并发槽位且可能重复扣费
- **定位** `internal/netx/throttle.go`（`DefaultThrottleOptions`、`admit`、`tryAdmit`、`roundTripAttempt`）和 `internal/netx/window.go`（`waitDuration`、`record`）。
- **原问题** 默认分钟、小时窗口与令牌桶的目标速率相同。请求在限流等待和重试退避期间持续占用并发槽位。共享冷却延长时，同一次发送尝试可能重复消耗令牌和窗口额度。
- **已完成**
  - 默认使用每 500 ms 补充一个令牌、容量为 1 的令牌桶，并保留 2 个并发槽位。需要严格滚动配额时，可将 `MinuteLimit` 或 `HourLimit` 设为正数，分别启用对应窗口。
  - 每次发送前先准备请求体，再统一检查共享冷却和所有窗口。只有成功取得令牌后才为各窗口记账。重放失败、等待取消或冷却延长均不会提前消耗额度。
  - 限流等待和重试退避期间释放并发槽位。单次 `Base.RoundTrip` 返回后，先更新共享 `Retry-After` 再释放槽位，排队请求取得槽位后重新检查准入条件。
- **回归验证** `internal/netx/throttle_test.go` 和 `internal/netx/window_test.go` 的定向测试通过。虚拟时钟用例中，冷却延长至第 5 秒后，请求在第 5 秒发出，修复前需等到第 62 秒。核心回归用例连续运行 30 次通过。

### `[OVER-002]` [P1] [已完成] `drive.Client` 依赖 115 专属登录方法，三家网盘的会话管理行为不一致
- **定位** `internal/drive/drive.go`、`login.go`、`device_login.go`、`guangya_login.go`、`pikpak_login.go`、`account.go`，以及 `internal/guangya/client.go`、`internal/pikpak/client.go`。
- **注册与关闭** `Drive.providers` 统一保存客户端、登录入口和各网盘独立的会话。115 扫码与设备授权分别由 `qrLoginClient`、`deviceLoginClient` 适配，光鸭和 PikPak 的六个空桩已移除。`Close()` 等待已登记的登录工作结束，再遍历注册表关闭客户端，重复调用不会重复释放。
- **会话替换** 取得二维码后才发布新会话。启动失败保留原会话，较早请求的迟到响应不能覆盖新会话。三家网盘保留原有登录方法和 JSON 字段。115 的旧会话被替换后改为返回 `Canceled`，无会话或自然过期仍返回 `Expired`。
- **轮询与提交** 同一会话合并并发轮询，已扫码状态不会退回等待。账号查询在 `d.commit` 锁外执行，写库前复核当前会话。临时失败可重试账号查询或写入，无需再次交换已签发的凭据。账号查询的 `ErrUnauthorized` 映射为 `KindUpstream`，成功后重复轮询保留 `AccountID`。
- **回归验证** `internal/drive`、`internal/guangya`、`internal/pikpak` 包测试通过。启动顺序、扫码状态与网盘隔离、轮询中替换会话、共享轮询与关闭四个用例连续运行 30 轮通过。`internal/{app,library,offline}` 的测试桩已同步移除对旧 `drive.Client` 登录方法的委托。

### `[OVER-003]` [P1] [已完成] 活跃扫描生成无效通知，扫描与离线通知相互等待
- **定位** `web/src/features/tasks/` 下的 `task-notification-diff.ts`、`task-notifications.tsx`、`task-toast.tsx`、`use-active-scan.ts`，以及 `web/src/api/tasks.ts`。
- **独立更新** 扫描和离线通知各自维护上次快照。任一路首次加载失败时，另一路仍可通知。缺失数据保留历史，有效空列表清理已消失的任务。首次加载的历史终态保持静默，关联扫描晚到也不会重弹历史离线失败通知。
- **扫描通知** 活跃扫描只记录任务引用与来源，不拼接进度指纹、不生成弹窗动作。完成或失败时通知一次。两次快照之间完成的重试可更新仍可见的结果，缺少 `retry_count` 时沿用失败任务的 `updated_at` 判断。移除 `isScanTask`，保留 HTTP 和 SSE 入口的类型校验。
- **切源与离线进度** 扫描以最近非空快照中的来源集合判断切源。来源完全更换时静默接收已有终态。离线通知按 `activity.source` 单独重置，保留关联进度、手动关闭、重试和断流等待提示。`waiting` 仅用于离线通知。
- **回归验证** TypeScript 检查和定向 lint 通过，5 个测试文件共 28 项通过。覆盖连续 100 次活跃进度更新、同 ID 重试、混合来源、经空快照切源、离线进度和通知清理。

### `[OVER-004]` [P1] [已完成] 精简 `SpotlightCard`，保留 `GradualBlur` 的渐进式模糊效果
- **聚光灯卡片** `web/src/components/ui/spotlight-card.tsx` 和同名 CSS 已使用项目主题色，保留指针跟随、键盘聚焦和边缘高光。旧版的 `grain`、`ambient`、`proximity` 配置已移除，本次不恢复。
- **封面渐进式模糊** `web/src/components/movie/gradual-blur.tsx` 的当前视觉效果符合预期，保留现有实现。
- **许可说明** 当前聚光灯组件及样式文件中未见旧清单提及的 `MIT + Commons Clause` 声明。本次未核查代码来源或许可证兼容性。

### `[OVER-005]` [P2] [已完成] 设置表单保存后无需通过 `resetToken` 强制重新挂载
- **定位** `web/src/features/settings/use-settings-form.ts`、`web/src/features/settings/{emby,network,javdb}-section.tsx`
- **已完成**
  - `useSettingsForm` 将本地草稿叠加到最新配置上。未编辑的字段跟随缓存刷新，改回当前配置值时释放该字段。保存成功后清空草稿，直接展示服务端返回的值。
  - Emby 和网络代理停用时由现有查询缓存处理乐观更新和失败后的状态恢复。Emby 服务器地址与认证信息、JavDB 账号信息分别成组编辑，避免刷新时混用不同配置。清除账号成功后显式关闭确认框并清除表单错误。
- **回归测试** `web/tests/settings-cache.test.tsx` 覆盖后台刷新、撤销编辑、乐观更新与回滚、保存后回显以及关联字段的成组更新。

### `[OVER-006]` [P2] [已完成] 前后端过度拆分微包/单函数文件与无意义薄壳转发
- **定位与问题**：
  - 后端：`internal/datex/datex.go`（24 行，重复定义标准库 `time.DateOnly`）、`internal/sizex/sizex.go`（38 行）、`internal/actors/actorid.go`（18 行单行转发）、`internal/library/scrape/canonical_export.go`（20 行）、`internal/database/{scope,movie_actor_index,task_indexes}.go`（各 12–15 行）、`internal/tasks/service.go`（11 个纯透传 `Bus` 方法）、`internal/api/jwt.go:17-22,64-72`（`jwtClaims` 仅在 `RegisteredClaims` 间来回拷贝且返回值被丢弃）、`internal/javdb/web.go:480-494`（7 个 `htmlx` 单行包装壳）
  - 前端：`web/src/lib/math.ts`（4 行 `clamp`）、`web/src/features/movies/types.ts`（3 行）、`web/src/features/history/search.ts`（8 行）、`web/src/features/actors/actor-grid-layout.tsx`（9 行）、`web/src/features/discover/{movie-grid,category-params,browse-params,common-filter-select,category-content}.ts(x)`（13–33 行单用文件）、`web/src/features/movie-detail/preview-frame.ts`（25 行单用文件）
- **已完成**
  - 后端：
    - 合并 `internal/datex` 与 `internal/sizex` 为 `internal/scrapeparse`（`ParseDate` 改用标准库 `time.DateOnly`，`ParseSize`），同步更新 `javbus`、`projectjav`、`sukebei` 解析器与测试。
    - 删除 `internal/actors/actorid.go`：`actorIDProviders` 转发改为直接调用 `domain.ActorIDProviders()`，`sharedActorID` 并入 `identity_link.go`，测试改名 `identity_link_test.go`。
    - `canonicalExportDocument` 并入 `internal/library/scrape/export.go`。
    - `database/movie_actor_index.go` 与 `task_indexes.go` 合并为 `indexes.go`，`Open` 中的离线部分索引也收进统一 `createIndexes` 入口。
    - `tasks.Service` 匿名内嵌 `*Bus`，删除 11 个透传方法；`Queue()`/`Registry()` 保留。
    - `internal/api/jwt.go` 删除 `jwtClaims`，直接使用 `jwt.RegisteredClaims`；`access_gate.go` 与相关测试同步调整。
    - 删除 `javdb` 的 `htmlx` 单行包装壳，`web.go`、`actor_web.go` 直接调用 `htmlx.*`。
  - 前端：
    - `lib/search-schema.ts` 新增共享 `validatePageSearch`，删除 `features/history/search.ts` 与 `features/actors/search.ts` 中的重复页码校验。
    - `MoviesFilter` 并入 `features/movies/search.ts`；`discover/{browse-params,category-params}` 并入 `discover/search.ts`。
    - `category-content` 内联进 `discover/page.tsx`；`common-filter-select` 并入 `category-filters.tsx`；`movie-grid` 并入 `movie-card.tsx`；`actor-grid-layout` 并入 `actor-card.tsx`；`preview-frame` 并入 `preview-zoom.ts`。
  - 保留项：`internal/database/scope.go` 的 `LibraryFiles`/`ReferencedFile` 为 5 个包复用的查询作用域语义；`web/src/lib/math.ts` 的 `clamp` 被 `pagination`、`preview-zoom`、`task-progress-state` 三处复用，且仓库已无 `gradual-blur`、`spotlight-card` 也不再含 `clamp`，原描述已过时，二者保留。
- **回归测试** `go build ./...`、`go test ./internal/...` 全部通过；`cd web && npm test && npm run typecheck && npm run lint` 全部通过（45 文件 / 263 用例）。
- **基线失败测试修复** 同步修复原先记录在遗留风险中的失败测试：
  - `internal/{app,library,offline}` 的测试 `panStub` 移除对已删除的 `drive.Client.BeginLogin/LoginStatus/ExchangeToken` 的委托，改走 fixture 默认扫码授权。
  - `web/tests/movie-detail-trigger.test.tsx` 按 `media-sync-section.test.tsx` 的既有做法 mock `useState`，适配直接调用 `LibraryMovieCardView` 检查元素树的用例。
  - `web/tests/refresh-call-sites.test.tsx` 删除已随 `libraryKeys.movies` 合并而废弃的 `['library', 'movies']` 期望键，使其与 `libraryKeys.cards` 的实际刷新范围一致。
- **遗留风险** 仅文件归属与调用路径调整，无行为、接口或数据结构变化。

### `[OVER-007]` [P2] [已完成] `monitor` 持有早已无用的下载偏好配置，迫使 `offline` 跨包匿名反序列化同一设置键
- **定位**：`internal/monitor/service.go:21, 30-63, 127-129, 149-178`、`internal/offline/config.go:11-26`
- **问题**：
  - `monitor` 已不触发任何离线下载（包内零引用 `Preferences`/`Download`），却仍托管该配置定义与保存；`offline` 为避循环依赖只能重新定义匿名结构体暗中反序列化 `"subscription.config"`，且读错行为分裂（`monitor` 静默降级默认，`offline` 直接阻断全站离线功能）。
- **解决方案**：
  - 将下载/磁力偏好配置读写收口到共享设置模块（如 `domain/download` + 统一 loader），`monitor` 仅管理巡检时间，`offline` 与 API 复用同一类型与校验。
- **已完成**
  - 新增共享 `internal/settings`：统一承载 `subscription.config` 的 `Subscription` 类型（检查时间、磁力偏好、下载开关、自动下载三档模式与目标账号）、默认值、规范化与校验；`monitor` 与 `offline` 共用同一 loader，后台读取失败统一返回错误并由调用方记录日志/跳过本轮，不再一边静默降级一边阻断功能。
  - API 的 `/api/settings/subscription` 改由 `settings.Store` 处理，`monitor` 移除 `Config`/`UpdateConfig` 等设置所有权；旧 JSON 配置保留原设置键与字段，反序列化自动补齐默认值。
  - 同步交付关注演员三档自动下载功能：`subscription` 表新增自动下载状态/来源/下次尝试时间/尝试次数/错误字段（含索引），新作检查与全量回填分别按模式入队，`offline.AutoDownload` worker 复用现有磁力偏好 Picker 与离线提交流程，支持全量存量扫描、跳过已有库/离线任务、按来源区分重试上限、关闭/切换模式清理队列；前端下载设置页增加「关闭 / 只下载新作 / 下载全量作品」与挂载账号选择，并通过保存按钮统一提交草稿修改。
- **回归测试** `go build ./...`、`go test ./internal/...` 全部通过；`cd web && npm test && npm run typecheck && npm run lint` 全部通过（新增 `internal/settings/settings_test.go`、`internal/monitor/auto_download_test.go`、`internal/offline/auto_test.go`、`internal/domain/download/schedule_test.go` 与 `web/tests/download-section.test.tsx`）。
- **遗留风险** 全量模式下大目录会逐批排队下载，耗时取决于磁力抓取与网盘提交；自动下载失败/重试状态目前仅落库与记录日志，尚未在关注页展示错误提示，用户可随时关闭开关停止未提交队列；重试耗尽的 `failed` 作品不会自动重新入队，可手动下载。

---

## 六、过度兜底（吞错、宽泛降级、僵尸重试与错误归并）

### `[FALL-001]` [P0] [已完成] 存储源加载失败时 `sources.data ?? []` 静默兜底并放行「添加源」，保存后清空全部已有源
- **定位**：`web/src/features/sources/sources-section.tsx:93-103, 136-143`（`SourcesSection`、`submit`）
- **问题**：
  - 「添加源」按钮未在 `sources.isPending || sources.isError` 时禁用；`submit` 用 `const list = sources.data ?? []` 静默兜底为空数组后直接 `persist([...list, newSource])` 全量覆写提交，导致用户在接口失败/加载中点添加并保存时**直接清空此前全部存储源与网盘绑定**。
- **解决方案**：
  - 当 `sources.isPending || sources.isError || !sources.data` 时禁用「添加源」按钮，并在 `submit`/`remove`/`bindAccount` 入口显式 `if (!sources.data) return` 防护。
- **已完成**
  - `SourcesSection` 新增 `ready = sources.data !== undefined && !sources.isError`，并将写入收口到单一 `persist(update, onSuccess)`：`ready` 不成立时直接返回，`submit`/`remove`/`bindAccount` 改为传入列表变换函数，移除全部参与写入的 `sources.data ?? []`；「添加源」按钮在 `!ready || sources.isPending` 时禁用。
- **回归测试** `cd web && npm test && npm run typecheck && npm run lint` 全部通过（新增 `web/tests/sources-section.test.tsx` 覆盖加载/失败时禁用按钮、列表不可用时拒绝写入及正常追加）。

### `[FALL-002]` [P0] [已完成] `offline.addForAccount` 对不可重试错误一律无限退避重试，制造僵尸任务并锁死取消 10 分钟
- **定位**：`internal/offline/add.go`（`addForAccount`）、`submit.go`（`addMagnet`、`submit`）、`recovery.go`（`deferAction`）、`control.go`（`resumeSubmission`、`advanceWithSettings`）
- **问题**：
  - `addForAccount` 在远端提交前先落库 `Status=Running` + `SubmissionStarted=true`；一旦 `submit` 返回永久业务错（`KindInvalid` 无效磁力、`KindConflict` 目录冲突、空间满等），不区分错误类型直接调 `deferAction` 进入无上限指数退避（每 64 分钟永久重打）。
  - 用户尝试取消该僵尸任务时，因 `SubmissionStarted == true` 且远端无记录，`control.go:240-245` 拒绝强制取消长达 10 分钟（`cancelForceAfter`）。
- **已完成**
  - 创建记录前校验磁力格式。首次提交和换源提交共用拒绝判定，明确拒绝后停止调度并保存失败原因。若没有待确认的提交，取消只更新本地记录。自动下载队列会将首次明确拒绝记为失败。
  - 每条磁力首次提交后最多再试 5 次，沿用指数退避和网盘冷却时间。重启保留次数，旧版超限记录恢复时只核对远端。取消和换源清理独立于提交次数限制。
  - 超时后优先核对远端，已取得回执但写入失败时按回执补记。结果仍未知时保留同账号磁力去重与取消保护，只有用户在首次请求取消满 10 分钟后再次取消才能强制结束未确认的本地记录。
- **回归测试** `go test -mod=readonly ./internal/offline ./internal/pan` 通过，覆盖明确拒绝、限流、重启、重试耗尽、迟到任务、跨目录取消、回执写入失败和自动下载状态。

### `[FALL-003]` [P0] [已完成] `offline` 强制要求 `remote.FileID != ""`，导致 0% 卡死/失败任务的自动换源与清理大面积失效
- **定位**：`internal/offline/control.go:224-235`、`internal/offline/submit.go:76-78`、`internal/offline/service.go:73`
- **问题**：
  - 0% 停滞（`zeroProgressTimeout = 15m`）或直接失败的离线任务在网盘侧尚未生成目录/文件，`remote.FileID` 天然为 `""`。
  - 但 `control.go:225-227` 与 `submit.go:76-78` 均硬性判定 `if remote.FileID == "" { return KindConflict }`，导致自动换源、手动「尝试下一条」及重复磁力清理几乎 100% 触发冲突并进入无限重试。
- **解决方案**：
  - 仅在 `remote.FileID != ""` 时检查 `remoteHasVideo`；当远端状态为失败或 0% 进度且 `remote.FileID == ""` 时，直接跳过视频检查执行 `RemoveOffline`。
- **已完成**
  - `checkRemovalTarget`（`internal/offline/submit.go`）仅在 `remote.FileID != ""` 时要求 `remoteHasVideo`；失败任务、排队任务（`OfflineStatusWaiting`）与已知 0% 进度的进行中任务直接跳过视频检查执行 `RemoveOffline`，并校验任务目录归属防止误删其他目录历史。
  - 换源（`control.go`）与重复磁力清理（`submit.go`）共用同一判定；对「失败 + 进度未知 + 无位置」的历史任务绕过缓存重查一次（`confirmFailedTask`），失败任务重新进入运行时重置观察窗口。
- **回归测试** `go test -mod=readonly ./internal/offline` 通过；覆盖 0% 停滞、排队（含进度未知）、失败部分进度、未知进度失败重查、删除失败重试、历史任务复用/保护与跨目录校验。

### `[FALL-004]` [P0] [已完成] `offline/projection.go` 查不到 `ScanTaskID` 即 500，与 30 天自动清理任务冲突构成定时瘫痪
- **定位**：`internal/offline/projection.go:239-243`、`internal/app/app.go:54-55, 394-403`
- **问题**：
  - `app.go:54, 395` 每日运行 `maintenance.PruneTasks` 删除超过 30 天的已完成 `Task` 记录；而 `projection.go:239-243` 遇到 `record.ScanTaskID != 0` 却在 `tasks` 表中查不到该任务时直接 `return nil, fmt.Errorf(...)`。
  - **直接后果**：任一离线下载完成满 30 天被清理后，该账号的 `GET /api/offline/tasks`、`ActivityForCode` 以及 `POST /api/discover/movies/:id/offline`（`add.go:104` 依赖投影）将**永久返回 500 彻底瘫痪**。
  - 另：`latestOfflineTasks:287` 按初始 `Hash` 分组而投影输出换源后的 `currentHash`，换源后活动列表会出现重复项，且 `activityFor` 同账号跑两遍全表 `GROUP BY`。
- **解决方案**：
  - `scans[record.ScanTaskID]` 未命中时视为扫描已结束（记录 warn 不再报错）；合并 `activityFor` 冗余查询并对 `ActivityForCode` 批量查询消除多账号 N+1。
- **已完成**
  - `projection.go` 查不到 `ScanTaskID` 时视为历史扫描已结束，不再返回 500，并将同批次缺失引用汇总记录一条 `slog.WarnContext` 告警。
  - `latestOfflineTasks` 合并 `activityFor` 的进行中/历史两轮查询为单条 SQL：按挂载范围与初始磁力保留最新工作流，按换源后的 `currentHash` 去重（活动任务优先），按 `UpdatedAt` 保留每个挂载最近 50 条历史。
  - `submissions` 跨挂载批量索引扫描与文件记录（文件键含账号、根目录与文件 ID）；`Activity` 与 `ActivityForCode` 均一次查询全部挂载，消除多账号 N+1。
- **回归测试** `go test -mod=readonly ./internal/offline` 通过；覆盖缺失扫描阶段回退、重新提交判定、缺失扫描告警、换源后 `currentHash` 去重，以及多挂载 `Activity`/`ActivityForCode` 的单次批量查询与文件索引隔离。

### `[FALL-005]` [P1] [已完成] `metadata.Service.resolve` 全局判定 `authoritative`，将非 FANZA 官方源网络故障伪装为 `NotFound`
- **定位**：`internal/metadata/service.go:125-131, 194-198, 218-235, 265-277`、`internal/metadata/providers/policies.go:12-54`
- **问题**：
  - `policies.go` 仅标 `FANZA`/`JavDB` 为权威源（`Supplemental: false`），所有 FC2/HEYZO/无码官方片商源均标为 `Supplemental: true`；`service.go:125-131` 只看全局是否启用 FANZA/JavDB，不看它们是否支持当前 `code`。
  - 刮削 `FC2-PPV-*`/`HEYZO-*`/无码本地片（无 `JavdbID`）时：若官方片商源全因代理故障报错，错误被归入 `supplementalFailures` 最终误返 `KindNotFound`（后台任务误判永久不存在不再重试，且继续向弱层查询引起错配）；若社区源先返回 6 个基础字段，`194-197` 还会直接 `cancelWork()` 放弃正在拉取中的官方源。
- **解决方案**：
  - 将严格限定片商番号格式的官方源标为 `Supplemental: false`；`resolve` 按**本层实际支持当前 `code`（对 JavDB 需有 `JavdbID`）的权威源**统计 `layerAuthoritative`，无有效权威源参与时 `supplementalFailures` 必须触发 `KindUpstream`。
- **已完成**
  - 官方片商源保留补充请求槽位与失败冷却，但按层参与权威判定：`JavDB` 无 `JavdbID` 且未搜索时返回 `ErrNotApplicable`（不作为身份缺失证据），本层无有效权威源时官方源故障按 `KindUpstream` 保留重试并触发冷却；社区源先完成字段时不再取消仍在执行的官方源，同层候选故障/冲突可正确汇总。
  - 官方片商 `Supports` 收窄至各自完整番号格式；OnePondo 支持 `1PONDO-` 前缀、MuraMura 支持 4 位日期序号、Heydouga 要求 `四位数-序号`、Caribbeancom 支持 `CARIB-` 前缀并保持前缀身份。同一裸日期番号被多个不同官方片商同时确认时返回 `KindConflict`，不再合并；带官方前缀可唯一定位片商。
  - HEYZO 适配新版 Next.js 站点：请求 `/movie/<id>` 并携带 `Accept: text/html`，以 canonical 校验影片身份，解析新版影片信息、日文配信日、`download.whole` 时长（为 0 时回退 `attribute_id=19` 的 `full` 时长）、评分、剧情、演员/标签/系列，并将公开图库缩略图还原为原图（跳过锁定图与异源图片）。
- **回归测试** `go test -mod=readonly ./...` 全部通过；新增官方源冲突/前缀消歧、HEYZO 新版解析与时长回退用例。另经本地代理实测：Caribbeancom/OnePondo 真实样本 32 个番号中 15 个同号双命中均返回 `KindConflict`、17 个单命中正确、47 个前缀查询全部正确且缓存命中；HEYZO 新版真实样本 19 个番号元数据、缓存与图库解析全部通过。

### `[FALL-006]` [P1] [已完成] 磁力聚合吞掉全源封禁并缓存 5 分钟空结果，`freejavbt` 绕过超时，`hasHanziWithoutKana` 系统性误标字幕
- **定位（修复前）**：`internal/magnet/aggregator.go:105-118, 134-164`、`internal/catalogue/magnets.go:52-60`、`internal/freejavbt/client.go:145-171`、`internal/magnet/quality.go:67-70, 109-121`、`internal/magnet/picker.go:104-125, 149-158`
- **问题**：
  - 聚合器将 `ErrBlocked` 排除在熔断和失败统计之外。所有参与查询的来源均被封禁时，返回的空结果会被缓存 5 分钟，后台刷新时还会覆盖已有资源。
  - `freejavbt` 使用同步 `group.Do` 等待已脱离调用方上下文的共享请求，超过聚合器默认的 8 秒期限后仍可能阻塞。
  - `hasHanziWithoutKana` 将去除版本词后无假名且含至少两个汉字的片名或演员名误判为字幕证据。推断只添加字幕标签，不改变站点的 `HasSubtitle` 字段，但可通过 `Picker` 的字幕必选筛选。偏好字幕时，推断加 5000 分，站点确认加 10000 分。
- **解决方案**：
  - 统一来源失败的处理逻辑，分离调用方等待期限与共享请求超时，移除仅凭汉字推断字幕的规则。
- **已完成**
  - `ErrBlocked` 计入连续失败，沿用连续失败 3 次后冷却 5 分钟的规则。至少一个来源参与且全部不可用时返回 `KindUpstream`，保留封禁错误链。首次查询失败不写入空缓存，刷新失败保留旧值。全部跳过仍返回正常空结果，部分成功沿用原缓存策略。
  - `freejavbt` 改用 `DoChan` 和 `select` 监听 `ctx.Done()`。单个调用方可按自己的期限退出，其他调用方仍能复用请求。共享请求独立超时，默认 15 秒，涵盖限流等待和 HTTP 请求。
  - 移除 `hasHanziWithoutKana`，保留站点标志、字幕关键词及 `FHDC`、`-C`、`-CH`、`-UC` 等标记，保持 `Picker` 计分和筛选规则不变。
- **回归测试** 修复前 6 项定向测试均复现问题。修复后 `internal/magnet`、`internal/catalogue`、`internal/freejavbt` 共 40 项定向测试及 `git diff --check` 通过。超时测试使用虚拟时钟和模拟 HTTP 请求，验证了调用方第 8 秒退出后，另一调用方第 10 秒仍能取得同一次请求的结果。因 `CGO_ENABLED=0`，未运行 `-race`。

### `[FALL-007]` [P1] [已完成] 演员跨语言归并误合未知性别演员、共享 ID 混入姓名索引且 `RebuildIdentities` 吞错
- **定位**：`internal/actors/reconcile.go:35-96, 367-379, 530-565, 607-617, 724-726`
- **问题**：
  - `MergeMovieCrossLanguage:64-95` 仅跳过 `GenderMale`，但约 20 个 provider 写入的性别为空/`unknown`，缺 `femaleCast` 时会把同片 1 名日文女优与 1 名未标性别的男优/欧美演员不可逆地合并为同一人。
  - `newProfileIdentity:561-563` 把 `"r18:12345"` 等共享 ID 直接塞入姓名索引 `entry.index`，进而被当作人名传给 SQL `MatchKeyIn`/`NormalizedIn` 并与人名共用 `owner` map。
  - `reconcile.go:724-726` 静默吞掉 `RebuildIdentities` 中的 reconcile 失败。
- **解决方案**：
  - 仅在有 `femaleCast` 或双侧明确标注 `female` 时执行自动跨语言合并；将 `idKeys` 与姓名索引结构拆分；透传 `RebuildIdentities` 的错误。
- **已完成**
  - `MergeMovieCrossLanguage` 按 profile 聚合所有同片 actor 行的性别证据：任一 actor 行明确为男性即排除该 profile；无 `femaleCast` 时仅双侧 profile 均显式标注 `female` 才执行自动合并，避免未知性别男优/欧美演员被误合。
  - `profileIdentity` 新增独立 `ids` 字段存放共享 provider ID，`newProfileIdentity` 不再把 ID 写入姓名 `index`；增量路径按 `entry.ids` 排队 `sharedIDs`，全量 reconcile 使用独立 `idOwner` 做共享 ID 合并，姓名匹配与共享 ID 隔离。
  - `rebuildIdentities` 不再仅记录 warn 后返回成功，直接透传最终 reconcile 错误给 `RebuildIdentities`/API 调用方。
- **回归测试** `go test -mod=readonly ./internal/actors` 通过；覆盖双侧未知/单侧未知/显式 female/已知 male 与 profile 含 male 行、共享 ID 不泄漏进姓名索引及不与同名匹配键误合、跨批次共享 ID 桥接保持有效、reconcile 失败时重建错误透传且已提交的清空重建结果保留。
- **遗留风险**：修复前已因误合而删除的 profile 无法自动拆分恢复；无 `femaleCast` 且两侧性别为 `unknown` 的合法跨语言别名不再自动合并，依赖后续别名/导入或人工确认。

### `[FALL-008]` [P1] [已完成] 本地扫描 NFO/字幕回退漏判单影片目录致平铺目录串写，且吞掉海报读取失败
- **定位**：`internal/library/scan/local.go:138-166, 295-312, 370-381`、`internal/library/scan/local_ingest.go:191, 211`
- **问题**：
  - `findMatchingNFO:308` 与 `findMatchingSubtitles:377` 在精确匹配为空且目录恰好有 1 个 `.nfo`/字幕时直接兜底绑定，**未检查目录是否只含一部影片**（对比云盘 `identity.go:118-136` 严格检查 `!shared`）。平铺目录下其余 N-1 部影片都会被串写同一份错误 NFO/字幕。
  - `local_ingest.go:191, 211` 静默忽略海报读盘和 `images.Restore` 错误，无任何日志。
- **解决方案**：
  - 在处理每个 `dirGroup` 前判断是否仅含单一影片，仅非共享目录启用唯一 NFO/字幕回退；海报读取/解码失败补记 `slog.WarnContext`。
- **已完成**
  - `findMatchingNFO` 仅保留 `<媒体 stem>.nfo` 与 `<媒体/目录番号>.nfo` 精准匹配，移除通用 `movie.nfo` 候选和「目录仅 1 个 NFO」猜测兜底；匹配失败视为无 NFO，由现有 Pending 刮削流程重新获取元数据。
  - `findMatchingSubtitles` 移除「目录仅 1 个字幕」兜底，仅按媒体 stem 或番号前缀精准关联；共享目录不再串写 NFO/字幕。
  - `prepareMedia` 为海报读取失败、空海报、fanart 读取失败及 `images.Restore` 失败补记 `slog.WarnContext`，保持原有 best-effort 与 sidecar 指纹重试语义。
- **回归测试** `go test -mod=readonly ./internal/library/scan` 通过；覆盖共享平铺目录不串写 NFO/字幕、精准命名仍正确绑定、标准 `movie.nfo` 仅在媒体名为 `movie` 等精准场景生效，以及海报/fanart 读取与解码失败告警且保留重试。
- **遗留风险**：外部 NFO/字幕若未按媒体名或番号精准命名，将不再被自动采用而改为重新刮削/不挂字幕；文件名与目录均无番号且仅靠通用 `movie.nfo` 才能识别的文件会被跳过（不再猜测归属）。

### `[FALL-009]` [P1] [已完成] 字幕搜索吞掉全部上游错误伪装 `200 []`；多处通知/探测吞错；本地缺文件错报 500
- **定位**：`internal/subtitle/finder.go:51-87`、`internal/subtitle/subtitlecat.go:62-82`、`internal/subtitle/service.go:351`、`internal/api/strm.go:40`、`internal/strm/relay.go:60`、`internal/api/playback.go:170-180`
- **问题**：
  - `Finder.Search` 不返回 `error`，全部字幕源故障时伪装为空切片，且候选番号循环未检查 `ctx.Err()`；`SubtitleCatProvider` 详情页全败同样返回 `nil, nil`。
  - `subtitle.Service.notify`、`api/strm.go:40`（`Probe`）、`strm/relay.go:60`（`MPVTargets`）静默丢弃错误不打日志；`localStreamHandler` 遇到 `os.ErrNotExist` 透出裸错误被映射为 500 而非 404。
- **解决方案**：
  - `Finder.Search` 返回 `([]Candidate, error)`（仅在全源失败时报错）并检查 `ctx.Err()`；补齐各静默吞错点日志；`localStreamHandler` 将 `os.IsNotExist` 映射为 `domain.KindNotFound`。
- **已完成**
  - `Finder.Search` 改为返回 `([]Candidate, error)`，循环前后检查 `ctx.Err()`；`search` 按 provider 汇总错误，仅当全部来源失败且无成功来源时返回合并错误，部分失败保留成功结果并继续记录 warn；`Service.Search` 将全源失败包装为 `KindUpstream` 返回，取消场景透传 `ctx.Err()`。
  - `SubtitleCatProvider.Search` 收集每个详情页的请求/非 200 错误：全部失败返回合并错误，部分失败记录一条汇总 warn 并返回成功页候选。
  - `finishFiles` 通知失败、`api/strm.go` HEAD 探测失败、`strm/relay.go` `MPVTargets` 直链解析失败均补记 `slog.WarnContext`，保留原有降级行为；`localStreamHandler` 对 `os.Open` 的 `os.ErrNotExist` 显式映射为 `domain.KindNotFound` 并返回明确提示（此前 `domain.KindOf` 已能将裸缺文件错误映射为 404）。
- **回归测试** `go test -mod=readonly ./internal/subtitle ./internal/api ./internal/strm` 通过；覆盖全源失败返回错误、部分失败保留结果、健康空结果继续尝试宽松番号、取消不调用 provider、Service 上游错误映射、SubtitleCat 全败报错/部分失败日志、字幕通知失败日志、HEAD Probe 失败日志与降级重定向、MPV 直链失败日志与 relay 兜底、本地缺文件 404 提示。

### `[FALL-010]` [P1] [已完成] `Drive.Accounts` 吞错并永留 6 小时假连接缓存；光鸭路径与 PikPak 配额降级吞错
- **定位**：`internal/drive/accounts.go:298-352`、`internal/drive/account_ops.go:36-118`、`internal/guangya/client.go:757-760, 978-980, 997-1005`、`internal/pikpak/client.go:478-487`
- **问题**：
  - `Accounts:338-342` 串行直调 `client.Account`（无 401 刷新重试、无 `singleflight`），把临时网络/限流错一律吞成 `Connected: false` 且丢弃 `Directory`；缓存超 6 小时后异步刷新若非 401 失败，陈旧的 `Connected: true` 永不失效，每次请求继续返回假在线并反复起后台 goroutine；且重登漏调 `invalidateAccountStatus`，`statusGeneration` 为全局计数器互相误伤。
  - 光鸭 `nameOf`/`pathFor` 静默吞掉 401/429/`ctx.Canceled`；`vodURL:757` 在 401/429/取消时仍盲发旧路径请求；`pikpak.space:480-486` 兜底返回空配额时 `err = fallbackErr` 把原错误覆盖成 `nil`。
- **解决方案**：
  - `Accounts` 并发复用 `AccountStatusFor`（按 `accountID` `singleflight` 与独立 generation），重登立即失效状态缓存，后台刷新失败记录退避或清陈旧态；
  - `nameOf`/`pathFor`/`vodURL` 透传鉴权/限流/取消错误；修复 `pikpak.space` 空结果覆写原错 Bug。
- **已完成**
  - `Drive` 状态缓存改为按账号 generation 并新增独立 `statusRefresh` singleflight：`AccountStatusFor` 按 `accountID+generation` 合并并发上游调用并处理 401 刷新重试；`saveAccountTokens` 成功后立即 `invalidateAccountStatus`；刷新失败会删除陈旧缓存并记录 warn，不再永久返回假在线或反复启动后台刷新。
  - `Accounts` 按账号并发复用了 `AccountStatusFor`：凭据为空或明确 unauthorized 的账号保持 `Connected:false`，临时网络/限流错误聚合返回 error 而不再伪装断开；账号间 generation 互不影响。
  - 光鸭 `directory`/`pathFor`/`pathFromIDs` 改为返回 error 并由 `List`/`Info` 透传：鉴权（401/403/业务 unauthorized）、限流（`KindRateLimited` 与 HTTP 429）及取消/超时向上返回，普通 detail 查找失败保持 best-effort 空名称；`vodURL` 仅对非致命首路径失败尝试旧命名空间兜底，鉴权/限流/取消时不再盲发旧路径，兜底失败合并双方错误。
  - `pikpak.space` 改为显式分支：fallback 空成功时保留首请求原错，首请求空成功而 fallback 报错时返回 fallback 错，双方均错用 `errors.Join` 保留，fallback 成功仍使用其结果。
- **回归测试** `go test -mod=readonly ./internal/drive ./internal/guangya ./internal/pikpak` 通过；覆盖 `Accounts` 401 刷新重试、临时错误透传、重登缓存失效、后台刷新失败清陈旧态、并发单飞与多账号并发、按账号 generation 隔离、光鸭目录鉴权/限流/取消透传与 VOD 兜底分类、PikPak 配额错误保留与 fallback 成功。

### `[FALL-011]` [P1] [已完成] 前端 `movie-detail-cache.ts` 键碰撞将磁力数组伪装成影片详情致渲染崩溃
- **定位**：`web/src/api/keys.ts:28-29`、`web/src/api/movie-detail-cache.ts:8-21, 38-49`、`web/src/api/discover.ts:216-229`、`web/src/api/play.ts:63-70`、`web/index.html:16-22`
- **问题**：
  - `discoverKeys.magnets(id, code)` 为 `['discover', 'movie', id, 'magnets', code]`，命中 `containsMovieCards` 的 `key[1] === 'movie' && key[2] === id`，`cachedCard:18` 直接把 `DiscoverMagnet[]` 数组强转成 `DiscoverMovieDetail` 返回；详情接口失败回退时 `cardToDetail` 展开数组造成缺字段渲染崩溃。
  - 另：`useReleasePlayback` 调不支持 `keepalive` 的 `apiDelete` 并 `.catch(() => {})` 吞错；`index.html:16-22` 读到损坏的 `miyabi-theme`（如 `"{}"`）时原样赋给 `theme` 回退浅色而非 `'system'`。
- **解决方案**：
  - 将 `discoverKeys.magnets` 改为 `['discover', 'magnets', id, code ?? '']` 并在 `cachedCard` 增加 `!Array.isArray(data)` 守卫；为 `apiDelete` 支持 `keepalive`；`index.html` 校验主题值白名单。
- **已完成**
  - `discoverKeys.magnets` 改为独立命名空间 `['discover', 'magnets', id, code, javdbID]`；`movie-detail-cache.ts` 用 `movieCardSource` 精确区分列表与详情 key，并以 `isRecord`/`findMovie` 统一守卫 detail 与 list 缓存形状，坏形状不再进入详情回退。
  - `apiDelete` 透传 `RequestOptions`，`useReleasePlayback` 通过 `releasePlayback` 发送 `keepalive: true` 请求并在失败时 `console.warn`，不再静默吞错。
  - 首屏主题脚本仅读取自身写入的 Zustand 持久化值，评估后不增加损坏值白名单校验（避免过度防御）。
- **回归测试** `cd web && npm test && npm run typecheck && npm run lint` 全部通过（新增磁力 key 命名空间、缓存形状守卫、`apiDelete` keepalive 与会话释放失败上报用例）。

### `[FALL-012]` [P1] [已完成] 「重新刮削失败影片」未设 Rebuild，命中 10 分钟负缓存秒失败
- **定位**：`internal/library/movie_actions.go:190-200`（`rescrapeJobs`）、`internal/library/scrape/scrape.go:528`、`internal/metadata/service.go:463-476, 609-634`
- **问题**：
  - 批量重试入口 `RescrapeFailed` 生成的 `ScrapeJob` 未设置 `Rebuild`：`resolveMetadata` 传 `Refresh: false`，`metadata.Service` 直接读取 `metadata_caches` 中 10 分钟内缓存的 `ErrNotFound` 负结果（缓存为 `Result=nil`），用户点「重新刮削失败影片」会把上次失败结果原样秒返、不重新请求来源。
  - 单影片「重新刮削」（`scan.RescrapeMovie`）本就以 `Rebuild: true` 入队，两个入口行为不一致；实机日志中 66 个「来源未找到」失败任务有 34 个在 10ms 内结束。
- **解决方案**：
  - 批量重试同样以 `Rebuild: true` 入队，使 `resolveMetadata` 传 `Refresh: true` 绕过元数据正/负缓存重新查询各来源，与单影片重新刮削语义一致。
- **已完成**
  - `rescrapeJobs` 生成的每个 `ScrapeJob` 设置 `Rebuild: true`；`RescrapeFailed` 注释明确重试绕过负缓存。未新增字段或改动 metadata 缓存策略，避免过度设计。
- **回归测试** `go test -mod=readonly ./internal/library/... ./internal/metadata ./internal/api ./internal/tasks` 通过；`TestRescrapeFailedQueuesOnlyFailedMoviesAndMarksThemPending` 断言批量任务均为 Rebuild，新增 `TestResolveMetadataForwardsRebuildAsRefresh` 锁定 Rebuild→Refresh，负缓存绕过由既有 `TestRefreshBypassesSuccessfulAndMissingSourceCaches` 覆盖。
- **遗留风险**：`Rebuild: true` 同时绕过正缓存，批量重试会重新请求所有来源；与单影片重新刮削行为一致。

---

## 七、流程统一性（端到端核心链路、状态机与基础设施收口）

### `[FLOW-001]` [P0] [已完成] `/api/image` -> `javdb.FetchMedia` 脱离全站 SSRF 体系；`netx.SafeTransport` 双查 DNS 且代理场景易误拦
- **定位**：`internal/api/discover.go:111-114, 273-286`、`internal/catalogue/service.go:294-300`、`internal/javdb/media.go:20-45`、`internal/netx/ssrf.go:113-141, 182-260, 287-320`
- **问题**：
  - `GET /api/image?url=...` 经 `catalogue.Service.Media` 调用 `javdb.FetchMedia`，后者使用 `netx.NewRestyClient`（非 `NewSafeDownloadClient`）且仅检查 `parsed.Scheme == "https" && parsed.Host != ""`，无任何域名白名单或私网 IP 拦截，构成任意 HTTPS SSRF（默认未设 `MIYABI_ACCESS_PASSWORD` 时甚至免认证可触发）。
  - 另一方面，`netx.SafeDownload` 先 `ValidateSafeURL`（DNS #1）进 `SafeTransport` 后再查一次 DNS（DNS #2）；在走代理翻墙场景下 `transport.Proxy` 仍用本地 `DefaultResolver` 解析域名，遭 DNS 污染返回保留/回环 IP 时会误拦合法代理请求；且 `DialContext:232-256` 漏 `len(ips) == 0` 保护会返回 `nil, nil`。
- **解决方案**：
  - `/api/image` 改为只接受后端签发的 HMAC 签名 token（`t` 参数），前端不再自行拼接任意 URL；后端在 API 响应出口统一把远端图片 URL 转换为签名代理地址，从根本上消除任意 URL SSRF 与图床白名单维护负担；
  - `javdb.FetchMedia` 仅处理验签后的服务端选定 URL（保留 https、禁止重定向、4 MiB 上限与安全传输），`netx` 以服务端选定目标策略替代固定域名白名单。
- **已完成**
  - 新增 `internal/api/image_signer.go`：HMAC-SHA256 签发 `/api/image?t=<payload>.<sig>` 并使用常量时间校验；签名密钥持久化到 `dataDir/image-signing.key`，重启后旧签名地址仍有效；`respondWithStatus` 统一为影片、演员、订阅、播放历史等响应中的远端图片字段签名，本地路径与非图片字段保持原样。
  - `imageHandler` 改为验签 `t` token 后按原始 URL 抓取，旧 `url=` 参数、缺失签名与篡改 token 均返回 400；`javdb/media.go` 移除 `jdbstatic.com` 域名白名单并改用 `netx.TrustedTargets()`，`netx` 移除 `TrustedHosts` 域名列表；直连仍解析并校验全部 IP，代理路径保留 URL 形态/私网字面量校验。
  - `netx` 保留 `resolvePublicIPs` 的空 IP 报错与私网校验、`SafeDownload` 对安全 transport 的单次 DNS 校验；前端 `imageURL()` 不再拼 `/api/image?url=`，只对后端签名地址追加宽度，远端 URL 不经过前端伪造代理地址。
- **回归测试** `go test ./internal/api ./internal/app ./internal/javdb ./internal/netx ./internal/catalogue ./internal/library`、`go build ./...` 与 `cd web && npm test && npm run typecheck && npm run lint` 全部通过（新增签名往返/篡改/持久化、响应图片字段签名与验签、非法 URL 拒绝、前端签名地址宽度与不再包装原始 URL 用例；golden 响应已更新为签名 URL）。
- **遗留风险** 旧的无签名 `/api/image?url=` 请求不再兼容；若删除或重建 `image-signing.key`，已缓存或收藏的签名图片地址会失效，前端重新请求 API 即可获取新签名；后续新增返回远端图片的 API 字段必须纳入 `ImageSigner.signResponse`（或继续使用本地图片端点），否则前端将按原样直接加载外部 URL 而不走后端代理。

### `[FLOW-002]` [P0] [已完成] `Drive.commit` 全局锁契约失效，且 `refreshAccountTokens` 脱离 `Close()` 生命周期
- **定位** `internal/drive/accounts.go:119-137, 183-248, 362-403`、`internal/drive/login.go`（`pollLogin`）、`internal/drive/account.go`（`acceptLogin`）、`internal/drive/account_session.go:94-130, 233-260`、`internal/drive/media.go:56-92`
- **已完成**
  - 随 `OVER-002` 将登录时的 `client.Account` 查询移出提交锁，保留查询阻塞期间启动新登录与阻止旧会话写入账号的行为。
  - `Drive.accountCommits` 以 64 个 `syncx.ContextLock` 按 `accountID` 分片，统一覆盖 token/挂载/账号删除写入与 `accountSession.Commit`/`CommitAccount`；`Drive.Commit` 按固定顺序锁全部分片。登录会话发布与落地改用 `storageProvider.sessionLock`，锁顺序固定为 provider 会话锁 -> 账号分片锁。
  - `ResolveMedia` 在进入 `singleflight` 前直接核对 Drive 当前 `AuthorizationVersion(accountID)` 与会话版本并查询内存缓存，命中不再进入 `singleflight` 或获取提交锁；未命中结果在返回前再次核对当前版本，并移除 `MediaSession.WithSource` 依赖。
  - `refreshAccountTokens` 在 `DoChan` 回调入口调用 `d.StartWork()` 并由 `defer done()` 覆盖上游刷新和写库；`StartAccountRefresh` 用 `sync.Once` 防重并在启动时立即巡检一次临期 token。
- **回归测试**
  - `go test ./internal/drive ./internal/app ./internal/library ./internal/offline` 与 `go vet ./internal/drive` 通过。
  - 新增账号写路径锁覆盖、`Drive.Commit` 全分片协调、不同账号并行提交、`Commit`/`CommitAccount` 同账号互斥、挂载变更等待在途事务并拒绝旧会话、取消调用方后 `Close()` 等待后台刷新、启动立即巡检、媒体缓存命中绕过提交锁、在途解析遇切源拒绝等用例；并发定向用例连续 20 轮通过。
- **问题**：
  - `removeAccount`/`saveAccountMount`/`markAccountInvalid` 修改账号与挂载状态时**未获取 `d.commit.Lock`**，无法阻止并发 `sess.Commit` 在断连后写入无主孤儿 `File`/`Movie`。
  - `ResolveMedia:59-91` 命中内存缓存后仍进 `singleflight` 并在 L87 调 `sess.WithSource(noop)` 抢占全局写锁。
  - `refreshAccountTokens` 在 `DoChan` 内使用 `context.WithoutCancel` 却未调用 `d.StartWork()` 登记到 `d.work`，`Drive.Close()` 不会等待其结束，进程关闭 DB 后仍会并发写库；`StartAccountRefresh` 缺防重启动保护且不立即巡检临期 token。
- **解决方案**：
  - 将 `d.commit` 细化为按 `accountID` 分片锁并覆盖 `removeAccount`/`saveAccountMount`。为 `ResolveMedia` 增加无锁内存缓存快路径（仅核对 `AuthorizationVersion`）。
  - `refreshAccountTokens` 接入 `d.StartWork()`；`StartAccountRefresh` 用 `sync.Once` 守卫并在启动时立即执行一次巡检。

### `[FLOW-003]` [P0] [已完成] `panKeys.account` 孤儿键致网盘掉线全局失效断链；三网盘登录路由/返回体与缓存刷新不统一
- **定位**：`web/src/api/keys.ts:71-80`、`web/src/api/query-client.ts:21-39`、`web/src/api/library.ts:233-246`、`web/src/api/pan.ts:53-112, 139-200`、`internal/api/router.go:206-211`
- **问题**：
  - 全仓无任何生产 `useQuery` 使用 `panKeys.account`（`['pan', 'account']`），实际键为 `panKeys.accounts` 与 6 小时缓存的 `panKeys.accountStatus(id)`。发生 `PAN_UNAUTHORIZED`/`PAN_DIRECTORY_REQUIRED`/`PAN_SOURCE_CHANGED` 时，`query-client.ts:28-35` 以 `exact: true` 失效孤儿键命中 **0 条缓存**，UI 持续显示过期状态；`library.ts:234` 读取 `panKeys.account` 恒为 `undefined` 令扫描任务源校验退化为死代码。
  - 路由与返回体割裂：115 走 `/pan/login` 返 `qr_code`，光鸭走 `/pan/guangya/login` 返 `qr_code_url`，PikPak 走 `/pan/pikpak/login` 返 `qr_code_url`；且 `pan.ts` 全部直调 `queryClient.invalidateQueries` 而绕过统一的 `refreshQueries`。
- **解决方案**：
  - 删除 `panKeys.account`；`refreshPanState` 改为前缀失效 `panKeys.accounts`（`exact: false`），清理 `library.ts:234` 死守卫；统一网盘登录路由为 `/api/pan/:provider/login` 并统一返回 `qr_code_url`，所有失效统一经 `refreshQueries`。
- **已完成**
  - `web/src/api/keys.ts` 删除 `panKeys.account`，`panKeys.accounts` 作为前缀覆盖账号列表、`accountStatus` 与 `accountFiles`；`query-client.ts` 的 `refreshPanState` 改为前缀失效 `panKeys.accounts`，跳过失败 query 与在途 query（`cancelRefetch: false`），`library.ts` 的 `panKeys.account` 死守卫已删除。
  - `web/src/api/pan.ts` 的缓存失效统一经 `refreshQueries`，登录查询按 `provider` 区分并使用 `qr_code_url`；`internal/api/router.go` 将登录接口收口为 `POST /api/pan/:provider/login` 与 `GET /api/pan/:provider/login/:id`，`provider` 仅允许 `115`/`guangya`/`pikpak`。
- **回归测试** `go test ./internal/api ./internal/drive` 与 `cd web && npx vitest run tests/query-errors.test.ts tests/pan-login-poll.test.ts`（14 项）通过，覆盖三类网盘登录与状态返回 `qr_code_url`、未知 provider 拒绝，以及 `PAN_UNAUTHORIZED`/`PAN_DIRECTORY_REQUIRED`/`PAN_SOURCE_CHANGED` 触发账号缓存前缀失效且不产生刷新循环。

### `[FLOW-004]` [P1] [已完成] 后端四条外部抓取链路基础设施完全割裂，`MinNano` 挂起可永久死锁 `getMu`
- **定位**：`internal/actors/minnano.go:28-38, 93-159`、`internal/actors/avleague.go:88-229`、`internal/javdb/{web.go:40-79, account.go:206-247}`、`internal/javbus/client.go:258-302`、`internal/magnetsearch/client.go:113-145`、`internal/metadata/providers/http.go:58-167`、`internal/catalogue/{service.go:103-108, cache.go:157-173}`
- **问题**：
  - `MinNano` 独立引入第三套 HTTP 栈（`cloudscraper`），无超时、无限流、无冷却；`minnano.go:124-158` 持 `getMu` 启动不可取消子协程，一旦挂起触发 `ctx.Done()`，泄漏子协程永久霸占 `getMu` 死锁后续全部查找；代理切换未关闭旧客户端。
  - `javdb` 内部 `fetchWebHTML`/`postForm` 绕过 `waitRequest` 冷却；`providers/http.go` 未识别 Cloudflare 挑战页（200 CF 页被误写 10 分钟负缓存）、发空 `Cookie:` 头、外部手动限流架空 `PoliteClient.Limiter`；`AVLeague` 遇代理 403 设 `directOnly=true` 后永不随代理变更重置且手写缺 HTTP-date 的 Retry-After。
  - Body 限长语义漂移（`PoliteClient`/`javdb` 溢出错，而 `javbus`/`magnetsearch`/`minnano`/`actors/images` 用 `LimitReader` 静默截断，图片会落盘损坏文件）；`catalogue/cache.go` `invalidate`/`reset` 未取消在途加载，`catalogue.New` 后期失败漏关 `javdb.Client`；`app.go:137-152` 失败路径漏关已建磁力客户端。
- **解决方案**：
  - 统一收口为两套底层抓取客户端（`SafeTransport` 普通版 + `ProxiedFingerprintClient` 指纹版），集中提供代理热更新、统一 UA、`MaxBody+1` 防截断、CF 识别与共享冷却；`MinNano` 加显式超时并改 `syncx.ContextLock`（或迁至统一指纹客户端）；`javdb` 全接口走 `waitRequest`；修复 `cache.go` 取消与 `New()` 失败清理。
- **已完成**
  - 抓取层统一到 `internal/netx`：外部客户端改用 `netx.Client`（`NewStd`/`NewFingerprint`/`NewProxiedFingerprintClient`），共享代理热更新、统一 UA、限流与 Cloudflare 挑战识别（`IsCloudflareInterstitial`）；响应读取统一走 `netx.ReadBody`，以 `MaxBody+1` 溢出报错替代 `LimitReader` 静默截断；`javdb` 网页与账号接口全部经过 `waitRequest`。
  - `MinNano` 会话改用 `syncx.ContextLock`，请求带 20 秒超时、`RequestGate` 限流与挑战页识别；超时或取消时 `abandon` 取消旧会话并放弃等待，下次查找重建 scraper，不再出现子协程永久占用 `getMu` 导致死锁；代理变更时取消并替换旧会话。
  - `metadata/providers/http.go` 接入 `netx.NewStd` 共享限流、拒绝 200 Cloudflare 挑战页且不再发送空 `Cookie`；`AVLeague` 的 `directOnly` 绑定代理地址并在代理变更后重置，`Retry-After` 改用 `domain.ParseRetryAfter` 并封顶 30 秒。
  - `catalogue/cache.go` 的 `invalidate`/`reset` 取消在途加载；`catalogue.New` 失败时经 `defer` 关闭 `javdb.Client`；`app.go` 失败路径逐个关闭已创建的磁力客户端。
- **回归测试** `go test ./internal/actors ./internal/javdb ./internal/javbus ./internal/metadata/... ./internal/catalogue ./internal/netx ./internal/library/...` 通过（`internal/magnetsearch` 无测试文件），覆盖 MinNano 超时会话放弃与代理切换、JavDB 限流冷却、provider 挑战页拒绝与省略空 Cookie、AVLeague 代理切换与 Retry-After、响应体溢出与缓存加载取消。

### `[FLOW-005]` [P1] [已完成] 本地扫描 vs 云盘扫描流程割裂（重建忽略本地、缺 100MB 阈值、本地海报被重裁、本地演员重复建行）
- **定位**：`internal/library/library.go:220-275`、`internal/library/scan/local.go:88-125, 290-293, 327-365`、`internal/library/scrape/artwork.go:53-61`、`internal/library/scrape/mapping.go:89-95, 121-152`
- **问题**：
  - `StartRebuild` 调用 `enqueueAllScans(ctx, true)`，但本地源（`library.go:239`）调用的 `startLocalSourceScan(..., false)`（第 4 参为 `incremental`）与 `EnqueueScanMode` 根本未接收 `rebuild` 参数，导致重建指令对本地源完全失效。
  - 本地扫描缺少 `domain.MinVideoSize`（100MB）过滤导致预告片入库、过滤前全量 `d.Info()`、缺暂停检查与中途进度更新；`isImageFile` 收集 `.jpeg`/`.webp` 但 `findMatchingArtwork` 只认 `.jpg`/`.png`。
  - 本地导入影片 `SelectedImage.Role == ""`、`PosterVersion == 0`，后续非重建再导出会命中 `RecropPoster` 把本地海报覆写成 fanart 裁剪图；`SaveMovieMetadata` 仅认严格 `DateOnly` 且无 ID 的本地 NFO 演员用 `code:index` 当 `source_id`，导致同一演员在 N 部本地片中生成 N 条重复 `actors` 行且 N+1 逐条写库。
- **解决方案**：
  - 本地扫描透传 `rebuild`、校验 `MinVideoSize`、仅对媒体文件 `d.Info()` 并周期执行 `Checkpoint`/`ReportScan`、对齐图片扩展名；
  - `RecropPoster` 仅在 `Role == "cover"` 时执行；`SaveMovieMetadata` 宽松解析日期，本地 NFO 演员以规范化姓名作 `source_id` 并批量化写入。
- **已完成**
  - `library.go` 的 `enqueueAllScans` 将 `rebuild` 透传给 `startLocalSourceScan`，本地入队参数与任务 payload 均携带 `rebuild`，重建指令对本地源与云盘源一致生效。
  - `scan/local.go` 仅对 `.strm` 与视频调用 `d.Info()`，普通视频要求 `Size >= domain.MinVideoSize`；遍历与批次均检查 `ctx.Err()`，按 250 文件周期及目录/批次边界回调进度（调用方执行 `ReportScan`/`Checkpoint`）；`findMatchingArtwork` 支持 `.jpg/.jpeg` 与 `.png/.webp`，与 `isImageFile` 对齐。
  - `scrape/artwork.go` 仅在 `SelectedImage.Role == "cover"` 时调用 `RecropPoster`，本地导入海报不再被重裁为 fanart；`scrape/mapping.go` 的 `parseMetadataReleaseDate` 兼容 `DateOnly`、RFC3339、带时间格式及 `yyyy/mm/dd`、`yyyy.mm.dd`，`normalizeDocumentActors` 为无 ID 的本地 NFO 演员统一生成 `provider=nfo`、`source_id=domain.NormalizeActorName(name)` 并合并同文档重复项，`SaveMovieMetadata` 以单次查询加 `CreateBulk(...).OnConflictColumns(...)` 批量写入演员与标签。
- **回归测试** `go test ./internal/library/...` 通过，覆盖重建透传本地源、低于 `MinVideoSize` 跳过、`.jpeg/.webp` 侧车匹配、本地导入海报策略变更不重裁、NFO 日期多格式解析及演员去重/批量写入。

### `[FLOW-006]` [P1] [已完成] 导出、清理与字幕联动闭环断裂（带字幕影片清理残留、删字幕先删文件后删 DB）
- **定位**：`internal/export/cleanup.go`、`internal/export/media.go`、`internal/domain/subtitle/target.go`、`internal/library/scrape/rename_export.go`、`internal/subtitle/service.go`
- **问题**：
  - `export.RemoveMovieExport` 的 `generatedExportName` 不认识己方导出的 `<stem>.*.srt/ass/ssa/vtt` 字幕，凡含导出字幕的影片删片或改番号重导出时 `allRecognized` 为 `false`，导致封面、字幕与目录全部残留；且 L79-86 对 `poster.jpg`/`fanart.jpg` 调 `hasMiyabiMarker` 先把整张图片读入内存再命中 `default` 丢弃。
  - `export/media.go:106` 删旧 `.strm` 大小写敏感且不校验 `generatedExportName`/`hasMiyabiMarker`；`rename_export.go` 不删已变空的旧目录也不迁移字幕；`subtitle.Delete:254-265` 先删本地与导出文件最后删 DB，若删 DB 失败会留下 404 且阻断重传（409）的孤儿 DB 行并误发 Emby 通知。
- **解决方案**：
  - `hasMiyabiMarker` 先按扩展名过滤避免读图片；在 `internal/domain/subtitle` 统一导出字幕命名匹配并由 `export.GeneratedExportName` 收口导出文件识别；`RemoveMovieExport` 与改番号清理仅删除基于已下载字幕记录确认归属的导出字幕，保留用户本地字幕，并联动回收空目录；扫描与账号删除链路持久化归属字幕文件名以支持重试清理；`media.go` 旧 `.strm` 清理复用命名与 Miyabi 标记校验；`subtitle.Delete` 改为先删 DB，再将磁盘文件清理作为 best-effort，删库成功后通知 Emby。
- **已完成**
  - `export/cleanup.go`：`hasMiyabiMarker` 先按扩展名过滤（仅 `.nfo`/`.strm` 读文件）；`GeneratedExportName` 统一识别海报、背景图、NFO、STRM、分片 STRM 与 `subtitle.Target.MatchesName` 命名的字幕；`RemoveMovieExport` 接收由已下载字幕记录生成的 `ownedSubtitles`，仅删除确认归属的导出字幕、保留用户本地字幕，混合目录只清理已验证的 Miyabi 文件，并在目录清空后回收影片目录与上级前缀目录。
  - `internal/domain/subtitle/target.go` 以 `ExportFileName`/`MatchesName` 统一导出字幕命名规则；`library/scan/reconcile.go` 传入 `ObsoleteSubtitles`/`RemovedSubtitles`，`drive/accounts.go` 传入账号删除归集的字幕文件名；`library/scrape/rename_export.go` 按已下载字幕记录删除改番号前的导出文件并回收空目录，重新导出后由 `SyncExport` 恢复字幕副本；`export/media.go` 旧 `.strm` 清理改为大小写不敏感并校验 `GeneratedExportName` 与 `hasMiyabiMarker`；`subtitle/service.go` 的 `Delete` 先删除 DB 记录，再 best-effort 删除本地与导出文件（失败仅记 warn）。
- **回归测试** `go test ./internal/export ./internal/domain/subtitle ./internal/subtitle ./internal/library/... ./internal/drive` 通过，覆盖导出字幕整目录清理、未归属字幕保留与混合目录清理、改番号字幕归属清理与空目录回收、旧 `.strm` 校验及删字幕先删库后清文件。

### `[FLOW-007]` [P1] [已完成] 播放与 STRM 中继链路分裂（缺文件夹/空 `PickCode`/空流校验、`HEAD` 双查库、路径拼装 4 处分散）
- **定位**：`internal/strm/relay.go:35-72, 92-124`、`internal/api/strm.go:34-55`、`internal/api/mpv_link.go:25-30`、`internal/export/export.go:48-55`、`internal/playback/files.go:53-104, 496`
- **问题**：
  - `playback.openFileRecord` 支持 `IsFolder` 展开、空 `PickCode` 回源 `sess.Info` 与视频校验，而 `strm.Relay` 完全缺失；且 `relay.go:44-47` 当 `DownloadURL` 与 `Streams` 均为空时返回空串无错误，`strmStreamHandler` 发出非法 `302 Location: ""`。
  - `HEAD /api/strm/play/:fileID` 先 `StreamURL` 后 `Probe` 查两次 `File` 表；`/api/strm/play/`、`/api/play-local/`、`?token=` 拼装散落在 `export`、`strm`（服务层越界硬编码 HTTP 路径）、`api`、`playback` 四处。
- **解决方案**：
  - `strm.Relay` 复用/对齐媒体记录解析并对空流返明确错误；合并 `HEAD` 解析消除二次查库；将 HTTP URL 拼装统一收口回 `api`/`export.STRMPlayPath`。
- **已完成**
  - `internal/drive/playable.go` 新增 `OpenPlayable`：展开影片文件夹占位符（`ResolveFolder`）、空 `PickCode` 回源 `sess.Info` 并校验非目录/视频类型/`WithinSource` 源边界，缺失播放句柄与 `ResolveMedia` 一致返回 `KindNotFound`；`playback.openFileRecord` 改为复用它，`strm.Relay.Resolve` 也走同一解析，`OpenFileSource` 的 `ErrSourceChanged` 与播放一致映射为 404 提示。
  - `internal/strm/relay.go` 改为 `Resolve(ctx, fileID, userAgent) (Stream, error)` 一次查询解析索引记录并返回绑定账号的 `Stream`（`URL()` 与 `Probe`），`HEAD` 不再二次查 `File` 表；`streamAddress` 优先直链、其次跳过空 URL 后选最佳转码流，均为空时返回 `KindUpstream`「未能获取到可播放的视频流」，`api` 不再发出空 `Location` 302。
  - 新增 `internal/mediapath` 统一 `/api/strm/play/`、`/api/play-local/`、`/api/subtitle-file/` 路径、gin 路由模式与 `WithToken`；`export.STRMPlayPath` 复用其常量，`STRMContent`、`playback` 本地源、`api` 路由与 MPV 链接统一引用；`MPVTargets` 的 URL 拼装移回 `api/mpv_link.go`，`strm` 不再感知 HTTP 路径，移除重复的 `tokenURL`/`withToken`。
- **回归测试** `go build ./...`、`go test ./internal/mediapath ./internal/drive ./internal/strm ./internal/playback ./internal/api ./internal/export ./internal/app` 通过，覆盖 `OpenPlayable` 空 `PickCode` 回源/缺失句柄 404 与源边界/视频校验、文件夹占位符展开、空流拒绝（502 且无 `Location`）与混有空 URL 的流选择、`HEAD` 单次解析（`Probe` 不依赖数据库）、`Resolve` 缓存与授权/挂载变化、MPV 本地/直链/中继/失败回退 URL 与 token 编码。`internal/strm/cache_test.go` 与 `internal/strm/relay_test.go` 适配新 `Resolve` 入口。
- **遗留风险** 固定 `.strm` URL 若直接指向文件夹占位符 `FileID`，首次解析时 `ResolveFolder` 会替换占位行，后续同一 URL 无法再按原 ID 解析（404）；本次按播放链路对齐复用占位展开，未改动占位持久化模型。

### `[FLOW-008]` [P1] [已完成] 任务重试、限流退避与全栈缓存刷新闭环失真
- **定位**：`internal/library/retry.go:17, 47, 54-64`、`internal/domain/retry.go:67-84`、`internal/library/scan/persist.go:173-201`、`internal/library/scrape/scrape.go:278-298`、`internal/library/library.go:330-336`、`internal/library/local.go:104`、`internal/tasks/queue.go:129-136, 176-180`、`web/src/features/tasks/task-events.tsx:59-80, 158, 230-240`、`web/src/api/query-refresh.ts:15-40`
- **问题**：
  - **后端**：`RetryTask:57` 展开 `reused_tasks` 使用事务前陈旧 payload 且漏重置失败子任务对应 `Movie.ScrapeStatus = pending`；`domain.RetryDelay:75-76` 遇 `KindRateLimited` 立即返回 `0, true` 短路丢失 `RetryAfter`；`scan/persist` 用 `if/else if` 处理位掩码吞掉 `ChangeOffline`，而 `scrape/library.Finished` 每次普通刮削又无条件返 `ChangeOffline`（触发前端 2,000 次无效刷新）；本地扫描双次递增 `Library` 版本；`tasks/queue` 未走 `domain.PublicMessage` 落库暴露底层原始错误。
  - **前端**：`task-events.tsx:77` 仅在 2000ms 内发生**第二次** `library` 变更时才置 `actorRefreshPending = true`，**单部影片刮削或单个离线入库永不刷新 `actorKeys.all`**（cleanup 也漏处理）；L158 `JSON.parse` 缺 `try/catch`；`refreshQueries` 按精确 `hashKey` 排队但 `cancelQueries` 按前缀取消，导致 `libraryKeys.all` 与 `libraryKeys.detail(id)` 并发互相取消。
- **解决方案**：
  - `RetryTask` 改用 `current.Payload` 并重置 `ScrapeStatus`；`RetryDelay` 保留 `RetryWait()`/`RetryAfter`；按位掩码发布事件且仅 `OfflineTaskID != 0` 触发 `ChangeOffline`；`tasks/queue` 统一走 `domain.PublicMessage`；前端首次 `library` 变更即标记 `actorRefreshPending`、补 `JSON.parse` 异常捕获并处理 `refreshQueries` 前缀互斥。
- **已完成**
  - `tasks.Bus` 新增 `NotifyChange(Change)` 按位发布；`scan/persist.go` 同时按 `ChangeLibrary|ChangeOffline` 组合位，`notifyAfterCommit` 改为一次发布整组修订。`library.Finished` 对本地扫描返回 0（`scanLocal` 的 `defer` 统一发布一次，消除 Library 双递增），云端扫描仅 `OfflineTaskID != 0` 返回 `ChangeOffline`。
  - `scrape.MetadataPayload` 与 `scan.ScrapeJob` 增加并透传 `OfflineTaskID`（`reconcile`/`local` 构造与 `NewScrapeTask`），`scrape.Finished` 先解码 payload，成功时仅离线刮削返回 `ChangeOffline`，失败时离线刮削返回 `ChangeLibrary|ChangeOffline`、普通刮削返回 `ChangeLibrary`。
  - `RetryTask` 事务内基于 `current.Payload` 查询失败子任务，解析并去重 `movie_id`，按 500 条分批把子任务重置为 queued，并仅将 `ScrapeStatus = failed` 的影片改回 `pending`，避免大批量重试触发 SQLite 绑定变量上限。
  - `domain.RetryDelay` 对 `KindRateLimited` 通过 `errors.As` 提取 `RetryWait()`/`RetryAfter`，无等待提示时保持 `0, true` 回退。
  - `tasks.Queue` 的 `Finish`/`Fail` 错误摘要改由可注入的 `errorMessage` 生成；`app.newTaskService` 注入 `domain.PublicMessage`（遵守 `tasks` 不依赖 `domain` 的分层约束），默认对无 `PublicMessage` 的错误返回「内部服务错误」，不再落库原始 `Error()`。前端 `actorRefreshPending` 首次变更置位与 cleanup 处理在本次修复基线中已存在（`6d7bc6cd`/`f0cf049f`），问题描述中该子项已不成立，本次核对保留。
  - 前端 `task-events.tsx` 的 `changes` 事件改为校验后的 `parseTaskChanges`，语法错误、非对象或字段类型不符均触发 `restartConnection()` 重连并以完整快照恢复；`query-refresh.ts` 在 `Refresh` 中保存原始 `queryKey`，按 TanStack partial-match 语义对前缀、嵌套数组前缀及对象约束做兼容性判断（`filterCompatible`/`keysOverlap`）并串行执行可能命中同一缓存的重叠范围，非重叠 key 保持并行，同键合并与取消语义不变。
- **回归测试** `go build ./...`、`go vet ./internal/tasks ./internal/domain ./internal/library/... ./internal/app`、`go test -count=1 ./internal/api ./internal/playback ./internal/tasks ./internal/domain ./internal/library/... ./internal/offline ./internal/app`、`cd web && npm test && npm run typecheck && npm run lint`（53 个测试文件 / 302 项）全部通过；新增覆盖组合位修订与真实扫描批次路径、离线刮削成功/失败事件归属、本地扫描单次 Library 修订、大批量失败子任务分批重试、失败影片状态重置、限流等待保留、未分类错误公共文案与应用装配注入、畸形/非对象 SSE 重连及父子/对象/嵌套数组 key 刷新互斥。
- **遗留风险** `OfflineTaskID` 依赖任务创建时透传，旧版本已入队或缺失该字段的刮削按普通任务处理；离线扫描通过 `reused_tasks` 复用其他扫描创建的刮削任务时，被复用任务完成不会单独推 Offline 修订，离线扫描自身完成仍会发布一次。

### `[FLOW-009]` [P1] [已完成] 订阅巡检与回填状态机异常推进（部分失败推迟 24h 并提前解锁 Backfill）
- **定位**：`internal/monitor/check.go:217-234, 305-312`、`internal/monitor/backfill.go:68-76, 116`
- **问题**：
  - `checkActor` 新作品写入发生部分失败时，仍执行 `SetNextCheckAt(nextDaily).AddChecks(1).ClearError()`：重试被推迟 24 小时、前端看不到报错，且首次检查尚未建立 `cursor` 却因 `Checks > 0` 提前解锁了本应延后的 `Backfill`；L231/311 错误日志打印演员订阅为空的 `record.Code`。
  - `backfillJavdb:68-76` 对 `len(movies) == 0 && hasMore` 无页数上限保护；`recordBackfillPage` 失败仅 `touchBackfill` 无退避，单待回填演员或全员失败时每分钟热循环重打同一失败页。
- **解决方案**：
  - `len(spawnErrors) > 0` 时改走 `deferCheck`（1 小时重试、记录错误、不推进 `Checks` 与 `cursor`），日志改用 `record.Title`/`TargetID`；`backfillJavdb` 补最大页数上限（如 200）与失败冷却时间。
- **已完成**
  - `checkActor` 在 `len(spawnErrors) > 0` 时不再执行每日推进，改走 `deferCheck`（1 小时重试、写入公开错误、保留 `Checks` 与 `Cursor`、不 `ClearError`）；首次检查部分失败仍为 `Checks == 0`，`nextBackfill` 的 `ChecksGT(0)` 继续锁住 Backfill。全部成功后才 `AddChecks(1)`、`ClearError` 并写入 `cursor`；已成功写入的作品保留，重试由 `addMovie` 去重。
  - 新增 `subscriptionLabel`（`Title` → `Code` → `TargetID`），替换 `deferCheck`、部分失败错误以及 Backfill 错误/告警中的空 `record.Code`/`record.Title`，错误与日志统一显示演员名称。
  - `backfillJavdb` 增加 `maxJavdbBackfillPages = 200` 页数上限，超过后不请求上游，在状态/来源/页码守卫下直接标记 `javdb_backfill_done` 且页码保持在上限内，同时清理冷却；进度继承分支失败同样进入冷却、成功清除残留冷却。
  - `Subscription` 新增可空字段 `backfill_retry_at`（`go generate ./internal/ent` 重新生成，`Schema.Create` 启动自动迁移）；抓取失败、读取设置失败与事务失败统一走 `deferBackfill`（刷新 `updated_at` 轮换并写入 `now + 30m` 冷却）；`nextBackfill` 过滤 `BackfillRetryAtIsNil || LTE(now)`；`recordBackfillPage` 成功更新时在同一事务内 `ClearBackfillRetryAt`。
- **回归测试** `go build ./...`、`go vet ./internal/monitor`、`go test -count=1 ./internal/monitor ./internal/app ./internal/database` 全部通过；在 `TestActorSubscriptionRetriesFailedWorks` / `TestFirstActorCheckRetriesFailedWorks` 补充部分失败按小时重试、`Checks` 不递增、`Error` 落库、错误带演员标题以及首次失败不触发 Backfill 的断言；`TestBackfillStopsAtJavdbPageLimit` 覆盖第 200 页仍被抓取、超限不请求且页码不越界并清冷却；`TestBackfillFailureCooldownSkipsFailedActor` / `TestBackfillFanzaFailureEntersCooldown` 与 `TestBackfillPageRollsBackAndRetriesWithoutDuplicates` 覆盖 JavDB/FANZA 抓取失败及页事务失败的冷却、时长约 30 分钟、冷却期内跳过与成功清空。
- **遗留风险** 回填冷却为固定 30 分钟，不区分错误类型也不指数退避；旧库新增列为 NULL，由 `Schema.Create` 自动补列；达到 JavDB 页数上限的演员标记完成后不再自动继续回填剩余页；巡检事务或订阅设置读取失败仍直接返回错误并按调度周期重试，未纳入 1 小时推迟分支。

### `[FLOW-010]` [P1] [已完成] Emby 通知重试、存储源校验、缓存维护与 Windows 托盘存在耦合阻断与死锁
- **定位**：`internal/emby/notifications.go:75-81, 158-160, 191-209`、`internal/api/movie.go:253-262`、`internal/source/source.go:87-132, 227-250`、`internal/maintenance/service.go:294-308, 354-376`、`internal/tray/tray_windows.go:63-103`
- **问题**：
  - `emby.RetryPending:76` 无条件 `AddRevision(1)`，与在途 `flushNotifications` 冲突致 `finishNotifications`（`RevisionEQ`）删不掉记录而重复投递；积压超 50 条失败时 L158 仍 `defer s.wake()` 绕过退避；`api/movie.go:255` 中 `RetryPending` 报错直接阻断 `POST /api/library/scan`。
  - `source.validate:232-243` 对 `Enabled == false` 的本地盘也执行 `os.Stat`，外接盘/NAS 离线时用户无法停用该源也无法保存其他源修改（且缺 trim 与云盘 `account_id` 去重）。
  - `maintenance.RefreshInfo:294` 漏清 30 分钟 `retainedAt` 导致强刷统计失真；`ClearCache:358-375` 在 `Prune` 完成后仍持 `artwork` 锁跑只读统计。
  - `tray_windows.go:64-102` 若 `ctx` 在 `onReady` 前取消，`serve(ctx)` 从未启动，L102 `<-serveErr` 永久死锁。
- **解决方案**：
  - `RetryPending` 仅更新 `NextAttemptAt` 不增 `Revision`，`flushNotifications` 仅 `err == nil` 满页才 `wake()`，`libraryScanHandler` 对其失败仅记告警；
  - `source.validate` 仅对启用本地源校验路径并去重云盘 `account_id`；`RefreshInfo` 同步清 `retainedAt`，`ClearCache` 提前解锁；`tray_windows` 用原子标志守卫 `serve` 是否启动。
- **已完成**
  - `emby.RetryPending` 仅 `SetNextAttemptAt(now)` 不再 `AddRevision(1)`，在途请求仍能按原 `Revision` 删除成功行或写回失败退避；`flushNotifications` 以 `fullPage` 标记满页，仅在发送成功且过期行清理/结果落库无失败时 `wake()` 继续排空；`libraryScanHandler` 对 `RetryPending` 失败只记 `slog.WarnContext` 并继续 `StartScan`。
  - `source.Replace` 校验前先 `normalizeSource`（trim `ID`/`Name`/`path`/`account_id` 并克隆 `Config`），`validate` 对停用本地源跳过路径与 `os.Stat` 校验，启用本地源保持原有校验；启用的云盘源按 `kind|account_id` 去重，停用源与跨 provider 同账号继续允许。
  - `maintenance.RefreshInfo` 在同一把锁内清空 `retained`/`retainedAt`、推进 `retainedGeneration`/`statsGeneration` 并清空 `statsAt`；引用扫描带代际校验（失效期间完成的旧扫描丢弃重试），统计写回同时校验引用与清理代际；`ClearCache` 把引用收集、`Prune` 与快照发布收进 `pruneArtwork`，持锁发布 `storeRetained` 后立即通过 `defer UnlockArtwork` 释放，后续只读统计不再持锁。
  - `tray.Run` 用互斥锁保护的 `closed`/`serveStarted` 同步 `onReady` 与主线程：`ctx` 已取消时直接返回；取消监听移入 `onReady`，避免初始化前调用 `systray.Quit` panic；`onReady` 在 `closed`/`ctx` 检查通过后才启动 `serve` 并在锁内记录，`Run` 返回后晚到的 `onReady` 不会启动 `serve`，若未启动则直接返回 `nil`。
- **回归测试** `go build ./...`、`go vet ./internal/emby ./internal/api ./internal/source ./internal/maintenance ./internal/tray`、`go test -count=1 ./internal/emby ./internal/api ./internal/source ./internal/maintenance ./internal/tray` 全部通过；更新 `TestNotificationTransactionsAndConcurrentUpdates` 区分手动重试成功不重复投递与失败保留退避，新增 `TestRetryPendingKeepsRevisionAndBypassesBackoff`、`TestFailedFullPageDefersWithoutWakingWorker`、`TestManualScanProceedsWhenRetryPendingFails`、`TestReplaceAllowsDisabledOfflineLocalSourceAndTrims`、`TestReplaceRejectsDuplicateEnabledCloudAccount`、`TestRefreshInfoRecomputesArtworkReferences`；托盘无自动化测试文件，以 Windows 构建通过验证。
- **遗留风险** 托盘退出/早退路径依赖 systray `onReady` 原生时序，未做自动化测试；云盘账号去重仅覆盖启用源，停用重复源仍可继续保存；`ClearCache` 引用查询失败时也会使统计缓存失效（仅多一次重算）。

### `[FLOW-011]` [P1] [已完成] 前端鉴权门禁与异常页恢复闭环不完整
- **定位**：`web/src/routes/__root.tsx:11-28`、`web/src/routes/{index,discover,movies,history,actors.index,actors.$key}.tsx`、`web/src/features/access-gate/access-gate.tsx:11-31`、`web/src/api/auth.ts:31-42`、`web/src/api/client.ts:119` vs `web/src/features/tasks/task-events.tsx:112`、`web/src/router.tsx:8-18`、`web/src/lib/search-schema.ts:3-10`
- **问题**：
  - `AccessGate` 位于组件层而非路由 `beforeLoad`，未登录访问时子路由 `loader`（`/history` 甚至 `await ensureQueryData`）提前触发受保护 API 批量 401，连环触发 `miyabi:unauthorized` 重复请求 `/api/auth/config`。
  - 收到 `miyabi:unauthorized` 时仅 `refetch()` 未立即切锁屏，重登后未清理旧会话遗留错误态/长缓存；`task-events.tsx:112` 对缺失 `code` 的 401 也触发登出，与 `client.ts:119` 严格校验 `code === 'UNAUTHORIZED'` 不一致。
  - `router.tsx` 缺失 `defaultNotFoundComponent`（未知路径露出英文 `"Not Found"`），`defaultErrorComponent` 无重试/返回首页按钮；叠加 `parseSearchPage` 对非法 `?page=` 抛错，用户陷入无法恢复页面。
- **解决方案**：
  - 将鉴权拦截提升至 `__root.tsx` `beforeLoad`；失效时即刻置 `authenticated: false` 并清理业务缓存；统一 401 判定条件；补全中文 404 组件与可恢复错误页，`parseSearchPage` 对非法页码优雅回退 `undefined`。
- **已完成**
  - `api/auth.ts` 抽出 `accessGateConfigOptions` 与 `isAccessGateGranted`；`__root.tsx` 在 `beforeLoad` 中先 `ensureQueryData` 鉴权配置，未授权访问非登录路径时在子路由 loader 之前重定向到 `/login?redirect=...`；新增 `/login` 路由与 `lib/redirect.ts` 的 `safeRedirectTarget`/`isLoginPath`，拒绝协议相对、反斜杠、登录页自循环及经点段规范化产生的 `//` 路径，已授权访问登录页回跳安全站内目标，并重新生成 `routeTree.gen.ts`。
  - `api/client.ts` 导出 `isUnauthorizedResponse(status, code)` 统一严格 401 判定，`request()` 与 `task-events.tsx` 探测共用；缺失 `code` 的 401 不再触发登出。
  - `expireAccessSession` 监听 `miyabi:unauthorized` 时立即把 auth 配置写为未认证，取消在途 auth 查询并取消、移除全部非 auth 查询；登录成功同样取消旧配置请求、清理残留业务查询后再写入已认证，旧响应无法覆盖会话状态。
  - 新增 `components/route-fallbacks.tsx` 并接入 `router.tsx`：中文 404 页与带「重试」（`reset()` + `router.invalidate()`）和「返回首页」的错误页。
  - 核对 `parseSearchPage` 当前实现已对非法页码返回 `undefined` 且 `search-schema.test.ts` 已覆盖，无需额外修改。
- **回归测试** `npm run typecheck`、`npm run lint`、`npm test`（55 个测试文件 / 313 项）全部通过；新增 `web/tests/auth-routing.test.tsx` 覆盖锁定导航仅请求 `/api/auth/config` 并重定向、登录回跳与外部 redirect 拒绝、点段规范化安全校验；新增 `web/tests/route-fallbacks.test.tsx` 覆盖中文 404/错误页文案与操作按钮；`access-gate.test.tsx` 增加失效立即锁屏并清理业务查询、登录清理残留、旧配置响应不能重新解锁；`task-events.test.tsx` 更新缺失 `code` 的 401 不登出；`client.test.ts` 增加 `/api/auth/` 401 不广播。
- **遗留风险** 运行中会话失效由 `AccessGate` 原地切到锁屏且保留当前 URL（刷新后才进入 `/login?redirect=`，重登后可直接留在原页面）；`LoginRoute` 登录成功后的 effect 导航与兜底页按钮点击未在 node 测试环境中做真实点击覆盖。

### `[FLOW-012]` [P1] [已完成] 网盘扫码登录 -> 选目录 -> 挂载 -> 扫库全链路反馈与状态断裂
- **定位**：`web/src/features/settings/qr-login-dialog.tsx:33, 71-99, 119, 161-175`、`web/src/features/settings/pan-directory-dialog.tsx:40-45, 118`、`web/src/features/sources/sources-section.tsx:294-346`、`internal/pikpak/client.go:927-975`、`internal/drive/account_session.go:221-229`
- **问题**：
  - `qr-login-dialog.tsx:33` 115 设 `deferAuthorized: false` 导致登录瞬间切走组件截断退场动画，且 L79/84 重复失效缓存；后端若返回 `authorized` 但缺 `account_id`，弹窗静默关闭无任何报错；L119 传内联 `onRetry` 进入 `useEffect` 依赖引起反复触发。
  - `PanSourceCard` 扫码、退出、选目录全是无文字无 Tooltip 的裸图标；退登无二次确认与 loading；`status.isError` 网络抖动时仅提供“重新绑定（清空绑定）”而不提供“重试”；挂载目录成功后无提示也无引导扫库。
  - 后端层面：`PikPak` 挂载根目录 `"0"` 时离线任务 `ParentID` 为 `""`/My Pack，而 `account_session.go:221-229` 只给 `ProviderGuangya` 做了空 `DirectoryID` 补填，导致 PikPak 根目录挂载后离线校验误报目录冲突。
- **解决方案**：
  - 统一三网盘 `deferAuthorized: true`、去除重复失效、对空 `account_id` 显式报错、稳定 `onRetry` 引用；补齐卡片 Tooltip、退登确认框、状态错误重试与挂载成功（带扫库快捷入口）提示；后端统一 PikPak 根目录 `"" <-> "0"` 映射并仅在远端 `DirectoryID` 非空且不符时报错。
- **已完成**
  - 三个网盘统一延迟消费授权结果：移除 `deferAuthorized` 分支，`Dialog` 始终监听 `onOpenChangeComplete`，只在退场动画结束后调用 `onAuthorized`；登录完成仅调用一次 `refreshPanAccounts`，去掉登录时多余的 library/offline/movie-state 刷新与关闭弹窗时的无条件失效；`onRetry` 通过稳定的 `beginLogin` 引用生成 `useCallback`，过期自动刷新 effect 改用 `useEffectEvent` 并移除 `onRetry` 依赖。
  - 授权缺失或空白 `account_id` 时不再关闭弹窗：展示错误文案与「重新获取二维码」，不触发 `onAuthorized`；后端 `acceptLogin` 对 `account_id` 做 trim，空值时不落库、不写入空账号并以空 `AccountID` 的 `authorized` 状态结束会话，后端返回错误或缺失 ID 时前端均有明确反馈。
  - `PanSourceCard` 为编辑、登录、退出、修改目录图标补齐 `Tooltip`/aria-label；退登改为 `ConfirmDialog` 二次确认并展示 pending Spinner；`status.isError` 单独展示可重试的 `InlineError`，不再清空绑定，只有查询成功但缺少 profile 才提供「重新绑定」。
  - 目录挂载成功弹出 toast（展示挂载路径并提供「查看扫描」action，跳转 `/settings/data`），与后端挂载事件自动 `EnqueueFreshScan` 的扫描流程衔接。
  - PikPak 客户端 `AddOffline` 通过 `normalizeParentID` 将 `""`/`"0"`/`"root"` 统一为 My Pack 根，`OfflineTasks` 通过 `offlineDirectoryID` 将根任务父目录归一为挂载根 `"0"`；离线归属校验统一使用 `directoryMatches`，远端 `DirectoryID` 为空时视为未知、仅非空且不一致时拒绝。
- **回归测试** `go build ./...`、`go vet ./internal/drive ./internal/offline ./internal/pikpak`、`go test -count=1 ./internal/drive ./internal/offline ./internal/pikpak`、`npm run typecheck`、`npm run lint`、`npm test`（58 个测试文件 / 320 项）全部通过；新增 `internal/pikpak/client_test.go` 根目录请求/响应归一测试、`internal/drive/login_test.go` 空/带空白 `account_id` 用例、`internal/offline/recovery_test.go` 远端空目录复用与 `directoryMatches` 测试、`web/tests/qr-login-dialog.test.tsx` 缺账号错误提示测试、`web/tests/sources-pan-card.test.tsx` 重试/重绑/工具提示测试、`web/tests/pan-directory-dialog.test.tsx` 挂载成功 toast 与跳转测试。
- **遗留风险** 前端 effect 驱动的行为（退场后 `onAuthorized`、过期自动刷新、退登确认框的点击与 pending 状态）未在无 DOM 的 node 测试环境中做真实交互覆盖；Base UI 嵌套 `TooltipTrigger`/`DialogTrigger` 已由类型与结构测试覆盖但真实浏览器交互仍需人工确认。

### `[FLOW-013]` [P1] [已完成] 播放器进度保存、字幕预览、磁力离线与详情弹窗的并发与生命周期收口
- **定位**：`web/src/features/library/{player-dialog,subtitle-dialog}.tsx`、`web/src/features/library/playback-progress.ts`、`web/src/features/movie-detail/{magnets,dialog,content}.tsx`、`web/src/api/{play,subtitles,keys}.ts`、`internal/playback/{files,history,service}.go`、`internal/api/playback.go`、`internal/domain/playback.go`、`internal/ent/schema/watch_history.go`、`internal/subtitle/service.go`。
- **复核更正**：
  - 原字幕预览已有 mutation 当前调用观察及 `variables.url` 校验，不能据此断言慢请求 A 必然覆盖 B；本次改为 query，统一当前选择、缓存与取消行为。
  - 离线后端已有“账号 + hash”锁和运行任务复用；原问题是不同卡片可同时提交不同磁力，而非完全没有同磁力去重。
  - 磁力查询、离线提交与离线状态实际均以番号 `code` 为契约，不应以 catalogue `id` 是否存在决定磁力区域是否可用。
- **已实现**：
  - **进度保存**：调用时捕获影片、文件、位置及设置快照；普通请求串行，单个待发项合并为最新快照并保留全部等待者。普通关窗等待实际保存成功后刷新徽章；失败沿用现有错误提示，播放器仍挂载期间按退避重试。恢复 seek 尚未完成时保存恢复目标，避免自动播放的小位置或媒体卸载后的旧快照覆盖原进度；seek 结束后恢复读取实时位置。`pagehide` 同步发起 keepalive，替代尚未发送的旧快照，不等待在途心跳。
  - **服务端防旧写**：`StartMovie` 为本地/网盘播放统一签发 UUIDv7 播放代次，前端在该次播放中递增序号，切换清晰度不重置。WatchHistory 持久化 `progress_generation` / `progress_sequence`，条件 upsert 原子拒绝旧代次、旧序号和重复快照；旧请求不能回滚位置、设置或观看时间。向后拖动按版本正常保存，不以最大播放位置判定新旧。判定不依赖已释放的代理播放会话。
  - **字幕管理**：预览按 `subtitleKeys.preview(movieID, offer.url)` 查询，向 POST 透传 AbortSignal，切换/收起取消旧观察，不复用其他来源的数据，并提供内联重试。Track 返回已有 `source_url`，精确标识已下载来源；下载错误显示在对应行，删除错误显示在确认框内。继续沿用后端“语言 + 版本 + 格式”的冲突规则。
  - **磁力操作**：`MovieMagnets` 统一持有新增/切换 mutation 和同步互斥 ref；列表内任一写操作在途时禁用其他按钮与账号菜单项，只有当前操作显示忙碌状态。「尝试下一条」接受成功后复用现有任务通知。互斥限于当前列表，不新增影片级永久唯一约束。
  - **详情生命周期与契约**：一份目标栈派生当前影片，推荐点击入栈、同目标不重复入栈、返回按钮出栈；关闭退场完成后清空，实时打开状态保护快速重开，并保留播放器打开时的关闭拦截。媒体库磁力等待详情解析出的非空 code，发现详情沿用 JavDB ID 解析提示；查询、离线状态和提交共享同一 code。浏览记录独立检查非空 id。
- **升级兼容**：新字段由现有 `Schema.Create` 启动迁移补充，默认空代次/零序号；原进度和偏好不变。无版本请求可继续写尚未版本化的记录；记录开始使用版本后，无版本旧请求按过期请求忽略，已打开的旧前端需刷新以使用新协议。无需新增依赖。
- **回归覆盖**：`web/tests/{play-progress,playback-progress-queue}.test.ts`、`web/tests/{player-progress-lifecycle,subtitle-preview,movie-magnets-actions,movie-detail-content,movie-detail-dialog}.test.tsx`、`internal/playback/history_test.go`、`internal/api/playback_test.go`、`internal/subtitle/service_test.go`。覆盖保存等待与合并、延迟恢复及媒体卸载、关窗实际写入后刷新徽章、卸载绕行、晚到/重复/旧代次拒写、向后拖动、预览取消、列表同步互斥与失败解锁、切换通知、无 catalogue ID 的磁力契约、返回栈及关闭重开竞态。

## 八、功能扩展记录

### `[FEAT-001]` [P1] [已完成] 同时支持 Emby 与 Jellyfin 媒体服务器
- **定位**：`internal/emby/{config,client,service,notifications,targets}.go`、`internal/api/{emby,router,movie}.go`、`internal/app/app.go`、`internal/ent/schema/embynotification.go`、`internal/database/sqlite.go`、`web/src/api/{emby,keys}.ts`、`web/src/features/settings/{emby-section,storage-section}.tsx`、`web/src/routes/settings.outputs.tsx`、`README.md`、`README_CN.md`。
- **实现**：
  - Jellyfin 使用独立配置键 `jellyfin.config`，新增 `/api/settings/jellyfin`、`/api/settings/jellyfin/test` 路由与前端 Jellyfin 设置卡片；Emby 原 `emby.config`、`/api/settings/emby`、输出目标页原有交互保持兼容。
  - 客户端按服务器类型选择认证头：Emby 继续使用 `X-Emby-Token`，Jellyfin 使用 `Authorization: MediaBrowser Token="..."`（本地 Jellyfin 12.4.0 实测原 `X-Emby-Token` 返回 401）；`/System/Info`、`/Library/Media/Updated`、`/Persons`、`/Items/{id}/Images` 与 Base64 头像上传请求体两边兼容复用。
  - 通知表 `emby_notifications` 新增 `target` 列（默认 `emby`），唯一约束改为 `(target, path)`；启动时在 ent schema 迁移后删除旧索引 `emby_notifications_path_key`，旧待发记录自动归属 Emby。双目标由 `emby.Targets` 在同一事务内分别入队、各自 worker 独立投递与退避，`RetryPending` 与队列查询按目标过滤，一个服务器失败不阻塞另一个。
  - App 装配两个 Service 并共用导出目录与 PublicURL；目标更新时同步另一方 `LocalDir`；演员头像同步按目标独立实例/缓存，错误与日志文案按服务器类型输出。前端将 Emby 表单泛化为媒体服务器卡片并新增 Jellyfin 卡片，导出目录分类文案调整为 Emby / Jellyfin 共用。
  - **真实实例核验**：Jellyfin 12.4.0 `/Persons` 返回 66 名演员、`/Items/{id}/Images` 结构与现有解析一致（无 `PrimaryImageTag` 时使用 `ImageTags`）；OpenAPI 头像上传写二进制但运行期仍要求 Base64 请求体（二进制返回 500），现有 Base64 实现返回 204；`RequiresElevation` 由管理员 API Key 满足；NFO 中相对 `poster.jpg` / `fanart.jpg` 触发 `MovieNfoProvider` 报错但本地图片扫描仍接管（27/27 部影片有 Primary 与 Backdrop），保持导出格式不变。
- **回归测试**：`go build ./...`、`go vet ./internal/emby ./internal/api ./internal/app ./internal/database`、`go test -count=1 ./internal/...`（全部通过）、`npm run typecheck`、`npm run lint`、`npm test`（59 个测试文件 / 327 项通过）。新增 `TestJellyfinClientUsesAuthorizationHeader`、`TestTargetsFanOutNotificationsPerServer`、`TestTargetsNotificationFailureIsIsolated`、`TestTargetsKeepLocalDirInSyncAndSettingsSeparate`、`TestJellyfinEndpointsUseJellyfinTarget`、`TestOpenMigratesLegacyNotificationTarget`，并补充前端 Jellyfin 配置缓存/表单渲染测试。
- **遗留风险**：未在本机真实 Jellyfin 上执行完整 Miyabi 进程的扫描通知与演员头像同步端到端联调（已完成 HTTP 接口与头像上传/删除探测及单元模拟）；Jellyfin 头像上传需要管理员权限的 API Key；NFO 相对图片路径报错为已知无害日志噪音；旧 SQLite 库启动时自动补列并移除旧索引，升级前建议备份 `data/miyabi.db`。
