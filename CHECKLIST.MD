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
| 一、UI（界面、交互、响应式、无障碍、视觉） | `UI-*` | 2 | 6 | 4 | **12** |
| 二、性能（并发、锁、查询、缓存、渲染、网络） | `PERF-*` | 6 | 11 | 1 | **18** |
| 三、一致性（契约、多源语义、API、交互规范） | `CONS-*` | 4 | 8 | 2 | **14** |
| 四、无效冗余（死代码、重复实现、未清理脚手架） | `RED-*` | 0 | 4 | 4 | **8** |
| 五、过度设计（过重抽象、接口污染、微文件碎片） | `OVER-*` | 0 | 4 | 3 | **7** |
| 六、过度兜底（吞错、宽泛降级、僵尸重试、错配） | `FALL-*` | 4 | 7 | 0 | **11** |
| 七、流程统一性（全链路闭环、状态机、基础设施收口） | `FLOW-*` | 3 | 10 | 0 | **13** |
| **总计** | — | **19** | **50** | **14** | **83** |

### 优先修复路线（P0 速览）

1. **安全与数据完整性**：`FLOW-001`（`/api/image` SSRF）、`CONS-004`（MPV `.ps1` 参数注入与 UA 拆毁）、`CONS-001`（`File.file_id` 跨账号全局唯一碰撞）、`FALL-001`（存储源加载失败保存清空全量源）、`FLOW-002`（`Drive.commit` 断连/改挂载漏锁与登录持锁发 HTTP）。
2. **线上定时炸弹与核心可用性**：`FALL-004`（30 天 `PruneTasks` 击穿离线投影 500）、`FLOW-003`（`panKeys.account` 孤儿键致掉线刷新断链）、`CONS-002`（PikPak 404/200/403 错分）、`CONS-003`（JavDB 丢弃纯数字搜索词）、`FALL-002`/`FALL-003`（离线僵尸重试与 `FileID==""` 阻塞换源）。
3. **重度并发与性能卡顿**：`PERF-001`（`metadata.Service` 8 槽饿死与假取消）、`PERF-002`（`image.Cache.artwork` 独占锁串联全库）、`PERF-003`（云盘目录模式逐文件夹写事务）、`PERF-004`（`publishMovie` 令 `dirCache` 失效并双倍拉目录）、`PERF-005`（PikPak 单例污染与缓存无界泄漏）、`PERF-006`（`offline.updateTask` 事务内独立查库与 `advance` 锁后竞态）。
4. **阻断性界面交互**：`UI-001`（媒体库卡片管理操作仅藏于右键菜单）、`UI-002`（播放器小屏竖排侧栏压扁视频区）。

---

## 一、UI（界面交互、视觉对比度、响应式、无障碍）

### `[UI-001]` [P0] 媒体库卡片所有管理操作完全藏于右键菜单，触屏与键盘不可达
- **定位**：`web/src/features/library/movie-card.tsx:47-89`、`web/src/features/library/movie-actions.tsx:28-96`（`LibraryMovieCardView`、`LibraryMovieActions`）
- **问题**：
  - 「查看详情」「字幕下载」「使用 MPV 播放」「纠正番号」「重新刮削」5 个核心功能全部仅存在于 `<ContextMenuContent>` 中，卡片上无任何可见的「更多操作」触发按钮。
  - 移动端/平板触屏用户难以发现且易与系统长按菜单冲突；键盘聚焦卡片按 Enter/Space 只能触发 `onPlay`，完全无法操作上述功能。
  - `movie-card.tsx:81` 播放遮罩仅写 `group-hover:opacity-100`，缺少 `group-focus-visible:opacity-100`。
- **解决方案**：
  - 在卡片角落添加低干扰「更多操作（`...`）」`DropdownMenu` 按钮，与右键菜单复用同一份菜单项配置；
  - 播放遮罩补充 `group-focus-visible:opacity-100`。

### `[UI-002]` [P0] 播放器弹窗在小屏垂直布局下侧栏挤压甚至压扁视频区域
- **定位**：`web/src/features/library/player-dialog.tsx:168-172, 245-249`、`web/src/features/library/player-dialog-lazy.tsx:46-49, 68`（`LibraryPlayerBody`、`LibraryPlayerDialogShell`）
- **问题**：
  - 外层 `DialogContent` 在 `< lg` 下为 `flex flex-col` 固定视口高度，视频容器（`player-dialog.tsx:171`）缺失 `min-h-0`（同模块骨架屏 `player-dialog-lazy.tsx:68` 已加）。
  - 信息侧栏 `<aside>`（`player-dialog.tsx:246`）设置了 `shrink-0` 且在 `< lg` 无高度上限；影片简介/演员/标签较多时，侧栏撑满高度将上方视频压成窄条或挤出可视区。
- **解决方案**：
  - 小屏下让视频区固定宽高比且 `shrink-0`（`shrink-0 lg:min-h-0 lg:flex-1`），侧栏承担剩余滚动空间（`min-h-0 flex-1 lg:flex-none lg:w-[26rem]`）。

### `[UI-003]` [P1] 预览图全屏查看器缺失 `DialogTitle`、移动端无法缩放与切图、窗口缩放后偏移失界
- **定位**：`web/src/features/movie-detail/preview-viewer.tsx:52, 87-97, 183-191, 202-215, 276`（`MoviePreviewViewer`、`PreviewStage`）
- **问题**：
  - L87 `<DialogContent variant="fullscreen" showCloseButton={false}>` 缺少 `<DialogTitle className="sr-only">`（违反无障碍规范，且与 `movie-detail/dialog.tsx:40`、`player-dialog-lazy.tsx:50` 不一致）。
  - L276 `touch-none` 禁用了浏览器原生双指缩放，但手势仅实现了鼠标滚轮/`ctrl+wheel` 与双击，缺失多点触控捏合缩放与滑动切图，且界面无左右切换按钮。
  - L183-191 `stageSize` 在窗口 resize 更新后未对当前 `view` 重新 `clampView`；L52 `frameSize` 永不重置，关闭后打开不同比例预览图会沿用旧尺寸。
- **解决方案**：
  - 补齐 `<DialogTitle className="sr-only">预览图</DialogTitle>`；增加左右切换按钮与双指 pinch-zoom / 水平 swipe 手势；在 `stageSize` 变化时重新 `clampView`，关闭时重置 `frameSize`。

### `[UI-004]` [P1] 暗色模式 `destructive` 徽章对比度不达标，影片卡片徽章与评分胶囊重叠
- **定位**：`web/src/styles/globals.css:156-157, 205, 217`、`web/src/components/ui/badge.tsx:15-18`、`web/src/components/movie/movie-card.tsx:23-29`、`web/src/components/movie/movie-cover-overlay.tsx:7-15`
- **问题**：
  - `.dark` 将 `--destructive` 提亮至 `oklch(0.704 0.191 22.216)`，但 `--destructive-foreground` 仍为纯白，导致顶栏「JavDB 已失效」等 `Badge variant="destructive"` 对比度仅约 **2.9:1**（远低于 WCAG AA 4.5:1）；同时 `--library-accent` 未在 `.dark` 同步覆写（仍为 `violet-600` 而 `--library` 为 `violet-500`）。
  - `movie-card.tsx:23` 左侧徽章区 `left-2 max-w-[calc(100%-3.5rem)]` 距右缘仅留 48px，而右侧 `MovieRatingPill` 距右缘 `right-2` 且宽约 54–62px，长番号或「入库处理中」徽章会直接遮挡评分胶囊。
- **解决方案**：
  - 为暗色模式调整 `destructive` 徽章配色（深色前景或半透明深红底+高亮浅红字，确保 ≥ 4.5:1），并同步 `.dark` 的 `--library-accent`；
  - 影片卡片顶部角标改用 `inset-x-2 top-2 flex items-start justify-between gap-2` 弹性布局，杜绝绝对定位重叠。

### `[UI-005]` [P1] `ThemeSwitcher` 图标语义与状态循环冲突，`CommandDialog` A11y 结构错位
- **定位**：`web/src/components/app-shell.tsx:21, 104-126`、`web/src/components/ui/command.tsx:42-55, 151`
- **问题**：
  - `ThemeSwitcher` 循环顺序为 `light → dark → system`，但在 `dark` 状态却显示 `<SunIcon />`，用户以为点按切浅色，实际切到 `system`（系统为暗色时界面毫无变化）；Tooltip 与 `aria-label` 也未标明当前模式。
  - `CommandDialog`（`command.tsx:44-47`）将 `DialogHeader`/`DialogTitle`/`DialogDescription` 置于 `<DialogContent>` 外部，未被渲染进 Portal 弹窗内；`CommandItem:151` 无条件渲染占位 `<CheckIcon className="ml-auto opacity-0" />`，每条搜索结果右侧白占 24px 宽度。
- **解决方案**：
  - `ThemeSwitcher` 图标改为展示当前模式，Tooltip 明确提示“当前：深色，点击切换为跟随系统”；
  - 将 `DialogHeader` 移入 `DialogContent` 内部，并仅在选中态或实际需要勾选图标时渲染 `CheckIcon`。

### `[UI-006]` [P1] 「重建媒体库」破坏性操作缺少二次确认，且与「扫描并修复」共享加载态
- **定位**：`web/src/features/settings/media-sync-section.tsx:83, 112-147`（`MediaSyncSection`）
- **问题**：
  - L112-123「重建媒体库」（红色 `destructive` 按钮，重新刮削全库并重建索引）点击立即执行，**无任何确认弹窗**；紧邻的「重建演员数据」（L124-147）却有 `ConfirmDialog`，保护级别倒挂。
  - L83 与 L119 两个 `LibraryScanButton` 均绑定 `pending={startScan.isPending}`，点任一按钮时另一个也会同步转圈。
- **解决方案**：
  - 为「重建媒体库」增加 `ConfirmDialog`；使用 `startScan.variables === true/false` 区分两个按钮各自的 `pending` 态。

### `[UI-007]` [P1] `FollowButton` 乐观状态易闪回、存在永久锁死分支且点击中无反馈
- **定位**：`web/src/features/actors/follow-button.tsx:14-27`（`FollowButton`）
- **问题**：
  - L21 `setOptimistic(next)` 在 `onSettled` 立即置 `null`，若缓存靠异步 `invalidateQueries` 更新，按钮会在完成到 refetch 间闪回旧态再跳回新态。
  - L24 `else if (subscription)` 未命中时（`followed` 为 true 但 `subscription` 恰好缺失），此前设置的 `setOptimistic(false)` 永远不被清理。
  - L17 仅在 query `isPending` 显示 `<Spinner />`，mutation 执行期间按钮禁用却保持静态图标，且裸书签图标无 Tooltip 说明。
- **解决方案**：
  - 在 `toggle` 入口校验 `if (!next && !subscription) return`；以 mutation 的 `isPending` + `variables`（或 React Query 缓存层 `onMutate` 乐观更新）替代本地 `optimistic` state；mutation 期间显示 `<Spinner />` 并补充 `Tooltip`。

### `[UI-008]` [P1] Discover 分类页直达/刷新闪烁并多发请求；空库首页先闪 3 排骨架屏再塌陷（CLS）
- **定位**：`web/src/features/discover/page.tsx:17-29, 35`、`web/src/features/library/page.tsx:20, 46-68`、`web/src/features/library/movie-shelf.tsx:107`
- **问题**：
  - 刷新 `/discover?view=category` 时，`useJavDBStatus()` 处于 `isPending`，`categoryAvailable` 初始为 `false`，L20 立即降级为 `'released'` 并发出无用的“最新发行”请求和渲染骨架屏；状态返回 `authenticated: true` 后又突然跳回 `'category'` 重新拉取。且未登录时副标题仍写“和分类内容”却无登录引导。
  - 空库打开首页时，三个货架（L46-64）先各自渲染 4 张大卡片骨架（共 12 张），加载完全部返回 `null` 塌陷成单个 `EmptyState`，产生剧烈 CLS；此外「最近加入」「高分影片」未传 `href`，且 `movie-shelf.tsx:107`「查看全部」按钮用实心主按钮 `variant="default"` 视觉权重过重。
- **解决方案**：
  - `requestedView === 'category' && javdb.isPending` 时暂缓渲染 `BrowseResults`（展示骨架占位），待鉴权结果返回后再切换或提示登录；
  - 首页待确认非空库后再挂载货架，为另两个货架补上 `/movies?sort=recent|rating` 入口，并将「查看全部」降级为 `variant="ghost"` 或 `outline`。

### `[UI-009]` [P2] 演员卡片字号与骨架屏失配、详情页图集不可放大且 URL 未编码
- **定位**：`web/src/features/actors/actor-card.tsx:44`、`web/src/features/actors/actor-grid-skeleton.tsx:23`、`web/src/features/actors/detail-page.tsx:81, 150, 162, 180-195`
- **问题**：
  - 5 列网格中 `actor-card.tsx:44` 姓名用 `text-2xl`（24px）易截断，而骨架屏 `h-4`（16px）高度失配引起跳动；`detail-page.tsx:81` 骨架屏多渲染了一行真实页面不存在的占位条。
  - `detail-page.tsx:180-195` 演员图集静默截断 12 张且无法点击查看大图；L187 `/api/actors/${actor.key}/image/${index}` 未对 `actor.key` 做 `encodeURIComponent`；L150/162 直接显示原始 `provider` 字符串未做名称映射。
- **解决方案**：
  - 演员姓名收敛为 `text-base`/`text-lg` 对齐骨架高度并删去多余骨架行；图集路径加 `encodeURIComponent` 并接入 `MoviePreviewViewer` 支持放大；来源名统一做映射。

### `[UI-010]` [P2] 多处表单/分页/导航存在无障碍与移动端细节缺陷
- **定位**：`web/src/features/access-gate/access-gate.tsx:65-75`、`web/src/components/overflow-tooltip.tsx:10-29`、`web/src/components/ui/pagination.tsx:7-45, 50, 69`、`web/src/components/ui/sidebar.tsx:188-191`、`web/src/components/ui/breadcrumb.tsx:8`、`web/src/features/discover/javdb-search-page.tsx:43, 64-94, 106`、`web/src/features/library/movie-actions.tsx:135`、`web/src/features/settings/javdb-section.tsx:258`、`web/src/features/settings/data-section.tsx:65-74, 85-95`
- **问题**：
  - `access-gate` 密码框、`movie-actions` 番号输入框、`javdb-section` 验证码框、`data-section` 两个刷新按钮均缺失 `<label>` 或 `aria-label`（`access-gate` 修改输入时不调用 `login.reset()` 清除旧错）。
  - `OverflowTooltip` 将 `TooltipTrigger` 挂在不可聚焦的 `<p>` 上，键盘用户无法触发查看完整截断文本。
  - `pagination.tsx:9` `<nav>` 缺少 `aria-label="分页"`，`PaginationLink` 固定 `size="icon"`（32px）致 4 位数页码溢出且 360px 窄屏易撑破；`sidebar.tsx:189-190`、`breadcrumb.tsx:8`、`pagination.tsx:50,69`、`command.tsx:29-30` 残留英文读屏文本。
  - `javdb-search-page.tsx` 缺少显式搜索提交按钮，`status.isPending` 时误显“登录 JavDB 后可搜索”禁用态，且 L106 `<Button render={<Link ... />}>` 漏传 `nativeButton={false}` 导致向 `<a>` 注入非法 `type="button"`。
- **解决方案**：
  - 逐一补全 `aria-label`/关联 `<label>`、汉化读屏文本、给 `OverflowTooltip` 溢出态增加 `tabIndex={0}`；`PaginationLink` 改为 `min-w-8 px-2`；JavDB 搜索页补提交按钮、`nativeButton={false}` 与独立 pending 占位。

