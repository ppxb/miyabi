# 演员资料后台富化与日文名优先 · 实施 Checklist

> 制定日期：2026-11-30
> 范围：`internal/actors`、`internal/app`、`web/src`（演员详情页）
> 状态：已实施（2026-11-30），待子代理 review 与手动验收
> 说明：本清单是方案与步骤；已实施条目在下方补充"改法 / 文件 / 测试 / 遗留"。

---

## 背景与结论

- 当前演员资料只在详情页首访时惰性获取：`enrichIfNeeded` 等 3 秒、后台最多 20 秒（`internal/actors/service.go:1082-1118`），没有批量预取入口。
- 详情请求还同步触发 gfriends 图片持久化（`service.go:436-442`），API 每次再查 100 部影片（`internal/api/actors.go:105-110`）；`enriching` 时前端每 3 秒轮询（`web/src/api/actors.ts:99-101`）。
- 演员 provider（minnano-av / av-league）返回的是日文名（`internal/actors/minnano.go:200`、`avleague.go:120`），但 `applyProfiles` 不写 `profile.Name`（`service.go:1204-1253`），日文名被丢弃。
- 主名规则把"复合名"排在 CJK 之前（`service.go:1527-1541`、`service.go:2258-2272`）：`Roman（日文名）` 这类拼写会选 Roman；只有 Roman 名的 profile 更无法自动纠正。
- 头像来源目前也不能保证"gfriends 优先"：`persistImages` 的跳过条件是"该 profile 有任何图片"（`service.go:2351-2356`），而详情页调用条件是"没有 gfriends 图片"（`service.go:436-438`）。一旦 provider 图片先入库，gfriends 图片永远不会补入；`imageSources` 只要 DB 有任何图片就不再查 gfriends（`service.go:1017-1028`），`FetchAvatar` 的 gfriends 分支于是拿不到图。后台 worker 若先富化、后写 gfriends，会稳定触发这个顺序问题。
- gfriends 只提供头像，图集必须由富化源聚合；当前 `imageSources` 同时服务头像和图集（`FetchImage` 用同一列表，`service.go:904-920`、`1017-1035`），导致 gfriends 图片也混进图集，且头像/图集的来源无法分别控制。
- 富化源目前也没有"头像 / 图集"之分：minnano 的唯一图片是 125×125 头像（`minnano.go:290-314`），av-league 的图片是 `.i-pic-box` 资料图 + `/image/cap_*` 作品截图（`avleague.go:208-237`），但都塞进 `Profile.Images`；头像回退只能拿图集第一张。

## 目标行为

1. 详情页只读数据库，不再发起 provider 网络请求；未富化时立即返回并显示"后台补全中"（前端已有徽章）。
2. 后台低频 worker 主动补全未富化 profile，关注的演员优先；可以慢慢跑，不占扫描 / 刮削队列。
3. canonical 名以日文名为主：日文名（假名或汉字）> 罗马名；同为日文名时当前名 > 曾用名，再比较假名 > 汉字。罗马名一律保留为别名（搜索仍可命中）。已有罗马名 profile 在"重建演员数据"后重新富化时纠正。
4. 头像与图集分开：
   - 头像：gfriends 可用头像 > 富化源的明确头像（当前只有 minnano 的 125×125）> 文字兜底。富化源没有明确头像时，不使用图集图片，也不使用作品刮削头像。
   - 图集：始终由富化源（av-league 的资料写真与作品截图等）聚合；gfriends 不参与，minnano 只提供头像、不提供图集，av-league 只提供图集、不提供头像。
5. 不做历史数据兼容：升级后由用户在设置中执行"重建演员数据"（`web/src/features/settings/media-sync-section.tsx:130`），重建会清空演员档案、别名、图片和关注；之后后台 worker 重新富化，按新规则生成头像、图集和日文名。

---

## 方案 A：后台异步富化

### A1 设计