### `[UI-011]` [P2] 设置与详情页存在误导性状态反馈、层级失衡与焦点劫持
- **定位**：`web/src/features/settings/javdb-section.tsx:158, 203-204`、`web/src/features/settings/data-section.tsx:85, 101, 147`、`web/src/features/settings/mpv-section.tsx:37-52`、`web/src/features/settings/tasks-section.tsx:33-38`、`web/src/features/sources/sources-section.tsx:178-180, 235-352, 454, 488`、`web/src/features/movie-detail/magnets.tsx:240`、`web/src/features/library/player-dialog.tsx:158-161`、`web/src/features/library/player-subtitles.tsx:37-44`、`web/src/features/subscriptions/actor-strip.tsx:44`
- **问题**：
  - `javdb-section.tsx:158` 在 `!result.authenticated` 时仍弹绿色 `toast.success('JavDB 登录未完成')`；L203 清空账号按钮仍配 `<SaveIcon />`。
  - `data-section.tsx`：`logs.isError` 时副标题卡在“正在读取日志路径…”；日志 `<pre>` 用 `font-sans` 而非 `font-mono`；清理确认框在 `clearCache.isPending` 时未被阻止关闭。
  - `mpv-section.tsx` 提供 Windows 专属 `.ps1` 却无系统提示，且安装/卸载同用实心主按钮 `variant="default"`。
  - `tasks-section.tsx` 标题为「任务」但仅硬截断展示最近 3 条扫描任务（无离线任务、无“更多”提示）。
  - `sources-section.tsx` 卡片不展示 `enabled === false` 停用状态、编辑框 `<Select>` 未随 `saving` 禁用、删除确认框在 `save.isPending` 期间可被 ESC 关闭。
  - `magnets.tsx:240` 全文 `break-all` 展示含超长 tracker 的完整 `magnet:` 链接造成视觉噪音；`player-dialog.tsx:158-161` 在切换 `source`（画质）时硬查询 `.media-skin` 强夺设置菜单键盘焦点；`player-subtitles.tsx:37-44` 负偏移未过滤 `endTime <= startTime` 的 0 时长 cue；`actor-strip.tsx:44` 漏 `no-scrollbar`。
- **解决方案**：
  - 区分 `toast.warning`/`toast.error` 与清空图标；日志改 `font-mono` 并修复错误副标题与 pending 关窗守卫；MPV 补充 Windows 说明并降级卸载按钮为 `outline`；存储源卡片展示停用徽章；磁力卡截断/隐藏 tracker；仅在播放器弹窗首次打开时聚焦 `.media-skin`；字幕负偏移过滤无效 cue。

### `[UI-012]` [P2] `globals.css` 全局通配滚动条规则冲突并覆写播放器皮肤，字体回退引用未安装字体
- **定位**：`web/src/styles/globals.css:234-252, 284-293`
- **问题**：
  - L234-252 在 `*` 上同时声明标准 `scrollbar-width: thin; scrollbar-color: ...` 与 `*::-webkit-scrollbar`：现代 Chromium(121+)/Firefox 中标准属性会使整个 `::-webkit-scrollbar` 块失效，且 `*` 会覆盖 VideoJS `.media-skin` 内部滚动菜单的 `--media-scrollbar-thumb-color`。
  - L284-293 `@utility font-media` 指定了未安装的 `'Inter Variable', Inter`，而项目实际引入的是 `@fontsource-variable/geist`（`'Geist Variable'`）。
- **解决方案**：
  - 移除相互冲突的滚动条双声明并将通配范围排除 `.media-skin`（或将滚动条样式收敛到 `:root` 与显式滚动容器）；`font-media` 改用 `var(--font-sans)`。

---

## 二、性能（并发、锁竞争、SQLite/Ent、缓存、网络与前端渲染）

### `[PERF-001]` [P0] `metadata.Service` 全局 8 槽被假放弃的补充源占满致权威源饿死，且预取未命中重复查库
- **定位**：`internal/metadata/service.go:54, 132-201, 317-330, 407-470, 494-539`（`Service.capacity`、`resolve`、`fetch`、`prefetchLayer`）
- **问题**：
  - 24+ 个 metadata provider 抓取与 `Image`/`ImageHeader` 图片下载共享同一个 8 槽通道；`resolve` 对单部影片并发启动所有已启用源，`fetch:419-420` 在**抢占槽位之前**就启动 `queryCtx`（默认 25s，部分源 8s/12s），慢补充源排满槽位后直接饿死权威源（`FANZA`/`JavDB`）。
  - `resolve:194-198` 在权威源齐全后调用 `cancelWork()`，但 `fetch:420` 内部 `singleflight.DoChan` 绑定的是长生命周期 `s.ctx` 而非 `workCtx`，被“放弃”的十几个补充源 goroutine 仍持续持有槽位、跑完在途网络 I/O 并写 SQLite `MetadataCache`。
  - `prefetchLayer:317-330` 已批量查完整层缓存，但未命中时 `fetch:422` 仍对每个源再发一次单条 SELECT（冷番号单层 1 + ~20 次查库）；非 `ErrNotFound` 错误无服务级熔断，每次请求反复占槽；L195 在权威源全部返回后每回一个补充源即全量 `merge()` 一次。
- **解决方案**：
  - 图片下载与元数据抓取拆槽，权威源保留独立配额或先于补充源并发；
  - 将 `queryCtx` 计时移至拿到槽位**之后**；为补充源 `singleflight` 引入 waiter 计数（无等待者即取消底层 HTTP 请求）使 `cancelWork()` 真正中止在途工作；
  - 向 `fetch` 传递 `prefetchedReady bool` 跳过二次单条查库，并为连续超时/5xx 补充源增加轻量熔断冷却。

### `[PERF-002]` [P0] `image.Cache.artwork` 独占锁串联全库对账、本地批导入与全部封面刮削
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

### `[PERF-003]` [P0] 云盘目录模式 `catalogFolder` 逐文件夹开独立 SQLite 写事务与 SSE 广播
- **定位**：`internal/library/scan/catalog.go:164-171, 228-255`（`scanRun.catalogDirectory`、`scanRun.catalogFolder`）
- **问题**：
  - 每发现一个番号目录就立即调 `catalogFolder` 执行一次完整 `r.withCommit`（源锁 + `Queue.Lock` + SQLite `BEGIN IMMEDIATE` 事务：单查 `Movie.Exist` + 单条 `indexMovies` + 单条 `CreateFolderPlaceholder`）并立刻发布 `ChangeLibrary` SSE（对比同文件 L208-224 散落视频已按每 100 条分批提交）。
  - 5,000 部影片目录会触发 5,000 次独立写事务、15,000+ 条 SQL、5,000 次 `counts`/`filterCache` 失效与 SSE 广播风暴。
- **解决方案**：
  - 在 `catalogDirectory` 中收集 `(entry, code)` 切片，按每 100 条为一批合并提交（批量 `indexMovies` + `CreateBulk` 文件夹占位符），每批仅发布一次 `ChangeLibrary`。

### `[PERF-004]` [P0] `publishMovie` 硬编码 `refresh=true` 令 `dirCache` 完全失效，且目录模式双倍拉取同一云盘目录
- **定位**：`internal/library/scrape/publish.go:34`、`internal/library/scrape/scrape.go:95-96, 321-390, 419-421`（`publishMovie`、`movieDirectories`、`loadDirectoryEntries`）
- **问题**：
  - `scrape.Service` 专门维护了约 75 行 `dirCache`，但包内唯一运行时入口 `publishMovie:34` 固定传 `refresh = true`，导致每次先删缓存再强拉远端。
  - 对目录模式产生的 `is_folder=true` 占位记录，`movieDirectories:334-342` 先调 `drive.ResolveFolder` 请求云盘 API 列出该目录写库，紧接着 L369 又带 `refresh=true` 调 `drive.DirectoryEntries` 再次列出**同一个目录**，使云盘 API 调用翻倍并加剧风控限流。
- **解决方案**：
  - `publishMovie:34` 改为 `refresh = false`（`scrape.go:373-378` 已具备缺目标文件时自动 `refresh=true` 回源机制）；对刚由 `ResolveFolder` 解析出的目录直接复用文件列表，跳过第二次远端列目录。

### `[PERF-005]` [P0] `PikPak` 单例跨账号状态污染、`lists`/`dirNames` 无界泄漏过期 token，且 `List(0,1)` 爬取全目录
- **定位**：`internal/drive/drive.go:104-109`、`internal/pikpak/client.go:41-56, 212-277, 623-650, 679-770`、`internal/drive/account_ops.go:135-145`
- **问题**：
  - 全局共享单一 `*pikpak.Client`，却持有单账号字段 `userID string` 且 `captchas` 仅按 `action` 键缓存，多 PikPak 账号并存时会互发对方 `user_id` 和 `x-captcha-token`。
  - `lists` 缓存以 `accessToken + "|" + directoryID` 为键且**从未做过期清理或容量淘汰**，每次 token 刷新都会永久滞留旧 token 与整目录 `[]pan.File` 切片直至 OOM；`dirNames`/`dirParents` 同样无界、跨账号共享且永不失效，目录移动/改名后永久返回旧路径。
  - `captchaToken` 与 `listFiles` 均无 `singleflight`，冷启动/过期瞬间并发请求重复轰炸上游；`SelectDirectoryForAccount` 调 `List(dirID, 0, 1)` 仅验证目录，却触发 `listFiles` 爬完多达 1,000 页（50 万条）再切 1 条。
- **解决方案**：
  - 移除单例 `userID`，从 token `sub` 或显式 `accountID` 隔离维度；`captchas`/`lists` 均加 `singleflight` 与按账号隔离的有界 LRU/TTL 淘汰；`SelectDirectoryForAccount` 改为调 `Info`（或 `pikpak.List` 在 `offset==0 && limit==1` 时只拉 1 页）。

### `[PERF-006]` [P0] `offline.updateTask` 在写事务内发独立 DB 查询（死锁/快照破坏）且 `advance` 锁后状态覆盖竞态
- **定位**：`internal/offline/sync.go:171-202`（`updateTask`）、`internal/offline/control.go:103-135, 309-333`（`advance`、`recordSubmission`）
- **问题**：
  - `updateTask` 在 `sess.CommitAccount` 已开启写事务（`_txlock=immediate`）并持有 `d.commit` 锁的回调内，第 197 行调 `service.currentMountFor` -> `service.drive.Mount` 在独立连接上查 `d.database`，破坏事务快照隔离，在单连接或连接池紧张时直接自死锁。
  - `advance` 在 L98 拿到 `operations.Lock` 并 L103 重读 `current` 后，仅在 `actionCancel` 时重建 `state`，其余动作沿用锁前陈旧 `state` 且未重检 `RetryAt`，可能把刚写入的 `RetryAt`/`Failures` 覆盖清零立刻重打。
  - `advance:131` 无条件将 `Status` 改为 `StatusRunning`（取消 `StatusFailed` 遇错时会倒退回 `Running`）；`recordSubmission:309, 323` 接收 `sess` 却调 `s.drive.Commit` 绕过 `checkSource()`。
- **解决方案**：
  - `updateTask` 改为在事务内用 `tx.PanAccount` 查询当前挂载（或提前在事务外查询再在事务内复核）；
  - `advance` 拿锁重读 `current` 后统一重建 `state` 并检查 `RetryAt`，禁止 `actionCancel` 将 `StatusFailed` 改回 `Running`；`recordSubmission` 统一改用 `sess.Commit`。

### `[PERF-007]` [P1] 26+ 个外部客户端各自建独立 `http.Transport` 连接池；`gfriends` 6.5MB JSON 全量常驻并在头像热路径同步加载
- **定位**：`internal/metadata/providers/http.go:71-73`、`internal/metadata/providers/{avwho,codeav,r18,javbus}.go`、`internal/actors/avleague.go:57-58`、`internal/freejavbt/client.go:72`、`internal/gfriends/client.go:78-109, 222-253, 272-309`、`internal/actors/images.go:171-189, 330-348`
- **问题**：
  - 23 个 metadata provider + `AVLeague`(2 个) + `FreeJavBT` 各自克隆独立 `http.Transport`，同域（如 `pics.dmm.co.jp`）无法复用连接；且 `Avwho`/`CodeAV`/`R18`/`JavBus` 未暴露 `Close()` 致关闭时连接池泄漏。
  - `gfriends` 将 6.5MB `Filetree.json` 全量反序列化常驻内存，刷新时原始 `body`、临时 `fileTree` 与 `allImages` 同时驻留数倍膨胀，每次 `Images()` 仍重复分配 map/slice 去重排序，且 L246 非原子写盘。
  - `actors/images.go:177, 342` 在 Web 头像 HTTP 热路径 `FetchAvatar` 中同步触发 `gfriends.Images()`，阻塞用户页面加载。
- **解决方案**：
  - 所有 `providers` 共享单一 `netx.NewSafeDownloadClient` 实例，各源仅保留独立限流/冷却/白名单/Cookie 并统一实现 `Close()`；
  - `gfriends` 在构建索引时一次性去重排序、流式解码并用 `atomicfile.WriteFile` 写盘；`FetchAvatar` 仅读已就绪本地索引或 DB，不在 HTTP 热路径同步拉取 6.5MB 索引。

### `[PERF-008]` [P1] `actors.Service` 快/慢富化队列共用游标互相重置，且 64 分片锁被 8 分钟慢源请求长占
- **定位**：`internal/actors/enrich.go:211-220, 262-335, 378-416`、`internal/actors/service.go:92-98`
- **问题**：
  - `EnrichPending`（快源 `minnano-av`）与 `EnrichSlowProviders`（慢源 `av-league`，1 req/min）共享同一对 `enrichCursor`/`enrichRest`；快队列追平后每次 tick 都执行 `enrichRest=false; enrichCursor=0`，持续把慢队列重置回起点，并发时还互相推跳跳过演员。
  - `enrichPendingProfile:389-415` 持有 `enrichLocks[pid%64]` 执行长达 `8m` 的慢源网络请求，同余 64 的其他演员在快队列全被 `TryLock` 跳过。
- **解决方案**：
  - 为快/慢队列各持独立游标结构体；将 64 分片锁替换为精确 `inFlight map[int]struct{}` + 短锁，仅互斥同一 `pid`。

### `[PERF-009]` [P1] 封面处理双倍全量解码 + 9 轮 Lanczos 人脸检测热点 + 原图代理无谓全量解码
- **定位**：`internal/library/scrape/artwork.go:76-78, 172`、`internal/image/cache.go:70-74, 101-114, 271-283`、`internal/image/poster.go:65-108`、`internal/image/resize.go:12-26`
- **问题**：
  - `selectCover:172` 完整解码候选图只为读宽高随后丢弃，`checkpointArtwork` 紧接着调 `FromCover`/`Restore` 再次完整解码同一字节流。
  - `detectPosterFaces` 用最慢的 `imaging.Lanczos` 缩放灰检图、做 2 次旋转 `NRGBA` 分配与 3 次灰度转换，固定跑满 `3 旋转 × 3 角度 = 9 轮` 高密度检测。
  - `storeThumbnail(width==0)` 与 `resize.Thumbnail`（原图已 `<= width` 时）仍完整解码整图再丢弃。
- **解决方案**：
  - 复用 `selectCover` 已解码图像对象消除二次解码；人脸检测下采样改 `Linear`/`Box`、单次灰度转换且正向已命中高置信人脸时跳过 90°/270° 旋转；`width==0` 与无需缩放场景改用 `image.DecodeConfig` 校验头与尺寸。

### `[PERF-010]` [P1] `ListTasks` 每次 SSE 全表扫历史任务执行 `json_each`，且 5 处热路径绕过暂停缓存直查 DB
- **定位**：`internal/library/workflow.go:48-56, 86, 208-241, 287-304`、`internal/library/scan/catalog.go:88`、`internal/library/scan/walker.go:427`、`internal/library/scrape/scrape.go:188, 194`
- **问题**：
  - `ListTasks`（每次 SSE 推送均执行）对全部历史 `type='scan' AND status IN ('done','failed')`（无 `LIMIT`）逐行执行 `json_each(payload, '$.reused_tasks')`。
  - `Workflows`、`scrape.go`、`catalog.go`、`walker.go` 5 处直接调 `tasks.LibraryPaused(ctx, db)` / `tasks.Checkpoint(ctx, db)` 查库，绕过 `tasks.Service` 已实现的内存缓存 `queue.libraryPaused`。
  - `loadReusedTaskEntries` 与 `queryMetadataGroups` 对子查询结果冗余自连接 `tasks` 表。
- **解决方案**：
  - 无活跃 scrape 时跳过 `shared` 查询，非空时限制扫描范围或结构化关联；在 `tasks.Service` 补齐缓存版 `LibraryPaused(ctx)`，并将上述 5 处直查改为统一调用 `Service.LibraryPaused` / 既有的 `Service.Checkpoint`；消除两处 SQL 冗余自连接。

### `[PERF-011]` [P1] Emby 每次通知刷新后无节流 N+1 全库探测头像，且配置更新阻塞且不取消旧重写
- **定位**：`internal/emby/actors.go:179-222, 350-368`、`internal/emby/client.go:109-127`、`internal/emby/notifications.go:187`、`internal/emby/service.go:116-153, 177-191`
- **问题**：
  - 每次 Emby 通知刷盘后 25s 即触发全量 `/Persons` 同步，并对每个已有 `PrimaryImageTag` 的演员在 `limiter.Wait` 之前以 4 并发无速率限制请求 `/Items/{id}/Images`（数千演员即数千次 HTTP 探测）；`avatarNotFound` 负缓存无定期清理。
  - `UpdateConfig` 调 `exportMgr.Set` 时会被正在进行的 `RewriteSTRM` 持有的 `writeMu` 阻塞（同时占住 `s.updateMu`），且连续改配置未取消前一次 `startSTRMRewrite` 导致整个导出目录重复重写两遍。
- **解决方案**：
  - 缓存已验证的 `personID -> primaryImageTag`，tag 未变则跳过 `/Items/{id}/Images` 探测（或在探测前纳管限流），每次同步顺带清理过期负缓存；
  - 为 `startSTRMRewrite` 维护可取消 `context`，新配置到来时先取消旧重写任务。

### `[PERF-012]` [P1] `logging.Writer` 持锁阻塞 256 容量 channel 卡死所有请求，且轮转失败后永久丢日志
- **定位**：`internal/logging/file.go:62-73, 88-122, 124-136`（`Write`、`write`、`rotate`、`Close`）
- **问题**：
  - `Write` 在持有 `w.mu` 期间阻塞发送 `w.queue <- entry`；日志突发或磁盘抖动队满时，所有打日志的 HTTP 请求协程及 `Close()` 全部卡死。
  - `rotate()` 失败直接 `return err` 跳过写入；重命名失败即使重开原文件，因 `w.size` 仍超上限，之后每条日志反复触发 Close→Rename 失败→丢弃；若重开失败，已关闭的 `w.file` 未置 `nil`，后续每次 `Close()` 报 `fs.ErrClosed` 永不恢复。
- **解决方案**：
  - `Write` 改 `select { case w.queue <- entry: default: }` 非阻塞入队；`rotate()` 失败且原文件仍可用时加退避继续写入，关闭后重开失败置 `w.file = nil` 以便下次重试打开。

### `[PERF-013]` [P1] `subtitle.Service` 全局锁跨越全部 DB/读盘/通知 I/O，且 `sameContent` 双文件全读入内存
- **定位**：`internal/subtitle/service.go:86, 104, 123, 132-170, 237-266, 270-302, 395-402`
- **问题**：
  - `Save`、`Delete`（`defer s.notify` 按 LIFO 落在锁内）、`SyncExport` 全程持有单一全局 `s.files` 锁执行 DB 查询、文件全读比对与写 Emby 通知表，完全串行化所有影片字幕操作。
  - `sameContent` 不先比 `os.Stat` 大小就直接 `os.ReadFile` 两份文件，不等时 `copyFile` 又再读一遍源文件；`Preview`/`Save`/`Delete` 查整行 `Movie`（含大 JSON `Metadata`）并联查全部 `Files` 仅取 `Code`。
- **解决方案**：
  - `s.notify` 移出 `s.files` 锁外；`sameContent` 先比大小或复用已读字节；非 `Search` 路径仅查询必要列而不联查 `Files` 与 `Metadata`。

### `[PERF-014]` [P1] `offline.recoverSource` 与 `monitor` 存在周期全表扫、单页百次 N+1 写库与超限 `IN` 子句
- **定位**：`internal/offline/recovery.go:90-147`、`internal/offline/sync.go:54, 79-90`、`internal/monitor/check.go:30, 71-115, 209-216`、`internal/monitor/backfill.go:50-99`、`internal/monitor/subscribe.go:236-263`
- **问题**：
  - `recoverSource` 每 30s 同步都全量查询该目录所有历史 `StatusFailed` 行并逐行反序列化 JSON；且一旦用户日后打开 `AutoSwitch`，会瞬间唤醒数月前所有历史失败任务重下。`syncSource:54` 在每个账号循环内重复查配置；L79-90 按 `Hash` 去重却按 `InfoHash` 建 `wanted` map 存在覆盖。
  - `monitor.dropUntracked` 每次 `Check` 入口无条件开写事务全表 `DELETE ... WHERE origin_id NOT IN (...)`；`recordBackfillPage` 单页 40 部作品串行发 120~160 次 DB 往返 + 最多 40 次 SSE 广播；`Remove` 对 `workKeys` 未分块 `IN`（超 SQLite 参数上限会失败）且单事务内逐条发 500~2000 次写 SQL。
- **解决方案**：
  - `StatusFailed` 非自动换源终态标记不可追回，仅查活跃/待恢复行；配置提到 `Sync` 外层单次读取，`wanted` 改为切片值 map；
  - `dropUntracked` 仅在启动或删订阅时执行；`recordBackfillPage` 批量预查+单页结束发一次广播；`Remove` 按 500 分块查询并按归属批量更新/删除。

### `[PERF-015]` [P1] 光鸭祖先路径 N+1 HTTP 风暴、`DownloadURL` 浪费路径请求、`ReadMetadata` 误走 API 限流池
- **定位**：`internal/guangya/client.go:536-574, 689-733, 899-923, 971-1021`
- **问题**：
  - 每次 `List`/`Info` 通过 `pathFromIDs` 串行发 N 次受限流的 `get_file_detail` 查祖先名；`DownloadURL:725` 为取一个 `GCID` 去调 `c.Info` 徒劳查完整条祖先路径再丢弃。
  - `ReadMetadata:703` 用带全局节流锁的 `c.http.Do` 而非 `c.media.Do` 下载 CDN 边车文件，阻塞该网盘全部 API 调用；`walkCloudTasks:899-923` 无最大页数上限与重复 cursor 检测，异常时陷入死循环。
- **解决方案**：
  - `DownloadURL` 直接调 `c.detail` 取 `GCID`；`ReadMetadata` 改走 `c.media`（并与 115/PikPak 统一）；`walkCloudTasks` 补最大页数上限（如 1000）与重复 cursor 校验。

### `[PERF-016]` [P1] 前端 `GradualBlur` 巨半径合成层、`SpotlightCard` 逐帧重绘与 `MediaImage` 双重拉图
- **定位**：`web/src/components/movie/gradual-blur.tsx:31-113`、`web/src/components/movie/movie-cover-overlay.tsx:30-36`、`web/src/components/ui/spotlight-card.tsx:227-241, 300-317, 367-390, 494-518`、`web/src/components/media-image.tsx:62-67`
- **问题**：
  - `GradualBlur` 以 `strength={4}` 算出第二层高达 **`blur(47.030px)`** 的 `backdrop-filter` + `mask-image`，单页 20–40 张卡片产生 40–80 个巨型毛玻璃合成层。
  - `SpotlightCard`（演员页每页 40 张）每次渲染未记忆化即拼装两次 16 阶 `color-mix()`，鼠标移动在 `rAF` 逐帧重写 16-stop `radial-gradient` 字符串强制样式重算，全局 `scroll` 事件对全部已挂载卡片（含视口外）同步调用 `getBoundingClientRect()`，且 `grain=0` 时仍挂载 SVG `<feTurbulence>` + `mix-blend-mode: overlay` 节点。
  - `MediaImage` 开启 `blurredBackground` 时，2x 屏 `<img>` 通过 `srcSet` 加载 `2x` 图，而背景层 `url(...)` 额外再拉一次 `1x` 图。
- **解决方案**：
  - 用纯 CSS 渐变遮罩替代 `GradualBlur`；用轻量 CSS hover 效果替代 519 行 `SpotlightCard`；`MediaImage` 背景复用 `onLoad` 捕获的 `event.currentTarget.currentSrc`。

### `[PERF-017]` [P1] 卡片级弹窗重复挂载、SSE 批量刮削引发请求风暴、首屏 `useTasks()` 废请求与 401 探测双开流
- **定位**：`web/src/features/library/movie-card.tsx:88`、`web/src/features/library/movie-actions.tsx:28-38, 97-165`、`web/src/features/tasks/task-events.tsx:91-129, 156-213`、`web/src/api/tasks.ts:87-98`
- **问题**：
  - 每张 `LibraryMovieCard` 挂载时都同步创建 `useRescrapeLibraryMovie`、5 个 state 及 `<SubtitleDialog>` + 纠正番号 `<Dialog>` 两棵子树（24+ 卡片即 48+ 弹窗实例）。
  - `task-events.tsx:177-180` 批量刮削时对 `libraryChangeKeys` 做了 2000ms 节流，却无节流直接推入 `movieStateKeys.all` 和 `offlineKeys.all`，每刮完 1 部片即 cancel + 重拉全页卡片状态与离线列表。
  - `useTasks()` 用 `refetchOnMount: false` 无法阻止空缓存首屏请求，每次刷新页面均先发 `GET /api/tasks` 再被 SSE 首包取消；`restartConnection:103` 为探测 401 直接 `fetch('/api/tasks/events')`，服务端真实建立 SSE 并生成首包后被立刻 `abort()` 丢弃，3 秒后再建 `EventSource`。
- **解决方案**：
  - 将「纠正番号」「字幕管理」按需挂载或提升为共享 Provider；把 `libraryChanged` 引发的 `movieStateKeys`/`offlineKeys` 纳入同一 2000ms 节流窗口；`useTasks()` 改为 `enabled: !streamAvailable`；401 探测改调轻量 `/api/auth/config`。

### `[PERF-018]` [P2] 全栈零散高频查询、内存淘汰与前端轻量开销汇总
- **定位与问题**：
  1. `internal/ttlcache/ttlcache.go:33-59`：`Get` 过期不 `delete`，`Set` 无上限时永不释放，满容时随机驱逐任意条目（可能驱逐热键）。
  2. `internal/actors/{reconcile.go:573-665, 680-691; catalog.go:353, 387; images.go:197}`：全表加载 profile、单对合并 `slices.Contains` O(A×B)、`BackfillActorAliases` 巨型 `IDIn` 易触 SQLite 参数上限、`Detail` 冗余 `Exist` 且查全行仅计数、`FetchAvatar` 按 provider N+1 查库。
  3. `internal/metadata/providers/fanza.go:96-186`：最多串行 13 次限流 GraphQL，超 120 条时直接报冲突而未检查前 120 条是否已有唯一精确匹配。
  4. `internal/tasks/pool.go:81-116`、`internal/tasks/pause.go:59` 及 `library` 6 处调用：无参 `WakePool()` 惊群唤醒所有池 worker，且 `SetLibraryPaused(true)` 仍在唤醒；`internal/library/library.go:855-871, 911-940, 960-989`：`BrowseMovies` 选定源时叠双 `HasFilesWith`、`total==0` 不短路、`FilterOptions` 缺 `singleflight`；`internal/playback/history.go:140-153` `total==0` 不短路。
  5. `internal/offline/add.go:39-51`（`warmMetadata` 无并发上限与同番号去重）；`internal/drive/folder.go:43-143`（`ResolveFolder` 缺 `singleflight` 且空目录反复全树遍历）；`internal/api/logging.go:39`（漏滤 `/previews/:index` 与 `/actors/:key/image/:index` 刷爆日志）；`internal/api/movie.go:194-205`（`libraryPreviewHandler` 缺兜底超时且用 `Do` 阻塞断连协程）；`internal/api/sse.go:24, 57, 65`（多 SSE 连接各自独立查库）。
  6. 前端：`web/src/components/app-search.tsx:72-77` 未复用 `<ActorAvatar>` 拉取未缩放原图；`web/src/api/browse-history.ts:66-76` `useIsMovieViewed` 缺 `enabled` 且 `movie-badges.tsx:14-15` 隐藏/已入库时仍订阅全站 `useMutationState`；`web/src/api/movie-states.ts:34, 76` 批处理未透传 `AbortSignal`；`web/src/components/app-shell.tsx:38-46` 全站无条件空闲预加载播放器；`web/src/stores/theme.ts:48-59` 首次挂载强制同步回流；`web/src/api/javdb.ts:51-65` 顶栏 30s 常驻轮询内存状态（已有错误码即时置失效）。
- **解决方案**：
  - 修复 `ttlcache` 过期清理与最早过期淘汰；`BackfillActorAliases` 改单条条件更新、`Detail` 改 `Count`、`FetchAvatar` 合并查询；`WakePool` 传精确 `Kind` 且暂停时不唤醒；`BrowseMovies`/`History` 在 `total==0` 短路；`warmMetadata` 加并发上限与去重；补齐 `logging.go` 过滤与 `libraryPreviewHandler` 超时/`DoChan`；`app-search` 复用 `<ActorAvatar>`，给 `useIsMovieViewed`/`MovieStateBadge` 加条件守卫，`ThemeSync` 仅在实际切换主题时禁过渡。

---

## 三、一致性（前后端契约、多源语义、API 与交互规范）

### `[CONS-001]` [P0] `File.file_id` 全局唯一约束未按 `account_id` 隔离，多账号/多网盘存在覆盖与错删隐患
- **定位**：`internal/ent/schema/file.go:20-22`、`internal/drive/folder.go:31, 87, 96, 125`、`internal/library/scan/persist.go:126`
- **问题**：
  - `File` 表将 `file_id` 设为全局 `Unique()`，写入/占位符更新全部使用 `OnConflictColumns(file.FieldFileID)`，且 `drive/folder.go` 查询/删除占位符时未带 `account_id` 过滤。
  - 在多云盘账号或跨 115 / 光鸭 / PikPak 场景下，不同账号/网盘出现相同 `file_id` 时会直接覆盖彼此的 `account_id`、`root_id` 与 `movie_id` 归属。
- **解决方案**：
  - 将唯一约束调整为 `(account_id, file_id)` 复合唯一索引（或对非本地文件按 `accountID:fileID` 命名空间化），所有 `OnConflictColumns` 与占位符删查均携带 `account_id`。