- 新增 `Service.EnrichPending(ctx) error`：
  - 查询 `ActorProfile`：`enriched_at IS NULL` 且有 source（`actorprofile.HasSourcesWith(actor.HasMovies())`）。
  - 关注演员优先：先取 `Subscription.KindActor` 的 `target_id`（profile id），在这一集合内处理未富化项；其余按 id 升序。
  - 每轮最多 20 个；每个单独 20s 超时（复用 `enrichTimeout`）；单个失败记录日志并继续；单轮总时长上限 5 分钟，超时直接返回，剩余留给下一轮。
  - 直接调用现有 `enrichProfile(ctx, pid, name)`；若它把 pid 合并掉，不影响后续处理。
  - 处理每个 profile 时先 `persistImages`（gfriends 头像，幂等），再调用 `enrichProfile`（资料 + 图集）；把原详情页的图片预取移到这里。
- 周期调度：复用 `tasks.RunPeriodic`（`internal/tasks/periodic.go:9`），例如 `actorEnrichInterval = 2 * time.Minute`；启动方式与 115 离线同步、订阅检查一致（`internal/app/app.go:322-327`）。
  - 不新增任务 Kind、不进入任务页：它是低优先级维护任务，不应占用扫描 / 刮削池。
- 头像与图集规则：
  - 数据模型：`Provider.Profile` 增加 `Avatar string`（明确头像 URL），`Images` 只表示图集。当前 provider 没有这个区分：minnano 的 `Images` 实际是 125×125 头像，av-league 的 `Images` 是 `.i-pic-box` 资料图 + `/image/cap_*` 作品截图。
  - 解析：minnano 把 125×125 图片放进 `Avatar`，`Images` 留空；av-league 把 `.i-pic-box` 第一张放进 `Avatar`，`/image/cap_*`（以及其余 `.i-pic-box`，可选）放进 `Images`。
  - 落库：`mergeProfiles(found)` 按 provider 注册顺序取第一个非空 `Avatar`；`Avatar` → `ActorImage role=avatar`（provider=来源）；各 provider 的 `Images` 合并 → `role=gallery`；按 (provider, url, role) 去重。
  - 头像解析顺序（`FetchAvatar`）：gfriends portrait → provider `role=avatar` → `ErrNotFound`（前端文字兜底）。**不读取 `role=gallery`，也不读取作品刮削头像（`Actor.Avatar` / scraped）。**
  - 图集：`FetchImage` / `Detail.ImageCount` 只取 `role=gallery`；gfriends 不参与；minnano 没有图集，只贡献头像。
  - worker 顺序：先 `profileNames` → `imageRels` → `persistImages`（gfriends），再 `enrichProfile`（资料、avatar、gallery）。
  - `persistImages` 的判重改为"没有 gfriends 图片"（按 `provider = gfriends` 计数），不再用"该 profile 有任何图片"；这样已有 provider 图集的 profile 也能补入 gfriends 头像。
  - 兼容策略：不做历史数据兼容。升级后由用户在设置中执行"重建演员数据"（`RebuildIdentities`，`internal/api/actors.go:26-31` / `web/src/features/settings/media-sync-section.tsx:130`）；重建会清空 profile / alias / image / 演员关注并重新链接身份，之后后台 worker 重新富化，生成新的 `role=avatar` / `role=gallery` 数据。
- 详情改造：
  - 删除 `enrichIfNeeded` 调用（`service.go:443`）与请求内 `persistImages`（`service.go:436-442`）。
  - `Enriching` 改为 `p.EnrichedAt == nil && 有启用的演员来源`（全部来源关闭时不再显示补全中）。
  - 保留 `loadProfile` 二次读取 + `profileByNames` 兜底（worker 可能在请求期间合并 profile）。
  - 无调用后删除 `enriching singleflight.Group` 字段与 `enrichWait` 常量。
- 可选增强（第一版可不做）：`Service` 暴露 wake channel，详情页发现未富化时非阻塞唤醒 worker，让刚打开的演员尽快排队；执行仍由 worker 限速。

### A2 步骤

- [x] A2.1 备份 `internal/actors/service.go`、`internal/app/app.go` 到 `backups/actor-enrich-20261130/`（D1）。
  - 改法：备份整个待改文件集（含 providers、tests、CHECKLIST、前端 api）。
  - 文件：`backups/actor-enrich-20261130/`。
  - 测试：—
  - 遗留：备份目录含 Go 文件，会让根目录 `go build ./...` 报多包；验证改用具体包路径。