### `[CONS-002]` [P0] 三大网盘适配器错误映射与刷新语义严重分裂（PikPak 404/200/403 错分）
- **定位**：`internal/pikpak/client.go:170-190, 250-255, 527-542, 654-665, 1000-1019, 1021-1064`、`internal/pan/http.go:18-20`、`internal/guangya/client.go:199, 249, 389-407`、`internal/drive/account_session.go:110-116`
- **问题**：
  - **PikPak 404 未映射 `pan.ErrNotFound`**：`callWithHeaders` 将 HTTP 404 统一转为 `KindUpstream`，导致 `offline.remoteHasVideo` 无法识别文件不存在，永久阻塞 PikPak 离线换源与历史清理。
  - **PikPak HTTP 200 误判 1 小时限流**：`callWithHeaders:178` 在判 `status < 200 || status >= 300` 前执行 `pan.IsRateLimitMessage(string(raw))`，目录中只要含“限流”/“rate limit”字样文件名就会把正常列表判为 1 小时限流。
  - **HTTP 403 误清 OAuth 凭证**：`pan.IsAuthRejection` 把 403 等同于 401（115 仅映射 401），WAF/风控或无 token 的 `captcha/init` 403 会触发 `markAccountInvalid` 清空数据库中用户的 Access/Refresh Token。
  - **刷新与播放分裂**：PikPak `RefreshToken` 先 `json.Unmarshal` 后判状态码掩盖真实错误码；光鸭 `RefreshToken` 响应省去 `refresh_token` 时存空字符串且不识别 400 `invalid_grant` 为 `ErrUnauthorized`；PikPak `DownloadURL` 抢先返回转码流令 `PlayURL` 成为死路径；PikPak 磁力 hash 输出大写而 115/光鸭均为小写。
- **解决方案**：
  - `callWithHeaders` 仅在非 2xx 分支映射 404 → `pan.ErrNotFound`、429/限流 → `RateLimitError`、5xx → `*domain.HTTPError`；
  - `pan.IsAuthRejection` 收窄至 401 及显式 `invalid_grant`/`invalid_token`，严禁 `captchaToken` 403 映射 OAuth 失效；
  - 统一 `RefreshToken` 先判状态码且保留旧 `refresh_token`；统一磁力 hash 小写；PikPak `DownloadURL` 仅返回直链，无直链返 `ErrDownloadUnavailable` 交由 `PlayURL`。

### `[CONS-003]` [P0] JavDB 搜索页丢弃纯数字查询参数，FC2 等纯数字番号搜索完全失效
- **定位**：`web/src/features/discover/javdb-search.ts:8-16`（对照 `web/src/features/discover/search.ts:36`）
- **问题**：
  - TanStack Router 会将 `?q=1234567`、`?q=2024` 等纯数字 query 解析为 `number`，而 `validateJavDBSearch` 仅接受 `typeof search.q === 'string'`，直接将纯数字丢弃为 `undefined`，导致用户搜索 FC2 纯数字番号提交后立即清空。同目录 `discover/search.ts:36` 已对数字做 `String()` 兼容。
- **解决方案**：
  - 允许有限数字转为字符串：`const raw = typeof search.q === 'number' && Number.isFinite(search.q) ? String(search.q) : search.q`，再执行 `trim()`。

### `[CONS-004]` [P0] Windows MPV 桥接脚本存在参数注入风险，且含空格 UA 必然被拆毁致 115 直链 403
- **定位**：`internal/api/mpvbridge/install-mpv-bridge.ps1:42-60`、`internal/api/mpv_link.go:36, 57, 66`
- **问题**：
  - `mpv-open.ps1` 行 55 仅校验 `$p['s'] -match '^https?://'` 未禁空白/引号，并将 `--sub-file=$($p['s'])` 置于 `--` **之前**传给 `Start-Process -ArgumentList`（PowerShell 5.1 以空格直接拼接数组不自动加引号）。恶意 `miyabi-mpv://` 链接可注入 `--script=...` 任意执行脚本。
  - 行 43 `$ua` 含多个空格，行 54 `--user-agent=$ua` 必然被拆成多个碎参数，破坏 mpv 参数且导致请求 115 CDN 的 UA 与 `mpv_link.go:36` 签发直链的 UA 不一致（403）。
  - `mpv_link.go:57,66` 用 `url.QueryEscape`（空格编为 `+`），脚本 `[Uri]::UnescapeDataString` 不解码 `+`；无 `=` 段致 `$kv[1]` 空异常；行 60 替换 `__MPV__` 未转义路径单引号。
- **解决方案**：
  - 严格校验 `u`/`s` 匹配 `^https?://[^\s"'<>]+$` 且 `$kv.Length -eq 2`；解码前 `.Replace('+', ' ')`；使用显式双引号转义或 `System.Diagnostics.ProcessStartInfo` 传递参数，并对 `$mpv` 中的 `'` 转义为 `''`。

### `[CONS-005]` [P1] 多个元数据 Provider 存在确定性字段、白名单、番号与编码缺陷
- **定位**：`internal/metadata/providers/r18.go:22-24`、`internal/metadata/providers/codeav.go:111-129`、`internal/metadata/providers/onepondo.go:26-31`、`internal/metadata/providers/javbus.go:29-50`、`internal/javdb/tag.go:32` vs `wire.go:131-137`、`internal/metadata/providers/charset.go:18-37`
- **问题**：
  - **`R18` 封面全败**：仅白名单 `"r18.dev"`，遗漏实际图床 `"r18.com"`（`pics.r18.com`）与 `"dmm.co.jp"`，全部 `Media` 请求返回 `KindInvalid`。
  - **`CodeAV` 颠倒标题**：将日文原题赋 `Title`、英文译名赋 `OriginTitle`，而 `merge.go:68-75` 优先取 `OriginTitle`，导致英文覆盖日文原题。
  - **`OnePondo` 拒下划线番号**：正则 `^\d{6}-\d{3}$` 拒绝 `codeid.Normalize` 保留的原生下划线番号 `050826_001`（同族源均接受 `[-_]`）。
  - **`JavBus` 容空不一致**：`NewJavBus` 仅在 `proxy != nil` 时初始化 `adapter.media`（其余 `New*` 构造器均支持 `proxy == nil` 直连），独立/测试传入 `nil` 时所有封面/预览请求必败，且缺少 `Close()`。
  - **`javdb.tagCategoryDisplayName` 漏调用**：`tag.go:32` 写 `category.Name` 丢失繁体本地化；`charset.go` 丢弃 `Content-Type` 头，遇无前 4KB meta 的 Shift_JIS 页面硬转 EUC-JP 乱码；`fc2`/`heyzo`/`pacopacomama` 在 `Fetch` 中未调 `codeid.Normalize`，`javbooks`/`javbus` 用 `!=` 严等而非 `IsFormatEquivalent`，`codeav.go:50` 用 `==` 而非 `errors.Is`。
- **解决方案**：
  - `R18` 补 `"r18.com"`, `"dmm.co.jp"`；`CodeAV` 均优先填日文原题；`OnePondo` 正则改 `[-_]`；`NewJavBus` 无条件初始化 `media` 并补 `Close()`；`tag.go:32` 调 `tagCategoryDisplayName`；`client.get` 保留 `Content-Type` 并统一使用 `IsFormatEquivalent`/`errors.Is`。

### `[CONS-006]` [P1] `playback.Service.openFile` 漏选 `file.FieldFileID`，导致 `StartHLS` 丢 `file_id` 且文件夹/旧记录播放必败
- **定位**：`internal/playback/files.go:53-59, 63, 75, 88`（`openFile`、`openFileRecord`、`StartHLS`）
- **问题**：
  - `openFile` 的 `Select(...)` 漏选 `file.FieldFileID`（同文件 `StartMovie:182`、`PrimaryFile:320` 均有选），使 `record.FileID` 恒为空串：导致 `GET /api/play/qualities` 丢 `FileID`，遇文件夹占位符调 `ResolveFolder` 与旧记录缺 `PickCode` 调 `sess.Info` 全部传入空 ID 失败。
- **解决方案**：
  - 在 `openFile` 的 `Select(...)` 中补上 `file.FieldFileID`。

### `[CONS-007]` [P1] 字幕与影片旗标判定逻辑自相矛盾且忽略字幕表 `language` 列
- **定位**：`internal/domain/subtitle/label.go:39-48`、`internal/movieflags/flags.go:43-92`
- **问题**：
  - `label.go:40` `hardSubtitlePattern` 将 `-UC` 判定为内嵌中文字幕（跳过在线搜字幕），但紧随其后的 `videoChineseSuffix:45-48` 明确排除 `UC` 不视作中字（卡片不显示中字徽章）。
  - `movieflags.Load:81-91` 查 `Subtitle` 表仅按文件名猜中文，忽略现成的 `language` 字段（`"zh-CN"`/`"zh-TW"`），导致 `SSIS-589.srt` 等标准命名中文字幕漏标 `HasSubtitle`；且 L43-77 文件级旗标未像 `Source` 一样过滤已卸载的挂载源。
- **解决方案**：
  - 统一 `-UC` 在两个判定函数中的约定；`movieflags.Load` 读取 `subtitle.FieldLanguage` 判断中文，并仅对当前有效/已挂载源计算文件级旗标。

### `[CONS-008]` [P1] 本地文件 `RootID` 硬编码 `"local"` 致源作用域割裂，且重刮削遗漏本地源与非 115 云盘
- **定位**：`internal/library/scan/local_ingest.go:382`、`internal/library/library.go:428-478, 500-506`、`internal/library/scan/local.go:206-288`、`internal/library/scan/movie_actions.go:133-151`、`internal/library/movie_actions.go:235-256, 293-301`
- **问题**：
  - 本地文件写入 `RootID = "local"` 而非目录路径 `rootDir`，迫使 `fileScope` 跳过 `RootID` 放行全部本地文件——**停用或删除本地源后影片永不消失**；`cloudSources` 也无条件合并全部 `drive.Mounts`，使已禁用云盘源继续留在列表范围。
  - `removeStaleLocalFiles` 无法利用 `root_id` 索引，只能无索引 `substr(path,...)` 全扫并重复 `os.Stat` 且 `IDIn(missing...)` 未分批。
  - `Scanner.RescrapeMovie` 写死 `AccountIDNEQ("local")` + `driveSvc.Mount`，导致本地与 `guangya`/`pikpak` 影片无法单部重刮削/改番号；`Service.rescrapeMounts` 同样漏掉 `s.sources` 其他云盘且未对 `s.drive` 判空。
- **解决方案**：
  - 本地文件统一写入 `RootID = rootDir`，`fileScope` 按启用中源精确过滤；`removeStaleLocalFiles` 复用当次扫描集合并按 500 分批删；统一源解析函数使单部与批量重刮削覆盖全部本地及云盘源。

### `[CONS-009]` [P1] `monitor` 中 FANZA/JavDB 行优先级矛盾、启发式失效致每日重写，且取关转移归属漏判误删
- **定位**：`internal/monitor/migrate.go:63-89`、`internal/monitor/subscribe.go:35-98, 253`、`internal/monitor/check.go:209-216`
- **问题**：
  - `MigrateWorkKeys` 去重保留 JavDB 行、删 FANZA 行；但 `addMovie`/`promoteFanza` 反过来用 FANZA `TargetID` 覆盖 JavDB 行，策略矛盾。
  - `isFanzaRow` 用 `codeid.Normalize(TargetID) == workKey` 判断，带前缀的 FANZA CID 恒返回 `false`，导致 `checkActor` 每天对全部 ~40 部作品重复 `Exist` + `UPDATE`。
  - `Remove:253` 用 `cursorSeenBy[work.TargetID]` 兜底归属转移，但 `SeenMovieIDs` 存的是归一化 `WorkKey`，对 JavDB 随机串 `TargetID` 必然漏判误删作品。
- **解决方案**：
  - 统一 `TargetID` 保留策略并增设显式 `source` 字段替代 `isFanzaRow` 猜测；`checkActor` 改为单次 `WorkKeyIn` 批量筛选后再升级；`Remove` 同时按 `indexKey(work)` 与 `TargetID` 查询 `cursorSeenBy`。

### `[CONS-010]` [P1] 前端六大列表页在分页越界、非法 URL、搜索历史栈、错误透传与滚动重置上全面分裂
- **定位**：`web/src/features/{movies,actors,history,subscriptions,discover,library}/*`、`web/src/routes/{movies,history,subscriptions,actors.index,actors.$key,discover,search}.tsx`
- **问题**：
  - **越界空页死胡同**：`movies/page.tsx:60`、`actors/catalog-page.tsx:73`、`history/page.tsx:44,60`、`subscriptions/page.tsx:75` 在 `page > 1 && items.length === 0` 时直接渲染 `EmptyState` 隐藏分页器（`history` 连「清空历史」也藏起），对比 `actors/detail-page.tsx:72` 自动回跳、`discover` 保留分页器。
  - **历史栈污染**：`actors/catalog-page.tsx:32` 防抖搜索未传 `{ replace: true }`（对比 `movies/filter-bar.tsx:43` 有传），且 `actors/search.ts:12` 未 `trim()`。
  - **非法参数行为割裂**：`movies`/`discover`/`actors`/`subscriptions` 的 search 校验遇到非法值直接 `throw Error` 炸入错误边界，而 `javdb-search`/`history` 优雅忽略。
  - **错态吞详情**：除 Discover 外，其余 5 个列表页全部丢弃 `describeApiError(error)` 真实错误文案；`resetScroll: false` 仅配置在部分列表路由。
- **解决方案**：
  - 建立统一的列表页规范：URL 校验对非法筛选静默回退默认；`page > 1` 空页统一保留分页器或回退有效页；防抖搜索统一 `{ replace: true }`；`ErrorState` 统一展示 `describeApiError(error)`；统一路由 `resetScroll` 策略。

### `[CONS-011]` [P1] `Movies` 页 URL 多选筛选用逗号拼接撕裂含逗号名称，且选项加载失败静默无提示
- **定位**：`web/src/features/movies/search.ts:25-36`、`web/src/features/movies/page.tsx:31, 50`、`web/src/features/movies/filter-multi-select.tsx:48-59`
- **问题**：
  - `splitList`/`joinList` 以 `,` 拼接/切分 `actors`/`makers`/`series`，名称本身含逗号时会被拆成两个无效值导致勾选失配且无法取消。
  - `movies/page.tsx:31,50` 忽略 `useLibraryFilterOptions()` 的 `isPending`/`isError`，失败时下拉框静默显示“无匹配项”（对比 `discover/category-filters.tsx:60-73` 有骨架与重试）。
- **解决方案**：
  - 改用 TanStack Router 原生数组参数（或对元素编码）承载多选值；在 `MovieFilterBar` 处理筛选选项的加载与失败重试态。

### `[CONS-012]` [P1] Settings 各 Section 表单交互模式、回车提交、输入校验与错误提示四轨分裂
- **定位**：`web/src/features/settings/{emby,network,javdb,download,data,media-sync}-section.tsx`、`web/src/features/settings/source-toggle-list.tsx`、`web/src/api/{javdb,emby,network,sources,metadata,magnet-sources,pan,subscriptions}.ts`
- **问题**：
  - **开关保存语义分裂**：`EmbySection`/`NetworkSection` 顶部主开关“开启仅展开不保存、关闭立刻保存”，而同卡的「同步演员头像」又不自动保存；`DownloadSection`/`SourceToggleList` 则全即时保存。
  - **缺失 `<form>` 与 URL 校验**：`EmbyForm`/`NetworkForm`/`JavDBForm` 均未包 `<form onSubmit>` 无法回车提交；`normalizeProxyInput` 不校验 URL 合法性。
  - **错误与成功反馈分裂**：部分 mutation 走全局 `meta.errorTitle` 弹 toast，部分走组件 `<InlineError>`，`javdb-section` 手动弹 `toast.error`，`subscriptions.ts:193` 唯一在 `api/` 层直弹 `toast.success`，`useDisconnectPanAccount` 则无任何报错提示；且普通 Toast 与任务 Toast 关闭按钮位置样式不一致。
- **解决方案**：
  - 为三大表单包 `<form onSubmit>` 并加 `new URL(...)` 校验；明确并统一各设置区块“即时保存 vs 手动保存”约定；收敛无表单内联错误区的 mutation 统一走 `meta.errorTitle`（补齐 `useDisconnectPanAccount`），统一 Toast 关闭交互。

### `[CONS-013]` [P2] API 层错误码、缓存头、鉴权中间件、分页与校验规则多处不统一
- **定位**：`internal/api/{error.go:52-54,121-135; auth.go:130,148,156; movie.go:59-64,152,232; router.go; data.go:25-45; subscription.go:62-71; playback.go:57-68,151; strm.go:30; mpv_link.go:19,83,94; actors.go:137; access_gate.go:33-35; jwt.go:49-56}`、`internal/emby/{config.go:47-50, service.go:194-201}`、`internal/config/config.go:44`
- **问题**：
  - `error.go:121-135` 一边硬编码 5 个跨包 `errors.Is`（耦合 `drive`/`pan`/`javdb`），一边定义 `codedError` 接口却只有 `auth.go:130` 实现；`requestError.PublicMessage` 泄露 Gin validator 英文原错与 Go 结构体名，且 `MaxBytesError` 返回 400 而非 413；`sameOriginMiddleware` 绕过 `errorMiddleware` 漏打日志。
  - 受 `authMiddleware` 保护的 `/api/library/artwork/:key` 设 `Cache-Control: public`（与 `helpers.go:93` `private` 冲突）；`router.go` 中动态 GET 接口 `noStore()` 分布零散，`mpv_link.go:94` 重复设置 `no-store`。
  - `strmAuthorized` 在 3 处内联且与 `bindURI` 顺序不一；`data.go:45` 手写精确 ETag 比较未复用 `etagMatches` 且先 `LogMeta` 读盘后校验 query；`subscriptionListHandler` 收 `page`/`limit` 却返裸切片；`libraryScrapeFailedHandler` 异步任务返 200 而非 202；`actors.go:137`/`movie.go:152` 校验提示为英文；`X-Forwarded-Proto` 未受 `TrustedProxies` 约束即被信任；`emby/config.go:47` 未校验 scheme 必为 `http/https` 且 `Test()` 无校验；`config.go:44` 拼 IPv6 `PublicURL` 未用 `net.JoinHostPort`；`jwt.go:49-56` 未校验 `Issuer`/`Subject`。
- **解决方案**：
  - 让需错误码的领域错误统一实现 `Code() string` 移除 `error.go` 跨包 `switch` 并补齐 413 与中文校验映射；`strmAuthorized` 收敛为中间件；`/artwork/:key` 改 `private`；`dataLogsHandler` 先校验后读盘并复用 `etagMatches`；统一 `isHTTPS(c)`、`emby` URL 校验与 `net.JoinHostPort`。

### `[CONS-014]` [P2] 领域模型、存储约束与界面术语存在多处微分裂
- **定位**：`internal/drive/{accounts.go:36-39, account_ops.go:146-153, drive.go:136-142, account_session.go:221-229}`、`internal/pan/play.go:98-121` vs `internal/guangya/client.go:925-939` & `internal/pikpak/client.go:1066-1080`、`internal/ent/schema/actorimage.go:39-41`、`internal/ent/schema/movie.go:117-136`、`internal/library/scan/enqueue.go:133`、`internal/guangya/client.go:546`、`web/src/features/{movie-detail/metadata.tsx:19, library/player-dialog.tsx:534, movies/filter-bar.tsx:101, actors/actor-card.tsx:5,50}`
- **问题**：
  - `Provider115` 在 `LibrarySource` 中多处被抹成 `""` 再还原，并在 `drive` 层散落 `ProviderGuangya` 特判；115 `OpenMedia` 做 header 白名单、`identity` 编码与 URL 脱敏，光鸭/PikPak 盲透传全部 header 并原样在错误中暴露带签名 URL；`pan.NewHTTPClients` 强转 `http.DefaultTransport` 且硬编码 35s，与 115 `netx.NewTransport` 不一致。
  - `ActorImage` 缺 `OnDelete(Cascade)` 且边非 `Required()`；`deriveRating10` 未处理 `m.FieldCleared("rating")`；`enqueue.go:133` 用结构体直等 `item.Source == job.Source` 与 `sameMount` 冲突；`guangya.List:546` 用 `offset/limit` 算页码在单页不满 `limit` 时重复拉页；分页入口 `FilesFor`/`monitor.List`/`ActorFeedPage` 未防御 `page <= 0`。
  - 前端 `maker` 分称「厂牌」「厂商」「制片商」，空值分称 `N/A` 与 `暂无`；`actor-card.tsx:5,50` 仅用 `sourceNames` 映射演员来源（不含 `actorSourceNames` 的 `av-league`/`minnano-av`/`gfriends`）。
- **解决方案**：
  - 统一 `LibrarySource.Provider` 显式存 `"115"` 并抽出共享 `pan.OpenMedia` 与 `netx.NewTransport`；补齐 `ActorImage` 级联与 `deriveRating10` 清空处理；`enqueue.go:133` 改用 `sameMount`；服务分页入口统一钳位正值；前端统一术语表与来源名称表。

---

## 四、无效冗余（死代码、重复实现与未清理脚手架）

### `[RED-001]` [P1] 订阅页点击已选演员取消选中与默认选中首项自相矛盾，产生死分支与截断隐患
- **定位**：`web/src/features/subscriptions/page.tsx:20, 33, 62-66, 77, 95`、`web/src/features/subscriptions/actor-strip.tsx:55`
- **问题**：
  - `ActorStrip:55` 允许点击已选中演员传 `null` 取消选中，`SubscriptionsPage:65` 转为 `{ actorID: undefined }`，但 L33 紧接着写 `const selectedID = search.actorID ?? actors.data?.[0]?.id ?? null`。
  - 结果：点第 1 位演员取消无反应，点第 2 位取消会跳回第 1 位，L77 `selectedID === null` 成为不可达死代码。另 L20 `ACTOR_LIMIT = 100` 静默截断超出 100 位的关注演员，URL 携带已取关 `actorID` 不回退，L95 硬编码 `rating: 0` 且漏传 `sources` 致详情丢 `javdbId`。
- **解决方案**：
  - 明确产品语义：若必选一位演员，移除二次点击取消与 L77 死分支并对失效 `actorID` 回退首项；若允许查看全部关注动态，则去除 `?? actors.data?.[0]?.id` 覆写。

### `[RED-002]` [P1] 云盘 `catalog.go` 与 `walker.go` 大段复制粘贴引发计数覆盖 Bug 与死 DB 查询
- **定位**：`internal/library/scan/catalog.go:27-226, 246`、`internal/library/scan/walker.go:313-339, 350-512`
- **问题**：
  - `catalog.go` 与 `walker.go` 复制粘贴整套分页遍历框架，已产生明显漂移：`catalogFolder:246` 递增 `Movies++` 未写 `r.codes`，遇到散落视频时 `catalogDirectory:219` 执行 `Movies = len(r.codes)` 直接清零此前目录影片数；`catalogDirectory` 漏计 `VideoFiles++`；`catalog()` 续扫漏重加载 `r.codes`。
  - `walker.go:486-490` 与 `catalog.go:203-207` 仍保留已弃用的 `applyKnownCodes` 查库调用（其唯一消费方 `ResolveNFOCodes` 已移除，且下一行 `savePage` 立即重查相同表）。
  - `retainSkippedDirectories:324` 用 `LIKE`（受 `_`/`%` 与大小写影响）拼 200 个 `OR` 扫表，与 `reconcile.go:42`/`local.go:212` 的 `substr(...)` 前缀判定分裂。
- **解决方案**：
  - 合并 `catalog` 与 `walk` 为统一 BFS 遍历器（通过 `folderCatalog` 开关分支）；删除两处死 `applyKnownCodes`；`r.seen` 拆分为目录级与单目录局部去重减少内存；`retainSkippedDirectories` 统一改 `substr(...)`。

### `[RED-003]` [P1] 后端大量跨包机械复制模板（三大网盘、20+ 爬虫源、4 套手写 TTL 缓存、重复原子写盘）
- **定位与问题**：
  - 三大网盘重复：`internal/guangya/client.go` vs `internal/pikpak/client.go` vs `internal/pan/`（设备登录、磁力解析、空间换算、`apiError`、`OpenMedia`、`ReadMetadata`、进度钳位约 300–400 行重复）
  - 元数据与爬虫重复：12+ 处重复域名后缀判定（且 `fc2`/`fc2db`/`h0930` 漏了 `u.Port() != ""` 校验）；`fc2`/`fc2db`/`heyzo` 重复 `meta()` 未复用 `heydouga.go:147`；`codeav`/`h0930group` 重复 `htmlx.RawText`；`duga`/`avleague`/`minnano` 三处重复解析日语日期；`pacopacomama` 与 `tenmusume`/`onepondo`/`muramura` 两套 `1pondo` API 解析；`catalogue/magnets.go:41` 与 `recommend.go:66` 重复查整行 `Movie` 只取 `JavdbID`
  - 基础设施重复：4 套独立手写 TTL 缓存（`library.counts`/`filterCache`、`scrape.dirCache`、`image.negative`、`ttlcache`）；`image/cache.go:186-227` 未复用 `atomicfile.WriteFile` 且漏 `Sync()`（断电可遗留 0 字节文件并被 `os.Stat` 永久误判命中）
- **解决方案**：
  - 在 `internal/pan` 下收拢共享网盘工具与 OAuth Device Flow 辅助函数；在 `providers/urls.go` 提供统一 `hostMatches` 并收口 HTML/日期解析；收敛简单 TTL 缓存至修复后的 `ttlcache`；`image/cache.go` 直接复用 `atomicfile.WriteFile` 并校验 `info.Size() > 0`。

### `[RED-004]` [P1] 后端零引用死代码、不可达分支与膨胀接口清单
- **定位与问题**：
  - **不可达/不可能分支**：`internal/actors/reconcile.go:633-647`（L570 已提前 return）；`internal/playback/proxy.go:86-94`（L73-76 已 return）；`internal/playback/files.go:349`（L343 已解引用 `service.drive`）
  - **包内/全仓零生产引用符号**：`internal/library/scrape/scrape.go:102-107`（`exportConfig`）、`406-409`（`directoryEntries`）、`317`（`Directories`）；`internal/emby/actors.go:364`（`clearCache`）；`internal/library/scan/walker.go:30`（`DefaultPacing`）；`internal/nfo/movie.go:112`（`Poster`）；`internal/subtitle/candidate.go:24`（`Kind`）；`internal/monitor/service.go`（`ActorFeed`）；`internal/drive/drive.go:199-207`（115 专属旧 `OpenMedia`）；`internal/pan/client.go:30`（仅测试断言的 `requestGap`）；`internal/guangya/client.go:605`（多余导出 `VideoResourceInfo`）；`internal/api/source.go:28`（丢弃 `Replace` 返回的 `changed bool`）
  - **膨胀接口与文件内重复**：`internal/api/discover.go:17,19`（`CatalogueManager` 声明未用的 `Browse`/`MovieDetail`，却把实际使用的 `Tags`/`SearchPage` 做运行时断言）；`internal/api/movie.go:26`（未用的 `StartIncrementalSync`）；`internal/api/discover.go:219-246`（`discoverMovieQuery` 与 `discoverMagnetsQuery` 完全一致）；`internal/subtitle/service.go:175-234`（`Cues`/`Text` 重复读盘解码）；`internal/playback/files.go:210-215, 509-515`（`StartMovie` 定位本地文件后丢弃再二次 `LocateLocalFile` 与 `Stat`，且与 `PrimaryFile` 逻辑重复）；`internal/emby/actors.go:376`（紧接 L185 后重复调 `isAvatarNotFound`）；`internal/emby/service.go:244-264`（重复 `filepath.Rel` 且 3 处手写目录包含判断）；`internal/monitor/subscribe.go:154-185`（`opts.Status == nil` 无变更仍写库广播）
- **解决方案**：
  - 删除确认的死代码、不可达分支与冗余接口方法；合并 `Cues`/`Text` 读文件、合并 `StartMovie`/`PrimaryFile` 候选解析并透传已定位路径；`monitor.Update` 无字段变更直接返回。

### `[RED-005]` [P2] 前端 VideoJS 脚手架死代码与 `globals.css` 大量未使用规则
- **定位**：`web/src/components/videojs/styles/audio/theme.css:1-61`、`web/src/components/videojs/styles/video/{theme,captions}.css`、`web/src/components/videojs/styles/base.css:79-90,111-113`、`web/src/components/videojs/ui/*.tsx`、`web/src/styles/globals.css:301-431, 491-500`
- **问题**：
  - 全仓仅使用 `data-theme="default" data-preset="video"`，但 25 个 `videojs/ui/*.tsx` 全部重复引入 61 行死文件 `audio/theme.css`、重复引入已在 `video/skin.tsx` 引入的 CSS，且 27 个文件含无用 Next.js `'use client'` 指令。
  - `video/theme.css`/`captions.css`/`base.css` 残留百余行 `neutral`/`compat`/`scaffold` 主题与不存在的 Web Component 死规则；4 个子菜单组件（`audio-track-menu`、`captions-submenu`、`choice-submenu`、`playback-rate-submenu`）复制粘贴 60+ 行相同 Tailwind class。
  - `globals.css` 含 **12 个未使用的 `@custom-variant media-*`** 与 2 个未使用 `@utility`（`mask-media-volume*`）。
- **解决方案**：
  - 删除 `audio/theme.css` 与非 `default`/`video` 死样式，将 VideoJS CSS 入口收敛到 `video/skin.tsx`，移除 `'use client'`，抽取公共子菜单 class 常量，清理 `globals.css` 未使用媒体变体。

### `[RED-006]` [P2] 前端零引用导出、未裁剪 UI 样板与只写不读的侧边栏 Cookie
- **定位**：`web/src/components/ui/sidebar.tsx:67-84`、`web/src/components/ui/tooltip.tsx:39`、`web/src/components/ui/{dropdown-menu,input-group,select,field,popover,sheet,dialog,textarea}.tsx`、`web/src/api/client.ts:49`、`web/src/api/subscriptions.ts:84,109`、`web/src/api/tasks.ts:129`、`web/src/components/movie/movie-card.tsx:12`、`web/src/features/movie-detail/metadata.tsx:13`、`web/src/features/{settings/emby-section.tsx:124, settings/network-section.tsx:93, discover/browse-params.ts:8-10}`
- **问题**：
  - `sidebar.tsx:81` 切换侧栏时写入 `document.cookie = 'sidebar_state=...'` 却**从未读取**，刷新页面折叠态必定丢失；`tooltip.tsx:39` 残留 Radix 死属性 `data-[state=delayed-open]:*`（本项目使用 Base UI）。
  - `textarea.tsx` 仅被 `input-group.tsx` 引用，而全仓未在任何地方渲染 textarea；`sidebar`/`dropdown-menu`/`input-group`/`select` 等保留约一半零引用样板导出。
  - 零引用导出/属性/死分支：`apiPatch`、`subscriptionListOptions`、`actorFeedOptions`、`isTaskStatus`、`movie-card` 的 `movie.title`、`metadata.tsx` 的 `zone` prop，以及 `emby-section:124`/`network-section:93`/`browse-params:8-10` 的不可达分支。
- **解决方案**：
  - 侧边栏改用 `localStorage` 真实持久化（或移除无用 cookie 写入）；按需清理零引用导出、死属性与死分支。

### `[RED-007]` [P2] 前端跨页面重复粘贴与冗余数据请求
- **定位**：`web/src/features/{library/page.tsx:20,23-24,71; movies/page.tsx:29-30,78; actors/detail-page.tsx:62-63,214; history/page.tsx:30-31,102; library/player-dialog.tsx:58,500; sources/sources-section.tsx:208-225; actors/actor-card.tsx:17-27; movie-detail/hero.tsx:29-32}`、`internal/api/movie.go:242`
- **问题**：
  - 4 个页面重复维护 `playingId` + `<LazyLibraryPlayerDialog>`，与全局 `MovieDetailDialogProvider` 割裂（且导致详情弹窗内无法直呼播放）。
  - `LibraryPage:20` 为取 `total === 0` 和 `source` 调用 `useLibraryMovies(1)` 拉取整页影片数组再丢弃（这也是后端与 `/library/browse` 重叠的 `/api/library/movies` 唯一生产调用方）；`player-dialog.tsx:58,500` 父子组件重复调 `useLibraryMovie`；`SourceSpotlight` 与 `ActorCard` 重复 9 个 `SpotlightCard` props；`MovieHero` 手写徽章未复用 `LibraryMovieBadges`。