- [x] A2.2 `internal/actors/service.go` 新增 `EnrichPending`：关注优先、limit=20、单轮 5 分钟上限；逐项先 `persistImages`（gfriends 头像）再 `enrichProfile`（资料 + 图集）。重建期间取到已被删除的 profile 时按 `ent.IsNotFound` 跳过，下一轮自然重试。
  - 改法：新增 `EnrichPending` / `pendingProfileIDs` / `enrichPendingProfile` / `providerDisplayName`；单轮 `context.WithTimeout(5m)`，每项 1s 间隔；provider 查询优先用库内最强日文拼写（`providerDisplayName`）。全部 provider 关闭时直接返回；队列用 `enrichCursor` 轮转，避免永久失败的档案占满每轮 20 个名额。
  - 文件：`internal/actors/service.go`。
  - 测试：`TestEnrichPendingRecordsAttempts`、`TestEnrichPendingMarksNotFound`、`TestPendingProfileIDsFollowsFirstAndCapsBatch`、`TestPendingProfileIDsRotatesQueue`、`TestPendingProfileIDsRequiresMovieActors`、`TestProviderDisplayNamePrefersJapanese`。
  - 遗留：5 分钟上限未做可注入时长的单测；永久失败档案仍会周期性重试（现为轮转，不再阻塞其它档案）。
- [x] A2.3 `internal/actors/service.go` 改造 `Detail`：移除网络富化与图片预取；`Enriching` 按 `enriched_at` + 来源开关计算；`ImageCount` 改为图集数量（不含 gfriends 头像）；清理不再使用的 singleflight / `enrichWait`。
  - 改法：删除 Detail 内 `persistImages` / `enrichIfNeeded`；新增 `enrichmentAvailable`；`ImageCount = len(gallerySources)`；删除 `enrichWait` 与 `singleflight` 字段/导入。
  - 文件：`internal/actors/service.go`。
  - 测试：`TestDetailDoesNotCallProviders`、`TestPersistGFriendsPortraitsOnce`。
  - 遗留：`Detail.Enriching` 每次读设置；量小，未缓存。
- [x] A2.4 `internal/app/app.go`：`App` 增加 `actors *actors.Service` 字段并在 `New` 赋值；`Run` 中启动 `tasks.RunPeriodic(ctx, a.logger, "actor enrich", actorEnrichInterval, nil, a.actors.EnrichPending)`。
  - 改法：字段名 `actorsSvc`；`actorEnrichInterval = 2 * time.Minute`；`workers.Go` 启动。
  - 文件：`internal/app/app.go`。
  - 测试：`go test ./internal/app` 通过。
  - 遗留：启动即跑第一轮（`RunPeriodic` 语义），重建后无需手动触发。
- [x] A2.5 更新 `internal/actors/service_integration_test.go` 中依赖"详情首访触发富化"的用例；新增用例：
  - 只处理未富化且有 source 的 profile；
  - 关注演员优先；
  - provider not-found 写 `enriched_at`，网络错误不写、下一轮重试；
  - limit 与单轮超时生效；
  - 已富化 profile 不再请求 provider。
  - 改法：删除 `TestDetailEnrichesOnce` / `TestDetailEnrichmentOutlivesTheRequest` / `TestDetailReportsBackgroundEnrichment`；新增上述 worker 用例；原富化合用例改为直接调用 `enrichProfile`。
  - 文件：`internal/actors/service_integration_test.go`。
  - 测试：见 A2.2；limit 由 `TestPendingProfileIDsFollowsFirstAndCapsBatch` 覆盖，单轮超时未直接覆盖（遗留）。
  - 遗留：无。
- [x] A2.6 前端 `web/src/api/actors.ts` 轮询 3s → 10s；确认 `web/src/features/actors/detail-page.tsx:131` 的"后台补全中"徽章在未富化时出现、worker 完成后消失。
  - 改法：`refetchInterval` 改为 10000，并更新注释为后台 worker。
  - 文件：`web/src/api/actors.ts`。
  - 测试：未跑前端测试；徽章逻辑未改。
  - 遗留：需手动验收 A2.7。
- [ ] A2.7 手动验收：冷启动打开未富化演员 → 立即返回、显示徽章；worker 跑一轮后刷新 → 徽章消失且资料出现；详情请求不再等待 3 秒。
  - 状态：未执行（需真实数据与网络）。