- **解决方案**：
  - 提供全局 `LibraryPlayerDialogProvider` 统一唤起播放；首页复用现有货架或轻量统计取代全页 `useLibraryMovies(1)` 并收拢 `/api/library/movies`；将 `detail` 从 `LibraryPlayerBody` 传给 `MovieInfo`；`MovieHero` 复用 `LibraryMovieBadges`。

### `[RED-008]` [P2] `pan_response.go` 冗余全字段拷贝层与 `sqlite.go` 每次启动无条件扫表清理
- **定位**：`internal/api/pan_response.go:1-97`、`internal/database/sqlite.go:93-136`
- **问题**：
  - `pan_response.go` 为网盘手写了 7 个 DTO 结构体做全字段机械拷贝，而其余 15 个 handler 均直接序列化带 JSON tag 的领域/服务类型。
  - `database/sqlite.go:93-136` 每次启动无论库是否已迁移，均无条件全表扫描 `actor_alias` 做两次 `DELETE` 并开一次写事务检查 3 张表的 `name_zht` 列。
- **解决方案**：
  - 为 `drive`/`pan` 相应响应类型补齐 JSON tag 直接序列化，删除 97 行无谓拷贝层；对一次性历史迁移使用 `PRAGMA user_version` 版本门控，已升级库直接跳过。

---

## 五、过度设计（不必要抽象、接口污染、微文件碎片化）

### `[OVER-001]` [P1] `netx.ThrottleTransport` 叠加与令牌桶等价的滑动窗口，且引入占位与双扣 Bug
- **定位**：`internal/netx/throttle.go:17-42, 121-192`、`internal/netx/window.go:11-49`
- **问题**：
  - `DefaultThrottleOptions` 已配置 `rate.Every(500ms), burst=1`（理论上限即 120/min、7200/hr），再叠加带锁的 `MinuteLimit=120`、`HourLimit=7200` 两个滑动窗口切片纯属多余。
  - 更糟的是，`RoundTrip:122-158` 在 `admit()` 休眠与重试 `sleep()` 期间一直霸占仅 2 个的 `inFlight` 槽位；`admit:164-192` 先扣 `limiter` 并写入 `window.times` 再检查 `retryAfter`，重入循环时会把单次请求**双倍扣费并重复记账**。
- **解决方案**：
  - 移除与 `rate.Limiter` 等价的默认分钟/小时窗口（或按需启用）；将 `inFlight` 槽位获取移入单次 `Base.RoundTrip` 区间，并在通过 `retryAfter` 检查后再记账。

### `[OVER-002]` [P1] `drive.Client` 接口被 115 专属方法污染，`Drive` 结构与登录器双轨冗余
- **定位**：`internal/drive/drive.go:27-43, 66-81, 149-169`、`internal/drive/login.go:23-193`、`internal/drive/device_login.go:16-212`、`internal/drive/{guangya,pikpak}_login.go`、`internal/guangya/client.go:377-387`、`internal/pikpak/client.go:796-806`
- **问题**：
  - `drive.Client` 强行塞入 115 专属的 `BeginLogin`/`LoginStatus`/`ExchangeToken`，迫使光鸭与 PikPak 实现 6 个永不调用的假方法。
  - `Drive` 同时维护 `providers map[string]Client` 与 3 个具名客户端字段及 3 套登录器；`Close()` 硬编码逐一关闭而非遍历 `providers`。
  - 115 的 `qrLogin` 与光鸭/PikPak 的 `deviceLogin` 双轨演进导致细微语义分叉（`qrLogin.begin` 先发半成品会话致并发 poll 误返 `Expired`、`qrLogin.poll` 不缓存 token 且瞬时错钉死会话、未转换 `ErrUnauthorized` 为 `KindUpstream`）。
- **解决方案**：
  - 将登录能力拆为独立可选接口/统一 `LoginFlow` 适配器，清除 6 个空桩；合并 `qrLogin` 与 `deviceLogin` 为单一 `loginManager`；`Drive` 仅保留 `providers` map 并在 `Close()` 遍历释放。

### `[OVER-003]` [P1] 任务通知链路存在活跃扫描空转 Diff、单一类型守卫与数据源互锁
- **定位**：`web/src/features/tasks/task-notification-diff.ts:43-78`、`web/src/features/tasks/task-notifications.tsx:20-21, 56-57`、`web/src/features/tasks/task-toast.tsx:56-59`、`web/src/api/tasks.ts:77, 121-123`
- **问题**：
  - `notifyScanTask:59` 对活跃任务直接 `return`，但 `diffTaskNotifications` 仍为每个活跃扫描任务拼装全字段进度指纹并在每次 SSE 推送时产出 `notify_scan` 动作供其空转丢弃，`options.waiting` 从未被读取。
  - `task-notifications.tsx:21` 强要求 `tasks.data && activity.data` 同时存在，任一接口首次失败都会卡死另一类通知；`type Task = ScanTask` 只有单一类型却全处调用恒真守卫 `isScanTask`。
- **解决方案**：
  - 扫描任务仅在终态参与通知 diff，删除 `waiting` 字段与活跃态指纹噪音；解除两类数据源互锁；移除冗余 `isScanTask`。

### `[OVER-004]` [P1] 519 行 `SpotlightCard` 与 113 行 `GradualBlur` 高度过度封装且存在许可合规风险
- **定位**：`web/src/components/ui/spotlight-card.tsx:1-519`、`web/src/components/ui/spotlight-card.css:1-53`、`web/src/components/movie/gradual-blur.tsx:1-113`
- **问题**：
  - `SpotlightCard`（572 行代码）仅在两处使用且调用方全部关闭了 `grain=0`、`ambient=false`、`proximity=0`，还内含未使用的 CSS 变量（`--spotlight-card-surface`/`--spotlight-card-shadow`）、硬编码 `#111111`/`#ffffff`（脱离项目语义 token），且文件头声明 `MIT + Commons Clause`（与项目根目录 GPL/开源许可兼容性存在隐患）。
  - `GradualBlur`（113 行支持 4 方向 1–16 层）仅在 `movie-cover-overlay.tsx:30` 单点以固定参数调用，且固定 `height="4rem"` 兜不住多行标题+进度条。
- **解决方案**：
  - 彻底移除 `SpotlightCard` 与 `GradualBlur`，改用 10 行以内的标准 Tailwind 渐变遮罩与语义化 hover 卡片样式（同时消除性能问题 `PERF-016` 与许可证风险）。

### `[OVER-005]` [P2] `useSettingsForm` 静态镜像服务端状态迫使表单引入 `resetToken` 强制 remount
- **定位**：`web/src/features/settings/use-settings-form.ts:5-21`、`web/src/features/settings/{emby,network,javdb}-section.tsx`
- **问题**：
  - `useSettingsForm` 用 `useState(initial)` 静态拷贝服务端 `config`，之后无法响应后续 `config` 更新，迫使 3 个设置页各自维护 `resetToken` 并在保存后通过 `key={resetToken}` 销毁重建整个表单 DOM，既丢焦点又高度依赖 `setQueryData` 与 `resetToken` 的严格同步时序。
- **解决方案**：
  - 去掉 `resetToken`，在 hook 内部维护 `draft: Partial<Form>` 与最新 `initial` 合并（`const form = { ...initial, ...draft }`），保存成功只需 `setDraft({})`。

### `[OVER-006]` [P2] 前后端过度拆分微包/单函数文件与无意义薄壳转发
- **定位与问题**：
  - 后端：`internal/datex/datex.go`（24 行，重复定义标准库 `time.DateOnly`）、`internal/sizex/sizex.go`（38 行）、`internal/actors/actorid.go`（18 行单行转发）、`internal/library/scrape/canonical_export.go`（20 行）、`internal/database/{scope,movie_actor_index,task_indexes}.go`（各 12–15 行）、`internal/tasks/service.go`（11 个纯透传 `Bus` 方法）、`internal/api/jwt.go:17-22,64-72`（`jwtClaims` 仅在 `RegisteredClaims` 间来回拷贝且返回值被丢弃）、`internal/javdb/web.go:480-494`（7 个 `htmlx` 单行包装壳）
  - 前端：`web/src/lib/math.ts`（4 行 `clamp` 且 `spotlight-card`/`gradual-blur` 未复用）、`web/src/features/movies/types.ts`（3 行）、`web/src/features/history/search.ts`（8 行）、`web/src/features/actors/actor-grid-layout.tsx`（9 行）、`web/src/features/discover/{movie-grid,category-params,browse-params,common-filter-select,category-content}.ts(x)`（13–33 行单用文件）、`web/src/features/movie-detail/preview-frame.ts`（25 行单用文件）
- **解决方案**：
  - 合并同域微小文件（如 `canonical_export.go` 并入 `export.go`、`database` 索引合并为 `indexes.go`、`datex` 改用标准库 `time.DateOnly`）；`tasks.Service` 内嵌 `*Bus`；`jwt.go` 直接用 `jwt.RegisteredClaims`；前端收敛仅单点使用的碎片文件并抽取共享 `validatePageSearch`。

### `[OVER-007]` [P2] `monitor` 持有早已无用的下载偏好配置，迫使 `offline` 跨包匿名反序列化同一设置键
- **定位**：`internal/monitor/service.go:21, 30-63, 127-129, 149-178`、`internal/offline/config.go:11-26`
- **问题**：
  - `monitor` 已不触发任何离线下载（包内零引用 `Preferences`/`Download`），却仍托管该配置定义与保存；`offline` 为避循环依赖只能重新定义匿名结构体暗中反序列化 `"subscription.config"`，且读错行为分裂（`monitor` 静默降级默认，`offline` 直接阻断全站离线功能）。
- **解决方案**：
  - 将下载/磁力偏好配置读写收口到共享设置模块（如 `domain/download` + 统一 loader），`monitor` 仅管理巡检时间，`offline` 与 API 复用同一类型与校验。

---

## 六、过度兜底（吞错、宽泛降级、僵尸重试与错误归并）

### `[FALL-001]` [P0] 存储源加载失败时 `sources.data ?? []` 静默兜底并放行「添加源」，保存后清空全部已有源
- **定位**：`web/src/features/sources/sources-section.tsx:93-103, 136-143`（`SourcesSection`、`submit`）
- **问题**：
  - 「添加源」按钮未在 `sources.isPending || sources.isError` 时禁用；`submit` 用 `const list = sources.data ?? []` 静默兜底为空数组后直接 `persist([...list, newSource])` 全量覆写提交，导致用户在接口失败/加载中点添加并保存时**直接清空此前全部存储源与网盘绑定**。
- **解决方案**：
  - 当 `sources.isPending || sources.isError || !sources.data` 时禁用「添加源」按钮，并在 `submit`/`remove`/`bindAccount` 入口显式 `if (!sources.data) return` 防护。

### `[FALL-002]` [P0] `offline.addForAccount` 对不可重试错误一律无限退避重试，制造僵尸任务并锁死取消 10 分钟
- **定位**：`internal/offline/add.go:127-146`、`internal/offline/recovery.go:213-236`、`internal/offline/control.go:240-245`
- **问题**：
  - `addForAccount` 在远端提交前先落库 `Status=Running` + `SubmissionStarted=true`；一旦 `submit` 返回永久业务错（`KindInvalid` 无效磁力、`KindConflict` 目录冲突、空间满等），不区分错误类型直接调 `deferAction` 进入无上限指数退避（每 64 分钟永久重打）。
  - 用户尝试取消该僵尸任务时，因 `SubmissionStarted == true` 且远端无记录，`control.go:240-245` 拒绝强制取消长达 10 分钟（`cancelForceAfter`）。
- **解决方案**：
  - 在 `deferAction` 及 `addForAccount` 失败分支区分确定性错误（`KindInvalid`/`KindConflict`/`KindNotFound`）与可重试错误，并设置重试次数上限（如 5 次），超限或确定性错误直接置 `StatusFailed`（未触达远端的校验失败直接清理草稿行）。

### `[FALL-003]` [P0] `offline` 强制要求 `remote.FileID != ""`，导致 0% 卡死/失败任务的自动换源与清理大面积失效
- **定位**：`internal/offline/control.go:224-235`、`internal/offline/submit.go:76-78`、`internal/offline/service.go:73`
- **问题**：
  - 0% 停滞（`zeroProgressTimeout = 15m`）或直接失败的离线任务在网盘侧尚未生成目录/文件，`remote.FileID` 天然为 `""`。
  - 但 `control.go:225-227` 与 `submit.go:76-78` 均硬性判定 `if remote.FileID == "" { return KindConflict }`，导致自动换源、手动「尝试下一条」及重复磁力清理几乎 100% 触发冲突并进入无限重试。
- **解决方案**：
  - 仅在 `remote.FileID != ""` 时检查 `remoteHasVideo`；当远端状态为失败或 0% 进度且 `remote.FileID == ""` 时，直接跳过视频检查执行 `RemoveOffline`。

### `[FALL-004]` [P0] `offline/projection.go` 查不到 `ScanTaskID` 即 500，与 30 天自动清理任务冲突构成定时瘫痪
- **定位**：`internal/offline/projection.go:239-243`、`internal/app/app.go:54-55, 394-403`
- **问题**：
  - `app.go:54, 395` 每日运行 `maintenance.PruneTasks` 删除超过 30 天的已完成 `Task` 记录；而 `projection.go:239-243` 遇到 `record.ScanTaskID != 0` 却在 `tasks` 表中查不到该任务时直接 `return nil, fmt.Errorf(...)`。
  - **直接后果**：任一离线下载完成满 30 天被清理后，该账号的 `GET /api/offline/tasks`、`ActivityForCode` 以及 `POST /api/discover/movies/:id/offline`（`add.go:104` 依赖投影）将**永久返回 500 彻底瘫痪**。
  - 另：`latestOfflineTasks:287` 按初始 `Hash` 分组而投影输出换源后的 `currentHash`，换源后活动列表会出现重复项，且 `activityFor` 同账号跑两遍全表 `GROUP BY`。
- **解决方案**：
  - `scans[record.ScanTaskID]` 未命中时视为扫描已结束（记录 warn 不再报错）；合并 `activityFor` 冗余查询并对 `ActivityForCode` 批量查询消除多账号 N+1。

### `[FALL-005]` [P1] `metadata.Service.resolve` 全局判定 `authoritative`，将非 FANZA 官方源网络故障伪装为 `NotFound`
- **定位**：`internal/metadata/service.go:125-131, 194-198, 218-235, 265-277`、`internal/metadata/providers/policies.go:12-54`
- **问题**：
  - `policies.go` 仅标 `FANZA`/`JavDB` 为权威源（`Supplemental: false`），所有 FC2/HEYZO/无码官方片商源均标为 `Supplemental: true`；`service.go:125-131` 只看全局是否启用 FANZA/JavDB，不看它们是否支持当前 `code`。
  - 刮削 `FC2-PPV-*`/`HEYZO-*`/无码本地片（无 `JavdbID`）时：若官方片商源全因代理故障报错，错误被归入 `supplementalFailures` 最终误返 `KindNotFound`（后台任务误判永久不存在不再重试，且继续向弱层查询引起错配）；若社区源先返回 6 个基础字段，`194-197` 还会直接 `cancelWork()` 放弃正在拉取中的官方源。