- [x] A2.8 `internal/actors/service.go`：修复 `persistImages` 判重为"没有 gfriends 图片"（按 `provider = gfriends` 计数）；worker 固定先写 gfriends 头像再富化。详情页原有调用条件保持 gfriends-only。
  - 改法：`persistImages` 计数加 `actorimage.ProviderEQ("gfriends")`；`enrichPendingProfile` 先 `persistImages` 再 `enrichProfile`。
  - 文件：`internal/actors/service.go`。
  - 测试：`TestPersistGFriendsPortraitsOnce`、`TestEnrichPendingStoresAvatarAndGallery`。
  - 遗留：无。
- [x] A2.9 Provider 层区分头像与图集：
  - `internal/actors/provider.go`：`Profile` 增加 `Avatar string`。
  - `minnano.go`：`minnanoImages` 改为返回头像 URL 并写入 `Avatar`，`Images` 置空；更新 `minnano_test.go`。
  - `avleague.go`：**不提供头像**；`.i-pic-box` 资料写真与 `/image/cap_*` 全部写入 `Images`；更新 `avleague_test.go`。
  - 改法：实站核查（2026-11-30，actress/2715.html）显示 `.i-pic-box` 只有一张 300×400 资料写真（`alt=演员名`），站点 `-s` 变体也是 165×220，没有独立方形头像；因此 `avLeagueAvatar` 已删除，`avLeagueGallery` 去重、上限 20，minnano 只取第一张 125×125 作为 `Avatar`。
  - 文件：`internal/actors/provider.go`、`minnano.go`、`avleague.go`、对应测试。
  - 测试：`TestMinNanoLookupParsesProfile`、`TestAvLeagueGallerySkipsPlaceholderData`、`TestAvLeagueGalleryCollectsProfilePhotoAndWorkCapturesCapped` 通过。
  - 遗留：av-league 演员只有 minnano 命中时才有头像，否则文字兜底；页面结构变化需同步。
- [x] A2.10 落库与读取：
  - `applyProfiles` / `appendProfileImages`：`Avatar` → `role=avatar`，`Images` → `role=gallery`；按 (provider, url, role) 去重。
  - 拆分 `gallerySources`（`role=gallery`，按 position）与 `avatarSources`（gfriends portrait → provider `role=avatar`，DB 缺失时实时 `imageRels` 兜底）。
  - `FetchImage` / `Detail.ImageCount` 用 `gallerySources`；`FetchAvatar` 用 `avatarSources`，移除 gallery 与 scraped 回退。
  - `persistImages` 判重改为"没有 gfriends 图片"（按 `provider = gfriends` 计数）。
  - 改法：各 provider 的 `Avatar` 分别落库（保留来源顺序）；未使用合并后的单个 Avatar，`mergeProfiles` 不合并该字段。
  - 文件：`internal/actors/service.go`。
  - 测试：`TestEnrichMergesProviderFields`、`TestFetchAvatarUsesProviderAvatarWithoutGFriends`、`TestFetchAvatarIgnoresScrapedAndGalleryImages`。
  - 遗留：行为变化——作品刮削头像不再作头像兜底；Emby 同步逻辑未改。
- [x] A2.11 测试 / 验收：
  - gfriends 有头像 + provider 头像/图集存在 → `FetchAvatar` 返回 gfriends；`FetchImage` / `ImageCount` 只含 gallery，不含 gfriends；
  - gfriends 无头像 + provider 有 `role=avatar` → `FetchAvatar` 返回富化源头像，不使用 gallery；
  - gfriends 无头像 + provider 只有 gallery（无 avatar）→ `FetchAvatar` 返回 `ErrNotFound`（文字兜底），不回退 gallery；
  - gfriends 只有 `nowprinting` 占位 → 跳过占位，继续尝试其它 gfriends 图，最终按上述规则回退；
  - 已有 provider 图集时仍能补入 gfriends 头像；
  - 重建演员数据后，新生成的 ActorImage 只包含 `role=avatar` / `role=gallery`，不依赖旧行兼容。
  - 改法 / 测试：上述场景对应 `TestFetchAvatarPrefersGFriendsPortrait`、`TestFetchAvatarUsesProviderAvatarWithoutGFriends`、`TestFetchAvatarIgnoresScrapedAndGalleryImages`、`TestFetchAvatarSkipsGFriendsPlaceholder`、`TestPersistGFriendsPortraitsOnce`、`TestEnrichPendingStoresAvatarAndGallery`；重建后 role 由代码路径保证，未加独立用例。
  - 遗留：`FetchAvatar` 对历史 gfriends gallery 行不做兼容（按约定由"重建演员数据"清理）。

---

## 方案 B：日文名优先

### B1 设计

- 主名选择（LinkProfiles 新建 / 重命名、Reconcile 合并、`newerGroupName`）统一走一个比较器；候选从"entry.primary"扩大到组内名字拼写（括号会拆成主名 + 曾用名），优先级（实施时校正）：
  1. 日文名（含假名或汉字）整体优先于罗马名；即使日文名只出现在括号（former）里，也胜罗马名；
  2. 同为日文名：非 former（当前名）> former；
  3. 同为当前/同为曾用：假名 > 纯汉字；
  4. 拼写数多；
  5. entry id 小。
  - 校正原因：若把"假名 > 汉字"排在"非 former"之前，`汐世（有栖花あか）` 会把已改名的 `有栖花あか` 重新选为 canonical，违背"当前名优先"。假名优势仅在当前/曾用状态相同时生效。
  - `profileIdentity` 的 canonical 候选只取存储名、主名和括号曾用名，**不取 alias 表**：alias 是搜索材料（可能是读音），不应覆盖当前日文艺名；罗马名 profile 的纠正由 `applyProfiles` 直接改名完成。
  - 按你的判断，即使日文名出现在括号里（former），也允许作为 canonical（罗马名只作别名）。
- 富化改名（主要纠错路径）：
  - `applyProfiles` 把 provider 返回的 `Profile.Name` 加入别名候选。
  - 合并后的 provider `Name` 若是日文名、当前 profile 名不是日文，则在**同一事务**内 `SetName` + `SetMatchKey`，旧名作为 alias。
  - 若新 `match_key` 已属于其它 profile：不改名，记录日志，提交后由现有 `mergeAliasCollisions` 合并（避免唯一约束报错打断富化）。
- 不迁移已有数据：
  - 不新增 setting marker，也不在启动时清空 `enriched_at`。
  - 升级后由用户在设置中执行"重建演员数据"；重建会清空 profile / alias / image / 关注，新建的 profile `enriched_at` 为空。
  - 方案 A 的 worker 随后重新富化并改名；罗马名保留为 alias。provider 查不到日文名的 profile 保持当前名（not-found 会写 `enriched_at`，不会反复重试）。

### B2 步骤

- [x] B2.1 抽出共享 `chooseCanonicalName`（或比较器），替换 `chooseActorPrimary`（`service.go:1510`）、`chooseProfilePrimary`（`service.go:2241`）、`moreCurrentActor`（`service.go:1527`）、`moreCurrentProfile`（`service.go:2258`）；候选覆盖组内所有拼写。
  - 改法：新增 `nameCandidate` / `candidatesFromSpellings` / `preferNameCandidate` / `chooseName`，删除两个 `moreCurrent*`；`chooseProfilePrimary` 同时返回保留的 profile 与 canonical 名。
  - 文件：`internal/actors/service.go`。
  - 测试：既有 LinkProfiles / Reconcile / Rebuild 用例全部通过。
  - 遗留：candidate 比较器未被单独单测，靠集成用例覆盖。
- [x] B2.2 增强脚本判断：区分"含假名（强日文）"与"纯汉字（日文汉字 / 中文译名）"；仅用于主名选择与改名，不改变 `NormalizeActorName`（`internal/domain/actorkey.go:11-19`）的匹配行为。
  - 改法：新增 `japaneseNameRank`（假名 2 / 汉字 1 / 其他 0）；`NormalizeActorName` 未动。
  - 文件：`internal/actors/service.go`。
  - 测试：`TestProviderDisplayNamePrefersJapanese` + 名称相关集成用例。
  - 遗留：纯汉字仍无法区分日文汉字与中文译名（`freejavbt` 已被隔离）。