- **解决方案**：
  - 将严格限定片商番号格式的官方源标为 `Supplemental: false`；`resolve` 按**本层实际支持当前 `code`（对 JavDB 需有 `JavdbID`）的权威源**统计 `layerAuthoritative`，无有效权威源参与时 `supplementalFailures` 必须触发 `KindUpstream`。

### `[FALL-006]` [P1] 磁力聚合吞掉全源封禁并缓存 5 分钟空结果，`freejavbt` 绕过超时，`hasHanziWithoutKana` 系统性误标字幕
- **定位**：`internal/magnet/aggregator.go:105-118, 134-164`、`internal/catalogue/magnets.go:55-64`、`internal/freejavbt/client.go:145-171`、`internal/magnet/quality.go:67-70, 109-121`
- **问题**：
  - `ErrBlocked`（CF/403）不计入熔断器，且 `activeSources = len(sources) - skipped - blocked` 在全源被封时等于 0，静默返回空切片和 `err = nil`，并被 `catalogue/magnets.go:56` 缓存 5 分钟。
  - `freejavbt/client.go:149-156` 用同步 `group.Do` + `context.WithoutCancel(ctx)` 无视聚合器 8s 超时，拖长聚合至 15s+。
  - `hasHanziWithoutKana:109-121` 只要标题无假名且含 ≥ 2 个汉字就判定 `HasSubtitle = true`，纯汉字日文片名/演员名均被误判中文字幕（在 `Picker` 中直接加 10000 分并决定强制筛选）。
- **解决方案**：
  - `ErrBlocked` 触发冷却，且全部非跳过源均失败或被封时返回 `KindUpstream`；`freejavbt` 改 `DoChan + select ctx.Done()`；移除或收窄 `hasHanziWithoutKana` 仅匹配明确中文标记或简体特有字。

### `[FALL-007]` [P1] 演员跨语言归并误合未知性别演员、共享 ID 混入姓名索引且 `RebuildIdentities` 吞错
- **定位**：`internal/actors/reconcile.go:35-96, 367-379, 530-565, 607-617, 724-726`
- **问题**：
  - `MergeMovieCrossLanguage:64-95` 仅跳过 `GenderMale`，但约 20 个 provider 写入的性别为空/`unknown`，缺 `femaleCast` 时会把同片 1 名日文女优与 1 名未标性别的男优/欧美演员不可逆地合并为同一人。
  - `newProfileIdentity:561-563` 把 `"r18:12345"` 等共享 ID 直接塞入姓名索引 `entry.index`，进而被当作人名传给 SQL `MatchKeyIn`/`NormalizedIn` 并与人名共用 `owner` map。
  - `reconcile.go:724-726` 静默吞掉 `RebuildIdentities` 中的 reconcile 失败。
- **解决方案**：
  - 仅在有 `femaleCast` 或双侧明确标注 `female` 时执行自动跨语言合并；将 `idKeys` 与姓名索引结构拆分；透传 `RebuildIdentities` 的错误。

### `[FALL-008]` [P1] 本地扫描 NFO/字幕回退漏判单影片目录致平铺目录串写，且吞掉海报读取失败
- **定位**：`internal/library/scan/local.go:138-166, 295-312, 370-381`、`internal/library/scan/local_ingest.go:191, 211`
- **问题**：
  - `findMatchingNFO:308` 与 `findMatchingSubtitles:377` 在精确匹配为空且目录恰好有 1 个 `.nfo`/字幕时直接兜底绑定，**未检查目录是否只含一部影片**（对比云盘 `identity.go:118-136` 严格检查 `!shared`）。平铺目录下其余 N-1 部影片都会被串写同一份错误 NFO/字幕。
  - `local_ingest.go:191, 211` 静默忽略海报读盘和 `images.Restore` 错误，无任何日志。
- **解决方案**：
  - 在处理每个 `dirGroup` 前判断是否仅含单一影片，仅非共享目录启用唯一 NFO/字幕回退；海报读取/解码失败补记 `slog.WarnContext`。

### `[FALL-009]` [P1] 字幕搜索吞掉全部上游错误伪装 `200 []`；多处通知/探测吞错；本地缺文件错报 500
- **定位**：`internal/subtitle/finder.go:51-87`、`internal/subtitle/subtitlecat.go:62-82`、`internal/subtitle/service.go:351`、`internal/api/strm.go:40`、`internal/strm/relay.go:60`、`internal/api/playback.go:170-180`
- **问题**：
  - `Finder.Search` 不返回 `error`，全部字幕源故障时伪装为空切片，且候选番号循环未检查 `ctx.Err()`；`SubtitleCatProvider` 详情页全败同样返回 `nil, nil`。
  - `subtitle.Service.notify`、`api/strm.go:40`（`Probe`）、`strm/relay.go:60`（`MPVTargets`）静默丢弃错误不打日志；`localStreamHandler` 遇到 `os.ErrNotExist` 透出裸错误被映射为 500 而非 404。
- **解决方案**：
  - `Finder.Search` 返回 `([]Candidate, error)`（仅在全源失败时报错）并检查 `ctx.Err()`；补齐各静默吞错点日志；`localStreamHandler` 将 `os.IsNotExist` 映射为 `domain.KindNotFound`。

### `[FALL-010]` [P1] `Drive.Accounts` 吞错并永留 6 小时假连接缓存；光鸭路径与 PikPak 配额降级吞错
- **定位**：`internal/drive/accounts.go:298-352`、`internal/drive/account_ops.go:36-118`、`internal/guangya/client.go:757-760, 978-980, 997-1005`、`internal/pikpak/client.go:478-487`
- **问题**：
  - `Accounts:338-342` 串行直调 `client.Account`（无 401 刷新重试、无 `singleflight`），把临时网络/限流错一律吞成 `Connected: false` 且丢弃 `Directory`；缓存超 6 小时后异步刷新若非 401 失败，陈旧的 `Connected: true` 永不失效，每次请求继续返回假在线并反复起后台 goroutine；且重登漏调 `invalidateAccountStatus`，`statusGeneration` 为全局计数器互相误伤。
  - 光鸭 `nameOf`/`pathFor` 静默吞掉 401/429/`ctx.Canceled`；`vodURL:757` 在 401/429/取消时仍盲发旧路径请求；`pikpak.space:480-486` 兜底返回空配额时 `err = fallbackErr` 把原错误覆盖成 `nil`。
- **解决方案**：
  - `Accounts` 并发复用 `AccountStatusFor`（按 `accountID` `singleflight` 与独立 generation），重登立即失效状态缓存，后台刷新失败记录退避或清陈旧态；
  - `nameOf`/`pathFor`/`vodURL` 透传鉴权/限流/取消错误；修复 `pikpak.space` 空结果覆写原错 Bug。

### `[FALL-011]` [P1] 前端 `movie-detail-cache.ts` 键碰撞将磁力数组伪装成影片详情致渲染崩溃
- **定位**：`web/src/api/keys.ts:28-29`、`web/src/api/movie-detail-cache.ts:8-21, 38-49`、`web/src/api/discover.ts:216-229`、`web/src/api/play.ts:63-70`、`web/index.html:16-22`
- **问题**：
  - `discoverKeys.magnets(id, code)` 为 `['discover', 'movie', id, 'magnets', code]`，命中 `containsMovieCards` 的 `key[1] === 'movie' && key[2] === id`，`cachedCard:18` 直接把 `DiscoverMagnet[]` 数组强转成 `DiscoverMovieDetail` 返回；详情接口失败回退时 `cardToDetail` 展开数组造成缺字段渲染崩溃。
  - 另：`useReleasePlayback` 调不支持 `keepalive` 的 `apiDelete` 并 `.catch(() => {})` 吞错；`index.html:16-22` 读到损坏的 `miyabi-theme`（如 `"{}"`）时原样赋给 `theme` 回退浅色而非 `'system'`。
- **解决方案**：
  - 将 `discoverKeys.magnets` 改为 `['discover', 'magnets', id, code ?? '']` 并在 `cachedCard` 增加 `!Array.isArray(data)` 守卫；为 `apiDelete` 支持 `keepalive`；`index.html` 校验主题值白名单。

---

## 七、流程统一性（端到端核心链路、状态机与基础设施收口）

### `[FLOW-001]` [P0] `/api/image` -> `javdb.FetchMedia` 脱离全站 SSRF 体系；`netx.SafeTransport` 双查 DNS 且代理场景易误拦
- **定位**：`internal/api/discover.go:111-114, 273-286`、`internal/catalogue/service.go:294-300`、`internal/javdb/media.go:20-45`、`internal/netx/ssrf.go:113-141, 182-260, 287-320`
- **问题**：
  - `GET /api/image?url=...` 经 `catalogue.Service.Media` 调用 `javdb.FetchMedia`，后者使用 `netx.NewRestyClient`（非 `NewSafeDownloadClient`）且仅检查 `parsed.Scheme == "https" && parsed.Host != ""`，无任何域名白名单或私网 IP 拦截，构成任意 HTTPS SSRF（默认未设 `MIYABI_ACCESS_PASSWORD` 时甚至免认证可触发）。
  - 另一方面，`netx.SafeDownload` 先 `ValidateSafeURL`（DNS #1）进 `SafeTransport` 后再查一次 DNS（DNS #2）；在走代理翻墙场景下 `transport.Proxy` 仍用本地 `DefaultResolver` 解析域名，遭 DNS 污染返回保留/回环 IP 时会误拦合法代理请求；且 `DialContext:232-256` 漏 `len(ips) == 0` 保护会返回 `nil, nil`。
- **解决方案**：
  - `javdb/media.go` 切至 `netx.NewSafeDownloadClient` 并加 JavDB 图床域名白名单；
  - `SafeDownload` 仅做 URL 形态校验消除重复 DNS，补 `len(ips) == 0` 报错，并区分可信写死抓取域名与用户可控 URL 的代理 DNS 校验策略。

### `[FLOW-002]` [P0] `Drive.commit` 全局锁契约失效，且 `refreshAccountTokens` 脱离 `Close()` 生命周期
- **定位**：`internal/drive/accounts.go:119-137, 183-248, 362-403`、`internal/drive/account.go:28-45`、`internal/drive/account_session.go:94-130, 233-260`、`internal/drive/media.go:56-92`
- **问题**：
  - `removeAccount`/`saveAccountMount`/`markAccountInvalid` 修改账号与挂载状态时**未获取 `d.commit.Lock`**，无法阻止并发 `sess.Commit` 在断连后写入无主孤儿 `File`/`Movie`。
  - 相反，`acceptLogin:29-42` 在持有全局 `d.commit.Lock` 期间调用 45s 外部 `client.Account`（冻结全进程写库与播放）；`ResolveMedia:59-91` 命中内存缓存后仍进 `singleflight` 并在 L87 调 `sess.WithSource(noop)` 抢占全局写锁。
  - `refreshAccountTokens` 在 `DoChan` 内使用 `context.WithoutCancel` 却未调用 `d.StartWork()` 登记到 `d.work`，`Drive.Close()` 不会等待其结束，进程关闭 DB 后仍会并发写库；`StartAccountRefresh` 缺防重启动保护且不立即巡检临期 token。
- **解决方案**：
  - 将 `d.commit` 细化为按 `accountID` 分片锁并覆盖 `removeAccount`/`saveAccountMount`；将 `acceptLogin` 的 `client.Account` 移到锁外；`ResolveMedia` 增加无锁内存缓存快路径（仅核对 `AuthorizationVersion`）；
  - `refreshAccountTokens` 接入 `d.StartWork()`；`StartAccountRefresh` 用 `sync.Once` 守卫并在启动时立即执行一次巡检。

### `[FLOW-003]` [P0] `panKeys.account` 孤儿键致网盘掉线全局失效断链；三网盘登录路由/返回体与缓存刷新不统一
- **定位**：`web/src/api/keys.ts:71-80`、`web/src/api/query-client.ts:21-39`、`web/src/api/library.ts:233-246`、`web/src/api/pan.ts:53-112, 139-200`、`internal/api/router.go:206-211`
- **问题**：
  - 全仓无任何生产 `useQuery` 使用 `panKeys.account`（`['pan', 'account']`），实际键为 `panKeys.accounts` 与 6 小时缓存的 `panKeys.accountStatus(id)`。发生 `PAN_UNAUTHORIZED`/`PAN_DIRECTORY_REQUIRED`/`PAN_SOURCE_CHANGED` 时，`query-client.ts:28-35` 以 `exact: true` 失效孤儿键命中 **0 条缓存**，UI 持续显示过期状态；`library.ts:234` 读取 `panKeys.account` 恒为 `undefined` 令扫描任务源校验退化为死代码。
  - 路由与返回体割裂：115 走 `/pan/login` 返 `qr_code`，光鸭走 `/pan/guangya/login` 返 `qr_code_url`，PikPak 走 `/pan/pikpak/login` 返 `qr_code_url`；且 `pan.ts` 全部直调 `queryClient.invalidateQueries` 而绕过统一的 `refreshQueries`。
- **解决方案**：
  - 删除 `panKeys.account`；`refreshPanState` 改为前缀失效 `panKeys.accounts`（`exact: false`），清理 `library.ts:234` 死守卫；统一网盘登录路由为 `/api/pan/:provider/login` 并统一返回 `qr_code_url`，所有失效统一经 `refreshQueries`。

### `[FLOW-004]` [P1] 后端四条外部抓取链路基础设施完全割裂，`MinNano` 挂起可永久死锁 `getMu`
- **定位**：`internal/actors/minnano.go:28-38, 93-159`、`internal/actors/avleague.go:88-229`、`internal/javdb/{web.go:40-79, account.go:206-247}`、`internal/javbus/client.go:258-302`、`internal/magnetsearch/client.go:113-145`、`internal/metadata/providers/http.go:58-167`、`internal/catalogue/{service.go:103-108, cache.go:157-173}`
- **问题**：
  - `MinNano` 独立引入第三套 HTTP 栈（`cloudscraper`），无超时、无限流、无冷却；`minnano.go:124-158` 持 `getMu` 启动不可取消子协程，一旦挂起触发 `ctx.Done()`，泄漏子协程永久霸占 `getMu` 死锁后续全部查找；代理切换未关闭旧客户端。
  - `javdb` 内部 `fetchWebHTML`/`postForm` 绕过 `waitRequest` 冷却；`providers/http.go` 未识别 Cloudflare 挑战页（200 CF 页被误写 10 分钟负缓存）、发空 `Cookie:` 头、外部手动限流架空 `PoliteClient.Limiter`；`AVLeague` 遇代理 403 设 `directOnly=true` 后永不随代理变更重置且手写缺 HTTP-date 的 Retry-After。
  - Body 限长语义漂移（`PoliteClient`/`javdb` 溢出错，而 `javbus`/`magnetsearch`/`minnano`/`actors/images` 用 `LimitReader` 静默截断，图片会落盘损坏文件）；`catalogue/cache.go` `invalidate`/`reset` 未取消在途加载，`catalogue.New` 后期失败漏关 `javdb.Client`；`app.go:137-152` 失败路径漏关已建磁力客户端。
- **解决方案**：
  - 统一收口为两套底层抓取客户端（`SafeTransport` 普通版 + `ProxiedFingerprintClient` 指纹版），集中提供代理热更新、统一 UA、`MaxBody+1` 防截断、CF 识别与共享冷却；`MinNano` 加显式超时并改 `syncx.ContextLock`（或迁至统一指纹客户端）；`javdb` 全接口走 `waitRequest`；修复 `cache.go` 取消与 `New()` 失败清理。