- [x] B2.3 `applyProfiles`：provider `Name` 入别名；日文名提升为 canonical（SetName / SetMatchKey，旧名 alias，match_key 冲突跳过并记录）。
  - 改法：`cur` 只读一次；仅当 `japaneseNameRank(p.Name) > japaneseNameRank(cur.Name)` 时尝试改名；冲突日志 `actor rename target already exists`；旧名入 alias。`applyProfiles` 额外返回 `renameBlocked`，即使本轮没有新增 alias 也会触发 `mergeAliasCollisions`。
  - 文件：`internal/actors/service.go`。
  - 测试：`TestEnrichPromotesJapaneseName`、`TestEnrichMergesAliasCollision`（改名被占用且 alias 已存在的路径）、`TestDetailRefreshesAfterEnrichMerge`。
  - 遗留：改名冲突依赖随后的 `mergeAliasCollisions` 合并，合并失败只报错重试。
- [x] B2.4 校对 `LinkProfiles` / `newerGroupName` 的改名路径使用同一比较器，避免 `Roman（日文名）` 仍保留 Roman 为主名。
  - 改法：`group.primary` 来自新比较器；`newerGroupName` 未改，仍以 `group.primary` 与 stored name 比较，行为随比较器生效。
  - 文件：`internal/actors/service.go`。
  - 测试：`TestLinkProfilesSplitsFormerName`、`TestLinkProfilesRenamesFormerNameProfile`、`TestReconcileIdentitiesMergesLegacyDuplicates`。
  - 遗留：无。
- [x] B2.5 不做历史兼容：不新增迁移 marker，也不清空 `enriched_at`；依赖用户在设置中执行"重建演员数据"（重建后 `enriched_at` 为空），随即由后台 worker 重新富化并按新规则选日文名。
  - 改法：未新增 marker/migration；`RebuildIdentities` 行为未改。
  - 文件：—
  - 测试：`TestRebuildIdentitiesFromExistingActors` 等仍通过。
  - 遗留：未执行重建前，历史 Roman canonical 只在被 worker 重新富化时纠正；若 `enriched_at` 非空则不重跑。
- [x] B2.6 测试：
  - `Roman` + `日文名` 两个来源 → canonical 日文名，Roman 是 alias；
  - 单条 `Roman（日文名）` → canonical 日文名；
  - 富化返回日文名 → profile 改名、match_key 更新、旧名可搜索；
  - 新 match_key 冲突 → 不违反唯一约束，合并后保留一个 profile；
  - Reconcile 不会把日文名改回 Roman；
  - `canonical_actors` 导出名使用日文名；
  - 反向验证：换回旧比较器，上述新测试失败。
  - 实施结果：前 5 项有覆盖（`TestEnrichPromotesJapaneseName`、`TestEnrichMergesAliasCollision`、`TestLinkProfilesSplitsFormerName`、`TestReconcileIdentitiesMergesLegacyDuplicates`）；`canonical_actors` 导出与"换回旧比较器"反向验证未做。
  - 遗留：导出路径需用真实重建数据验收。
- [ ] B2.7 重建验收：执行"重建演员数据"后，后台 worker 重新富化；详情 / 搜索 / NFO 显示日文名，Roman 搜索仍命中。
  - 状态：未执行（需真实数据与网络）。

---

## 测试与验收

- `go test ./internal/actors ./internal/app ./internal/library/scrape ./internal/domain`
- 前端 `npx vitest run`、`npm run typecheck`（若改轮询 / 徽章）
- 验收：
  - 详情首访 P95 不再受 provider 延迟影响；
  - 未富化演员显示"后台补全中"，worker 完成后自动消失；
  - 全库没有 `Roman（日文名）` 继续以 Roman 作为 canonical；
  - 关注演员在新的后台任务中优先被补全；
  - 头像：gfriends 有可用头像时不用富化源头像；gfriends 无头像而富化源有明确头像时用富化源头像；两者都无时文字兜底（即使有图集也不拿来当头像）；
  - 图集：只含富化源聚合图片，不含 gfriends 和富化源头像；
  - 执行"重建演员数据"后，后台 worker 自动重新富化，头像 / 图集 / 日文名全部按新规则生成，不需要额外迁移步骤。