### `[FLOW-005]` [P1] 本地扫描 vs 云盘扫描流程割裂（重建忽略本地、缺 100MB 阈值、本地海报被重裁、本地演员重复建行）
- **定位**：`internal/library/library.go:220-275`、`internal/library/scan/local.go:88-125, 290-293, 327-365`、`internal/library/scrape/artwork.go:53-61`、`internal/library/scrape/mapping.go:89-95, 121-152`
- **问题**：
  - `StartRebuild` 调用 `enqueueAllScans(ctx, true)`，但本地源（`library.go:239`）调用的 `startLocalSourceScan(..., false)`（第 4 参为 `incremental`）与 `EnqueueScanMode` 根本未接收 `rebuild` 参数，导致重建指令对本地源完全失效。
  - 本地扫描缺少 `domain.MinVideoSize`（100MB）过滤导致预告片入库、过滤前全量 `d.Info()`、缺暂停检查与中途进度更新；`isImageFile` 收集 `.jpeg`/`.webp` 但 `findMatchingArtwork` 只认 `.jpg`/`.png`。
  - 本地导入影片 `SelectedImage.Role == ""`、`PosterVersion == 0`，后续非重建再导出会命中 `RecropPoster` 把本地海报覆写成 fanart 裁剪图；`SaveMovieMetadata` 仅认严格 `DateOnly` 且无 ID 的本地 NFO 演员用 `code:index` 当 `source_id`，导致同一演员在 N 部本地片中生成 N 条重复 `actors` 行且 N+1 逐条写库。
- **解决方案**：
  - 本地扫描透传 `rebuild`、校验 `MinVideoSize`、仅对媒体文件 `d.Info()` 并周期执行 `Checkpoint`/`ReportScan`、对齐图片扩展名；
  - `RecropPoster` 仅在 `Role == "cover"` 时执行；`SaveMovieMetadata` 宽松解析日期，本地 NFO 演员以规范化姓名作 `source_id` 并批量化写入。

### `[FLOW-006]` [P1] 导出、清理与字幕联动闭环断裂（带字幕影片清理残留、删字幕先删文件后删 DB）
- **定位**：`internal/export/cleanup.go:12-45, 79-112`、`internal/export/media.go:106`、`internal/library/scrape/rename_export.go:19-52`、`internal/subtitle/service.go:254-265`
- **问题**：
  - `export.RemoveMovieExport` 的 `generatedExportName` 不认识己方导出的 `<stem>.*.srt/ass/ssa/vtt` 字幕，凡含导出字幕的影片删片或改番号重导出时 `allRecognized` 为 `false`，导致封面、字幕与目录全部残留；且 L79-86 对 `poster.jpg`/`fanart.jpg` 调 `hasMiyabiMarker` 先把整张图片读入内存再命中 `default` 丢弃。
  - `export/media.go:106` 删旧 `.strm` 大小写敏感且不校验 `generatedExportName`/`hasMiyabiMarker`；`rename_export.go` 不删已变空的旧目录也不迁移字幕；`subtitle.Delete:254-265` 先删本地与导出文件最后删 DB，若删 DB 失败会留下 404 且阻断重传（409）的孤儿 DB 行并误发 Emby 通知。
- **解决方案**：
  - `hasMiyabiMarker` 先按扩展名过滤避免读图片；`generatedExportName` 统一识别导出字幕并在改番号/删片时联动清理/迁移与回收空目录；`media.go:106` 复用安全校验；`subtitle.Delete` 改为先删 DB 再删磁盘文件并仅在成功后发通知。

### `[FLOW-007]` [P1] 播放与 STRM 中继链路分裂（缺文件夹/空 `PickCode`/空流校验、`HEAD` 双查库、路径拼装 4 处分散）
- **定位**：`internal/strm/relay.go:35-72, 92-124`、`internal/api/strm.go:34-55`、`internal/api/mpv_link.go:25-30`、`internal/export/export.go:48-55`、`internal/playback/files.go:53-104, 496`
- **问题**：
  - `playback.openFileRecord` 支持 `IsFolder` 展开、空 `PickCode` 回源 `sess.Info` 与视频校验，而 `strm.Relay` 完全缺失；且 `relay.go:44-47` 当 `DownloadURL` 与 `Streams` 均为空时返回空串无错误，`strmStreamHandler` 发出非法 `302 Location: ""`。
  - `HEAD /api/strm/play/:fileID` 先 `StreamURL` 后 `Probe` 查两次 `File` 表；`/api/strm/play/`、`/api/play-local/`、`?token=` 拼装散落在 `export`、`strm`（服务层越界硬编码 HTTP 路径）、`api`、`playback` 四处。
- **解决方案**：
  - `strm.Relay` 复用/对齐媒体记录解析并对空流返明确错误；合并 `HEAD` 解析消除二次查库；将 HTTP URL 拼装统一收口回 `api`/`export.STRMPlayPath`。

### `[FLOW-008]` [P1] 任务重试、限流退避与全栈缓存刷新闭环失真
- **定位**：`internal/library/retry.go:17, 47, 54-64`、`internal/domain/retry.go:67-84`、`internal/library/scan/persist.go:173-201`、`internal/library/scrape/scrape.go:278-298`、`internal/library/library.go:330-336`、`internal/library/local.go:104`、`internal/tasks/queue.go:129-136, 176-180`、`web/src/features/tasks/task-events.tsx:59-80, 158, 230-240`、`web/src/api/query-refresh.ts:15-40`
- **问题**：
  - **后端**：`RetryTask:57` 展开 `reused_tasks` 使用事务前陈旧 payload 且漏重置失败子任务对应 `Movie.ScrapeStatus = pending`；`domain.RetryDelay:75-76` 遇 `KindRateLimited` 立即返回 `0, true` 短路丢失 `RetryAfter`；`scan/persist` 用 `if/else if` 处理位掩码吞掉 `ChangeOffline`，而 `scrape/library.Finished` 每次普通刮削又无条件返 `ChangeOffline`（触发前端 2,000 次无效刷新）；本地扫描双次递增 `Library` 版本；`tasks/queue` 未走 `domain.PublicMessage` 落库暴露底层原始错误。
  - **前端**：`task-events.tsx:77` 仅在 2000ms 内发生**第二次** `library` 变更时才置 `actorRefreshPending = true`，**单部影片刮削或单个离线入库永不刷新 `actorKeys.all`**（cleanup 也漏处理）；L158 `JSON.parse` 缺 `try/catch`；`refreshQueries` 按精确 `hashKey` 排队但 `cancelQueries` 按前缀取消，导致 `libraryKeys.all` 与 `libraryKeys.detail(id)` 并发互相取消。
- **解决方案**：
  - `RetryTask` 改用 `current.Payload` 并重置 `ScrapeStatus`；`RetryDelay` 保留 `RetryWait()`/`RetryAfter`；按位掩码发布事件且仅 `OfflineTaskID != 0` 触发 `ChangeOffline`；`tasks/queue` 统一走 `domain.PublicMessage`；前端首次 `library` 变更即标记 `actorRefreshPending`、补 `JSON.parse` 异常捕获并处理 `refreshQueries` 前缀互斥。

### `[FLOW-009]` [P1] 订阅巡检与回填状态机异常推进（部分失败推迟 24h 并提前解锁 Backfill）
- **定位**：`internal/monitor/check.go:217-234, 305-312`、`internal/monitor/backfill.go:68-76, 116`
- **问题**：
  - `checkActor` 新作品写入发生部分失败时，仍执行 `SetNextCheckAt(nextDaily).AddChecks(1).ClearError()`：重试被推迟 24 小时、前端看不到报错，且首次检查尚未建立 `cursor` 却因 `Checks > 0` 提前解锁了本应延后的 `Backfill`；L231/311 错误日志打印演员订阅为空的 `record.Code`。
  - `backfillJavdb:68-76` 对 `len(movies) == 0 && hasMore` 无页数上限保护；`recordBackfillPage` 失败仅 `touchBackfill` 无退避，单待回填演员或全员失败时每分钟热循环重打同一失败页。
- **解决方案**：
  - `len(spawnErrors) > 0` 时改走 `deferCheck`（1 小时重试、记录错误、不推进 `Checks` 与 `cursor`），日志改用 `record.Title`/`TargetID`；`backfillJavdb` 补最大页数上限（如 200）与失败冷却时间。

### `[FLOW-010]` [P1] Emby 通知重试、存储源校验、缓存维护与 Windows 托盘存在耦合阻断与死锁
- **定位**：`internal/emby/notifications.go:75-81, 158-160, 191-209`、`internal/api/movie.go:253-262`、`internal/source/source.go:87-132, 227-250`、`internal/maintenance/service.go:294-308, 354-376`、`internal/tray/tray_windows.go:63-103`
- **问题**：
  - `emby.RetryPending:76` 无条件 `AddRevision(1)`，与在途 `flushNotifications` 冲突致 `finishNotifications`（`RevisionEQ`）删不掉记录而重复投递；积压超 50 条失败时 L158 仍 `defer s.wake()` 绕过退避；`api/movie.go:255` 中 `RetryPending` 报错直接阻断 `POST /api/library/scan`。
  - `source.validate:232-243` 对 `Enabled == false` 的本地盘也执行 `os.Stat`，外接盘/NAS 离线时用户无法停用该源也无法保存其他源修改（且缺 trim 与云盘 `account_id` 去重）。
  - `maintenance.RefreshInfo:294` 漏清 30 分钟 `retainedAt` 导致强刷统计失真；`ClearCache:358-375` 在 `Prune` 完成后仍持 `artwork` 锁跑只读统计。
  - `tray_windows.go:64-102` 若 `ctx` 在 `onReady` 前取消，`serve(ctx)` 从未启动，L102 `<-serveErr` 永久死锁。
- **解决方案**：
  - `RetryPending` 仅更新 `NextAttemptAt` 不增 `Revision`，`flushNotifications` 仅 `err == nil` 满页才 `wake()`，`libraryScanHandler` 对其失败仅记告警；
  - `source.validate` 仅对启用本地源校验路径并去重云盘 `account_id`；`RefreshInfo` 同步清 `retainedAt`，`ClearCache` 提前解锁；`tray_windows` 用原子标志守卫 `serve` 是否启动。

### `[FLOW-011]` [P1] 前端鉴权门禁与异常页恢复闭环不完整
- **定位**：`web/src/routes/__root.tsx:11-28`、`web/src/routes/{index,discover,movies,history,actors.index,actors.$key}.tsx`、`web/src/features/access-gate/access-gate.tsx:11-31`、`web/src/api/auth.ts:31-42`、`web/src/api/client.ts:119` vs `web/src/features/tasks/task-events.tsx:112`、`web/src/router.tsx:8-18`、`web/src/lib/search-schema.ts:3-10`
- **问题**：
  - `AccessGate` 位于组件层而非路由 `beforeLoad`，未登录访问时子路由 `loader`（`/history` 甚至 `await ensureQueryData`）提前触发受保护 API 批量 401，连环触发 `miyabi:unauthorized` 重复请求 `/api/auth/config`。
  - 收到 `miyabi:unauthorized` 时仅 `refetch()` 未立即切锁屏，重登后未清理旧会话遗留错误态/长缓存；`task-events.tsx:112` 对缺失 `code` 的 401 也触发登出，与 `client.ts:119` 严格校验 `code === 'UNAUTHORIZED'` 不一致。
  - `router.tsx` 缺失 `defaultNotFoundComponent`（未知路径露出英文 `"Not Found"`），`defaultErrorComponent` 无重试/返回首页按钮；叠加 `parseSearchPage` 对非法 `?page=` 抛错，用户陷入无法恢复页面。
- **解决方案**：
  - 将鉴权拦截提升至 `__root.tsx` `beforeLoad`；失效时即刻置 `authenticated: false` 并清理业务缓存；统一 401 判定条件；补全中文 404 组件与可恢复错误页，`parseSearchPage` 对非法页码优雅回退 `undefined`。

### `[FLOW-012]` [P1] 网盘扫码登录 -> 选目录 -> 挂载 -> 扫库全链路反馈与状态断裂
- **定位**：`web/src/features/settings/qr-login-dialog.tsx:33, 71-99, 119, 161-175`、`web/src/features/settings/pan-directory-dialog.tsx:40-45, 118`、`web/src/features/sources/sources-section.tsx:294-346`、`internal/pikpak/client.go:927-975`、`internal/drive/account_session.go:221-229`
- **问题**：
  - `qr-login-dialog.tsx:33` 115 设 `deferAuthorized: false` 导致登录瞬间切走组件截断退场动画，且 L79/84 重复失效缓存；后端若返回 `authorized` 但缺 `account_id`，弹窗静默关闭无任何报错；L119 传内联 `onRetry` 进入 `useEffect` 依赖引起反复触发。
  - `PanSourceCard` 扫码、退出、选目录全是无文字无 Tooltip 的裸图标；退登无二次确认与 loading；`status.isError` 网络抖动时仅提供“重新绑定（清空绑定）”而不提供“重试”；挂载目录成功后无提示也无引导扫库。
  - 后端层面：`PikPak` 挂载根目录 `"0"` 时离线任务 `ParentID` 为 `""`/My Pack，而 `account_session.go:221-229` 只给 `ProviderGuangya` 做了空 `DirectoryID` 补填，导致 PikPak 根目录挂载后离线校验误报目录冲突。
- **解决方案**：
  - 统一三网盘 `deferAuthorized: true`、去除重复失效、对空 `account_id` 显式报错、稳定 `onRetry` 引用；补齐卡片 Tooltip、退登确认框、状态错误重试与挂载成功（带扫库快捷入口）提示；后端统一 PikPak 根目录 `"" <-> "0"` 映射并仅在远端 `DirectoryID` 非空且不符时报错。

### `[FLOW-013]` [P1] 播放器进度保存、字幕预览、磁力离线与详情弹窗存在并发竞态与状态残留
- **定位**：`web/src/features/library/player-dialog.tsx:352-357, 404-409, 474-476, 482-489`、`web/src/features/library/subtitle-dialog.tsx:119-126, 189-206, 223-225`、`web/src/features/movie-detail/magnets.tsx:159-170, 194-195, 266`、`web/src/features/movie-detail/dialog.tsx:23-47`、`web/src/features/movie-detail/content.tsx:29, 48-50, 112`
- **问题**：
  - **进度保存竞态与 `pagehide` 丢进度**：`saveInFlight.current === true` 时 `saveProgress` 排队后直接 `return true`，关窗 `.finally(refreshCardBadges)` 在写入完成前提前刷新致徽章滞后；`pagehide` 触发时若恰有非 `keepalive` 心跳在飞，`keepalive: true` 的最终保存被迫排队随页面卸载被浏览器掐断。
  - **字幕预览乱序覆盖**：快速先后预览字幕 A 与 B 不取消旧请求，慢返回的 A 会覆盖 B 的预览内容；下载/删除失败无弹窗内错误提示与已下载去重。
  - **磁力并发重复提交**：每张 `MagnetCard` 各自实例化 `useAddOffline(movieID)`，提交 A 时不禁用 B，可连点并发创建重复任务；「尝试下一条」成功无反馈。
  - **详情弹窗状态残留**：关闭详情仅 `setOpen(false)` 未通过 `onOpenChangeComplete` 清理 `movie`（与播放器/字幕弹窗不统一），点推荐片覆盖无返回栈；`content.tsx:29,48` 在 `detail.data.id` 为空时仍提前发了 `useDiscoverMagnets` 请求，且磁力与离线分别传 `code` 和 `detail.data.id`。
- **解决方案**：
  - `keepalive: true` 绕过 `saveInFlight` 队列直发，普通排队返回可等待 Promise 保证关窗刷新时序；
  - 字幕预览改用 `useQuery(['subtitle-preview', movieID, previewing])` 或递增请求序号防乱序，补齐内联错误；
  - 将 `useAddOffline` 提升至 `MovieMagnets` 互斥禁用，补「尝试下一条」成功提示；详情弹窗在 `onOpenChangeComplete` 清理状态并对齐 `useDiscoverMagnets` 的 `enabled` 与 ID 契约。