## 风险与遗留

- "gfriends 有可用头像"的轻量判断基于索引里有 rel 且 URL 不含 `nowprinting`；占位图的哈希只能下载后确认。误判时 `FetchAvatar` 运行时会检测占位并继续尝试其它 gfriends 图，之后按"富化源明确头像 → 文字"回退；必要时可在 worker 中对第一张 gfriends 图做一次严格检查（有磁盘缓存）。
- 不再使用作品刮削头像（scraped / `Actor.Avatar`）作为头像回退是行为变化；如果实际仍需要，可在富化源头像之后加回这一级。
- Emby 演员头像同步（`internal/emby/actors.go:241-274`）目前是 gfriends → scraped avatar，与新规则不一致；是否改为 gfriends → 富化源头像 → 跳过需要确认，第一版不动，记为遗留。
- av-league 的 `.i-pic-box` 是 300×400 资料写真，站点没有独立方形头像（`-s` 变体也是 165×220）；已确认不作为头像，只进图集。页面结构变化需要同步调整解析与测试。
- minnano 头像固定 125×125，低分辨率在大尺寸展示时受限。
- 不做兼容：未执行重建前不会生成 `role=avatar`，头像只认 gfriends（无则文字兜底），且历史图集仍可能包含 minnano 头像；设置页的"重建演员数据"已明确说明会清空演员档案、别名、图片和关注。
- 升级库中 `enriched_at` 非空的旧档案不会被 worker 重新富化（`BackfillActorAliases` 的 marker 在旧版本已置位），因此旧档案的日文名提升与 `role=avatar` 补写要等用户执行"重建演员数据"；这是"不做历史兼容"约定的直接结果，不是遗漏。
- 图集改为只取 `role=gallery` 后，gfriends 图片不再出现在图集里（行为变化）。未执行重建前，历史 minnano 头像仍以 gallery 行存在、可能继续出现在图集；重建后按新规则重新生成。
- 图集数量 / 索引语义变化（不含 gfriends 头像）：前端按 `ImageCount` 循环的图集无需改代码，但需回归确认空图集时的展示。
- 头像 URL 有 `Cache-Control: private, max-age=86400`（`internal/api/actors.go:153`），gfriends 头像替换后浏览器可能继续显示旧 provider 头像最多 24 小时。
- 重建演员数据后全部 profile 的 `enriched_at` 为空，worker 会重新富化全库，可能持续数小时（后台限速）。批量参数（20 个 / 2 分钟 / 单轮 5 分钟）先设保守，观察后再调。
- `former` 里的日文名被提升为 canonical，若某来源的括号语义是"旧名"，会显示旧名；Roman 仍是别名可搜索。若需要，可加设置开关回退为"只用当前名"。
- 纯汉字无法区分日文名与中文译名；`freejavbt` 已被 `translationOnlyProviders` 隔离（`service.go:175`），其它中文来源若有译名需要加入同一名单。
- provider 页面结构变化 / 限速：worker 失败只记录，不写 `enriched_at`，下一轮重试；反复失败的 profile 会每轮重试（未做失败退避，作为遗留）。
- worker 与 Emby 演员头像同步（`internal/emby/actors.go:126`）都会访问 gfriends；gfriends 索引有 7 天缓存，可接受。
- 前端轮询未加最大次数：长期无法富化的演员会一直 10s 轮询详情页（用户关闭页面即停止）；如需可加退避。
- worker 的改名与刮削事务内的 `LinkProfiles` 建档案都会写 `match_key`；SQLite 只串行化写入，唯一约束竞争时一方报错（worker 下轮重试，刮削该次失败）。属既有模式的延续，未加全局串行化。
- 不新增任务 Kind，因此后台富化不会出现在任务页；若后续需要进度 / 暂停，再包成任务类型。
- 按 D2，功能完成后调用子代理做只读 review（范围限于交付文件及其直接依赖）。

## 提交信息建议

- `docs(checklist): add background actor enrichment and Japanese-name priority plan`
- 后续实现分开提交：
  - `feat(actors): enrich profiles in a background worker`
  - `feat(actors): prefer Japanese names over romanized spellings`
