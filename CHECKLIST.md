# Miyabi 项目审计清单

- 审计基线：`master @ a8ed6bd`，2026-11-30
- 审计方式：只读审计，未改代码。前端分 2 个范围、后端分 3 个范围并行审阅，每条都附了文件和行号；汇总时又抽查了关键条目。
- 标记说明：
  - `✔已复核`：汇总时又打开源码核对过一遍。
  - `⚠待实测`：结论依赖运行时行为或真实数据，修改前需要先验证。
  - 严重度：**高**＝影响正确性、数据或全局性能；**中**＝明显的浪费、不一致或隐患；**低**＝清理类、一致性类。
- 行号以基线 commit 为准，代码改动后可能偏移。

---

## 0. 优先处理（Top 15）

| 序 | ID | 严重度 | 一句话 |
|---|---|---|---|
| 1 | BE-L-01 | 高 | reconcile 在全局 commit 锁下执行长 I/O 和整库长事务，会冻结所有账号的写入与任务认领 |
| 2 | BE-L-03 | 高 | 演员订阅 spawn 失败后游标照样推进，失败的作品永久丢失 |
| 3 | BE-L-02 | 高 | 事务提交后清理失败会让任务误判为失败，重试时直接跳过，Emby 目录变孤儿 |
| 4 | BE-L-04 | 高 | tasks 表从不清理，且多处按 JSON payload 查询，耗时随历史线性增长 |
| 5 | BE-S-01 | 中高 | 影片合并与演员管线的身份键不一致，没用上 DMM 共享 id，同一演员重复出现 |
| 6 | BE-S-12 | 高 | 定向别名合并每次都全表扫描全部演员档案，回填期间为 O(N²) |
| 7 | BE-S-10 | 中高 | av-league 冷却期间，minnano 对同一批档案每 2 分钟重复查询和写入 |
| 8 | FE-P-01 | 高 | 全局搜索把所有分页拉完并全量渲染，叠加逐项 blur 的滚动特效 |
| 9 | FE-P-02 | 高 | 封面模糊背景用 CSS background-image，使 `loading="lazy"` 失效，首屏请求全部封面 |
| 10 | FE-Q-01 | 高 | 关闭播放器时，进度保存与列表刷新之间有竞态，"正在观看"显示旧进度 |
| 11 | BE-I-01 | 中 | JWT 密钥和 STRM token 只由访问密码派生，.strm 文件泄露即可离线暴力破解密码 |
| 12 | BE-I-02 | 中 | 全局没有请求体大小限制，未鉴权的登录接口可被超大 JSON 撑爆内存 |
| 13 | BE-I-03 | 中 | `main` 不打印 `run()` 返回的错误，配置错误时静默 `exit 1` |
| 14 | BE-L-05 | 中 | tasks 池遇到未注册的任务类型时取消整个 errgroup，整池停摆，重启后复现 |
| 15 | BE-I-28 | 中 | backups/ 下的 .go 文件被纳入主模块，参与 `go build/vet/test ./...`；Docker 构建上下文也会带上它 |

---

## 1. 后端

### 1.1 影片削刮与演员削刮的数据合并（BE-S）

#### 合并设计评估

**影片侧**（`internal/metadata/service.go:137-240`、`merge.go:14-157`）
- 按 `codeid.Layers` 逐层处理：完整番号 → 去后缀等弱化身份。
- 每层并发请求全部启用且 `Supports` 的来源（共注册 26 个，普通有码番号约命中 10 个以上），等全部返回后再合并。
- 合并规则：
  - 单值字段按来源顺序取第一个非空值，FANZA 固定排第一。
  - Plot 字段中 JavDB 只做兜底。
  - 演员、标签取并集，去重键为 `lower(trim(name))`。
  - 只要 avwho 有女优表，就用它过滤演员。
- 缓存与并发：`MetadataCache` 正缓存 7 天、负缓存 10 分钟，singleflight 加全局并发上限 8。

**演员侧**
- `SaveMovieMetadata` 按 (provider, source_id) upsert Actor，再由 `LinkProfiles` 按名字、别名或 DMM 共享 id 挂到 ActorProfile。
- 之后 `MergeMovieCrossLanguage` 按"单个日文名 + 单个拉丁名"的启发式合并档案。
- 后台 `EnrichPending` 依次查询 av-league 和 minnano；补到新别名后会触发全表 reconcile。

**主要问题**
1. 两条管线的身份键不一致：影片侧用 lower/trim，演员侧用去空白的 `NormalizeActorName` 加 DMM id。只能靠事后启发式合并和导出时的 `canonicalActors` 补救。
2. 合并时为了拿到头像，会替换演员的 provider/ID，可能丢掉 DMM id。
3. avwho 的权威过滤规范化太弱，而且会顺带删掉男优。同一部片的输出取决于 avwho 当时是否可用。
4. 多语言标签直接取并集，同义标签重复。
5. 全量扇出并等待全部返回。封面阶段对所有候选逐个完整下载并解码。
6. 身份冲突只比较番号，D2Pass 系厂牌共用 `MMDDYY-NNN` 格式，有误合并风险。

#### 业务流程与合并正确性

- [x] **BE-S-01｜中高｜身份匹配一致性** 影片合并的演员去重键与演员管线不一致，没用上 DMM 共享 id
  - **已处理（2026-11-30）**：没有照原建议在合并阶段按 DMM id 折叠。原因是那样会导致这部片不再写入 r18dev 演员行，演员档案就拿不到拉丁名别名（`LinkProfiles` 靠这一行做 DMM id 桥接）。实际做法如下：
    - `merge.go` 和 `confirmedActors` 的演员去重键统一改为 `domain.NormalizeActorName`。
    - 媒体库详情接口改用 `actors.CanonicalActors`，按档案折叠演员，和 Emby 导出同一口径。该函数从 `library/scrape` 移到了 `internal/actors`，以满足 `app/deps_test.go` 的依赖规则。
    - `catalogue.actorPredicate` 增加"同档案的其他来源行"匹配，避免详情折叠后"同演员作品"推荐变少。
    - 新增 4 个测试。
  - 后续：同一部片里日文名、拉丁名两条记录仍会写入 NFO 元数据（展示层已去重）。如果以后要在合并阶段折叠，需要先给 `domain.Actor` 增加"被折叠身份"字段。
  - 位置：`internal/metadata/merge.go:101-105`、`internal/metadata/service.go:257-271`、`internal/metadata/providers/r18.go:115-118`、`internal/domain/actorkey.go:11-19`
  - 问题：合并时去重键为 `"name:"+lower(trim)`，演员侧用 `NormalizeActorName`（去掉全部空白）；FANZA 与 r18dev 共享的 DMM id 在合并时没有使用。同一演员在 NFO 中会出现日文名、拉丁名各一条。
  - 依据：`key := "name:" + strings.ToLower(strings.TrimSpace(person.Name))` ✔已复核
  - 建议：去重键优先用共享 id 命名空间（如 `dmm:<id>`），否则用 `domain.NormalizeActorName`。把 `actorIDNamespaces` 和 `sharedActorID` 下沉到 domain 两边共用；`confirmedActors` 同步改用同一规范化。

- [x] **BE-S-02｜中｜数据合并** 为了头像替换已合并演员的 Provider/ID
  - 位置：`internal/metadata/merge.go:106-115`
  - 问题：已有条目没有头像时，会把 Provider/ID 整体换成提供头像的来源。FANZA 的 DMM id 可能被 javbooks/javbus 的 id 顶掉，而 `sharedActorID`（`actors/actorid.go:12-15`）和关注匹配（`actors/service.go:312-316` 中的 `fanza\x00`）都依赖它。`FieldSources["actors"]` 也会被改写。
  - 依据：`existing.Avatar = person.Avatar; existing.Provider = person.Provider; existing.ID = person.ID` ✔已复核
  - 建议：保留首个来源的身份，给 `domain.Actor` 新增 `AvatarProvider` 字段，下载头像时按它路由。
  - 已处理（2026-11-30）：已合并演员携带 FANZA/r18dev 的数字 DMM id（非男优）时，不再为了头像替换身份，也不借用其他来源的头像；其余情况保持原行为（头像与身份一起换源，保证下载路由正确）。判定规则从 `actors/actorid.go` 下沉为 `domain.SharedActorID`，merge 与 actors 共用。新增 2 个测试。
  - 取舍：FANZA 本身没给头像时，这部影片的合并结果不再带 javbus/avmoo 的头像。Emby（`emby/actors.go:258-268`）仍会按名字从库里其他同名、带头像的行补头像。若之后要两者兼得，仍按原建议新增 `AvatarProvider` 字段。

- [x] **BE-S-03｜中｜业务不一致** avwho 有结果时男优被整体丢弃，名字差一个空格也会误删
  - 位置：`internal/metadata/service.go:214-218`、`:257-271`、`providers/avwho.go:138-144`、`providers/fanza.go:287-289`
  - 问题：`confirmedActors` 只保留 avwho 女优表中的名字，FANZA 解析出的男优（Histrions）被全部删除；avwho 超时或缺失时又会保留。匹配只做 lower/trim。
  - 依据：`merged.Detail.Actors = confirmedActors(merged.Detail.Actors, femaleCast)` ✔已复核
  - 建议：过滤只作用于 `Gender != "male"` 的演员，匹配改用 `NormalizeActorName`。
  - 已处理（2026-11-30）：项目不维护男优，改为在合并阶段统一丢弃 `Gender == "male"` 的演员（`merge.go:102-106`），有无 avwho 结果时演员表一致；名字空白差异已在 BE-S-01 用 `NormalizeActorName` 修好。`domain.SharedActorID` 相应去掉性别参数，男优排除留在 `actors.sharedActorID`。
  - 范围与已知缺口：只有 FANZA（Histrions）与 JavDB API 会标出 male；JavDB Web 回退只标 `actor-female`（`javdb/web.go:265-269`），其余为 unknown，javbus/r18dev/avmoo 也不给性别，这些男优无法识别。本地 NFO 导入绕过 merge（`library/local_ingest.go` → `scrape/mapping.go:123-137`），sidecar 里带 `<gender>male</gender>` 的演员照旧入库。已写入的 NFO 与 actor 表中的男优不会自动清理，重新刮削后才消失。

- [x] **BE-S-04｜中｜数据合并** 标签跨语言直接取并集
  - 位置：`internal/metadata/merge.go:136-149`
  - 问题：FANZA（日文）、JavBus（繁中）、r18dev（英文）、avwho 等来源的标签只按字面去重，同义标签会在 NFO 和 Tag 表中堆积。
  - 建议：指定 1-2 个标签权威源（如 FANZA + JavDB 的 `NameZHT`），其他来源只在权威源为空时补充。
  - 已处理（2026-11-30）：改为权威源优先。标签只取合并顺序中第一个有标签的来源（顺序即来源优先级：FANZA > avwho > JavDB > 其他），其余来源只在它没有标签时补充，不再跨来源取并集（`merge.go` 标签段）。新增 2 个测试。
  - 影响：一部影片只保留一个来源的标签，低优先级来源独有的标签不再补充，同一标签的多语言重复消失；JavDB/JavBus 作为首选或补充源时仍会带来中文标签，这是保留中文来源的取舍。没人使用的 `NameZHT` 字段已整条删除（domain、nfo、ent schema、mapping、detail、javdb、avmoo、前端类型），启动时丢弃遗留的 `tags.name_zht` 列。

- [ ] **BE-S-05｜中｜冲突处理｜⚠待实测** D2Pass 系厂牌同号可能被拼成一部片
  - 位置：`providers/caribbeancom.go:34`、`providers/onepondo.go:27-30`、`providers/pacopacomama.go:33`、`providers/muramura.go:25`、`metadata/service.go:197-203`
  - 问题：这四家都对 `\d{6}[-_]\d{3}` 返回支持，而冲突检测只比较番号是否等价，可能出现标题取 A 厂、演员取 B 厂的混合结果。
  - 建议：同一层有两个以上官方厂牌源同时命中时判为 `KindConflict`，或者要求文件名带厂牌前缀。需要先用真实同号样本确认。

- [x] **BE-S-06｜中｜错误分类** 次要来源的网络故障会把"查不到"报成"上游失败"
  - 位置：`internal/metadata/service.go:189-193`、`:230-252`、`:391-393`
  - 问题：只有 javdb、avwho 被视为补充源。jav321、avmoo 等任一来源网络失败都会把 `layerFailure` 置为 true，阻止降层，最后返回 `KindUpstream`（提示"检查网络和代理"）。标题为空等解析问题也被算作网络故障。
  - 依据：`if item.id != "avwho" { layerFailure = true }`
  - 建议：给 `Source` 增加 `Authoritative()`（或白名单），只有权威源失败才阻断降层；结果不完整时按 NotFound 处理。
  - 已处理（2026-11-30）：新增 `authoritativeSource`，只认 FANZA、JavDB。只有它们的故障会置 `layerFailure`、阻断降层并最终报 `KindUpstream`；avwho、jav321、avmoo、javbus、javbooks、r18dev 和各厂牌站的故障只记一条 warn 日志，按未命中处理。`onlySupplemental` 与 `answered` 随之删除。
  - 结果不完整或不匹配（标题为空、番号不等价）不再算网络故障：记 warn 后按 `NotFound` 返回，且不写缓存，修好解析后立即生效。
  - 行为变化：JavDB 故障现在报"上游失败"（之前当补充源、返回未找到）；只有品牌站的影片在其站点故障时变成"未找到"、不提示重试。新增 3 个测试，调整 3 个测试。
  - review 补修（2026-11-30）：没有启用任何权威源时，补充源的整体故障仍按 `KindUpstream` 返回并保留重试，而不是误报未找到；新增 1 个测试。

- [x] **BE-S-07｜中｜身份合并正确性** 跨语言合并在没有 femaleCast 时不判断性别
  - 位置：`internal/actors/service.go:637-656`
  - 问题：只有 `len(verified) > 0` 时才跳过男优。avwho 无结果且影片为"一名日文女优 + 一名拉丁名男优"时，两人的档案会被错误合并。合并不可逆，会删除档案并迁移关注。
  - 已处理（2026-11-30）：男优过滤改为无条件——`MergeMovieCrossLanguage` 遍历演员时先跳过 `Gender == male`（`actors/service.go` 循环入口），日文、拉丁两个分支都覆盖，不论 avwho 是否给了名单。新增 1 个测试。
  - 残留：只有 FANZA、JavDB 标注 male，javbus、javbooks、avmoo 等来源的演员性别是空（入库为 unknown），这类男优仍无法识别；本地 NFO 导入也保留性别字段，导入数据同样受保护。
  - 未做：建议里"优先用 DMM 共享 id 合并"没有实现，`MergeMovieCrossLanguage` 仍按名字脚本启发式判断；需要时再单独处理。
  - 依据：`if len(verified) > 0 && r.Gender == actor.GenderMale { continue }`
  - 建议：两侧都无条件跳过 `GenderMale`；优先用 DMM 共享 id 合并（见 BE-S-01），启发式降为最后手段。

- [x] **BE-S-08｜低中｜数据丢失** Actor upsert 用空值覆盖已有头像
  - 位置：`internal/library/scrape/mapping.go:135-140`
  - 问题：`SetAvatar(person.Thumb)` 加上 `UpdateNewValues()`，如果本次来源没给头像，会把已有头像清成 `""`。Emby 的 `findAvatar` 依赖 `actor.AvatarNEQ("")`（`emby/actors.go:258`）。
  - 依据：`.SetGender(gender).SetAvatar(person.Thumb)` + `OnConflictColumns(...).UpdateNewValues()` ✔已复核
  - 建议：只在值非空时设置；冲突更新时用 `Update(func(u){...})` 只更新非空列。
  - 已处理（2026-11-30）：演员写入改为逐行 upsert，冲突时只更新本次提供的字段——`name` 照旧更新，`avatar` 仅在非空时更新，`gender` 仅在 female/male 时更新（空或 unknown 不覆盖）。同一问题也让性别被降级成 unknown，会削弱 `SharedActorID` 与 BE-S-07 的男优排除，这次一并修好。新增 1 个测试。
  - 未动：下方标签 upsert 仍是 `UpdateNewValues()`，`category_id` 理论上也会被空值覆盖；影响小，暂未处理。
  - review 补修（2026-11-30）：冲突更新的回调补上 `UpdateUpdatedAt()`，重刮后演员行的更新时间不再停留在首次插入时间。

- [x] **BE-S-09｜中｜头像优先级** UI 与 Emby 选头像的逻辑不一致
  - 位置：`internal/actors/service.go:975-1017` 对比 `internal/emby/actors.go:241-275`
  - 问题：UI 取档案所有拼写下的 gfriends 头像（过滤占位图），再取 av-league/minnano，不用影片抓到的头像。Emby 只按单个名字取 gfriends 第一张（不过滤占位图），再取影片头像。两边可能显示不同头像，Emby 还可能拿到 "Now Printing" 占位图。
  - 建议：Emby 侧改为调用 `actors.Service.FetchAvatar(profileID)`（导出时 `canonicalActors` 已经有 profile id），统一成一条优先级链。
  - 已处理（2026-11-30）：Emby 同步改为优先走 App 的头像链。`emby` 定义 `AvatarResolver` 接口，`actors.Service` 新增 `Avatar(ctx, pid)`（包装 `FetchAvatar` 并返回 `domain.Media`），`app.go` 注入；`findAvatar` 先按名字找到演员档案调用它，拿到与 UI 相同的字节（全拼写 gfriends + 占位图过滤 + av-league/minnano）。
  - 保留：档案链没有头像时仍回退影片刮到的头像；目录里没有档案的人（Emby 残留 person）仍按单个名字查 gfriends。已知演员不再重复走 Emby 自己的 gfriends，避免与 App 的头像开关设置不一致。新增 2 个测试。
  - review 补修（2026-11-30）：按 actor 行名找不到档案时，再按档案名、match_key 和别名匹配，覆盖被改名/提升的档案（导出 NFO 用的是档案规范名）；新增 1 个测试。

- [x] **BE-S-10｜中高｜重复查询** av-league 冷却期间 minnano 反复查询和写入同一批档案
  - 位置：`internal/actors/service.go:1160-1165`、`:1179-1192`、`:1201-1204`
  - 问题：av-league 熔断期间 `cooling=true`，档案永远不会被标记 `EnrichedAt`，但 minnano 每轮照常查询，`applyProfiles` 每轮重写。按每 2 分钟一轮（`app.go:49`）计算，30 分钟内同一批要重复约 15 轮；如果 av-league 长期 403，会无限持续。
  - 依据：`if errors.Is(err, errProviderCoolingDown) { cooling = true; continue }` … `if cooling { return nil }`
  - 建议：按 provider 分别记录完成状态（如 `enriched_providers` 或分列的时间戳），已成功的 provider 不再重查。
  - 已处理（2026-11-30）：`actor_profiles` 新增 `enriched_providers`（已问过的来源，逗号分隔）和 `enrich_retry_at`（冷却期的推迟时间）。`enrichProfile` 跳过已问过的来源，只有"找到"或"确认没有"才算问过，失败来源下轮重试；冷却时记下已完成的部分并把整批推迟 10 分钟（`enrichRetryDelay`），冷却后只补缺的来源，全部问完才写 `enriched_at`。`pendingProfileIDs` 过滤未到期的档案，`BackfillActorAliases` 重置时一并清空 `enriched_providers`。新增 1 个测试，调整 1 个测试。
  - 效果：30 分钟冷却期间，同一档案对 minnano 的请求从约 15 次降到 1 次。
  - review 补修（2026-11-30）：熔断触发时先落盘本轮已取得的来源结果，再记录进度并暂停，避免数据永久缺失；冷却期推迟只由慢速队列遵守，快速队列照常补自己的来源。

- [x] **BE-S-11｜低中｜流程设计** 演员补全批次参数与 av-league 限速不匹配
  - 位置：`internal/actors/avleague.go:24`、`internal/actors/service.go:1113`、`:1155-1178`、`:1218-1223`
  - 问题：av-league 每分钟 1 个请求，每个档案至少需要 2 个请求，minnano 再串行排在后面。每轮 5 分钟的预算只够 2-3 个档案，`enrichBatchSize=20` 形同虚设。
  - 建议：provider 之间相互独立，可用 `errgroup` 并行、各自限速；或让 minnano 单独排队。批次大小按实际吞吐设置。
  - 已处理（2026-11-30）：av-league 拆成独立的常驻队列。`EnrichPending` 只跑快速来源（minnano 等），新增 `EnrichSlowProviders` 只跑 av-league，轮预算 20 分钟、单个查询 8 分钟超时，不会再被 5 分钟的轮预算中途取消而浪费配额；`app.go` 多注册一个 `actor enrich slow` worker。
  - 两个队列共享 BE-S-10 的按来源进度记录，只补自己负责的来源，全部来源问完才写 `enriched_at`；用 64 片 `enrichLocks` 避免同一档案被两边同时补全而互相覆盖，撞片的那个 worker 本轮跳过、下轮再来。快速来源的数据不再排在 av-league 的 1 分钟等待后面。
  - 吞吐：受 av-league 每分钟 1 次限制，理论上限约 30 个/小时，之前调度浪费后约 21 个/小时。`enrichBatchSize` 仍只是上限，真正的限制是 provider 节奏。测试相应调整（3 个改名、若干断言更新）。
  - review 补修（2026-11-30）：剩余来源全部被停用的档案会被重新选中并标记补全，不再永久停留在"补全中"；新增 3 个测试。

#### 性能

- [x] **BE-S-12｜高｜全表扫描** 定向别名合并每次都全表加载
  - 位置：`internal/actors/service.go:1187-1190`、`:2210-2214`、`:2219-2232`
  - 问题：每次补全得到新别名都会调用 `mergeAliasCollisions(pid)` → `reconcileIdentitiesLocked`，加载全部 ActorProfile 及别名和全部 fanza/r18 Actor 行，做完 union-find 后只处理包含 survivor 的那一组。`BackfillActorAliases` 会清空所有 `enriched_at`，回填期间总代价为 O(N²)。
  - 依据：`profiles, err := s.db.ActorProfile.Query().WithAliases().All(ctx)`
  - 建议：定向模式只查与 pid 的拼写或共享 id 有交集的档案（`MatchKeyIn` / `HasAliasesWith(NormalizedIn)` + `SourceIDIn`），全量模式只在启动或重建时使用。
  - 已处理（2026-11-30）：`survivor != 0` 时改走 `reconcileIdentityGroup`，从 survivor 的规范化拼写（`match_key`、别名 `normalized`）和共享 DMM id 出发做 BFS，只加载该连通分量的档案，再沿用原合并/归一化逻辑；全量模式（启动 reconcile、重建）保持不变，条目构建抽成 `newProfileIdentity` 共用。拼写去重与空集合防护沿用旧行为，id 发现会重算 `sharedActorID` 校验命名空间并排除男优。新增 1 个"拼写边→共享 id 边"定向合并测试。
  - 已知取舍：只能发现落库在 `match_key`/别名里的拼写；复合名/复合别名拆分出的派生拼写若从未落库，定向模式可能漏组，由启动时的全量 reconcile 修复（该路径本就会拆写别名）。

- [x] **BE-S-13｜中｜预加载过度** 演员目录为了计数而预加载全部影片 ID
  - 位置：`internal/actors/service.go:223-227`、`:347-350`、`:361-368`
  - 问题：每页 20 个档案都用 `WithSources(WithMovies(Select id))` 拉回所有影片 ID，只为在 Go 里 `len(map)`。
  - 建议：分页后用一条 `COUNT(DISTINCT movie_id) GROUP BY profile_id` 聚合 SQL（ent 的 `Modify`）；Sources 预加载不再带 Movies。
  - 已处理（2026-11-30）：`withSourceMovies` 改为 `withOrderedSources`（保留 provider/source_id 排序，不再预加载影片）；新增 `movieCounts`，用一条 `SELECT actors.actor_profile, COUNT(DISTINCT movie_actors.movie_id) ... GROUP BY actors.actor_profile` 按页内 profile id 批量计数，Catalog 分页后调用、Detail 单独调用一次，`summaryOf` 改为接收计数。本仓库 ent 只启用了 `sql/upsert`，标准 `Modify` 不可用，故启用官方 `sql/execquery` feature 并重新生成，生成代码仅新增 `QueryContext/ExecContext`（client.go、tx.go 共 +52 行），service 通过 `s.db.QueryContext` 执行聚合。
  - 已知取舍：计数与档案读取分属两次快照，若之间发生身份合并，被合并方可能短暂显示 0 部（仅显示值）；Detail 新增的计数查询失败会让详情返回错误。review 无 important 问题。

- [x] **BE-S-14｜中｜浪费的工作** 封面候选逐个串行完整下载并全量解码
  - 位置：`internal/library/scrape/artwork.go:103-146`（`:125` 为 `imaging.Decode`）、`providers/fanza.go:308-312`
  - 问题：约 10 个来源的封面候选逐个下载并完整解码，即使第一张已经满足 `hasPreferredPosterSize` 也会继续。完整解码只为取宽高。FANZA 还会额外塞一张 MediumURL 小图。
  - 建议：按优先级排序，满足条件即停；用 `image.DecodeConfig` 取尺寸，选中后再解码；FANZA 有 LargeURL 时不再加 MediumURL；确实要比较时用 `errgroup.SetLimit(3)`。
  - 已处理（2026-11-30）：`selectCover` 用 `image.DecodeConfig` 头尺寸初筛，只对将要保留的候选完整解码；解码后的方向化尺寸（EXIF）再参与比较与落库，避免旋转图误判达标；保留候选达标后立即停止，同 pass 后面仍有 `poster` 候选时继续扫描以保留 authored poster 优先规则；javdb 兜底 pass 同样提前停止。未采用 `errgroup`：提前停止后已无需并行比较。FANZA 只输出 `m.Cover`（LargeURL，缺失时回退 MediumURL），不再追加 MediumURL 小图候选。
  - 已知取舍：LargeURL 存在但下载失败时不再退到 MediumURL；头尺寸不参与最终比较，仅决定哪些候选值得解码。
  - review 修正（2026-11-30）：首版直接用头尺寸比较，review 指出 EXIF 旋转会误判达标并错误提前停止；改为解码后重算尺寸/优先级。补充 3 个测试：主 pass 提前停止、javdb pass 提前停止、authored poster 例外、EXIF 方向（`fanza_test.go` 映射断言同步为 1 个封面候选）。

- [x] **BE-S-15｜中｜冗余查询** 演员详情连续两次执行重型 `loadProfile`
  - 位置：`internal/actors/service.go:429-449`
  - 问题：两次调用之间只有一次纯内存的 `sourceNames(p)`，第二次加载没有意义。
  - 建议：只加载一次，NotFound 时直接走 `profileByNames`。
  - 已处理（2026-11-30）：`Detail` 只执行一次 `loadProfile`（主查询 + sources + aliases）。为保留"请求期间被后台合并"的存活档案解析，第二次重型加载换为主键 `Exist` 探测（`SELECT id ... LIMIT 1`）；行不存在时仍用 `profileByNames(p.Name, names)` 解析 survivor 并重算 `names`。合并事务会删除被并档案，因此 `Exist=false` 与原第二次加载的 `ErrNotFound` 在所有可达状态上等价。
  - 已知取舍：同一请求返回首次加载的快照，不再偶然带上两次加载之间写入的字段（enrichment 完成状态以下一次请求为准）；`Exist` 之后到响应之间仍有与原实现相同的 TOCTOU 窗口（可能返回刚被删的 id）。`Exist` 未带 `HasSources()` 谓词，与旧行为仅在"有行无 source"状态不同，该状态当前不可达。
  - review 无 important 问题；同步修正了 `TestProfileByNamesFindsMergedProfile` 的过期注释。

- [x] **BE-S-16｜低中｜热路径 I/O** `sourceEnabled` 每次都读库并解码设置 JSON
  - 位置：`internal/actors/service.go:154-165`、`:900`、`:980`、`:993-996`、`:1156`
  - 问题：目录页每张卡片调用 `FetchAvatar`，每次要读 3 次以上 `metadata.actor_sources`。
  - 建议：每次调用读一次并转成 `map[string]bool` 往下传，或像 metadata 服务那样在内存中维护设置。
  - 已处理（2026-11-30）：仿照 metadata 服务在 `Service` 内缓存合并后的来源开关（`settingsMu` RWMutex + `settings`/`settingsLoaded`）。`Settings` 走 RLock 快路径，未加载时在写锁内读库一次并按默认值合并；`UpdateSettings` 校验后写库并在同一写锁内刷新缓存；`sourceEnabled`/`enrichmentAvailable` 逻辑不变。`FetchAvatar` 热路径不再读库/解码 JSON。
  - 已知取舍：缓存进程内不主动过期；本仓库唯一写入者就是 `actors.UpdateSettings`（生产单实例），与 metadata 服务同模式。写锁覆盖 `SaveSetting`，设置保存撞上长时间 SQLite 写事务时热路径最多等待 busy_timeout（5s），但保证缓存与库写入同序。
  - review 补测（2026-11-30）：review 指出刷新路径无测试覆盖；新增 `TestActorSettingsCacheRefresh`（预热缓存后更新立即可见 + 新实例读取持久化值）。

- [x] **BE-S-17｜低中｜DB 往返** `applyProfiles` 逐条写入，并重复查询已有图片
  - 位置：`internal/actors/service.go:704-713`、`:850`、`:1453-1463`、`:1486-1496`
  - 问题：每个 provider 调两次 `appendImageRows`，每次都重查该档案全部 ActorImage；别名逐条 `Create().Exec`；合并时逐条更新或删除。
  - 建议：先汇总再一次写入；别名用 `CreateBulk`；合并用 `Update().Where(IDIn)` / `Delete().Where(IDIn)`。
  - 已处理（2026-11-30）：`applyProfiles` 先汇总所有 provider 的头像/图库条目，只调用一次 `appendImageRows`（一次全量查询 + 一次 `CreateBulk`），position 序列与旧的逐次调用一致（每 provider 先 avatar 后 gallery）；`appendProfileAliases` 改用 `CreateBulk`；`mergeProfiles` 把待迁移/重复别名分组，分别用 `Update().Where(IDIn)` 与 `Delete().Where(IDIn)` 两条语句完成；删除不再使用的 `appendProfileImages`。
  - review 补测（2026-11-30）：新增 `TestApplyProfilesBatchesImagesAndAliases`（多 provider 的顺序/position、重复执行不重复写、别名批量计数）；`TestEnrichMergesAliasCollision` 增加"重复 alias 只保留一条"的断言。
  - 仍存覆盖缺口（既有）：仅由"新增 alias"触发合并的用例、enrichment 多轮之间图片去重的端到端用例尚未添加。

- [x] **BE-S-18｜低｜手写实现** AVLeague 持锁 sleep，等于手写了一个限速器
  - 位置：`internal/actors/avleague.go:186-201`
  - 问题：`wait` 持有 `a.mu` 最长 sleep 1 分钟，期间 `coolingDown`、`proxyActive`、`resetForbidden` 都被阻塞。
  - 建议：改用 `rate.NewLimiter(rate.Every(time.Minute), 1).Wait(ctx)`，熔断状态继续单独用 mu 保护。
  - 已处理（2026-12-01）：`AVLeague` 的 `minInterval`/`next` 字段替换为 `limiter *rate.Limiter`（`NewAVLeague` 构造 `rate.NewLimiter(rate.Every(avLeagueMinInterval), 1)`；nil 表示不限速，测试沿用此入口）；`wait` 改为直接 `a.limiter.Wait(ctx)`，不再触碰 `a.mu`，熔断状态（`directOnly`/`forbidden`/`cooldownUntil`）仍由 mu 单独保护。请求节奏与旧实现一致（首次立即放行、相邻请求开始间隔约 1 分钟，重试仍在每次 attempt 前过限速），但等待期间 `coolingDown`/`recordForbidden`/`proxyActive` 不再被阻塞。
  - 测试：更新 `TestAvLeagueSpacesRequests`（limiter 构造）、`TestNewAVLeagueWiresDirectClientAndInterval`（断言限速与 burst）；新增 `TestAvLeagueWaitDoesNotBlockBreakerState`（限速等待期间熔断状态方法可立即返回）；`go test ./internal/actors -count=1` 全过。
  - 遗留风险：`rate.Limiter.Wait(ctx)` 在 ctx deadline 不足时返回自定义错误而非 `context.DeadlineExceeded`；已确认 actors 包内无基于该错误类型的判断，错误仅透传。

- [x] **BE-S-19｜中｜ctx 取消** minnano 请求不响应 ctx
  - 位置：`internal/actors/minnano.go:121-128`
  - 问题：`scraper.Get(target)` 不接收 ctx，`enrichTimeout` 和 `enrichRunBudget` 都管不住它，请求期间还一直持有 `getMu`。
  - 建议：如果库支持 `Do(req)`，就用 `http.NewRequestWithContext`；否则放进 goroutine，用 select 监听 ctx 并在超时后放弃结果。
  - 已处理（2026-12-01，治标）：确认 cloudscraper v0.0.0-20260710121900 只导出 `Get(url)`/`Post(...)`，执行请求的 `do(req)` 未导出，第一方案不可行。`MinNano.get` 改为把 `scraper.Get`、状态码检查、读 body（仍限 4MB）和 `Body.Close` 放进 goroutine，结果经带缓冲 channel 返回，调用方 `select` 监听 `ctx.Done()`，超时/取消立即返回 `ctx.Err()`。`getMu` 在 goroutine 结束时才释放，避免与仍在运行的旧 Get 并发（库的 `Transport.Proxy` 每请求无锁替换，并发 Get 会 race）；因此取消只能让上层停止等待，不能中止底层请求，下一次 get 仍需等旧请求结束。
  - 测试：新增 `TestMinNanoGetHonorsContextCancellation`（服务器挂起请求，取消 ctx 后 `get` 在 2s 内返回 `context.Canceled`）；`go test ./internal/actors -count=1` 全过。`-race` 未运行（环境 cgo 未启用）。
  - 遗留风险：底层 HTTP 请求与 getMu 占用无法根治；根治需 cloudscraper 导出 `Do(req)` 以配合 `http.NewRequestWithContext`，计划另开新项目处理。

- [x] **BE-S-20｜低｜循环内查询** resolve 时对每个来源单独查一次缓存
  - 位置：`internal/metadata/service.go:360`（被 `:165-170` 中每个来源的 goroutine 调用）
  - 建议：在 `resolveLayer` 之前用 `CodeIn(...)` 批量取出缓存，未命中的再进 singleflight。
  - 已处理（2026-12-01）：新增 `prefetchLayer`，`resolve` 在每层启动来源 goroutine 之前用一次 `Where(metadatacache.CodeIn(codes...))` 取出该层所有 provider 的缓存行，整理成 `provider:code` → `*ent.MetadataCache` 传给 `resolveLayer` → `fetch`。`fetch` 在进入 singleflight 之前检查预取条目：非 refresh 且未过期时直接返回（`Result == nil` 的否定缓存还原为 `ErrNotFound`）；过期/未命中/refresh 仍走原路径，singleflight 执行体内的单行查询保留，作为并发写入后的准据。预取查询失败返回 nil，自动回退到逐来源查询；`Fallback` 的 fetch 调用传 nil，行为不变。
  - 测试：新增 `TestPrefetchLayerLoadsEveryProviderAndSkipsRefresh`（一次查询取到两个 provider、refresh 返回 nil）与 `TestResolveLayerUsesPrefetchedCache`（hit 不调用来源、negative 返回 ErrNotFound、过期条目回退来源）；现有 refresh 与缓存复用测试通过；`go test ./internal/metadata -count=1` 全过。
  - review 修正（2026-12-01）：(1) 原测试在快路径失效时仍会通过（回退后的 DB 缓存给出相同结果），改为手工构造预取 map、DB 留空、来源返回不同标题，快路径失效即失败；(2) stub 中的 `t.Fatal` 会在 singleflight 的 goroutine 里执行，改为正常返回并用调用计数断言；(3) 快路径绕过 `s.closed`，`Close()` 后命中缓存不再返回 `context.Canceled`，`fetch` 快路径补上 closed 检查并新增 closed 用例；全包测试与 `go build ./internal/...` 通过。
  - 遗留风险：预取使用调用方 ctx，查询失败仅回退不报错（与改动前行为一致）；未命中/过期路径仍保留 singleflight 内的一次点查询（批量预取只覆盖命中快路径）；预取快照的时间点从 fetch 入口前移到每层启动前，并发 refresh 的可见窗口略变（无强一致保证，与旧实现同属最终一致）。

- [x] **BE-S-21｜低｜冗余** `enrichPendingProfile` 中有重复查询和无效计算
  - 位置：`internal/actors/service.go:1144`、`:1309`、`:1324`、`:2583-2591`
  - 问题：`ActorProfile.Get` 执行了两次；`imageRels` 每轮都会对所有名字查 gfriends 索引，而 `persistImages` 在已有 gfriends 行时会直接返回。
  - 建议：把 `p` 传下去；先 Count，再计算 rels。
  - 已处理（2026-12-01）：`enrichProfile` 拆成 `enrichProfile`（保留原签名，加载后转调，测试与其他调用不受影响）和 `enrichLoadedProfile`（接收已加载的 `*ent.ActorProfile`）；`enrichPendingProfile` 直接调用后者，`ActorProfile.Get` 从两次降为一次。新增 `seedGfriendsImages`：先用一次廉价 COUNT 判断 profile 是否已有 gfriends 行，命中直接返回，不再对各名字执行 gfriends 索引查询；未命中才计算 `imageRels` 并调用原 `persistImages`。`persistImages` 内部在 `persistMu` 下的 COUNT+批量插入保持不变，保证检查与写入原子。
  - 测试：`TestPersistGFriendsPortraitsOnce` 改为调用 `seedGfriendsImages`（覆盖首次写入与重复短路），并在已有行后把 `svc.gfriends` 置 nil 再调一次——若仍查询索引会 panic；`TestEnrich*` 全套通过；`go test ./internal/actors -count=1` 全过。
  - 遗留风险：`enrichPendingProfile` 传入的 `p` 读取于 `persistImages` 之前（该步骤只写 ActorImage，不改 profile 行）；并发删除/合并 profile 的极端场景下与原先“enrichProfile 内重新读取”有细微差异，生产单实例且有 `lockEnrichment` 兜底。条目中的 `:2583-2591`（`identityNeighbors` 的 sharedIDs 循环）没有对应的问题描述项，未改动。

#### 跨 provider 的重复代码

- [x] **BE-S-22｜中｜重复代码** HTML 辅助函数至少有 4 份
  - 位置：`internal/actors/html.go:11-93` 与 `internal/metadata/providers/html.go:13-105`（几乎逐行相同）、`internal/javdb/web.go:344-409`、`internal/javbus/parser.go:226-239`、`internal/actors/avleague.go:409-422`（`absoluteURL`，与 `providers.absolute` 相同）
  - 建议：新建 `internal/htmlx`，提供 attr、hasClass、nodes、first、text、absolute、integer；跳过 `display:none` 作为一个选项保留。
  - 已处理（2026-12-01）：新建 `internal/htmlx`，提供 Attr、HasClass、HasClassToken、Nodes、First、Find、FindAll、Tag、Class、ElementByID、IsElement、Text、TextSkippingHidden、RawText、Absolute、Integer、IntegerPrefix。为保持行为不变，原有语义差异保留为独立函数：`Text`（actors：跳过 script/style 并规整空白）、`TextSkippingHidden`（providers：额外跳过 `display:none`/`zoom:0.01`）、`RawText`（javdb/javbus：原样拼接）；`Integer`（`\d+`）与 `IntegerPrefix`（`\d+(?:\.\d+)?`，Atoi 遇小数返回 0，providers 旧行为）；`HasClass`（Contains，actors/providers）与 `HasClassToken`（Fields 精确匹配，javdb）；`First`/`Nodes` 只匹配 ElementNode，`Find`/`FindAll` 不限制节点类型（javdb 旧行为）。各包原短名函数改为薄转发（actors/html.go、metadata/providers/html.go、javdb/web.go、javbus/parser.go），调用点不动；`actors/avleague.go` 的 `absoluteURL` 删除，avleague 与 minnano 的调用改为 `htmlx.Absolute`。
  - 测试：新增 `internal/htmlx/htmlx_test.go` 覆盖三种 Text、First/Find 的节点类型差异、Absolute、Integer 两变体、两种 class 匹配；`go test ./internal/htmlx ./internal/actors ./internal/metadata/... ./internal/javdb ./internal/javbus -count=1` 全过；`go build ./internal/...` 通过。
  - 行为差异（极端路径）：javdb 的 `htmlAttr`/`htmlHasClass` 在 nil 节点上由 panic 变为空串/不匹配，正常调用点的节点均来自匹配结果或非 nil；其余函数与原实现逐行等价。
  - review 确认（2026-12-01）：只读子代理逐函数对照备份原实现，未发现高/中问题；转发映射、`absoluteURL` 全局替换、无残留旧实现均通过。唯一确认差异即上述 javdb nil 行为（调用点不可达）。按 review 补测：`TestTextVariants` 增加 `RawText` 保留 `<style>` 元素的断言，`TestClassMatching` 增加 `HasClass` 子串语义的区分性断言；补测后全组合测试与 `go build ./internal/...` 再次通过。

- [x] **BE-S-23｜中｜重复的限速与重试** 限速、冷却和状态码处理有 4 套实现
  - 位置：`providers/http.go:21-67`、`javdb/retry.go:15-59`、`actors/avleague.go:110-227`、`freejavbt/client.go:105-141`
  - 问题：同一语义有 4 套实现，错误类型也不统一（`domain.HTTPError`、`javdb.HTTPError`、`domain.Blocked`、裸 `fmt.Errorf`），直接影响 BE-S-06 的失败判定。
  - 建议：在 netx 中提供 `PoliteClient{limiter, cooldown, maxBody, statusMapper}`，统一返回 `domain.HTTPError`。
  - 已处理（2026-12-01）：新增 `internal/netx/polite.go` 的 `PoliteClient{HTTP, Limiter, MaxBody, Source, Status}`：可选限流等待；非 200 先交给 `Status` 映射（nil 时返回带 Source/Retry-After 的 `domain.HTTPError`），不读 body；读取 `MaxBody+1` 字节，超限返回 `netx.ErrBodyTooLarge`；传输/读取错误原样返回，由各调用方保留自己的包装与冷却。接入三处：`providers/http.go` 的 `do`（`admit`/`failed` 与 15s 冷却不变，`metadataStatus` 404→`metadata.ErrNotFound`、其余→`domain.HTTPError`，16 MiB 文案不变）；`freejavbt/client.go` 的 `get`（限流等待仍在入口、上下文错误原样返回；`freejavbtStatus` 的 404/403/503/其他语义与文案不变，CF 检测仍在读完 body 后）；`actors/avleague.go` 的 `download`（limiter 交给 `PoliteClient`，删除 `wait` 方法；`avLeagueStatus` 403→`errAVLeagueForbidden`、429 带 `avLeagueRetryAfter` 上限、其余→`domain.HTTPError`；3 次重试、退避、403 熔断、代理→直连回退均不变）。javdb 未迁移：使用 bogdanfinn/fhttp 传输且 `javdb.HTTPError` 带定制 `PublicMessage`，替换会丢失消息并波及按 `*javdb.HTTPError` 断言的调用点；providers 的跨请求冷却与 avleague 的熔断语义本就不同，仍由各自保留。
  - 行为差异（已确认）：avleague 非 200 错误由裸 `fmt.Errorf("av-league status %d")` 改为 `*domain.HTTPError`（条目目标；5xx 现在可重试）；body >4 MiB 由静默截断改为报错；200 后读取错误不再复位 forbidden 计数；freejavbt 读取错误与传输错误共用“freejavbt 请求失败”文案。均无测试或调用方依赖。
  - 测试：新增 `internal/netx/polite_test.go`（正常 body、超限、默认 HTTPError+Retry-After、自定义 Status 映射）；`go test ./internal/netx ./internal/metadata/providers ./internal/freejavbt ./internal/actors ./internal/metadata/... -count=1` 全过，`go build ./internal/...` 通过（-race 不可用：本环境无 cgo）。
  - review 确认（2026-12-01）：只读子代理对照 `backups/be-s-23-20261201/` 原实现，providers 逐行等价，avleague 除上述列明差异外等价。发现 freejavbt 限流等待错误被包装成 `KindUpstream`（旧实现原样返回，仅 `Media` 取消路径可见），已改为在 `get` 入口执行 `limiter.Wait` 并原样返回后复测全过；另一差异为 avleague 200 读取错误不再返回部分 body，两个调用方均先判错再取 body，无可观察影响。

- [x] **BE-S-24｜低｜重复代码** FANZA 的 graphQL 重复了 `client.postJSON` 的流程
  - 位置：`providers/fanza.go:213-258` 对比 `providers/http.go:91-133`
  - 建议：让 `do`/`postJSON` 接收额外请求头和大小上限参数。
  - 已处理（2026-12-01）：`providers/http.go` 新增 `postJSONWith(ctx, target, payload, header, source, maxBody, status)` 与 `doWith(req, source, maxBody, status)`，原 `postJSON`/`do` 改为传入 metadata、16 MiB、`metadataStatus` 的薄包装；额外 header 在默认头之后按 key 覆盖。`providers/fanza.go` 的 `graphQL` 删除手写 admit/marshal/NewRequest/Do/状态码/LimitReader，改为 `postJSONWith(..., fanzaGraphQLHeaders{Fanza-Device: BROWSER, User-Agent: ""}, "FANZA", 4<<20, nil)`，status 为 nil 时走 `netx.PoliteClient` 默认映射。
  - 行为差异（已确认）：FANZA GraphQL 请求新增 `Accept: application/json`（该接口为 JSON API，风险低）；metadata 超限文案由 “response exceeds 16 MiB” 变为 “metadata response exceeds 16 MiB”（无字符串匹配或 `errors.Is` 依赖），FANZA 的 “FANZA response exceeds 4 MiB” 不变；`postJSON` 先 marshal 后 admit（旧 graphQL 相反），三个调用点 payload 固定、marshal 不会失败；`maxBody>>20` 仅在非 MiB 对齐时少报，当前调用方均为整数 MiB。其余（请求头、Cookie/Referer、非 200 映射、传输/读取错误的 `failed` 冷却、4 MiB 上限、envelope 解码）逐项等价。
  - 测试：`go test ./internal/metadata/providers/... ./internal/netx/... -count=1` 全过；`go build ./internal/...` 通过。
  - review 确认（2026-12-01）：只读子代理对照 `backups/be-s-24-20261201/` 原实现逐项核对，未发现高/中风险；调用方 avmoo（`postJSON`）与 fanza_actress（`graphQL`）签名均未变。

- [x] **BE-S-25｜低中｜重复代码** Pacopacomama 重写了 D2Pass 的 JSON 接口
  - 位置：`providers/pacopacomama.go:63-105` 对比 `onepondo.go:38`、`muramura.go:32`、`tenmusume.go:42-51`
  - 建议：改为 `fetchPondoJSON(ctx, &s.client, code, id, "pacopacomama", 2469)`，图库作为后处理。
  - 已处理（2026-12-01）：`providers/tenmusume.go` 抽出 `fetchPondoBody(ctx, c, movieID)`，统一 `dyn/phpauto/movie_details/movie_id/<id>.json` 的请求；`fetchPondoJSON` 与 `Pacopacomama.Fetch` 均改用它，图库仍由 Pacopacomama 后处理。
  - 未直接改用 `fetchPondoJSON` 的原因：两者只是接口地址相同，JSON schema 与映射语义不同。Pacopacomama 的演员/标签/系列使用数字 ID（`ActorID`+`ActressesList`、`UC`+`UcNameList`、`SeriesID`），通用解析器以名字作 ID；Pacopacomama 还保留 Maker、多个经白名单校验的封面候选、`Status` 下架判定、身份/空标题错误分类（普通错误而非 `ErrNotFound`）与依赖原始 body 的图库流程。上述行为均被 `pacopacomama_test.go` 断言，直接替换会改变实体身份与错误分类；请求层是能共享的最大公共边界。
  - 测试：`go test ./internal/metadata/providers/... -count=1` 全过；`go build ./internal/...` 通过。
  - review 确认（2026-12-01）：只读子代理对照 `backups/be-s-25-20261201/` 核对，`fetchPondoBody` 对两处调用方与原内联 GET 逐字等价，无遗漏调用方；确认直接复用通用解析器会破坏 9 类被测试锁定的语义，在不改断言的条件下没有更优拆分。

- [x] **BE-S-26｜低｜重复代码** 进程内 TTL 页面缓存写了两遍
  - 位置：`javbus/client.go:206-226` 对比 `freejavbt/client.go:171-195`
  - 建议：抽一个小型泛型 `ttlcache[K,V]`。
  - 已处理（2026-12-01）：新增 `internal/ttlcache` 的 `Cache[K comparable, V any]`（`New(ttl, limit)`、`Get`、`Set`；过期视为未命中并返回零值，超过上限时任意淘汰一项，非正 TTL 禁用存储，互斥锁内置）。`javbus` 用 `Cache[string,string]` 替换 `detailCacheEntry`/`mu`/`cacheTTL`/`cacheCap` 与 `cachedPage`/`storePage`；`freejavbt` 用 `Cache[string,detail]` 替换 `cacheEntry`/`mu`/`cacheTTL`/`cacheSize` 与 `cached`/`store`。`CacheTTL`/`CacheSize` 选项与默认值不变。
  - 行为差异（已确认）：freejavbt 在缓存已达上限且重新写入一个仍在 map 中的 key（只可能是过期条目重抓）时，旧实现会无条件淘汰一项、可能误删仍有效的无关条目，新实现只在插入新 key 时淘汰；javbus 的 `!exists` 淘汰条件与旧实现逐字一致，其旧代码缺少的 TTL 守卫因 TTL 恒为正而不可达。过期条目仍不主动删除，与旧实现相同。freejavbt 测试中零值字段构造的 client 改为显式 `ttlcache.New(0,0)`，保持“禁用缓存”的既有测试语义。
  - 测试：新增 `internal/ttlcache/ttlcache_test.go`（TTL 过期、上限淘汰、覆盖不淘汰、非正 TTL 禁用）；`go test ./internal/ttlcache/... ./internal/javbus/... ./internal/freejavbt/... -count=1` 全过；`go build ./internal/...` 通过。
  - review 确认（2026-12-01）：只读子代理对照 `backups/be-s-26-20261201/` 逐项核对，未发现高/中问题；Get 的锁与过期判断、javbus 淘汰条件、两处调用点（singleflight 外层/内层检查、空 body 与解析失败不写缓存）均等价；全部 `&Client{}` 构造已初始化 cache，测试断言不依赖 map 迭代顺序。

- [x] **BE-S-27｜中｜规范化不一致** 演员名规范化有三套
  - 位置：`domain/actorkey.go:11-19`（去掉所有 Unicode 空白）、`gfriends/client.go:206-210`、`:324`（只去 ASCII 空格）、`metadata/merge.go:102` 与 `metadata/service.go:260`（只做 lower/trim）
  - 问题：这是 BE-S-01、BE-S-03 的根源，而且三处都没做全角/半角（NFKC）归一。
  - 建议：统一使用 `domain.NormalizeActorName`，可在其中先做 `norm.NFKC`（`golang.org/x/text` 已在依赖中）。
  - 已处理（2026-12-01）：`domain.NormalizeActorName` 开头增加 `norm.NFKC`（随后 ToLower、TrimSpace、删除全部 Unicode 空白）；`gfriends` 删除只做 lower/trim 的本地 `normalizeName`，`Lookup`、`buildAllIndex`、`Images` 与测试辅助 `buildIndex` 全部改用 `domain.NormalizeActorName`，三处 `strings.ReplaceAll(norm, " ", "")` 的 noSpace 回退因已去除全部空白而删除。审计中 `metadata/merge.go`、`metadata/service.go` 的旧行号已过期，现均直接使用 `domain.NormalizeActorName`，无需再改。
  - 行为差异（已确认）：查询含空格时不再优先命中“带空格键”，而是与无空格查询返回同一首图（如 `三上 悠亜` 与 `三上悠亜` 一致），属身份一致性修正；NFKC 扩大等价类（全角字母/数字、半角片假名、组合浊音、CJK 兼容汉字如 塚→塚），metadata 合并键与启动 reconcile 的 `match_key` 会随之合并。`gfriends_tree.json` 存的是原始 Filetree.json，键在加载时用当前代码重建，不存在旧键缓存问题。
  - 遗留风险：启动 `ReconcileIdentities` 会全量重写 `match_key` 并按新键合并 profile，NFKC 等价（尤其兼容汉字）的既有演员会被不可逆合并，建议发布前只读确认库内是否存在此类拼写；`alias.normalized` 不回填，可能为同一别名补出旧/新两行（无唯一约束）；reconcile 失败只记日志，旧 `match_key` 会保留并导致精确查找漏配。另：NFKC 后再删空白对“基字符 + 空格 + 组合记号”的极端输入不再组合（如 `か ゙` 与 `が` 不相等），现实演员名不会出现。
  - 测试：`domain/actorkey_test.go` 新增 `TestNormalizeActorName`（空白、全角字母数字、半角片假名、NFKC 组合、兼容汉字）；`gfriends/client_test.go` 增加全角空格查询与带空格查询首图一致性断言。`go test ./internal/domain/... ./internal/gfriends/... ./internal/actors/... ./internal/metadata/... ./internal/emby/... ./internal/catalogue/... ./internal/library/... -count=1` 全过；`go build ./internal/...` 通过。
  - review 确认（2026-12-01）：只读子代理对照 `backups/be-s-27-20261201/` 核对，未发现高/中问题；确认 NFKC 顺序正确、范围内无遗留 lower/trim 实现；指出并已补测 NFKC 组合形式、兼容汉字与带空格查询首图；更正 gfriends 磁盘缓存不存规范化键。

- [x] **BE-S-28｜低｜重复代码** union-find 写了两遍
  - 位置：`internal/actors/service.go:1618-1630` 对比 `:2248-2260`
  - 建议：抽一个小型 `disjointSet` 类型。
  - 已处理（2026-12-01）：新增 `internal/actors/disjoint.go` 的 `disjointSet`（`newDisjointSet(capacity)`、`add`、递归路径压缩的 `find`、`union` 将 b 的根挂到 a 的根）；`groupActorNames` 与 `reconcileIdentitiesLocked` 两处内联实现改为使用它，索引由 `set.add()` 分配。
  - 行为差异：无。`add()` 返回的 `len(parent)` 与旧 `len(entries)` 在两条路径上逐一对应（含 `groupActorNames` 跳过空 normalized 名称的路径），union 根选择、路径压缩、预分配容量、分组/roots 遍历顺序均不变。
  - 测试：新增 `internal/actors/disjoint_test.go`（传递合并、第一根胜出、父节点改挂后的递归路径压缩）；`go test ./internal/actors -count=1` 全过；`go build ./internal/...` 通过。
  - review 确认（2026-12-01）：只读子代理对照 `backups/be-s-28-20261201/actors-service.go` 核对，未发现严重/中问题；索引同步、union/find 语义、预分配与遍历顺序严格等价，包内无残留内联实现；按 review 补了“中间节点改挂后再 find”的路径压缩测试。

- [x] **BE-S-29｜低｜重复代码** gfriends 路径转义重复
  - 位置：`internal/gfriends/client.go:135-145` 对比 `:347-357`
  - 建议：直接调用 `escapeContentRel(relPath)`。
  - 已处理（2026-12-01）：`FetchAvatar` 删除内联的分段 `url.PathEscape` 转义循环，改为 `c.download(ctx, escapeContentRel(relPath), 10<<20, nil)`；`escapeContentRel` 实现未动。
  - 行为差异：无。两段转义代码逐字等价（仅末段保留 `?` 后的查询串），`strings`/`net/url` 仍被 `escapeContentRel` 与文件其他位置使用。
  - 测试：`go test ./internal/gfriends -count=1` 全过；`go build ./internal/...` 通过。简单单点等价替换，按 D2 免 review。

#### 过度设计、无效代码与并发约定

- [x] **BE-S-30｜低｜无效代码** `results = slices.Clone(results)` 没有作用
  - 位置：`internal/metadata/merge.go:38-39`（现值 `:37`）
  - 建议：删除。
  - 已处理（2026-12-01）：删除 `merge` 中的 `results = slices.Clone(results)` 及不再使用的 `slices` import（import 块改为单行）；函数内 `results` 仅被 `range` 遍历、从未写入，克隆无任何作用。
  - 行为差异：无。浅拷贝只用于遍历，原切片与合并结果均不受影响。
  - 测试：`go test ./internal/metadata/... -count=1` 全过；`go build ./internal/...` 通过。简单单点删除，按 D2 免 review。

- [x] **BE-S-31｜低｜浪费的工作** provider 计算的 `PreviewImages` 和 `HasPreview` 在合并时被丢弃
  - 位置：`providers/fanza.go:320-323` 对比 `merge.go:22-36`、`:155`（行号已漂移；该模式实际存在于 11 个 provider）
  - 建议：provider 只产出 `Images`。
  - 已处理（2026-12-01）：删除 11 个 provider（fanza、avmoo、caribbeancom、dahlia、duga、fc2、h0930group、heyzo、jav321、pacopacomama、tokyohot）中对 `Detail.PreviewImages`/`Detail.HasPreview` 的写入；avmoo 改用局部 `previews` 切片供 `Images` 生成，fc2 删除仅供旧字段使用的 thumbnail 计算；`javdb.go:80` 保留（读取 catalogue 数据的 `PreviewImages` 来生成 `Images`，不是被丢弃的计算）。测试新增 `helpers_test.go` 的 `previewCandidates`，各 provider 断言改为检查 `Images` 中 `Role=="preview"` 的候选，语义等价。
  - 行为差异：无。merge 只从 `Images`（`Role=="preview"`）重建 `PreviewImages` 并计算 `HasPreview`，provider 返回值中除这两个被删字段外完全不变。
  - 测试：`go test ./internal/metadata/... -count=1` 全过；`go build ./internal/...`、`go vet ./internal/metadata/...` 通过。
  - review 确认（2026-12-01）：只读子代理对照 `backups/be-s-31-20261201/` 逐文件核对，未发现高/中问题；确认 avmoo 局部切片等价、fc2 删除的 thumbnail 计算无副作用、javdb 对 catalogue 数据的读取应保留；按 review 补回 avmoo 测试对第二个 preview 角色的断言；heyzo “Thumbnail=Original” 的覆盖已由 merge 层测试承担。

- [x] **BE-S-32｜低｜过度抽象** `normalizeName` 是一层薄包装；方法与包级函数同名
  - 位置：`internal/actors/service.go:167-170`、`:670`（方法 `s.mergeProfiles`）、`:1514`（包级函数 `mergeProfiles`）（现值 `:200-203`、`:738`、`:1759`）
  - 建议：直接调用 domain 中的函数；包级函数改名为 `mergeProviderProfiles`。
  - 已处理（2026-12-01）：删除 `service.go` 的 `normalizeName` 包装，包内 41 处调用（service.go 37、avleague.go 2、minnano.go 2）全部改为 `domain.NormalizeActorName`，`minnano.go` 补 `domain` import 并同步注释；包级 `mergeProfiles` 改名 `mergeProviderProfiles`（定义与唯一调用点），方法 `(*Service).mergeProfiles` 不变；删除 `service_test.go` 的 `TestNormalizeMergesWhitespaceAndCase`（用例已由 `domain.TestNormalizeActorName` 覆盖），并在 domain 测试补已归一化输入的幂等用例。
  - 行为差异：无。`normalizeName` 仅转发 `domain.NormalizeActorName`，替换后参数与结果用途逐处一致；重命名只涉及包级函数。
  - 测试：`go test ./internal/actors/ ./internal/domain/ -count=1` 全过；`go build ./internal/...`、`go vet ./internal/actors/`、`gofmt -l`、`git diff --check` 通过。
  - review 确认（2026-12-01）：只读子代理对照 `backups/be-s-32-20261201/` 核对，未发现高危问题；逐处确认 41 处替换参数一致、无旧名残留、包级函数改名完整；指出并已修复 `service_test.go` 尾部多余空行（gofmt/CI 问题），并按建议在 domain 测试补幂等用例。

- [x] **BE-S-33｜低｜设计** 来源策略硬编码在 Service 中，与"No source is privileged"注释矛盾
  - 位置：`metadata/service.go:71-84`、`:96-100`、`:189-193`、`:242-252`、`:349-357`、`merge.go:79-88`（行号已漂移）
  - 建议：给 `Source` 增加 `Policy()`，返回 `{Order, Timeout, Supplemental, PlotFallback}`，Service 不再按 ID 写 switch。
  - 已处理（2026-12-01）：新增 `metadata/policy.go` 的 `SourcePolicy{Order, Timeout, Supplemental, PlotFallback}` 与 `DefaultSourcePolicy()`（25s、supplemental），`Source` 接口增加 `Policy()`；`service.go` 删除 `sourceOrder`/`authoritativeSource` 与 timeout switch，排序、validate、权威判定、`Fallback`、merge 的 plot 回退分别改用 `s.order`/`s.authoritative`/`Source.Policy().Timeout`（`cmp.Or` 兜底 25s）/`s.fallbackSource()`/`s.plotFallback`；`merge` 增加 `plotFallback func(string) bool` 参数。各 provider 策略集中在 `providers/policies.go`（fanza -3/非补充、avwho -2/12s、javdb -1/8s/非补充/plot 回退、avmoo 12s，其余默认），freejavbt 在 `client.go`（Order 1）。测试 stub 镜像策略，merge 测试改用 `mergeForTest`，新增 `providers/policies_test.go` 守护策略值。
  - 行为差异：无。Order、权威/补充、超时、Fallback、plot 回退逐项与旧硬编码一致；未知来源 ID 仍按默认处理。新增语义：多个 PlotFallback 来源时按 settings 顺序取第一个（当前仅 JavDB）。
  - 残留：`attachSourceIdentity` 的 JavDB catalogue ID 透出与 avwho femaleCast 仍按 ID 判断，不在本条目的四个策略字段内，未动。
  - 测试：`go test ./internal/... -count=1` 全过；`go build ./internal/...`、`go vet ./internal/...`、`gofmt -l` 通过。
  - review 确认（2026-12-01）：只读子代理对照 `backups/be-s-33-20261201/` 逐项核对，未发现高/中问题；确认 26 个注册实例策略覆盖完整、nil 处理与锁语义等价、merge 回退语义不变；采纳建议补齐 app 测试 stub 镜像，并新增 `policies_test.go` 守护策略值。

- [x] **BE-S-34｜低中｜并发约定** `MergeMovieCrossLanguage` 没有获取 `reconcileMu`
  - 位置：`internal/actors/service.go:106-108`、`:661`、`:2202`、`:2211`（行号已漂移）
  - 问题：它与 reconcile 并发执行时，快照可能已经过期，`tx.ActorProfile.Get(merged)` 返回 NotFound，导致整轮 reconcile 中断。
  - 建议：也先获取 `reconcileMu`；reconcile 遇到 NotFound 时跳过该组继续。
  - 已处理（2026-12-01）：`MergeMovieCrossLanguage` 全函数获取 `reconcileMu`（defer 释放），与 `ReconcileIdentities`/`mergeAliasCollisions`/`rebuildIdentities` 串行化，快照在 `mergeProfiles` 前保持有效；`reconcileIdentityGroup` 与 `reconcileIdentitiesLocked` 的合并循环在 `mergeProfiles` 返回 `ent.NotFound` 时 `continue` 跳过（不计入 merged），不再中断整轮；`reconcileMu` 注释同步更新。
  - 行为差异：`MergeMovieCrossLanguage` 现在与重建/对账串行，`RebuildIdentities` 期间 scrape 收尾合并会等待（预期代价）；锁序恒为 `reconcileMu -> persistMu -> db tx`，无反向嵌套。`MergeMovieCrossLanguage` 仅被 `library/scrape` 在提交事务后调用，无自锁。
  - 测试：`go test ./internal/actors/ -count=1` 全过；`go build ./internal/...`、`go vet ./internal/actors/`、`gofmt -l` 通过。`-race` 在当前环境不可用（需要 cgo + gcc，未安装；安装后可运行 `go test -race ./internal/actors/`），锁序改由 review 核查。
  - review 确认（2026-12-01）：只读子代理核对全部加锁点与调用链，未发现高/中问题；确认锁序一致、defer 覆盖所有返回路径、跳过逻辑不影响 canonical/normalize 与计数；指出 `fillProfileFrom` 的 NotFound 也会被跳过，但单进程内所有删除路径均在 `reconcileMu` 下，实际不可达（低风险，未改代码）。

- [x] **BE-S-35｜低｜ctx 语义** JavBus 的 singleflight 使用发起者的 ctx
  - 位置：`javbus/client.go:180-186` 对比 `freejavbt/client.go:153-156`、`metadata/service.go:358`（行号已漂移）
  - 问题：磁力查询的发起方取消后，同一番号等待中的元数据请求会拿到 `context.Canceled`，被计为 javbus 失败。
  - 建议：用 `context.WithoutCancel(ctx)` 并单独设置超时。
  - 已处理（2026-12-01）：`MoviePage` 的 singleflight 回调改用 `fetchPage(context.WithoutCancel(ctx), code)`，与 `freejavbt.detail` 一致；等待者仍通过 `DoChan` 的 select 以自身 ctx 限制等待；HTTP client 的 `FingerprintOptions.Timeout`（默认 15s）继续约束请求。适配两处测试：`TestClientContextErrorsDoNotDisableSource` 的 detail 分支改为 `release`/`flightDone` 握手并断言 flight 的请求 ctx 不再被调用者取消；`TestClientSharedRequestLimit` 在被取消调用返回后推进 2s 虚拟时间，让被限流的 flight 完成。
  - 行为差异：发起者取消不再终止共享 flight（请求继续、由 HTTP 超时兜底，结果仍写入缓存）；等待者自身 ctx 到期仍立即返回。限流排队不受 HTTP 超时约束，与 freejavbt 相同（既有特性）。
  - 测试：`go test ./internal/... -count=1` 全过；`go vet ./internal/javbus/`、`gofmt -l` 通过。`-race` 不可用（缺 cgo/gcc）。
  - review 确认（2026-12-01）：只读子代理核对 flight ctx、等待者 select、缓存与错误路径，未发现高/中问题；确认两处测试改动能区分新旧行为且无死锁（mock 锁顺序、synctest 时间推进已核实）；限流排队无时间上界的特性与 freejavbt 一致，未扩大修改。

- [x] **BE-S-36｜低｜重复解析** avwho 对同一页面解析两次
  - 位置：`providers/avwho.go:91-98`（现值 `:90-98`、`:187-204`）
  - 建议：直接从 doc 中的 `script[type=application/ld+json]` 节点取 JSON-LD，去掉正则。
  - 已处理（2026-12-01）：`avwhoMovieData` 改为接收已解析的 `*html.Node`，用 `nodes` 查找 `script[type="application/ld+json"]` 并经 `rawText`（新增于 `html.go`，包装 `htmlx.RawText`）读取内容；正则 `avwhoJSONLD` 与 `regexp` import 删除，页面只做一次 `html.Parse`。
  - 行为差异：畸形 JSON-LD 块跳过后继续尝试其他块的逻辑不变；属性名大小写由 HTML 解析器规范化（顺带接受 `TYPE=` 写法），属性值仍精确匹配；script 内容按原始文本读取，与正则捕获等价。
  - 测试：`go test ./internal/metadata/... -count=1` 全过（avwho 测试覆盖正常 JSON-LD 与畸形块后有效块的场景）；`go build ./internal/...`、`gofmt -l` 通过。简单单点等价替换，按 D2 免 review。

- [x] **BE-S-37｜低｜可维护性** `actors/service.go` 有 2598 行，存在清晰的拆分边界（只按文件拆，不引入新抽象）
  - `identity_link.go`：约 1590-2185 行（`groupActorNames`、`LinkProfiles` 等）
  - `reconcile.go`：约 670-833 行、2186-2565 行
  - `enrich.go`：约 1109-1588 行
  - `images.go`：约 835-1107 行、2572-2598 行
  - `catalog.go`：约 186-562 行
  - 已处理（2026-12-01）：原文件已增至 3018 行，按实际函数边界拆为 `service.go`（包注释、共享类型、Service、New、来源设置，186 行）、`catalog.go`（目录/详情读模型，454 行）、`identity_link.go`（姓名分组与 LinkProfiles，861 行）、`reconcile.go`（合并/身份重建，834 行）、`enrich.go`（演员资料补全，406 行）、`images.go`（图片抓取与缓存，350 行）；只移动声明，未改函数体、接收者、标识符或注释，import 按各文件实际使用重新分配（并集与原 30 个 import 一致）。
  - 测试：`go build ./internal/...`、`go test ./internal/actors -count=1`、`go vet ./internal/actors/`、`gofmt -l internal/actors` 全部通过；行覆盖脚本确认 3018 行中所有非空行恰好落入一个新文件，无丢失/重复。
  - review 确认（2026-12-01）：只读子代理逐一核对 104 个顶层声明（kind/接收者/名称/函数体/注释），确认 1:1 无缺失、无重复、无改动；git 交叉核对备份 SHA-1 与拆分前 HEAD 一致，`service.go` 仅删除 2833 行且保留行未修改。
  - 遗留风险：无行为变化；`Detail` 类型仍在 `service.go`，`Detail` 方法与其余读模型在 `catalog.go`；`deref`/`derefInt` 在 `catalog.go`，`scriptOf`/`japaneseNameRank` 在 `identity_link.go`，跨文件引用合法但阅读时需留意。

---

### 1.2 扫描入库、任务、离线下载与网盘（BE-L）

#### 业务流程与并发正确性

- [x] **BE-L-01｜高｜并发 / SQLite 写竞争** reconcile 在全局 commit 锁下执行长 I/O 和整库事务
  - 位置：`internal/library/scan/reconcile.go:133-168`、`:434-560`、`internal/drive/account_session.go:338-361`
  - 问题：`session.WithSource` 持有所有账号共用的 `drive.commit` 锁，在锁内依次执行：
    - `cleanupReassignedExports`、文件 I/O、通知；
    - `prepareReconcile`（对每部已完成影片跑 `ExportLocalMovie` 并检查图片）；
    - 再获取 Queue.Lock，开整库写事务，按每批 100 条执行 PlanScrapes 和 CreateBulk。
    
    这段时间内，所有账号的 `CommitAccount`、offline 的 updateTask/RetryTask、所有任务池的 Claim 都被阻塞，其他写入方超过 `busy_timeout(5000)` 后会报 busy。
  - 建议：导出、图片检查、清理和通知放到锁外，先算好计划；只在最后写库的一小段持锁；按批提交事务；commit 锁按 accountID 分片（可复用 offline 的 keyed lock）。
  - 已处理（2026-12-01）：`reconcile` 只在数据库事务内持有 `drive.commit` 锁——`cleanupReassignedExports`、`prepareReconcile`（导出修复、图片检查、进度保存）移到 `session.WithSource` 之外；原整库事务拆为三段：`reconcileCleanupTx`（索引清理与离线任务回填，并把被删影片番号写入 payload 的 `RemovedCodes`）、`reconcileEnqueueTx`（每页最多 100 部影片的 PlanScrapes + CreateBulk，一页一个事务，页间释放锁，Claim 与其他写入可穿插进行）、`reconcileFinishTx`（导出通知、Stage=done、payload 保存）。提交后的 Emby 目录清理在锁外执行，失败走 BE-L-02 的补偿重试（`walker.go`、`reconcile.go`）。锁顺序保持 commit → Queue.Lock → 事务，与挂载回调和 `RescrapeMovie` 的既有顺序一致，无反转。
  - 测试：`TestReconcileHoldsSourceLockOnlyForDatabaseCommit`（清理通知/准备期写在锁外、任务创建在锁内）、`TestReconcileBulkFailureKeepsCommittedBatchesForRetry`（第 2 页失败保留第 1 页，重试经 PlanScrapes 复用、无重复 resource key）、`TestScanNotificationsFollowTransactionCommit` 适配三段事务；`go test ./internal/library/... -count=1`、`go test ./internal/app/ -count=1`、`go build ./internal/...`、`go vet`、`gofmt -l` 全部通过；只读子代理 review 确认锁顺序、重试幂等与通知语义。
  - 遗留风险：commit 锁未按 accountID 分片。每批持锁只覆盖单页 DB 写；SQLite 以 WAL + `_txlock(immediate)` + `busy_timeout(5000)` 打开（`database/sqlite.go`），同一时刻本就只有一个写事务，分片只会把进程内排队变成 SQLite busy 失败，收益为零，故不做；单页事务长度由 `reconcileBatchSize=100` 约束。

- [x] **BE-L-02｜高｜部分失败 / 幂等** 事务提交后清理失败会误报任务失败，并永久漏掉清理
  - 位置：`internal/library/scan/reconcile.go:450-469`、`internal/library/scan/walker.go:78`
  - 问题：`tx.OnCommit` 在提交后执行 `os.RemoveAll` 和通知，并返回 `errors.Join`，任务因此被判失败并重试。重试时 Stage 已经是 `"done"`，直接 `return nil`，这次被移除的番号不会再处理，对应 Emby 目录成为孤儿。
  - 建议：提交后的清理失败只记日志，或写入待清理表；也可以把 removed 列表持久化到 payload，由 done 阶段补偿清理。
  - 已处理（2026-12-01）：采用第三个方案。被删影片番号写入 payload 新字段 `RemovedCodes`，与清理事务同事务持久化；`cleanupPendingExports` 在提交、释放锁后删除 Emby 目录并发通知，全部成功才清除列表并保存 payload；失败返回 `*domain.RetryError`，队列按 15s/30s/60s 自动重试，重试进入 `Stage=="done"` 分支只执行 `drainRemovedExports`，不再重跑扫描（`walker.go`）。清理前会检查影片是否已被重新索引，避免误删重建后的新导出；`ensureScanTask` 不再把 Stage=done 的残留任务当作可复用扫描，避免吞掉新的同步请求（`workflow.go`）。
  - 测试：新增 `TestReconcilePersistsRemovedExportsForRetry`（失败后 Stage=done + `RemovedCodes` 持久化，重试真正删除目录并清空列表）、`TestDrainRemovedExportsPreservesRecreatedMovie`、`TestReconcileBulkFailureKeepsCommittedBatchesForRetry`，`internal/library/scan_reuse_test.go` 新增 Stage=done 不复用子测试；`go test ./internal/library/... -count=1`、`go test ./internal/app/ -count=1`、`go build ./internal/...`、`go vet`、`gofmt -l` 全部通过；只读子代理 review 复核，指出并修复了重建影片误删、测试未覆盖实际删除、Stage=done 复用三个问题。
  - 遗留风险：队列最多自动重试 3 次；仍失败时任务标为 failed、`RemovedCodes` 保留在 payload，需手动重试该任务才能继续清理，新的扫描任务不会接管旧任务的待清理列表（如需全自动，可改为待清理表 + 周期 worker，本次未做）。

- [x] **BE-L-03｜高｜数据丢失** 演员订阅 spawn 失败后游标照样推进
  - 位置：`internal/monitor/actor.go:81-89`、`internal/monitor/check.go:152-169`
  - 问题：`spawnMovie` 出错时只记 Warn；`checkActor` 不管 spawn 是否成功，都执行 `cursor = cursor.advance(movies, today)` 并写库。失败的作品被永久视为"已见"。
  - 依据：`for _, movie := range cursor.newWorks(movies) { service.spawnMovie(ctx, record, movie) }; cursor = cursor.advance(movies, today)` ✔已复核
  - 建议：`spawnMovie` 返回 error；有失败时不推进游标（或只推进到连续成功的位置），下一轮重试。
  - 已处理（2026-12-01）：采用"有失败就不推进游标"。`spawnMovie` 记录 Warn 并返回 error；`checkActor` 收集本页全部 spawn 错误，仅当零错误时才把 snapshot/advance 后的游标写库（`LastCheckedAt`、`NextCheckAt`、`AddChecks`、`ClearError` 仍总是更新），失败作品保持"未见"并在下一轮重试；已成功作品靠 `addMovie` 既有的 `(kind,target_id)` 去重与唯一约束冲突回查保持幂等。首次检查部分失败时不落初始基线。复核发现该方案会让首次检查的重试再次进入"首次解析来源"：若首次因 FANZA 瞬时失败回退 JavDB 且部分 spawn 成功，重试时 FANZA 恢复会切换来源，混用两套作品 ID 名空间，故来源解析改按 `Checks == 0`（从未尝试过检查）判断，与游标是否初始化解耦（`check.go`）。聚合错误用 `%w` 包裹 `errors.Join`，`errors.Is` 可追溯具体原因。
  - 测试：重写 `TestActorSubscriptionRetriesFailedWorks`（失败作品比页面最新作早 45 天，超过 `backfillToleranceDays=30`，旧"照样 advance 只剔除失败 ID"方案会在重试时过滤掉它；断言失败后游标逐字节不变、成功作品不重复、重试后整页标记已见）、`TestFirstActorCheckRetriesFailedWorks`（首次失败不落基线，重试后两件均入库且 seen）；新增 `TestFirstCheckFailureKeepsTheResolvedSource`（首次检查 FANZA 失败回退 JavDB 且部分 spawn 失败，重试时 FANZA 恢复也不切换来源、不混入 FANZA 作品）。`go test ./internal/monitor/ -count=1`、`go test ./internal/app/ -count=1`、`go build ./internal/...`、`go vet`、`gofmt -l` 全部通过；只读子代理 review 复核，指出并修复了上述来源切换回归。
  - 遗留风险：作品列表只取第 1 页（JavDB/FANZA 均 40 条）。失败作品若在被挤出第 1 页后才重试，仍无载体恢复（没有待重试表，失败 ID 只存在于未落库的游标与日志中）；部分失败时 `NextCheckAt` 仍为次日，订阅行不记录该错误（`ClearError` + 仅返回给调用方日志），持续失败的订阅每天最多重试一次；若 spawn 成功后的整条记录更新（含 `AddChecks`）本身失败，重试仍会重新解析来源，属既有极端故障窗口。

- [x] **BE-L-04｜高｜性能 / 数据增长** tasks 表无保留策略，且多处按 JSON payload 查询
  - 位置：仓库中搜不到 `Task.Delete`；`internal/library/workflow.go:45-47`、`:218-274`、`internal/library/retry.go:56-57`、`internal/maintenance/service.go:292`
  - 问题：
    - `json_each(payload,'$.reused_tasks')` 和 `sqljson.ValueEQ` 都没有索引可用。
    - maintenance 每次都扫描所有未完成的 scrape 任务，而 failed 任务会永久留在里面。
    - 以上耗时都随历史任务数线性增长。
  - 建议：
    - 增加保留策略，例如 done/failed 超过 N 天就归档或删除行，具体由你决定。
    - 把常用 payload 字段（source、scan_task_id、parent）提升为真实列并建索引；`task_indexes.go:10` 已有表达式索引的先例。
  - 已处理（2026-12-01，保留策略）：按用户方向只删行、不归档、不加外部配置。`maintenance.PruneTasks` 按 `updated_at` 删除超过 30 天的 `done`/`failed` **scrape** 任务；每批最多 500 行，批间释放 SQLite 写锁，避免首次清理长时间阻塞写入；删除语句重复校验 type/status/updated_at，避免与手动重试竞态。`app.Run` 新增每日周期 worker（启动即执行一次），固定常量 `taskRetention=30*24h`、`taskPruneInterval=24h`（`app.go`）。queued/running 任务永不删除。复核发现 scan 任务被 `OfflineDownload.ScanTaskID` 长期引用（离线活动与重加磁力在任务缺失时直接报错），同时是任务列表分组的父行、失败 scan 还承载 BE-L-02 的 `RemovedCodes` 补偿，因此 **scan 任务不参与清理**；逐影片累积的 scrape 任务才是增长主因，已由本次策略覆盖。
  - 测试：`TestPruneTasksDeletesOnlyOldFinishedScrapes`（31 天前的 done/failed scrape 被删；新 done、旧 queued/running、旧 done scan 保留）；`go test ./internal/maintenance/ ./internal/app/ -count=1`、`go test ./internal/... -count=1`、`go build ./internal/...`、`go vet`、`gofmt -l` 全部通过；只读子代理 review 复核，据此把清理范围从全部任务收窄到 scrape。
  - 遗留风险：scan 任务仍无限累积（每次同步/扫描一行，含较大的 ScanProgress payload），量级远低于 scrape；若后续要清理 scan 任务，需同时处理离线下载引用、active 子任务的父行引用和 `RemovedCodes`。原建议第二项（payload 常用字段提为真实列并建索引）未做，30 天窗口内的 JSON 表达式查询仍无索引，但规模已从无限增长变为有界；任务历史页只保留 30 天内的 scrape 记录。

- [x] **BE-L-05｜中｜健壮性** 遇到未注册的任务类型会让整个任务池停摆
  - 位置：`internal/tasks/pool.go:111-113`
  - 问题：`runWorker` 返回 error 会取消 errgroup。只要 DB 里有一条历史遗留或未知类型的任务，扫描池或刮削池就会整池退出，重启后复现。
  - 依据：`return fmt.Errorf("no handler registered for task type %s", job.Type)` ✔已复核
  - 建议：把该任务标记为永久失败，然后继续循环。
  - 已处理（2026-12-01）：`runWorker` 查不到 handler 时不再返回错误：记录 Error 日志后调用 `Queue.Finish`，以 "no handler registered for task type ..." 作为任务错误置为 `failed`（未注册类型不走重试策略，清除 `retry_at`，资源键释放），随后 `continue` 服务同池其他任务。Finish 的瞬时错误重试循环提取为 `pool.finish` 并有界化：最多 3 次；仍失败则调用新增的 `Queue.Fail` 直接置 `failed`（跳过已失败的完成回调，清除 `retry_at` 并唤醒池），避免任务行被删除、payload 解码失败等永久错误无限钉住 worker；`ErrPaused` 特判为不降级失败，保留 running 等重启 `Recover` 重新入队（`pool.go`、`queue.go`）。
  - 测试：`TestPoolKeepsRunningWhenATaskTypeHasNoHandler`（未知 scan 任务失败后 scrape 照常执行，取消返回 nil）、`TestPoolMarksTaskFailedWhenFinishKeepsFailing`（Finish 永久失败时恰好 3 次尝试后 Fail 一次，保留 handler 错误，worker 继续；旧代码会无限重试、测试超时）；`go test ./internal/tasks/ -count=1`、`go test ./internal/app/ -count=1`、`go build ./internal/...`、`go vet`、`gofmt -l` 通过；两轮只读子代理 review 复核，按第二轮意见修正了 ErrPaused 语义与兜底通知。
  - 遗留风险：兜底 `Fail` 本身也因数据库持续不可用而失败时，任务保持 `running`，worker 继续服务其他任务，但该任务及其 resource key 要等下次启动 `Recover` 才能恢复（没有周期性 running 回收；maintenance 只清理 done/failed）。兜底跳过 Finished hook，失败 scrape 的 `movie.scrape_status` 可能停在 pending（仍可重新刮削）。未注册 handler 路径只在"池声明了某 kind 但 Registry 缺 handler"时触发；当前 Pool 与 Queue 共用同一 Registry，app 为两个池都注册了 handler，正常不会命中。DB 中不属于任何池 kind 的历史遗留任务不会被认领，仅留在 queued（保留策略不清理），未做孤儿类型清扫。错误文案为英文原始诊断，会在任务视图直接展示。

- [x] **BE-L-06｜中｜静默降级** 挂载或来源查询出错时返回 nil，云端影片在前端"消失"
  - 位置：`internal/library/library.go:398-407`（mountList）、`:428-433`（mergeSources）
  - 依据：`if err != nil { return nil }`
  - 建议：把错误向上返回（列表接口返回 5xx），或至少记 Warn 并在响应中标记数据不完整。
  - 已处理（2026-12-01）：采用第一方案。`mountList`、`mergeSources`、`cloudSources`、`scope` 改为返回 error（包装为 `load mounted sources` / `load configured sources`）；Movies、BrowseMovies、TopRated、FilterOptions、Movie 详情、PendingCount、MatchingMovies、RescrapeFailed、FailedRescrapeCount 在查询失败时直接返回错误，不再把范围悄悄缩小到本地库导致云端影片消失。API 经统一错误中间件返回 5xx，普通错误使用通用文案，不泄露内部信息。`Source()` 签名没有 error 返回（当前无调用者），失败时记 Warn 并降级为 nil，是唯一保留的容忍路径。
  - 测试：新增 `TestLibraryReadsSurfaceSourceLookupErrors`（来源查询失败时上述读路径均返回错误，Movie 用 `errors.Is` 校验包装链）与 `TestLibraryReadsSurfaceMountLookupErrors`（`DROP TABLE pan_accounts` 制造挂载查询失败，Movies/Movie 返回的错误包含 `load mounted sources`）。`go test ./internal/... -count=1`、`go build ./internal/...`、`go vet ./internal/...`、`gofmt -l internal/library` 全部通过。
  - review 确认（2026-12-01）：只读子代理核对全部调用点、正常路径与 API 错误映射，未发现 high/medium 问题。指出的两处 low 已修：`Source()` 注释删去已不成立的 `catalogue.LocalState` 接口描述；Movie 的测试断言改为 `errors.Is` / 错误信息匹配，能区分新旧行为。
  - 遗留风险：来源或挂载查询失败现在会让依赖云端范围的接口整体报 500，这是本条的预期行为；测试用 `DROP TABLE pan_accounts` 制造 mount 失败，依赖该表没有外键引用。

- [x] **BE-L-07｜中｜吞错** 订阅游标解码失败时静默重置
  - 位置：`internal/monitor/schedule.go:27-32`
  - 问题：`_ = json.Unmarshal(...)` 失败后游标归零，会重放基线，导致重复提交或重新走"首次订阅不下载"的逻辑。
  - 建议：返回错误，本轮跳过该订阅。
  - 已处理（2026-12-01）：`decodeCursor` 改为返回 `(ActorCursor, error)`，空游标仍是正常的未初始化状态。`checkActor` 解码失败时走 `deferCheck`：本轮不检查该订阅、不写游标，记录错误并推迟 1 小时重试，Check 汇总返回该错误。另外两处调用同步收紧：`Update` 恢复订阅时解码失败直接返回错误，不再当作"未初始化"提前重检；`Remove` 迁移作品时任一相关游标损坏会中止删除事务，而不是按空已见集合误删作品。
  - 测试：新增 `TestActorSubscriptionSkipsCorruptCursor`（损坏游标使 Check 报错、游标原样保留、错误落到订阅行、NextCheckAt 推迟、不产生作品）；`TestActorCursor_Initialization` 增加空游标与损坏游标的解码断言，测试辅助改用 `mustDecodeCursor`。`go test ./internal/monitor ./internal/app -count=1`、`go build ./internal/...`、`go vet ./internal/monitor`、`gofmt -l internal/monitor` 全部通过。简单单点修改（一个辅助函数 + 三处调用），按 D2 免 review。
  - 遗留风险：损坏游标会让该订阅每小时重试并持续失败，需人工修复或重新关注；`Remove` 现在会因任一相关订阅的损坏游标而失败，这是为避免误删作品的有意取舍。

- [x] **BE-L-08｜中｜数据残留** 本地扫描只增不删
  - 位置：`internal/library/local.go:84-115`
  - 问题：磁盘上已删除的文件，对应的 file 行永远不会删除；云端 reconcile 有 `removeUnreferencedMovies`，本地没有。
  - 建议：复用云端按 `(account_id, root_id, scan_id)` 清理过期行的逻辑，该索引已存在（`file.go:250-255`）。
  - 已处理（2026-12-01）：没有照搬 scan_id 方案——本地扫描任务由 `ensureScanTask` 创建，payload 从不设置 `ScanID`（只有云端 walker 生成），照搬会在生产静默失效（首轮 review 发现）。改为按行内保存的绝对路径判断：走查完成后查询扫描根下的本地 file 行（`account_id=root_id=local`，用精确 `substr(path,1,length(?)) = ?` 前缀，避免 LIKE 大小写问题），逐个 `os.Stat`，只删除路径不存在或已变成目录的行，再复用 `removeUnreferencedMovies` 删除无文件的影片；结果写入扫描进度 `RemovedFiles/RemovedMovies`。仍存在但本次无法识别的文件（如临时读不到 NFO）会保留。`os.Stat` 在写事务外执行，避免慢盘长时间占用 SQLite 写锁（第二轮 review 意见）。空目录保护：走查未见到任何媒体文件且存在待删行时返回错误、不删除任何行，防止挂载点未挂载时清空本地库。
  - 测试：新增 `TestLocalScanRemovesDeletedFilesAndUnreferencedMovies`、`TestLocalScanCleanupStaysWithinScannedRoot`、`TestLocalScanCleanupKeepsMoviesWithCloudFiles`、`TestLocalScanRemovesDeletedLinkedSTRM`、`TestLocalScanEmptyDirectoryWithoutIndexSucceeds`、`TestLocalScanKeepsIndexWhenDirectoryIsEmpty`、`TestLocalScanKeepsRowsForUnidentifiedFilesStillOnDisk`，以及经 `library.Service.Scan` 任务流的 `TestLocalScanRemovesDeletedFilesThroughTheTaskFlow`（断言进度字段）。`go test ./internal/... -count=1`、`go build ./internal/...`、`go vet`、`gofmt` 全部通过。
  - review 确认（2026-12-01，两轮只读子代理）：第一轮指出初版 scan_id 方案在生产不生效、空目录与"仍存在但未识别"文件存在误删风险，已改为此版；第二轮复核删除谓词、stat 容错、事务与测试，无 high 问题；按意见把 stat 移出写事务、保护改用媒体文件计数、路径变成目录也视为失效，并补齐进度断言与空目录/链接 STRM 用例。
  - 遗留风险：嵌套挂载点单独未挂载而根内其他目录仍有媒体时，全局保护不会触发，对应行仍会被删除；根目录被合法清空后扫描会持续报错（需恢复文件或移除来源），属安全取舍。Windows 下以不同大小写重配同一目录时旧路径行不会被新前缀匹配（既有 file_id 身份模型问题）。stat 与删除之间文件被重新创建时存在一次"行被删、下次扫描重建"的窗口。

- [x] **BE-L-09｜中｜业务流程** 失败重刮的父 workflow 只取 `jobs[0].Source`
  - 位置：`internal/library/movie_actions.go:124`
  - 问题：jobs 跨多个 source 时，父任务的归属会出错。
  - 建议：按 source 分组，每组建一个父任务；或父任务不绑定 source。
  - 已处理（2026-12-01）：采用第一方案，按 source 分组。`RescrapeFailed` 以 `account_id + "\x00" + directory_id` 为 key 维护父任务表；`rescrapeFailedPage` 在事务内为每个有新创建任务的来源各建一个父 workflow（同页先查共享表、再查页内表避免重复），只给 `plan.Create` 的任务回填各自来源的 `ScanTaskID`；提交成功后才把页内新父任务并入共享表，回滚不会留下失效 ID，跨页复用已提交的父任务。`plan.Reused` 的现有任务保持原父任务不变。删除了只取 `jobs[0].Source` 的单父逻辑。
  - 测试：扩展 `TestRescrapeFailedQueuesOnlyFailedMoviesAndMarksThemPending` 为 4 部失败影片、3 个来源（同一 115 挂载 2 部、本地两个目录各 1 部）：断言生成 3 个 BulkRescrape 父任务、同来源影片共享父任务、不同来源与不同本地目录各自成组、影片状态转 pending、二次执行不重复。`go test ./internal/... -count=1`、`go build ./internal/...`、`go vet`、`gofmt` 全部通过。
  - review 确认（2026-12-01）：只读子代理复核跨页复用、事务/回滚、`plan.Reused` 语义与下游（ListTasks/Workflows/metadataGroups、重试、前端任务列表），未发现 high/medium 问题；按意见补强测试，覆盖同来源共享与同 account 不同本地目录。前端 `useActiveScan` 只取一个活跃扫描，多来源批量重刮的进度环与完成通知按父任务分别展示（旧实现为单一汇总），属展示层取舍，未改动。
  - 遗留风险：一次批量重刮可能生成多个父任务，任务列表与通知从 1 条变为每来源 1 条；设置页只显示前 3 条扫描，来源较多时部分父任务需进入完整任务列表查看。任务正确性、重试与计数不受影响。

- [x] **BE-L-10｜低｜生命周期** `warmMetadata` 在 `context.Background()` 上起 goroutine
  - 位置：`internal/offline/add.go:39-49`
  - 问题：服务关停时不会等待它，也无法取消。
  - 建议：使用服务根 ctx 并在 Close 时 Wait，或交给已有的任务队列。
  - 已处理（2026-12-01）：采用第一方案。`offline.Service` 新增服务根 ctx/cancel 与 `sync.WaitGroup`；`warmMetadata` 的 60 秒超时改为基于根 ctx，启动前 `Add`、结束时 `Done`；新增 `Close()` 取消根 ctx 并等待所有预热 goroutine 退出。`app.App.Close` 最先调用 `offline.Close()`——此时 HTTP 服务已关闭、不会再有新的预热请求，随后才关闭 metadata 等服务，保证在途 Resolve 先结束。未采用任务队列方案：预热只是尽力而为的缓存填充，为它建任务会引入不必要的调度与重试语义。
  - 测试：新增 `TestWarmMetadataCloseCancelsAndWaits`（Resolve 阻塞直到 ctx 取消，Close 返回前预热必须结束）。`go test ./internal/... -count=1`、`go build ./internal/...`、`go vet`、`gofmt` 全部通过。简单生命周期修改（3 个源码文件 + 1 个测试），按 D2 免 review。
  - 遗留风险：`Close` 依赖调用方在停止接收新请求之后调用（当前 `App.Run` 先 `Shutdown` HTTP 再 `Close`）；若将来有其他入口在关停后继续调用 `AddForAccount`，`WaitGroup.Add` 与 `Wait` 并发属误用，需要额外的关闭态保护。

- [x] **BE-L-11｜低｜吞错** `distinctMovieNames` 中错误处理不一致
  - 位置：`internal/library/library.go:921-933`
  - 问题：maker/series 查询失败返回空列表，同一函数里 actor 查询失败却返回 err。
  - 建议：统一返回 error。
  - 已处理（2026-12-01）：`distinctMovieNames` 改为返回 `([]FilterOption, error)`，查询失败时包装为 `list <field> filter values` 向上返回；`FilterOptions` 对 maker、series 两次调用都检查错误，与 actor 查询一致。
  - 测试：新增 `TestFilterOptionsSurfacesMovieQueryErrors`（用 ent 拦截器让 MovieQuery 返回错误，断言 FilterOptions 通过 `errors.Is` 返回该错误）。`go test ./internal/library/ ./internal/app -count=1`、`go build ./internal/...`、`go vet ./internal/library/`、`gofmt` 全部通过。简单单点修改，按 D2 免 review。
  - 遗留风险：无。筛选值查询失败现在会让筛选接口返回 500，这是本条的预期行为。

- [x] **BE-L-12｜低｜吞错** 扫描中有多处吞错
  - 位置：`internal/library/scan/walker.go:213`、`:224`、`internal/library/scan/local_ingest.go:328`
  - 问题：
    - checkpoint 用 `_ = json.Unmarshal` 解码，失败时会从头扫描；
    - `err == nil` 的判断把 DB 错误当成"不存在"；
    - `body, _ := os.ReadFile` 读 NFO 失败后当作空内容处理。
  - 建议：区分 NotFound 和其他错误，其他错误上抛或记 Warn。
  - 已处理（2026-12-01）：
    - checkpoint 解码抽成 `resumeDirectories`：解析失败记 Warn 并显式返回 nil，从根目录重新扫描；同时消除"半解码列表被当作剩余目录"导致漏扫目录的隐患。
    - resume 时加载已索引番号的 DB 查询失败改为包装上抛（`load indexed movie codes`），不再当作空集合继续。
    - `identifyMedia` 读取 `.strm` 内容失败改为返回错误（`read local .strm <path>`），不再静默退化为 hash 身份。审计描述为读 NFO，包内唯一的 `body, _ := os.ReadFile` 实际是读取 `.strm` 媒体文件。
  - 测试：新增 `TestResumeDirectoriesRestartsOnCorruptCheckpoint`（有效/空/损坏/截断）、`TestWalkSurfacesResumeCodeLookupErrors`（拦截 MovieQuery 返回错误，walk 通过 `errors.Is` 上报）、`TestIdentifyMediaSurfacesSTRMReadErrors`。`go test ./internal/library/... ./internal/app -count=1`、`go build ./internal/...`、`go vet ./internal/library/scan/`、`gofmt` 全部通过。简单单点修改，按 D2 免 review。
  - 遗留风险：`.strm` 暂时不可读会让整次扫描失败并重试（而不是用 hash 身份入库、之后再产生重复行），这是有意的取舍；checkpoint 损坏时从头扫描仍会多耗一次全量遍历，但不会再漏目录。

#### 性能（DB、索引、全量加载）

- [x] **BE-L-13｜中｜写放大** 扫描时每个目录都序列化剩余目录列表并写库
  - 位置：`internal/library/scan/walker.go:230-247`、`internal/tasks/pause.go:24-33`、`:67-90`
  - 问题：`json.Marshal(r.directories[next:])` 每个目录执行一次，总量为 O(N²)，写库 O(N) 次。每次 `Checkpoint` 都从 DB 读设置，没用 queue 已缓存的暂停状态。
  - 建议：按时间（如 5 秒）或每 K 个目录节流；只存游标，目录列表只在开始时写一次；Checkpoint 读内存中的暂停状态。
  - 已处理（2026-12-02）：
    - walk 改为每 25 个目录（`checkpointEvery`）才调用新增的 `saveCheckpoint` 序列化剩余目录并写库，写次数从 O(N) 降为 O(N/25)；暂停检出时先精确 flush 到当前目录再返回 `ErrPaused`，flush 失败用 `errors.Join` 保留暂停语义。
    - 目录是在遍历中增量发现的，剩余列表必须持久化才能避免漏扫，因此未采用“只存游标”方案；崩溃/暂停最多重扫最近 25 个目录，scan marker 与分块提交已支持幂等重扫。
    - chunk 提交落库的计数改为 checkpoint 时刻的快照（`saveCheckpoint` 同时设置 `checkpointProgress`），保证与持久的 `Checkpoint` 边界一致，修复了只读 review 发现的“节流窗口内崩溃导致恢复后计数重复累加”问题。
    - 新增 `tasks.Service.Checkpoint`：暂停检查走 `queue.libraryPaused` 的内存缓存（`SetLibraryPaused` 是唯一写者），walk 与 reconcile 不再每目录/每批读 settings 表；`tasksSvc` 为空时回退到原 `tasks.Checkpoint`。
  - 测试：新增 `TestScanThrottlesCheckpointWrites`（30 个目录恰好写 2 次）、`TestScanCheckpointCountersMatchResumePoint`（第 3 个 chunk 提交后中断，断言落库计数属于 checkpoint 边界、恢复后 `DirectoriesScanned=30`/`FilesScanned=3` 无重复；已验证旧实现会失败）、`TestServiceCheckpointUsesCachedPauseState`（旁路写库不触发重读、`SetLibraryPaused` 后立即生效）。`go test ./internal/tasks/ ./internal/library/ ./internal/library/scan/ ./internal/app/ -count=1`、`go build ./internal/...`、`go vet`、`gofmt -l` 全部通过；子代理两轮只读 review，第一轮发现的计数问题已修复，第二轮确认无遗留问题。
  - 遗留风险：崩溃/取消最多重扫 25 个目录（幂等，但多耗网盘请求）；两次 checkpoint 之间 chunk 提交写的是 checkpoint 时刻的计数，扫描期间的 UI 进度会落后于实际，下一次 checkpoint 或结束时追平；暂停缓存为进程内状态，绕过 `SetLibraryPaused` 直接改库不会被运行中的扫描感知（与 queue 既有假设一致）。

- [x] **BE-L-14｜中｜CPU / 画质** 本地重扫没有变更检测，图片每次都重新编码
  - 位置：`internal/library/scan/local_ingest.go`（`sidecarSignature` / `importDecisions` / `ingestBatch`）、`internal/image/cache.go`（`Restore` / `saveSource` / `saveBytes`）、`internal/ent/schema/file.go`
  - 问题：每次重扫都会重新解析 NFO，图片以 JPEG q90 重新编码（有损），并重复写元数据、状态和 artwork。
  - 建议：在 file 行记录 NFO 和图片的 mtime/size，没变就跳过；源图已是合规的 JPEG 时直接复制字节。
  - 已处理（2026-12-02）：
    - `files` 新增 `sidecar_signature`，记录 NFO / poster / fanart 的绝对路径、size 与 mtime（UnixNano）。重扫时 `importDecisions` 每批只查一次 file 行（`WithMovie`），签名一致且电影缓存 artwork 完整（或无需导入 artwork）时跳过 `prepareMedia`，事务内跳过元数据、状态、artwork 写入与 Emby 通知，仅继续索引字幕。
    - 手工修正的电影无条件跳过 sidecar 预处理（事务原本就会忽略其 sidecar）；Miyabi 导出仍走既有 `settled` 分支；缓存中的 artwork 被清理时会强制重新导入。
    - 签名只在 sidecar 全部成功读取/处理后写入；NFO 解析失败、fanart 读取失败、图片恢复失败或 `SaveMovieMetadata` 失败都会保持空签名，下次扫描重试。文件事实（name/size/path）变化的本地行不会命中跳过。
    - 无 sidecar 的普通本地视频也参与 unchanged 判定，重扫不再重复发送 Emby 通知。
    - JPEG 直拷：`Restore` 对已是合法 JPEG 的 poster/fanart 直接按源字节 sha256 落缓存（`saveSource` → `saveBytes`），不再有损重编码；缩略图仍需解码缩放。
  - 测试：新增 `TestLocalRescanSkipsUnchangedSidecars`（首次导入→未变重扫不覆盖后续 rescrape→NFO 变化重新应用）、`TestLocalRescanRestoresMissingCachedArtwork`（删除缓存项后强制恢复，恢复后再次跳过）、`TestLocalRescanRetriesBrokenNFO`（损坏 NFO 不写签名）、`TestLocalRescanRetriesFailedMetadataWrite`（非法 premiered 触发保存失败，两次扫描均重试且签名为空）、`TestLocalRescanReimportsChangedPoster`（poster 变化重新导入）、`TestLocalRescanReimportsWhenMediaFileChanges`（媒体文件 size 变化不命中跳过）、`TestLocalRescanSkipsSidecarlessVideos`（无 sidecar 视频重扫不重复通知）、`TestRestoreKeepsJPEGSourceBytes`（缓存键等于源字节 sha256）。`go test ./internal/tasks/ ./internal/library/ ./internal/library/scan/ ./internal/image/ ./internal/app/ -count=1`、`go vet`、`gofmt -l` 全部通过；两轮只读 review 通过。
  - 遗留风险：变更检测是 size+mtime 启发式——内容不变但 mtime 变化会多导一次（幂等）；内容变化但 size/mtime 被保留（如 `cp -p` / rsync `-t` 覆盖）则不会察觉，需等下次变化或缓存清理。`ScrapeStatusFailed` 的电影会记录签名但不应用 NFO，后续批量重刮成功后本地重扫也不会再用旧 NFO 覆盖，只有 sidecar 变化才重新触发。直拷保留源 JPEG 的 EXIF 方向/CMYK 等信息（刮削 poster 同样受影响），识别 EXIF 的客户端显示一致，缩略图仍按解码后的方向生成。

- [x] **BE-L-15｜中｜N+1 / 写放大** 离线任务同步时逐条查挂载，并无条件写 ObservedAt
  - 位置：`internal/offline/sync.go:159-232`、`internal/offline/recovery.go:24-33`
  - 问题：每条记录调用一次 `currentMountFor`，而调用方已经持有 source；每个 30 秒周期，所有 running 任务都写一次 `ObservedAt=now`。
  - 建议：把 source 和 mount 作为参数传入；状态没变时不写库，或限频（例如超过 5 分钟才写一次）。
  - 已处理（2026-12-02）：
    - 挂载查询改为惰性：`updateTask` 只在远端任务完成、且确实需要排队 targeted scan 时才调用 `currentMountFor`，running/failed 记录的常规同步不再查询。未采用“轮询开始时把 mount 传参”的方案：`TestOfflineSyncRespectsSourceChangesDuringRemotePolling` 要求远程轮询中途切换/清空挂载后不得在旧挂载上排队扫描，完成时必须实时确认当前挂载。
    - 写放大：状态与进度（status / progress / RemoteStatus / ProgressAt / Stalled / RetryAt / Failures / 错误文案）无变化，且持久化的 `ObservedAt` 距 now 小于新增的 `observationRefresh`（45s = `observationGap`/2）时跳过 UPDATE；达到刷新间隔只刷新观察时间。30 秒轮询下进度不变的任务最多每 60 秒写一次，状态变化仍立即落库。
  - 测试：新增 `TestOfflineSyncThrottlesUnchangedObservationWrites`（窗口内未变化不重写 ObservedAt；到达 45 秒只刷新观察时间、`ProgressAt` 保持不变；进度变化与 Waiting→Running 状态变化均立即持久化）。`go test ./internal/offline/ -count=1`、`go build ./internal/...`、`go vet ./internal/offline/`、`gofmt -l internal/offline/` 全部通过；子代理只读 review 确认无漏写/漏通知、ObservedAt 陈旧上界小于 `observationGap`、惰性挂载保持换挂载语义，已按其建议补充测试断言与注释。
  - 遗留风险：未按条目建议限频到 5 分钟——`recoverSource`/`markStalled` 依赖 `ObservedAt` 距 now ≤ `observationGap`（90s）判定观察新鲜，超过会阻断 stall 检测，因此刷新间隔取 45s；进度不变的任务仍至少每 45 秒写一次，无法完全零写；`ProgressUnknown` 的任务仍每轮写（既有语义：每轮重置 ProgressAt）。完成路径仍会查询一次挂载（数量与完成事件同级，且是语义必需）；该查询现在位于写事务内，当前连接池未限流且为 WAL、无阻塞，若将来限制为单连接需移回事务外。

- [x] **BE-L-16｜中｜全量加载** 离线活动页没有 limit
  - 位置：`internal/offline/projection.go:71-134`、`:276-285`、`internal/api/offline.go:38-49`
  - 问题：`latestOfflineTasks` 不设上限，随后的 `library.Workflows` 又触发 N 次查询（见 BE-L-17）。“离线活动页”实际是 `GET /api/offline/tasks` 接口，由全局任务通知组件轮询消费，并非独立页面。
  - 建议：分页或限定时间窗口；Workflows 改为批量查询。
  - 已处理（2026-12-02）：
    - 通知流有界：`activityFor` 分两次查询，所有 running 与等待文件位置的 done 任务不限量，其余终态记录按 hash 取最新后按 `updated_at DESC, id DESC` 取前 50（`activityHistoryLimit`）；合并后按 ID 降序并按 hash 只保留最新一条，避免同 hash 跨状态重复。窗口按最后变更时间而非提交 ID，慢下载刚完成时不会被新提交挤出通知流。
    - 电影详情页不再复用通知流：新增 `ActivityForCode` 与 `GET /api/offline/tasks?code=...`，跨挂载返回该影片每个 hash 的最新记录，不受通知窗口限制；前端 `useMovieOfflineTasks` 改用独立 query（key `['offline','code',code]`），SSE 与添加/控制操作经 `offlineKeys.all` 前缀失效刷新。
    - 乐观更新覆盖两个 query：`useAddOffline` 与 `useOfflineControl`（新增可选 `movieID` 参数）在 `onMutate` 快照并通过 `updateIfCurrent` 同时更新通知流与对应 code query，避免电影页按钮在刷新完成前回退为可再次提交；`magnets.tsx` 改用 `useTaskStreamConnected()`（无 Provider 时安全返回 false）决定是否轮询。
    - 通知组件仍请求不带 code 的列表；接口字段不变。
  - 测试：新增 `TestOfflineActivityForCodeIsIndependentOfHistoryLimit`（55 条同 code 终态 + 1 running：code 查询返回 56、通知流只返回 51）、`TestOfflineActivityLimitsFinishedHistory`（55 done + 旧 running + 旧 done-awaiting → 52）、`TestOfflineActivityWindowFollowsLastUpdate`（最低 ID 的 running 任务最后完成并更新 updated_at 后仍在 50 条窗口内）、`TestOfflineActivityKeepsNewestRecordPerHash`、`TestOfflineActivityLimitAppliesAfterGrouping`（300 条终态/50 个 hash 返回 50，验证 limit 作用于分组后）。`go test ./internal/offline/ ./internal/library/ ./internal/api/ ./internal/app/ ./internal/tasks/ -count=1`、`go build ./internal/...`、`go vet ./internal/offline/ ./internal/api/`、`gofmt -l`、`npm run typecheck`、`npm run lint`、`npm test`（194 tests）全部通过；子代理只读 review 发现“同 hash 跨状态重复返回”“done-awaiting 可能被截断”“code query 缺乐观更新”“完成窗口按提交 ID 可能丢通知”，均已修复并补测试。
  - 遗留风险：通知流只保留最近变更的 50 条终态，更早任务的 toast 会 dismiss 且不再通知（历史可通过电影页 code 查询看到）；failed 等待重试、done 但扫描仍 queued/running 的长尾任务若持续无变更且超出窗口会从通知流消失（后台流程不受影响）；`latestOfflineTasks` 的按 hash 去重子查询仍扫描该挂载全部历史行（返回量受限，扫描量未变）；code 查询不设上限，单影片不同 hash 的历史数量理论上无界（实际远小于全库历史）。

- [x] **BE-L-17｜中｜N+1** `metadataGroups` 对每个父任务单独查询 ReusedTasks
  - 位置：`internal/library/workflow.go:149-278`
  - 建议：收集所有 id 后用一次 `IDIn(...)` 查询，在内存中分组。
  - 已处理（2026-12-02）：
    - 先在 Go 中汇总并去重所有父任务 `ReusedTasks` 的引用（同一父任务内重复引用只计一次），`loadReusedTaskEntries` 用一次 SQL 加载全部被引用的 scrape 任务（id/status/error/updated_at/retry_at，`metadata_ready` 在 SQLite 内提取；ID 数组经 `json_each(?)` 展开，规避绑定参数上限）。
    - `groupReusedTasks` 在内存中按 parent/type/status 复现原窗口函数分组：count、retrying（queued 且 retry_at 非空）、metadata_ready 取或、Error/UpdatedAt 取最新（平局 id 最大）；同一子任务被多个父任务引用时分别计入。
  - 测试：现有 `TestReusedTasksContributeProgressAndCanBeRetried`（复用任务进度与重试）、`TestLargeSharedWorkflowAvoidsSQLiteParameterLimit`（40,000 个重复引用，验证去重与参数上限）通过；`go test ./internal/library/ -count=1`、`go build ./internal/...`、`go vet`、`gofmt` 全部通过。
  - 遗留风险：一次查询会把所有被引用子任务的轻量列加载到内存（不解码完整 payload），父任务/引用数极大时内存占用随引用总量增长；分组结果顺序不再由 SQL 决定，但调用方按 parent 桶累加，不受影响。

- [x] **BE-L-18｜中｜重复往返** 网盘的每次 List/Info 都至少查 2 次 DB
  - 位置：`internal/drive/account_session.go:31-41`、`:129-151`、`internal/drive/accounts.go:146-167`、`internal/drive/session.go:40-70`
  - 问题：`accountRecord` → 请求 → `checkSource→Mount`，扫描大目录时开销会被放大。
  - 建议：在扫描会话内缓存账号和挂载快照，只在 commit 时校验一次版本。
  - 已处理（2026-12-02）：
    - `checkSource` 不再调用 `Mount`（即不再执行第二次 `accountRecord`），只比较内存中的授权版本；挂载变更的唯一写路径 `saveAccountMount` 与 `removeAccount` 都会 bump 该版本。`List`/`Info`/`Read`/`PlayURL`/`DownloadURL` 每次从 2 次 PanAccount 查询降为 1 次，`WithSource`（commit 前校验）从 1 次降为 0 次，`AddOffline`/`RemoveOffline` 同样少一次。
    - 消除“版本与快照错配”窗口：`saveAccountMount` 改为 DB 写入成功后 bump（写入失败或账号不存在时不失效旧会话）；`OpenSource` 先读授权版本、再读账号行快照。若挂载正在变化，会话创建要么读到新目录被校验拒绝，要么随后被版本提升失效，不会把新版本和旧目录配在一起。
    - 挂载快照仍由会话的 `s.source` 持有；请求开始时的 `accountRecord` 继续承担 token 读取与目录初检。未缓存 token：保留这次查询以避免会话缓存与后台刷新/重新授权产生陈旧 token、并发写和额外的 401 重试，同时它仍是挂载的 DB 兜底。
  - 测试：新增 `TestReadUsesSingleAccountQuery`（用 ent 拦截器断言 `sess.Info` 只触发 1 次 PanAccount 查询）、`TestCommitRejectsChangedMount`（清空挂载后 `WithSource` 返回 `ErrSourceChanged`，锁定 commit 校验不依赖 DB 查询）；现有 `TestReadRejectsMountChangedDuringRequest`（请求过程中清空挂载）、`TestOpenSourceRejectsChangedMount`（打开后清空挂载）继续通过。`go test ./internal/drive/ ./internal/offline/ ./internal/library/ ./internal/library/scan/ ./internal/playback/ ./internal/strm/ ./internal/api/ ./internal/app/ -count=1`、`go build ./internal/...`、`go vet ./internal/drive/`、`gofmt` 全部通过；子代理只读 review 确认读取路径无漏检。
  - 遗留风险：授权版本是进程内状态，默认单实例直连 SQLite；若其他进程绕过 Drive 直接修改 `pan_accounts.directory_id`，读取不会察觉，直到该账号下一次经本进程变更挂载或账号。DB 写入失败时不再 bump，旧会话继续有效（挂载实际未变，语义正确）。`saveAccountMount` 写完到 bump 之间、`removeAccount` 删除到 bump 之间各存在一个微秒级窗口，旧会话的 `AddOffline`/`Commit` 可能在此期间通过（读取路径会读账号行并拒绝）；彻底消除需要把写入与版本失效原子化，未在本轮引入额外锁。

- [x] **BE-L-19｜中｜重复往返** HLS 每个分片请求都要 `OpenSource` 查一次 DB
  - 位置：`internal/playback/session.go:27-48`、`:100-112`、`internal/playback/proxy.go:27-49`、`internal/drive/drive.go:189-213`
  - 建议：会话创建时解析 source 并缓存在 session 上（session 本身有 TTL）。
  - 已处理（2026-12-02）：
    - `playSession` 创建时缓存 `authVersion`（来自创建播放源时已打开的 drive.Session）；播放列表/分片请求的 `resource` 不再调用 `OpenSource`，只比较 `Drive.AuthorizationVersion` 的内存值。挂载或账号变更时仍释放会话并返回“登录账号或媒体目录已变更，请重新播放”，行为语义不变。
    - 会话的 `source` 已含解析后的 provider；proxy 改用新增的 `Drive.OpenMediaByProvider` 直接选择客户端，不再经 `OpenMediaFor` 按 accountID 查账号行。HLS 分片路径上的 PanAccount 查询从每请求 2 次降为 0 次（会话创建时的一次 `OpenSource` 保留）。
    - `OpenMediaFor` 保留（BE-L-36 建议使用）并复用 `OpenMediaByProvider`；`accountAuthVersion` 导出为 `AuthorizationVersion` 供 playback 比较。
  - 测试：新增 `TestResourceUsesSessionAuthorizationVersion`（数据库/客户端为 nil 的 Drive + 版本一致的会话可通过，锁定 `resource` 不再访问 `OpenSource`）与 `TestResourceRejectsChangedAuthorizationVersion`（版本不一致返回 NotFound 并释放会话）；更新 `createSession`/`resource` 的调用与测试。`go test ./internal/drive/ ./internal/playback/ ./internal/strm/ ./internal/api/ ./internal/app/ -count=1`、`go build ./internal/...`、`go vet ./internal/drive/ ./internal/playback/`、`gofmt` 全部通过；子代理只读 review 未发现高/中风险。
  - 遗留风险：播放会话在 TTL 内使用创建时的 provider 与授权版本快照。版本比较比旧的“目录 ID + token 是否为空”更严格：挂载/账号变更、重新登录（登录会 bump 授权版本）都会立即打断正在播放的会话并提示重新播放，即使目录实际未变（幂等重挂载/重新登录属误杀，重试即可恢复）；token 自动刷新不 bump，不影响播放。极窄的 Close 与分片并发窗口不再检查 `closedState`，最坏向已关闭的 client 发一次请求。授权版本是进程内状态，与 BE-L-18 相同的单实例假设。

- [x] **BE-L-20｜中｜重复查询** 同一个详情请求加载了两次挂载
  - 位置：`internal/library/detail.go:24-105`、`internal/library/library.go:415-440`、`internal/drive/accounts.go:117-150`
  - 建议：每个请求只算一次 scope 并往下传；挂载列表按 drive 的 revision 做进程内缓存。
  - 已处理（2026-12-02）：
    - `Movie` 详情请求先加载一次合并后的 sources，用 `detailRecordInScope` 复用 `fileScope(sources)` 查询影片；随后的 source badge/flags 直接复用同一份 sources，不再第二次调用 `mountList`/`mergeSources`。`Preview` 仍走 `detailRecord`（内部只算一次 scope）。
    - 挂载缓存下沉到 `Drive.Mounts`：按内部挂载版本缓存查询结果，缓存命中返回副本；`saveAccountMount` 写库成功与 `removeAccount` 删除成功后递增版本。生产装配下 `Options.Sources`（`source.LibrarySources`）内部还会再调用一次 `Drive.Mounts`，下沉后命中同一缓存——详情请求的挂载 DB 查询从冷启动 2 次/热缓存 1 次降为冷启动 1 次/热缓存 0 次，其他列表请求同样受益。`mergeSources` 每次仍执行以合并可能变化的配置来源。
    - 未做单飞：并发首次请求可能各自查询一次，结果一致；查询期间版本变化时本次仍返回查询到的快照，下次重新加载，与无缓存时的语义一致。
  - 测试：新增 `TestMountsCacheFollowsMountVersion`（Drive：连续两次 `Mounts` 只查 1 次 PanAccount；换挂载、断开账号后版本递增并重新查询）、`TestMovieComputesScopeOnce`（模拟生产 `Sources` 回调也读挂载，详情请求只解析一次 sources）。`go test ./internal/... -count=1`、`go build ./internal/...`、`go vet ./internal/drive/ ./internal/library/`、`gofmt` 全部通过；子代理只读 review 发现“生产 Sources 回调仍会二次查询挂载”，已通过缓存下沉修复。
  - 遗留风险：挂载版本是进程内状态，与 BE-L-18 相同的单实例假设；其他进程绕过 Drive 直接修改 `pan_accounts` 不会使缓存失效。写入成功到版本递增之间的微秒窗口内缓存可能短暂返回旧挂载。缓存没有主动清除入口，挂载变更前一直持有最近一次挂载快照（数据量很小）。

- [x] **BE-L-21｜中｜重复解析** 同一页的 file 行查了两次
  - 位置：`internal/library/scan/walker.go:398-403`（`indexDirectory` 的 `applyKnownCodes`）、`internal/library/scan/persist.go:37-45`（`processPageTx` 的 previous 查询）
  - 建议：把第一次查到的结果随 page 传给 persist。
  - 已评估（2026-12-02）：**不实施**。两次查询之间隔着 `ResolveNFOCodes`，它会读取 sidecar NFO；读取期间可能发生并发身份确认（测试中的 `readMetadata` 会把影片从 Failed 改为 Done）。persist 的 `directoryPartConflict` 与 unchanged 判断必须读取自己事务内的最新 file/movie 行，复用 `applyKnownCodes` 在 NFO 解析前加载的快照会漏检并发确认。该查询本身也不是 persist 所需数据的超集：`preserveUnchanged` 为真时只取 `HasMovie` 行（为假时只取手工码行），且字段缺少 unchanged 判断所需的 `ParentID/PickCode/UploadTime/RootID/Path`。实际尝试（`applyKnownCodes` 返回 map，`savePage`/`processPageTx` 增加 `previousFiles` 参数）后，`TestScanRetriesWholePartGroupWhenAnIdentityIsConfirmedConcurrently` 立即失败（`expected an identity retry, got <nil>`），说明复用会把已确认身份的分段错误并入目录级影片。只对 `video.DirectoryCode != ""` 的行重读也不可取：unchanged 判断同样使用该快照，其余行仍可能覆盖并发更新。
  - 未改动代码。若后续要减少这次查询，需要把 `applyKnownCodes`/`ResolveNFOCodes` 一并重构进页级事务，并重新设计目录级 shared/firstCode 判定，属于较大改动，不在本轮范围。
  - 测试：回退后 `go test ./internal/library/scan/ ./internal/library/ -count=1`（含上述并发重试测试）与 `go test ./internal/... -count=1` 全量通过。
  - 遗留风险：存在 sidecar 的目录每页保留两次 file 读取（目录级一次 + 每页事务内一次）；这是当前并发安全语义的边界，查询按 `file_id` IN 索引，单页最多 100 行，开销可控。

- [x] **BE-L-22｜低｜全量加载** `rescrapeMounts` 取回全部 file 行后在 Go 里去重
  - 位置：`internal/library/movie_actions.go:233-257`
  - 建议：改用 `.Unique(true).Select(file.FieldAccountID).Strings(ctx)`（或 `GroupBy`）。
  - 已处理（2026-12-02）：
    - `rescrapeMounts` 改为 `Unique(true).Select(file.FieldAccountID).Strings(ctx)`，由 SQLite 的 `SELECT DISTINCT file.account_id` 直接返回去重后的账号列表，不再把所有失败影片的 file 行加载到内存；删除 Go 内的 `mounts[...]` 去重判断。
    - 过滤条件不变（排除本地账号 + `HasMovieWith(Failed)` 的 EXISTS 子查询）；每个账号仍只调用一次 `Drive.Mount`，无挂载账号继续被跳过。
  - 测试：现有 `TestRescrapeFailedQueuesOnlyFailedMoviesAndMarksThemPending`（同一 115 账号的两个失败影片共享 mount 与批量工作流）及全部 rescrape 测试通过；`go test ./internal/library/ -count=1`、`go test ./internal/... -count=1` 全量通过；`gofmt` 无差异。
  - 遗留风险：DISTINCT 作用于过滤后的账号列，与原 Go 去重语义一致；若未来为该查询加入 `Order`，所选列受 DISTINCT 约束（当前不需要排序）。

- [x] **BE-L-23｜低｜重复计算** 历史记录读取整列 metadata 来计算评分
  - 位置：`internal/playback/history.go:157`、`:200`
  - 问题：`movie.rating10` 列已经由 schema hook 派生（`internal/ent/schema/movie.go:109-133`）。
  - 建议：直接 Select `rating10`。
  - 已处理（2026-12-02）：
    - `History` 的 movie 查询改为 `Select(... movie.FieldRating10)`，不再读取 `rating` 与整列 `metadata`；列表项直接使用 `item.Rating10`，删除 `NormalizeRating10(ValueOrZero(item.Rating), doc.RatingMax)` 的重复计算。
    - 评分来源与影片库列表 `movieItem`（`internal/library/library.go:613`）一致，避免同一影片在两个页面显示不同评分。
  - 测试：`TestWatchHistorySaveResumeAndClear` 增加评分断言（影片 `SetRating(4.5)`，hook 派生 `rating10=9`，History 返回 9，锁定查询确实读取派生列而不是遗漏 Select 后取零值）；`go test ./internal/playback/ -count=1`、`go test ./internal/... -count=1` 全量通过；`gofmt` 无差异。
  - 遗留风险：`rating10` 是 2026-11-20（45eca33）引入的派生列，没有历史数据回填；升级前已存在且此后未再写入 rating/metadata 的影片，rating10 保持默认 0。影片库列表自该提交起已使用 rating10，历史页现在与其一致（均可能显示 0），重新刮削/更新后恢复。hook 在仅更新 rating 而不带 metadata 时按 5 分制归一化，可能与旧历史页用 `metadata.rating_max` 重算的结果不同，现在统一为列表所用的规范值。

- [x] **BE-L-24｜低｜全量加载** 每次预览图请求都加载完整的 movie 行
  - 位置：`internal/library/detail.go:105-113`、`:117-137`
  - 建议：只 Select 需要的列。
  - 已处理（2026-12-02）：
    - `Preview` 改为调用 `detailRecord(ctx, id, movie.FieldMetadata)`；`detailRecord`/`detailRecordInScope` 增加可选 `fields ...string`，传入字段时使用 `Select(fields...).Only(ctx)`。预览图请求只读取 `metadata` 一列，仍保留 `HasFilesWith(scope)` 的媒体库范围校验与 404 映射。
    - 影片详情等其他调用不传字段，继续加载完整行，行为不变。
  - 测试：现有 `TestSavedDetailNeedsNoJavDBAndKeepsSourceIdentities`（预览图候选、index 越界 404、移出 scope 后 404）与 `TestDetailSourceRequiresMountedAccount` 通过；`go test ./internal/library/ -count=1`、`go test ./internal/... -count=1` 全量通过；`gofmt` 无差异。
  - 遗留风险：预览图请求仍需先执行一次挂载/scope 计算（权限校验必需），本次只减少读取列、不减少 SQL 次数；`metadata` 是 JSON 列，仍是该请求的主要数据量。

- [x] **BE-L-25｜低｜全量加载** `retainedArtwork` 加载全部影片和所有未完成任务
  - 位置：`internal/maintenance/service.go:341-406`
  - 问题：与 BE-L-04 叠加后会越来越慢。
  - 建议：只 Select 图片相关列，分批迭代。
  - 已处理（2026-12-02）：
    - 未完成 scrape 任务与影片两段查询都改为按主键 keyset 分页（`artworkReferenceBatchSize = 500`，`id > lastID ORDER BY id LIMIT 500`），逐批并入同一个 retained 集合；峰值内存从“全部行 + 集合”降为“单批行 + 集合”。列投影保持原样：任务只取 payload 中 poster/fanart/thumbnail 三个 JSON 字段，影片只取 ID 与封面三列。
    - 任务分页仍全部先于影片分页执行，保持原有“先读任务、后读影片”的交接顺序；任务完成先写影片引用再置 done，因此分页不改变原有防漏检语义。
  - 测试：新增 `TestDataCleanupReadsArtworkReferencesInBatches`（填充 500 条影片/任务，让带图片引用的最后一条落在第 501 行，断言两段查询的后续分页引用在 `ClearCache` 后都保留）；现有 `TestDataCleanupPreservesAllLibraryAndUnfinishedTaskReferences`、`TestDataCleanupRetainsArtworkWhenCoverFinishesBetweenReferenceQueries` 等通过。`go test ./internal/maintenance/ -count=1`、`go test ./internal/... -count=1` 全量通过，`go build ./internal/...`、`go vet ./internal/maintenance/`、`gofmt` 通过。
  - 遗留风险：retained 集合本身仍随影片总数线性增长（`Prune`/`Stats` 需要完整集合判断缓存文件是否仍被引用），分页只降低峰值行切片与单次结果集大小；两段查询之间没有事务级快照，仍依赖 artwork 锁与“先任务后影片”的读取顺序保证不误删。

- [x] **BE-L-26｜低｜N+1** 两处在循环中执行 `.Exist`
  - 位置：`internal/library/scan/reconcile.go:52-100`、`:305-330`、`internal/library/scan/local.go:338-398`、`internal/library/scan/local_ingest.go:281`
  - 建议：先用 `CodeIn(...)` 查出存在集合，再在内存中判断。
  - 已处理（2026-12-02）：
    - 导出清理：新增 `recreatedMovieCodes`，用 `movie.CodeIn(chunk...).Select(movie.FieldCode)` 按 500 个番号分批查出仍存在的集合（分批同时规避 SQLite 绑定变量上限）；`cleanupReassignedExports` 与 `cleanupRemovedExports` 中逐项 `.Exist` 改为内存判断。`EmbyDir` 或代码列表为空时不发查询；查询失败时不再逐项删目录，`RemovedCodes`/`ObsoleteCodes` 保持原样等待重试。
    - 本地字幕：新增 `localSubtitleIndex`，`ingestBatch` 在事务内按候选影片 ID 一次 `Subtitle.MovieIDIn(...)` 预取已有字幕的 storage_path 与“已导出轨道”键；`indexLocalSubtitle` 改为内存判重，并登记本事务内新建的行，同一批后续文件仍能命中。
  - 测试：新增 `TestExportCleanupChecksRecreatedMoviesInOneQuery`（reassigned/removed 两个场景各 2 个番号，断言只发 1 次 Movie 查询，且重建影片的导出保留、被删影片的导出移除）；新增 `TestLocalScannerIndexesSubtitlesWithOneBatchQuery`（一批 3 个字幕文件只发 1 次 Subtitle 查询，并写入 3 行）与 `TestLocalScannerSkipsSubtitleCoveredByExportedTrack`（source_url 非空 + language/version/format 相同的已导出轨道不重复入库）。现有 `TestDrainRemovedExportsPreservesRecreatedMovie`、`TestReconcileHoldsSourceLockOnlyForDatabaseCommit`、`TestLocalScannerBatchesQueriesAndPreservesRemoteFileIdentity`、`TestLocalBatchCommitRollbackAndCancellation` 等通过。`go test ./internal/library/scan/ -count=1`、`go test ./internal/... -count=1` 全量通过，`go build ./internal/...`、`go vet ./internal/library/scan/`、`gofmt` 通过；子代理只读 review 复核语义与测试有效性。
  - 遗留风险：目录删除仍逐项执行（`os.RemoveAll` + 通知），本次只去掉逐项存在性查询；检查按 500 分批、与逐项删除交错进行，若检查后有并发扫描重建影片，窗口比原逐项查询略大，最坏误删一次导出（后续扫描会重建），未引入新故障类别。本地字幕预取基于事务首次读取的快照，事务内新建的行由索引自身登记；当前没有其他写路径创建 Subtitle。

- [x] **BE-L-27｜低｜算法** `addPending` 线性查重，遍历 map 的顺序不稳定
  - 位置：`internal/library/scan/local.go:24-41`、`:185-192`
  - 建议：用 `map[string]struct{}` 去重，遍历前对 key 排序。
  - 已处理（2026-12-02）：
    - `LocalScanResult` 增加未导出的 `pending map[int]struct{}`（ID 是 int，故用 int 键而非建议中的 string）；`addPending` 由线性遍历切片改为 O(1) 集合写入。
    - `Scan` 结束前把集合导出为 `PendingMovieIDs` 并按 ID 排序。目录遍历使用的是 `dirs` map，原插入顺序不确定；排序后下游 `applyLocalMetadataMode` 收到的待处理顺序稳定。
  - 测试：新增 `TestLocalScannerDeduplicatesPendingMoviesInSortedOrder`（6 部影片按与文件名相反的顺序创建，扫描后断言待处理 ID 去重且升序；若改回切片插入顺序会确定性失败，若漏掉排序则 6 个 ID 随机有序的概率仅 1/720）。`go test ./internal/library/scan/ -count=1`、`go test ./internal/... -count=1` 全量通过，`go build ./internal/...`、`go vet ./internal/library/scan/`、`gofmt` 通过。
  - 遗留风险：只稳定了 `PendingMovieIDs` 的顺序；扫描仍按 `dirs` map 的随机顺序处理目录，任务入队与 Emby 通知的先后顺序不变（无正确性影响）。

- [x] **BE-L-28｜低｜缺失索引** BrowseMovies 的筛选列没有索引
  - 位置：`internal/ent/schema/movie.go:81-92`、`internal/ent/migrate/schema.go:278-292`、`internal/database/movie_indexes_test.go`
  - 问题：按 scrape_status、maker_name、series_name 筛选，这几列都没有索引。
  - 建议：按实际筛选频率补加索引。
  - 已处理（2026-12-02）：
    - `Movie.Indexes` 增加 `scrape_status`、`maker_name`、`series_name` 三个单列索引并重新生成 ent 代码（只有 `internal/ent/migrate/schema.go` 变化）；现有数据库启动时由 `Schema.Create` 的增量迁移自动补建，无需手工迁移。
    - 未做复合索引：三个筛选条件（等值 / IN）与三种排序（created_at、release_date、rating10）组合会膨胀出 9 个索引，收益不确定；按审计建议只补筛选列。
  - 测试：新增 `TestMovieFilterIndexesSurviveReopen`：删除三个索引后重开数据库，断言增量迁移自动重建；插入 5 部影片后用 EXPLAIN 确认 `scrape_status=`、`maker_name IN`、`series_name IN` 分别命中三个索引。`go test ./internal/database/ -count=1`、`go test ./internal/... -count=1` 全量通过，`go build ./internal/...`、`go vet ./internal/database/ ./internal/ent/...`、`gofmt` 通过。
  - 遗留风险：`scrape_status` 只有 3 个取值，单列索引选择性低；实际 BrowseMovies 查询含 `HasFilesWith` EXISTS 与排序，SQLite 可能选择排序索引或 files 表驱动，本次只保证筛选列有可用索引。三个索引会增加少量写入开销，大库升级后首次启动多一次 `CREATE INDEX` 耗时。

- [x] **BE-L-29｜低｜冗余索引** task 的 `(type,status)` 是 `(type,status,retry_at)` 的前缀
  - 位置：`internal/ent/schema/task.go:43-47`
  - 建议：删除 `(type,status)` 之前，先用 `database/task_indexes_test.go` 的 EXPLAIN 测试确认执行计划不变。单列 `(type)` 有注释说明用途，保留。
  - 已处理（2026-12-02）：按建议先验证后决策，结论为**保留**，schema 与生成代码最终无改动。
    - 临时移除 `index.Fields("type", "status")` 并重新生成 ent 代码后实测：单类型 claim `WHERE type IN (?) AND status=? ORDER BY id LIMIT 1` 的计划由 `SEARCH tasks USING INDEX task_type_status (type=? AND status=?)` 退化为 `SEARCH tasks USING INDEX task_type (type=?)`。虽然仍无 TEMP B-TREE，但丢失 status 约束，需要沿 id 顺序扫描该类型的全部状态（含 done/failed 历史）才能找到 queued，领取热路径会随历史增长变慢。
    - 根因：SQLite 复合索引尾部含隐式 rowid（即 id），`(type,status)` 在固定 type+status 内天然按 id 有序，可直接满足 claim 的 `ORDER BY id`；`(type,status,retry_at)` 先按 retry_at 排序，无法提供同样顺序，因此它不是可替代的前缀。
    - 多类型 claim（`type IN (?,?)`）原本就需要 TEMP B-TREE；删除短索引后改走 `task_type_status_retry_at (type=? AND status=?)` 再排序，成本相当。Recover 与 active 查询原本就走长索引，不受影响。
  - 测试：用临时 EXPLAIN 探针（已移出仓库）对删除前后做 7 类查询对照：单/多类型 claim、scan/batch history、NextRetry、Recover、active；仅单类型 claim 的执行计划退化。恢复原 schema 后 `go test ./internal/database/ -run 'TestTaskQueueIndexesAndRecordsSurviveReopen|TestTaskWorkflowIndexSurvivesReopen' -count=1`、`go test ./internal/... -count=1` 全量通过，`go build ./internal/...`、`go vet ./internal/database/ ./internal/ent/...`、`gofmt` 通过。
  - 遗留风险：`(type,status)` 与 `(type,status,retry_at)` 高度重叠，每次 task 写入需维护两个近似索引，存在一定写放大；若将来 claim 改为按 `(retry_at,id)` 排序并接受队列语义变化，可重新评估合并。当前以领取热路径的选择性优先。

- [x] **BE-L-30｜低｜轮询** Emby 通知每 3 秒轮询一次 DB
  - 位置：`internal/emby/notifications.go:16-72`、`:103-186`、`internal/emby/notifications_test.go:153-283`
  - 问题：next_attempt_at 有索引，实际影响很小。
  - 建议：改为由 Bus 唤醒，并保留一个较长的兜底间隔。
  - 已处理（2026-12-02）：
    - `NotifyUpdated` 入队成功后非阻塞唤醒 worker；`enqueueNotification` 改为返回是否实际入队（配置未就绪、空路径、目录外不唤醒）。`NotifyUpdatedTx` 用 `tx.OnCommit` 把唤醒推迟到事务真正提交之后——WAL 下其他连接看不到未提交行，提交前唤醒会空转并错过本次投递；回滚不会触发唤醒。`RetryPending` 复用同一 `wake()`。
    - worker 收到唤醒后等待 200ms 合并窗口再 flush，保留“一次扫描的多个目录合并为一个 Emby 请求”的批量语义；兜底 ticker 由 3s 放宽到 30s，仅用于计划中的重试（15s 起退避）和其他进程写入的行。
    - 只读 review 发现单事务通知超过 50 条时，容量 1 的唤醒通道会把同批唤醒合并，完整页之后剩余行只能按 50 条/30s 排空（大库重导可能延迟数分钟）。已修复：`flushNotifications` 取到满页（`notificationPageSize=50`）时在结束处再次 `wake()`，连续排空积压，不必等待兜底 ticker。
  - 测试：新增 `TestNotifyUpdatedTxWakesAfterCommitOnly`（不用 worker，直接断言入队/回滚后无唤醒 token、提交后有 token）、`TestNotificationTransactionDeliversAfterCommit`（提交后 2s 内送达且队列清空）、`TestNotificationBacklogDrainsWithoutWaitingForFallback`（60 条积压 3s 内排空；若去掉满页自唤醒，剩余 10 条需等 30s ticker，测试确定性失败）。既有 `TestEmbyService_NotifyUpdatedBatch`（3 条去重为 2 个目录并合并为一次请求）与 `TestNotificationsPersistFailureBackoffAndRecoverAfterRestart`（`RetryPending` 后 3s 内重投）通过；新用例 `-count=10` 稳定。`go test ./internal/... -count=1` 全量通过，`go build ./internal/...`、`go vet ./internal/emby/`、`gofmt` 通过。
  - 遗留风险：进程重启时上次未投递的行最坏等待 30s 兜底（保存配置/手动重试会立即唤醒）；首次失败重试按 30s ticker 粒度执行，实际在失败后 15-30s；200ms 合并窗口短于原 3s，跨窗口的离散更新会拆成多次 Emby 请求；满页且恰好无剩余时会多一次 200ms 后的空查询。

#### 网盘客户端与重试限流

- [x] **BE-L-31｜中｜无界增长** 光鸭客户端每次同步拉取全部历史任务，名称映射只增不减
  - 位置：`internal/guangya/client.go:852-868`、`:915-949`、`:971-1000`、`internal/guangya/client_test.go:184-403`
  - 问题：
    - `cloudTasks` 每 30 秒拉取状态 0-5 的全部任务；
    - `RemoveOffline` 列出全部任务后只删一个；
    - `names` 映射没有淘汰，`nameOf` 和 `pathFor` 吞掉错误；
    - `OfflineTasks` 在 page>1 时返回空。
  - 建议：只查未完成状态，或按时间增量拉取；names 改为有容量上限的 LRU，或按需查询；补全分页语义。
  - 已处理（2026-12-02）：
    - `names` 改为容量 1024 的 LRU（`container/list` + map）：读命中提升热度，更新已存在项不会重复入表，溢出淘汰最久未用项。`List`/`Info` 现在只缓存目录名（`item.directory()`），文件名不再挤占路径缓存。
    - `cloudTasks` 抽出 `walkCloudTasks(visit)`；`RemoveOffline` 命中 hash 后立即停止翻页并删除，不再先把全部历史任务聚合成切片。`cloudTasks` 仍聚合全部游标页供 `OfflineTasks` 使用。
    - `OfflineTasks(page>1)` 与 `nameOf`/`pathFor` 保留原语义并补注释：前者因所有游标页已聚合成 page 1 才返回空页（`WalkOfflinePages` 在 `PageCount=1` 时不会请求第 2 页）；后者路径名是 best-effort，祖先目录缺失不应让整次文件列表失败。
    - 未改 `status 0-5` 过滤：`internal/offline/sync.go` 的 `syncSource` 需要 status 2 触发 `completeTask`/扫描、status 3-5 写入远端失败状态；只查未完成会把已完成任务误判为 missing。仓库内也没有时间增量参数的证据，按 D5 不以猜测实现。
    - 全量历史拉取的根治需要接口改造：现有 `drive.Session.OfflineTasks(ctx, page)` 无法携带关心的 hash 集合或 cursor，跨调用缓存 cursor 会在并发 sync/submit 间互相覆盖并可能漏项，逐页从头重走是 O(n²)。review 确认现有接口内没有安全方案，留作后续访问者式接口（如 `WalkOfflineTasks`）设计。
  - 测试：新增 `TestNameCacheEvictsLeastRecentlyUsed`（1024 满后更新已有项不增长、访问提升、溢出淘汰最久未用）、`TestRemoveOfflineStopsPagingAfterMatch`（首页命中只发 1 次 list）、`TestRemoveOfflineFindsTaskOnLaterPage`（第 2 页命中，断言 2 次 list 且删除 t2）、`TestRemoveOfflineWalksAllPagesWhenMissing`（无匹配遍历全部页且不删除）、`TestOfflineTasksAggregatesCursorPages`（两页游标聚合为 PageCount=1 的两条任务）；既有 `TestOfflineTasksMapsStatusAndPagination` 增加请求体 status 必须含 0-5 的断言。新用例 `-count=10` 稳定；`go test ./internal/... -count=1` 全量通过，`go build ./internal/...`、`go vet ./internal/guangya/`、`gofmt` 通过。
  - 遗留风险：30 秒同步仍会拉取全部历史状态任务（含已完成/失败），这是当前 `OfflineTasks` 契约下的已知上限；`walkCloudTasks` 沿用旧行为，cursor 非空但 list 为空时静默结束，若上游异常返回该组合会截断列表并可能让 sync 误标 missing（非本次引入）；LRU 上限 1024 在极宽目录树下仍可能淘汰仍需复用的目录名，导致额外 `get_file_detail` 调用（受 5 req/s 限流，仅影响延迟）；`nameOf`/`pathFor` 仍吞掉错误并返回空名称（best-effort）。

- [x] **BE-L-32｜中｜重复 / 能力不对等** 光鸭和 115 各写了一套 HTTP 栈
  - 位置：`internal/guangya/client.go:38-63`、`internal/pan/client.go:133-177`
  - 问题：光鸭只有 `rate.NewLimiter(5,5)`，没有 429/Retry-After 处理和重试；media client 没有 `ResponseHeaderTimeout`。115 则这些都有。
  - 建议：把"限流 + Retry-After + 有界重试 + 超时"抽成共享的 `http.RoundTripper`。
  - 已处理（2026-12-02）：
    - 新增 `internal/netx/throttle.go` 的 `ThrottleTransport`：统一限流、`MaxInFlight`、共享 Retry-After 冷却、每次尝试超时（仅覆盖到响应体 EOF/Close）与有界短重试；请求体经 `GetBody` 重放，不可重放则不重试。429 对任意可重放方法重试；408/502/503/504/网络错误只对 GET/HEAD 重试。
    - 长冷却不再占住 worker：`Retry-After` 超过 `MaxRetryWait` 时结束内联重试并把完整 hint 交回上层；共享冷却也截断到 `MaxRetryWait`，后续请求最多等 5s 而不是完整 hint（review 修订，避免一小时级 429 让所有 115 槽位和 worker 原地睡眠）。
    - 115 `New()` 迁移到该 transport：Limiter 250ms/burst 1、MaxInFlight 2、Timeout 35s、Retries 2、RetryWait 1s、MaxRetryWait 5s；删除 `panTransport`/`timedResponseBody` 以及 resty 的 `SetRetryCount`/`SetRetryWaitTime`/`SetRetryMaxWaitTime`/`AddRetryCondition`。错误仍映射为带 `Retry-After` 的 `domain.HTTPError`。
    - 光鸭 API 客户端迁移到同一 transport（Limiter 5/s burst 5、不限 MaxInFlight、其余参数同 115），删除 `limiter` 字段与两处手动 `Wait`；media 改用 `http.DefaultTransport.Clone()` 并设置 `ResponseHeaderTimeout=35s`，保留系统代理行为。
    - 光鸭非 2xx（含 `ReadMetadata` 的 CDN 状态）改用 `statusError`：保留中文消息与上游 detail，`DomainKind=KindUpstream`，408/429/5xx `Retryable` 且 `RetryWait=Retry-After`，使任务/恢复层能按 hint 调度。`PollDeviceLogin` 保留 `KindRateLimited` 的可读登录提示：它是浏览器驱动的轮询，不经过 `domain.RetryDelay`，hint 已由 transport 的短重试消费。
    - `MaxInFlight` 语义与旧 `panTransport` 一致，只约束到响应头返回；选项注释已写明响应体在释放槽位后流式读取（review 低风险项，未改语义）。
  - 测试：`internal/netx/throttle_test.go` 覆盖限流下的重试间隔、并发上限、429 短等待重试、共享截止时间延长后重查、取消释放槽位、每次尝试重新计算 35s 截止时间与请求体重放、长 hint 不内联等待且后续请求只等待截断后的 5s、非幂等请求仅 429 重试、非幂等 5xx 不重试、不可重放 body 不重试、响应头/体超时与 body 生命周期。`internal/pan/client_test.go` 改为注入 `ThrottleTransport.Base`，覆盖长 hint 返回 `HTTPError`、resty POST body 重放、35s 头/体超时；`metadata_test.go`/`file_test.go` 迁移到同一注入方式。光鸭新增长 hint 交给 `domain.RetryDelay`、429+body 重放、`ReadMetadata` 保留 503/Retry-After hint、media `ResponseHeaderTimeout` 测试。`go test ./internal/... -count=1` 全量通过；`go vet`、`gofmt` 通过。
  - 遗留风险：115 的 HTTP 层重试从 resty 3 次（4 次尝试）降为 2 次（3 次尝试）；共享冷却截断后，长 429 期间每 5s 仍可能有少量后续请求到达上游并再次收到 429（每次都能拿到 hint 调度，受 limiter 限制不会形成风暴）；`MaxInFlight` 不覆盖响应体读取阶段（API 响应体很小，窗口有限）；`PollDeviceLogin` 不使用 Retry-After hint；当前环境 `CGO_ENABLED=0` 未执行 `-race`；`go build ./...` 会被 `backups/` 下历史快照的同名包干扰（非本次引入），本次用 `go test ./internal/...` 覆盖内部包编译。

- [x] **BE-L-33｜中｜重试叠加** 115 请求有三层重试叠加
  - 位置：`internal/pan/client.go:133-177`、`internal/tasks/queue.go:137-144`、`internal/offline/recovery.go:204-225`
  - 问题：resty 层 3 次（429 最长等 120 秒），任务层 3 次（15s<<n），offline 的 deferAction 再一层。最坏情况下一个操作要等数十分钟，期间一直占着 worker。
  - 建议：只在一层做重试：transport 层对 429/5xx 做短重试，任务层只处理可恢复的业务错误。
  - 已处理（2026-12-02）：
    - 删除 resty 的全部重试配置与最长 120s 的内联等待；立即重试只保留在 `ThrottleTransport`（Retries=2、RetryWait=1s、MaxRetryWait=5s）。`Retry-After > 5s` 时 transport 立即返回响应/错误及 hint，不再持有 worker 等待。
    - 任务队列（`internal/tasks/queue.go`）与 offline 恢复（`internal/offline/recovery.go`）保留原有的 `retry_at` 调度式重试，逻辑未改，仅补注释说明「transport 只做短重试，本层只负责延后调度」，避免重复叠加忙等。
  - 测试：`TestThrottleTransportLongRetryAfterSkipsInlineRetry`（60s hint 只尝试 1 次、0 等待）、`TestThrottleTransportLongRetryAfterCapsSharedCooldown`（后续请求最多等 5s）、`TestPanClientLongRetryAfterReturnsHintWithoutInlineWait`（GET/POST、60/120s 都返回 `HTTPError` 且 attempts=1）、`TestLongRetryAfterIsScheduledNotWaited`（光鸭 `domain.RetryDelay` 得到 60s/true）、`TestReadMetadataKeepsRetryHint`（503 + 30s hint 不被内联等待）；既有 tasks/offline 全量测试通过。
  - 遗留风险：层级仍有三层，但职责已分离为「transport 立即短重试；任务/恢复层按 retry_at 延后」；极端情况下一个 Scan 任务仍可能经历 transport 3 次尝试加任务层 3 次调度（每次之间有退避，不再有 120s 内联等待）；重试参数硬编码在各客户端构造函数，未新增配置项。

- [x] **BE-L-34｜低｜双重限流** walker 每页额外 sleep 350-500ms，与 transport 层限流重复
  - 位置：`internal/library/scan/walker.go:26-34`
  - 问题：115 的 transport 已经有 `rate.Every(250ms)` 加 maxInFlight=2。
  - 建议：去掉 walker 层的 pacing，或在 transport 已限流时设为 0。
  - 已处理（2026-12-02）：
    - `scan.New` 不再把 `DefaultPacing` 作为默认值：未显式传入 pacing 时 `Scanner.pace` 为 nil，`indexDirectory` 不再在每页 `List` 前额外 sleep 350-500ms；页面节奏完全交给 `ThrottleTransport`（115 250ms/burst 1 + MaxInFlight=2，光鸭 5/s burst 5）。
    - 保留 `DefaultPacing` 与 `library.Options.Pacing` 作为显式 opt-in，便于未来接入没有 transport 限流的 drive；`Options.Pacing` 注释改为“production 留 nil，transport 已限流”。
    - 生产装配（`internal/app`）没有传入 `Pacing`，仅测试传 no-op，因此默认行为立即生效。
  - 测试：`TestScannerPacingIsOptIn` 断言默认 `pace == nil`、显式 opt-in 仍生效、`DefaultPacing` 的取消/超时语义不变；`go test ./internal/library/... ./internal/app/... ./internal/offline/... -count=1` 通过，`go vet`、`gofmt` 通过。
  - 遗留风险：scan 页间隔现在由 transport 决定（115 约 250ms/页，光鸭受 5/s 限制）；若上游风控要求更慢的冷启动节奏，需要显式传入 `scan.DefaultPacing`（当前生产未传）。

- [x] **BE-L-35｜低｜重复代码** "查 file 行 → Mount → 校验 root → OpenSource"的流程写了两遍
  - 位置：`internal/strm/relay.go:72-93`、`internal/playback/files.go:58-87`、`:235-244`
  - 建议：在 drive 或 library 层提供 `OpenFile(ctx, fileID)`。
  - 已处理（2026-12-02）：
    - 在 `internal/drive/session.go` 新增 `(*Drive).OpenFileSource(ctx, accountID, rootID)`，统一执行 `Mount → 校验 rootID → OpenSource`；账户未挂载或根目录变化返回 `ErrSourceChanged`。
    - `strm.relay.sessionForFile` 与 `playback.openFileRecord` 改用该 helper，删除 `playback.sourceFor`；playback 仍把 `ErrSourceChanged` 映射为原有的 `KindNotFound` 用户提示（“当前挂载目录中未找到该影片的媒体文件”），STRM 仍原样返回 `ErrSourceChanged`。
    - 未合并“按 fileID 查行”：两处投影字段不同（STRM 只要 PickCode，播放需要 Name）且 NotFound 错误消息不同；强行共用会改变可见错误或读取无用字段。本次只收敛重复的会话打开流程，查询保留在各调用方。
  - 测试：新增 `TestOpenFileSourceVerifiesMountedRoot`（成功返回 session/source；root 不匹配与账户缺失均返回 `ErrSourceChanged`）；`go test ./internal/drive/ ./internal/strm/ ./internal/playback/ -count=1` 通过，`go test ./internal/... -count=1` 全量通过，`go vet`、`gofmt`、`git diff --check` 通过。
  - 遗留风险：`playback.openFileRecord` 现在把 `OpenSource` 返回的 `ErrSourceChanged` 也映射为 `KindNotFound`（旧实现只映射 Mount 后的 root 校验，OpenSource 内部的同类错误原样返回 `KindConflict`）；该差异仅在 Mount 与 OpenSource 之间发生挂载变更的竞态下出现，两者都要求重新扫描，影响可忽略。按 fileID 的查询仍存在两份。

- [x] **BE-L-36｜低｜多网盘正确性｜⚠待实测** STRM 的 HEAD 探测固定走 115 客户端
  - 位置：`internal/strm/relay.go:66-68`、`internal/drive/drive.go:181-187`、调用方 `internal/api/strm.go:38-39`
  - 问题：`StreamURL` 对任意账号的文件都返回地址，但 `Probe` 调用的 `OpenMedia` 固定使用 115 客户端，光鸭文件的 HEAD 探测会用错客户端。探测失败时有降级，影响是 Emby 读不到媒体信息。
  - 依据：`client, ok := d.providerClient(Provider115)` ✔已复核
  - 建议：改用 `OpenMediaFor(ctx, accountID, ...)`。
  - 已处理（2026-12-02）：
    - `api.STRMRelay.Probe` 增加 `fileID` 参数；`strmStreamHandler` 传入 URI 中的 fileID。
    - `strm.Relay.Probe` 先通过新增的 `indexedFile`（复用 `sessionForFile` 的 file 行查询与 NotFound 映射）读取文件的 `AccountID`，再调用 `drive.OpenMediaFor`；后者按账号 `Provider` 选择 115 或光鸭客户端。不再使用固定 115 的 `drive.OpenMedia`。
    - HEAD 探测失败时保留原有降级：忽略 Probe 错误并 302 跳转到 `streamURL`。
  - 测试：新增 `TestProbeRequiresIndexedFile`（未索引文件返回 NotFound 且不发起 HEAD）与 `TestOpenMediaForRoutesToAccountProvider`（光鸭账号只调用光鸭 stub，115 stub 调用 0 次）；`TestSTRMStreamHandlerForwardsHEAD` 增加 Probe 收到请求 fileID 的断言；更新既有 Probe 调用。`go test ./internal/drive/ ./internal/strm/ ./internal/api/ ./internal/app/ -count=1` 与全量 `go test ./internal/... -count=1` 通过，`go vet`、`gofmt`、`git diff --check` 通过。
  - 遗留风险：未做真实光鸭 STRM HEAD / Emby 探测实测（无可用账号环境），本次只验证了 provider 路由和 fileID 传递；Probe 每次 HEAD 增加一次按 file_id 的索引查询；若光鸭 CDN 的 HEAD 响应与 115 不同，仍可能走降级并影响 Emby 读取媒体信息，需实测确认。

#### 过度设计与冗余

- [x] **BE-L-37｜低｜冗余串行化** 扫描池大小已经是 1，Scan 内部还多了一把全局锁
  - 位置：`internal/library/library.go:285-305`、`internal/app/task_workers.go:12-16`
  - 建议：二者保留其一。
  - 已处理（2026-12-02）：
    - 保留 KindScan 单 worker 池作为唯一串行化点：生产的 `Scan` 只通过 `tasks.KindScan` handler 调用（`internal/app/app.go:240`），由池大小为 1 的 worker 串行执行，内部 `scanLock` 属于重复保护。
    - `library.Service` 删除 `scanLock syncx.ContextLock` 字段与 `Scan` 内的 Lock/Unlock，并删除不再使用的 `syncx` import；`Scan` 注释明确“由单 worker KindScan 池串行化，禁止并发调用”。
    - `internal/app/task_workers.go` 注释补充该池大小为 1 同时承担扫描串行化职责，避免后续误调大小。
    - `internal/library/local_test.go` 删除仅用于验证锁等待可取消的场景（锁已不存在），并清理不再使用的 `context`/`errors` import。
  - 测试：`go test ./internal/library/... ./internal/app/... -count=1` 与全量 `go test ./internal/... -count=1` 通过；`go vet`、`gofmt`、`git diff --check` 通过。
  - 遗留风险：串行化现在完全依赖装配层（KindScan 池大小 1）；若未来把该池调大或在池外并发调用 `library.Scan`，扫描会并行并破坏“同一时间只写库/导出”的既有假设（已由 `Scan` 注释标明）。

- [x] **BE-L-38｜低｜仅测试使用** 三个导出函数只有测试调用（已 grep 确认）
  - 位置：`internal/library/scan/persist.go:18-24`（ProcessScanPage）、`internal/library/scan/reconcile.go:28-31`（ReconcileScan）、`internal/drive/drive.go:204-210`（Drive.Source，内部用 `context.Background()`）
  - 建议：前两个移到 `_test.go` 或 testutil；Drive.Source 直接删除。
  - 已处理（2026-12-02）：
    - 删除 `Drive.Source`：其唯一用途是测试，且内部使用 `context.Background()`，会绕过调用方取消。在 `internal/library/fixture_test.go` 与 `internal/offline/fixture_test.go` 各新增 `firstMountedSource(t, *drive.Drive)`，通过 `Mounts(t.Context())` 取第一个挂载源；两个包的 17 处测试调用全部替换，语义与原 `mounts[0]` 一致。
    - `ProcessScanPage` 与 `ReconcileScan` 保留：调用方位于 `internal/library`、`internal/offline` 的测试包，不在 `scan` 包内；Go 的 `_test.go` 符号对跨包测试不可见。若迁到独立 testutil 包，必须导出 `scanRun`/`Scanner` 内部字段，或复制事务逻辑，属于过度改造（A7/D4）。两者仍只是 6 行事务包装，作为跨包测试 seam 保留。
  - 测试：`go test ./internal/drive/... ./internal/library/... ./internal/offline/... -count=1` 与全量 `go test ./internal/... -count=1` 通过；`go vet`、`gofmt`、`git diff --check` 通过。
  - 遗留风险：`scan` 包仍有两个仅测试使用的导出阶段 helper；若未来要彻底移除，需要把 `internal/library`/`internal/offline` 的相关集成测试改为通过 `Scanner.Run` 驱动或引入专门的测试支撑包。`Drive.Source` 无生产调用，删除无行为影响。

- [x] **BE-L-39｜低｜重复实现** `Movies()` 与 `BrowseMovies` 大体重复
  - 位置：`internal/library/library.go:530-574`、`:785+`；调用方 `internal/api/movie.go:206`
  - 建议：让 `Movies` 以默认参数调用 `BrowseMovies`。
  - 已处理（2026-12-02）：
    - `Movies` 改为 `s.BrowseMovies(ctx, BrowseFilter{Page: page, Limit: limit})`，删除重复的挂载解析、计数、查询、标记与分页逻辑，同时移除不再使用的 `entgo.io/ent/dialect/sql` import。
    - 行为对齐 `BrowseMovies`：页码 <1 归 1，超过末页夹到末页，`limit` 夹在 1-100。`/api/library/movies` 的请求绑定本来就限制 `page>=1`、`1<=limit<=100`，正常请求无变化；只有越界 `page` 从“返回空列表、Page 保持请求值”变为“返回末页、Page 为末页”。
    - 总数从 `COUNT(DISTINCT file.movie_id)` 改为与 browse 相同的 `Movie.HasFilesWith(scope)` 计数；两种写法统计的都是“在挂载源内有文件的影片”，结果一致。
  - 测试：更新 `TestLibraryPagesContainTwentyDistinctMoviesAndTheRemainder`（越界页改为断言夹到末页）、`TestLibraryListingReusesTheRecentTotalCount`（两次列表的 File 查询 3→2，计数改走 Movie 查询）与 `TestLibraryPageLoadsCardMetadataWithScopedCounts`（Movie 查询 1→2、File 查询 2→1）；`go test ./internal/library/... ./internal/api/... ./internal/app/... -count=1` 与全量 `go test ./internal/... -count=1` 通过；`go vet`、`gofmt`、`git diff --check` 通过。
  - 遗留风险：`/api/library/movies?page=越界` 现在返回末页内容而非空列表；若有调用方依赖原“越界为空”语义需要适配。计数查询从 file 表改为 movie 表，执行计划不同，但 `/api/library/browse` 已在用同一查询。

 - [x] **BE-L-40｜低｜手写实现** 分批时手写 min，同文件其他地方已经在用内置 `min`
   - 位置：`internal/library/scan/enqueue.go`（分批循环）
   - 建议：改为 `end := min(start+batch, len(x))`。
   - 已处理（2026-12-02）：
     - `PlanScrapes` 与 `CreateScrapeTasks` 两处分批循环均改为 `end := min(start+scrapeEnqueueBatchSize, len(keys/jobs))`，删除后面的 `if end > len(...)` 夹取；与同包 `walker.go`、`identity.go`、`persist.go`、`reconcile.go` 的写法一致（`go.mod` 为 go 1.27，内置 `min` 可用）。
     - 纯等价改写，批次边界与切片的 `[start:end]` 范围不变，无行为差异。
   - 测试：`gofmt -l` 无输出、`go vet ./internal/library/scan/...` 通过、`go test ./internal/library/scan/... -count=1` 通过。
   - 遗留风险：无。

- [x] **BE-L-41｜低｜锁粒度 / 增长** 改写 playlist 时持有服务级全局锁；session.resources 只增不减
  - 位置：`internal/playback/proxy.go:165-172`、`internal/app/app.go:114`
  - 建议：锁改为 session 级；resources 按 URL 去重或替换。
  - 已处理（2026-12-02）：
    - `playSession` 新增 per-session `mu`，保护 `resources`/`byURL`；`register` 自身加锁。`Service.resource` 只在 `Service.mu` 下查会话 map，释放后再在 session 锁下按索引取资源，两把锁不嵌套。
    - `Stream` 改写 playlist 时不再持有 `Service.mu`（`internal/playback/proxy.go`）：大 playlist 的解析与 URL 注册只阻塞同一会话的请求，其他会话的创建、查询、释放不受影响；保留 best-effort 的 `session.ctx.Err()` 检查。
    - `resources` 按 URL 去重（`byURL`）在审计基线上已存在，本次未改；仍只增不减，但会话 8 小时 TTL 后整体释放，live HLS 滚动窗口内新增条目量级可控。替换/淘汰会让已签发的流链接失效，需要额外的失效语义，未做。
  - 测试：新增 `TestRegisterDeduplicatesConcurrentPlaylistRewrites`（8 个 goroutine 并发改写同一 playlist，断言 URL 去重后 `resources`/`byURL` 各 2 条；缺锁时会重复 append 或并发 map 写崩溃）；`gofmt -l` 无输出、`go vet ./internal/playback/` 通过、`go test ./internal/playback/... -count=1` 通过、全量 `go test ./internal/... -count=1` 通过。
  - 遗留风险：`-race` 因本机 CGO 关闭未执行；Release 与正在改写 playlist 的请求之间仍有 best-effort 窗口（返回的 playlist 链接可能随会话结束而 404，旧实现同样存在）；单个 8 小时会话内 `resources` 仍会随 live HLS 的新 segment URL 增长，未加淘汰。

- [x] **BE-L-42｜低｜无意义接口** 光鸭客户端的 `Close` 是空实现
  - 位置：`internal/guangya/client.go`（Close）
  - 建议：在其中调用 `CloseIdleConnections()`，或者不实现这个接口。
  - 已处理（2026-12-02）：`Close` 改为对 API 与 media 两个 `http.Client` 调用 `CloseIdleConnections()`，与 `pan.Client.Close` 一致；保留 `drive.Client` 的接口方法，不做接口拆分。
  - 说明：API 客户端使用 `netx.ThrottleTransport`，它没有实现 `CloseIdleConnections`，所以 `c.http.CloseIdleConnections()` 目前是 no-op；media 客户端持有独立的 `*http.Transport` 克隆，会真正关闭空闲连接。未给 `ThrottleTransport` 转发 `CloseIdleConnections`：其 Base 是共享的 `http.DefaultTransport`，关闭会影响进程内其他默认客户端。
  - 测试：新增 `TestCloseClosesIdleMediaConnections`（httptest 服务端 `ConnState` 观察到 media 空闲连接被关闭；空实现时 2s 超时失败），`-count=10` 稳定；`gofmt -l` 无输出、`go vet ./internal/guangya/` 通过、`go test ./internal/guangya/... -count=1` 通过。
  - 遗留风险：API 客户端的空闲连接仍由共享的 `http.DefaultTransport` 管理，`Close` 对其无效；若要真正释放，需要给每个光鸭客户端使用独立的 `http.DefaultTransport` 克隆，属于额外的行为变更，未做。

---

### 1.3 API、启动装配、基础设施与安全（BE-I）

#### 安全与健壮性

- [x] **BE-I-01｜中｜安全** JWT 密钥和 STRM token 只由访问密码派生
  - 位置：`internal/config/config.go:215-225`、`internal/api/access_gate.go:15`、`:28-36`、`internal/export/media.go:79`、`:86`
  - 问题：两者都是 `HMAC(公开常量盐, 密码)`。STRM token 以明文写入 .strm 文件，能读到 Emby 目录或某个 cookie 的人可以离线暴力破解访问密码。不改密码就无法吊销。
  - 建议：首次启动生成 32 字节随机 secret，存入 settings 表或数据目录，JWT 和 STRM token 都由它派生。
  - 结论（2026-12-02）：按现状接受，不修改。评估认为当前部署形态下风险可接受；原问题与建议保留，若威胁模型变化（.strm 文件或 Emby 目录可能外泄、需要独立吊销 token）再按原建议引入随机 secret。

- [x] **BE-I-02｜中｜DoS** 没有请求体大小限制
  - 位置：`internal/api/router.go:58-64`、`internal/api/helpers.go:12-18`、`internal/app/app.go:266-271`
  - 问题：未鉴权的 `POST /api/auth/login` 直接 `ShouldBindJSON`；`http.Server` 只设置了 `ReadHeaderTimeout`。
  - 依据：全仓库搜不到 `MaxBytesReader` ✔已复核
  - 建议：加全局中间件 `c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 1<<20)`。媒体流都是 GET/HEAD，不受影响。
  - 已处理（2026-12-02）：`NewRouter` 全局注册 `requestBodyLimitMiddleware(maxRequestBodySize)`，用 `http.MaxBytesReader` 把请求体限制为 1 MiB，覆盖所有路由（含未鉴权的 `/api/auth/login`）。
  - 说明：超限请求在 JSON 绑定时返回 400，内存占用在读取阶段即被限制；`internal/api` 没有 multipart/文件上传路由，所有绑定体都是元数据类 JSON，1 MiB 足够。媒体与字幕流都是 GET/HEAD，不受影响。
  - 测试：新增 `TestLoginRejectsOversizedRequestBody`（`/api/auth/login` 发送超过 1 MiB 的 JSON，断言返回 400），`-count=10` 稳定；`gofmt -l` 无输出、`go vet ./internal/api/` 通过、`go test ./internal/api/... -count=1` 通过。
  - 遗留风险：上限固定为常量，未做成配置；请求体读取仍没有时间限制（慢速发送请求体的 slowloris 不在本项范围）；未来若新增 multipart 上传，需要单独放宽或绕过该中间件。

- [x] **BE-I-03｜中｜可观测性** 入口不打印错误
  - 位置：`cmd/cmd.go:22-24`、`:27-34`、`:48-56`
  - 问题：usage 提示、`MIYABI_LOG_LEVEL` 或 `MIYABI_TRUSTED_PROXIES` 非法、单实例获取失败、日志打开失败等情况，都会静默 `exit 1`。
  - 依据：`if run(ctx, os.Args[1:]) != nil { os.Exit(1) }` ✔已复核
  - 建议：`if err := run(...); err != nil { fmt.Fprintln(os.Stderr, err); os.Exit(1) }`
  - 已处理（2026-12-02）：`main` 改为 `if err := run(...); err != nil { fmt.Fprintln(os.Stderr, err); os.Exit(1) }`；日志初始化前的 usage、配置校验、单实例获取、日志打开等失败都会输出到 stderr。
  - 说明：日志初始化后的错误原本已由 `run` 的 defer 写入结构化日志（stdout + 文件），现在同时以纯文本打印到 stderr，两条输出流目的地不同。
  - 测试：新增 `TestMainPrintsRunError`（重新执行测试二进制触发 `main`，传入不支持的测试参数，断言退出码 1 且 stderr 含 usage 提示），`-count=5` 稳定；`gofmt -l` 无输出、`go vet ./cmd/` 通过、`go test ./cmd/... -count=1` 通过。
  - 遗留风险：早期错误只写 stderr、不进日志文件（此时日志文件尚未打开，符合预期）；若数据目录不可写导致 `logging.Open` 失败，该错误同样只在 stderr 可见。

- [x] **BE-I-04｜低｜安全** SSRF 校验与代理判断不在同一次读取
  - 位置：`internal/netx/ssrf.go:153-155`
  - 问题：Dial 阶段用 `proxyManager.Resolve() != nil` 判断，与 `transport.Proxy` 不是同一次读取；代理恰好在两者之间切换时，直连请求会绕过校验。只有管理员能改代理，窗口很小。
  - 建议：在 Proxy 回调中通过 ctx 标记"本请求走代理"，Dial 读这个标记。
  - 已处理（2026-12-02）：新增 `netx.SafeTransport`（内嵌 `*http.Transport`），`RoundTrip` 每请求只 `Resolve()` 一次，把结果作为 `proxyDecision` 写入请求 ctx；Proxy 回调与 `DialContext` 都只读这一份快照。代理回调仍对目标做 `ValidateSafeURL`；`DialContext` 仅在快照为"代理"时跳过代理地址校验。
  - 说明：没有照建议直接在 `transport.Proxy` 里写 ctx——Go 的 `transportRequest.ctx` 在调用 Proxy 之前就已派生，Proxy 内修改请求 ctx 传不到 Dial，因此快照放在外层 `RoundTrip`。`NewSafeTransport` 返回 `*SafeTransport`；无快照（直接使用内嵌 transport）一律按直连校验，两个回调结论一致；`NewSafeTransport(nil)` 仍保持 `Proxy == nil`。
  - 测试：新增 `TestSafeTransportValidatesDirectDialWithoutProxySnapshot`（manager 启用代理但 ctx 无快照时，直连回环地址仍被拒）、`TestSafeTransportDialsProxyWhenSnapshotIsProxied`（快照为代理时允许拨代理地址）、`TestSafeTransportProxyUsesRequestSnapshot`（Proxy 回调优先取快照，无快照视为直连），`-count=10` 稳定；`gofmt -l` 无输出、`go vet ./internal/netx/ ./internal/actors/` 通过、`go test ./internal/netx/... ./internal/actors/... -count=1` 通过、全量 `go test ./internal/... -count=1` 通过。
  - 遗留风险：`SafeTransport` 是自定义 `RoundTripper`，`http.Client` 不会走 `knownRoundTripperImpl` 的 Timeout 快路径，带超时请求会多用 legacy 计时 goroutine（功能无影响）；`resp.Request` 指向 `WithContext` 副本；零值 `SafeTransport{}` 不可用。直接使用内嵌 `*http.Transport` 会忽略代理并按直连校验，代理场景必须经 `SafeTransport` / `NewSafeDownloadClient`。

- [x] **BE-I-05｜低｜安全** 手写的私网段表有遗漏
  - 位置：`internal/netx/ssrf.go:24-58`
  - 问题：没有覆盖组播 224.0.0.0/4 和 NAT64 64:ff9b::/96。
  - 建议：改用 `netip.Addr` 加 `IsMulticast()`，再配一个 `[]netip.Prefix` 表。
  - 已处理（2026-12-02）：`IsPrivateOrLoopbackIP` 增加 `ip.IsMulticast()`（覆盖 IPv4 224.0.0.0/4 与 IPv6 ff00::/8）；用 `netip.AddrFromSlice().Unmap()` 检查 NAT64 前缀表 `64:ff9b::/96` 与 RFC 8215 本地前缀 `64:ff9b:1::/48`。
  - 说明：未按建议把整个函数重写为 `[]netip.Prefix` 表——现有 `net.IP` 分类（IsPrivate/IsLinkLocal/IsUnspecified）与 v4 特判已覆盖其余范围，整体重写会扩大行为变化面（A7/D4）；只补缺失的两类。
  - 测试：`TestIsPrivateOrLoopbackIP` 增加 224.0.0.1、239.255.255.250、ff05::1:3、64:ff9b::10.0.0.1、64:ff9b::808:808、64:ff9b:1::1 与公共 IPv6 2606:4700:4700::1111 用例；`go test ./internal/netx/ -run TestIsPrivateOrLoopbackIP -count=10` 稳定。
  - 遗留风险：NAT64 前缀整体阻断（包括嵌入公网 IPv4 的地址），DNS64/NAT64 纯 IPv6 网络下公网下载会被拒，属安全取舍；网络自定义 NAT64 前缀无法穷举；`ff02::1` 原本已被 `IsLinkLocalMulticast` 覆盖。

- [ ] **BE-I-06｜低｜安全** 无条件信任 `X-Forwarded-Proto`
  - 位置：`internal/api/auth.go:229`、`internal/api/mpv_link.go:91`
  - 建议：只在 `c.RemoteIP()` 属于可信代理时读取，或启用 gin 的 `TrustedPlatform`。

#### gin 用法与 handler

- [x] **BE-I-07｜中｜分层** 发现页和影片详情的业务逻辑写在 handler 里
  - 位置：`internal/api/discover.go:347-385`、`internal/api/movie.go:122-144`
  - 问题：番号规范化、metadata 与 catalogue 二选一、合并推荐都在 handler 中，推荐的获取方式写了两遍。
  - 建议：下沉到 catalogue 服务，例如 `DetailWithRecommendations(ctx, id, code)`。
  - 已处理（2026-12-02）：新增 `catalogue.Service.DetailWithRecommendations(ctx, id, code)`，把番号规范化（显式 code 优先、回退路径 id）、有效番号走 `ResolveExcept(..., "javdb")`、无效番号回退 `MovieDetail`、`ProjectMetadataDetail` 投影与本地推荐合并全部下沉；发现详情 handler 只剩绑定与 `respond`。
  - 说明：catalogue 在 app 装配中先于 metadata 构造（metadata 的 JavDB provider 依赖 catalogue），因此用 `SetMetadataResolver` 在 `app.New` 中一次性注入，约定仅启动期调用；catalogue 只新增 `MetadataResolver` 接口，不引入 import 环。
  - 库详情路径：新增 `catalogue.AttachRecommendations(ctx, meta, *domain.MovieDetail)`，handler 只保留 `library.Movie` 调用与该附加调用；推荐查询失败由 catalogue 记 warn 并保持原列表，响应仍是 200，与旧 `c.Error` 行为等价。`api.MetadataManager` 删除不再使用的 `ResolveExcept`。
  - 测试：新增 `TestDetailWithRecommendationsUsesMetadataAndLocalRecommendations`（resolver 入参、JavDB 排除、投影与推荐）、`TestDetailWithRecommendationsPropagatesResolverErrors`、`TestDetailWithRecommendationsKeepsDetailWhenRecommendationsFail`（推荐失败 best-effort）、`TestDetailWithRecommendationsFallsBackToCatalogueForInvalidCodes`，`-count=10` 稳定；新增 API 接线测试 `TestDiscoverMovieHandlerPassesPathAndQueryCode`（防 id/code 参数顺序写反）；golden `discover_movie` 通过；`gofmt -l` 无输出、`go vet ./internal/catalogue/ ./internal/api/ ./internal/app/` 通过、全量 `go test ./internal/... -count=1` 通过。
  - 遗留风险：`SetMetadataResolver` 无并发保护，依赖启动期一次性调用；app 装配本身没有单独测试，误删该行会让有效番号详情返回 500；`AttachRecommendations` 的 meta 与 detail 由调用方保证来自同一影片；推荐失败不再进入请求日志的 error 标记，改为 `slog.WarnContext`。

- [x] **BE-I-08｜中｜分层** 图片缩略图缓存的读、缩放、写都在 handler 中同步执行
  - 位置：`internal/api/discover.go:428-458`
  - 问题：写入错误被 `_ =` 吞掉。
  - 建议：移到 `mediaimage.Cache.Thumbnail(ctx, url, w, fetch)`。
  - 已处理（2026-12-02）：新增 `image.Cache.Thumbnail(ctx, source, width, fetch)` 与 `image.FetchMedia`，统一处理缓存读取、抓取、缩放与写入；`imageHandler` 只剩参数绑定与响应。
  - 说明：缓存写入失败由静默吞错改为 `slog.WarnContext`，仍返回已缩放的字节（缓存是加速层，写入失败不应让图片请求失败）；width<=0 直接抓取原图、不写缓存；命中/未命中/窄图/无法解码的响应头与 Content-Type 与旧实现一致。
  - 测试：新增 `TestCacheThumbnailCachesResizedImages`（首次抓取并写缓存、二次命中不再抓取）、`TestCacheThumbnailKeepsNarrowImagesUncached`（窄图保留原图且不写缓存）、`TestCacheThumbnailWithoutWidthFetchesOriginal`（width=0 不缓存、抓取错误透传）、`TestCacheThumbnailServesResizedImageWhenCacheWriteFails`（写缓存失败仍返回缩放结果），`-count=10` 稳定；既有 `TestImageHandlerCachesThumbnails` 继续覆盖 handler 端到端；`gofmt -l` 无输出、`go vet ./internal/image/ ./internal/api/` 通过、全量 `go test ./internal/... -count=1` 通过。
  - 遗留风险：同一 URL 的并发未命中仍各自抓取与缩放（`Cache.Write` 只按目标文件合并写，旧实现同样如此）；持续写失败时每次未命中都会告警一次；缓存键版本仍为 `thumbnail:v1`。

- [x] **BE-I-09｜中｜分层** 来源设置 handler 自己做 List、Replace、diff 和触发同步
  - 位置：`internal/api/source.go:522-557`
  - 问题：List 和 Replace 不在同一事务；日志用全局 slog，没用注入的 logger。
  - 建议：让 `source.Service.Replace` 返回 changed 标志，由服务层触发同步。
  - 已处理（2026-12-02）：`source.Service.Replace` 改为返回 `([]Source, changed bool, error)`；before 列表读取、`scanTargetsChanged` 比较与整表 delete/create 在同一 `ent.WithTx` 事务内完成（SQLite `_txlock=immediate` 下 BEGIN 即持写锁，消除旧 List/Replace 之间的竞态）；commit 后 changed 时由服务层触发 `StartIncrementalSync`。
  - 说明：`source.New` 注入 `*slog.Logger`（nil 回退 `slog.Default`），同步入队失败的 warn 从 handler 移入服务层；`SyncScheduler` 通过 `SetSyncScheduler` 在 app 启动期注入（source 先于 library 构造）。`sourceUpdateHandler` 现在只绑定 JSON 并响应，router 不再传入 Library，`internal/api/source.go` 不再使用 `slog`/`maps`。
  - 行为变化：before 列表读取失败现在会中止保存并返回错误，而不是继续覆盖保存并强制同步；这是"同一事务内计算 diff"的必然结果（SQLite 单写锁下读失败通常意味着库不可用）。
  - 测试：`TestReplaceReportsAndQueuesScanTargetChanges` 覆盖首次保存、仅改名、禁用、修改路径、新增来源、纯重排（不同步）与校验失败（不同步）；`TestReplaceKeepsSavedSourcesWhenSyncEnqueueFails` 验证入队失败只记日志、保存与 changed 不受影响；API 冒烟测试断言响应来自 Replace 返回值且请求体已透传；`gofmt -l` 无输出、`go vet ./internal/source/ ./internal/api/ ./internal/app/` 通过、全量 `go test ./internal/... -count=1` 通过。
  - 遗留风险：`SetSyncScheduler` 无并发保护，未注入时会静默跳过同步（约定启动期注入，app 已注入）；before 读取失败即无法保存，历史上损坏的 config 行不能再靠整表覆盖修复；未单独模拟事务内写失败回滚。

- [x] **BE-I-10｜低｜分层** .strm 读取解析、光鸭特判、URL 拼接写在 handler 中
  - 位置：`internal/api/playback.go:635-649`、`internal/api/mpv_link.go:110-162`
  - 建议：下沉到 playback 或 strm 服务。
  - 已处理（2026-12-02）：`.strm` 读取、首个非空行提取与 http/https 校验下沉为 `playback.Service.LocalStream(ctx, fileID) (path, target, err)`；handler 只负责 302 或打开 `path` 交给 `http.ServeContent`。
  - mpv 链接：新增 `strm.Relay.MPVTargets(ctx, fileID, provider, local, base, token, userAgent)`，统一选择本地 `/api/play-local`、光鸭直链（失败或空值回退中继）与 115 中继 URL，并完成 token 拼接；handler 只拼 `miyabi-mpv://` 深链与字幕 URL。
  - 说明：`requestBase` 仍留在 API（依赖请求头）；字幕 URL 继续使用 API 的 `withToken`；`PlayManager` 以 `LocalStream` 替换 `LocateLocalFile`，`STRMRelay` 增加 `MPVTargets`，测试桩同步；`firstNonBlankLine` 复用 playback 既有实现，未新增副本。
  - 测试：新增 `TestLocalStreamResolvesSTRMWrapper`（有效、大写 `.STRM`、纯空白、非法 scheme 与普通文件透传）、`TestMPVTargets`（本地/115/光鸭直链/空直链回退/缺失文件回退/token 转义）、`TestPlayLocalRedirectsSTRMTarget`（302 分支），`-count=10` 稳定；`gofmt -l` 无输出、`go vet ./internal/playback/ ./internal/strm/ ./internal/api/` 通过、全量 `go test ./internal/... -count=1` 通过。
  - 遗留风险：strm 服务现在硬编码 `/api/play-local`、`/api/strm/play` 两个路由前缀，路由改名需跨包同步；`strm.tokenURL` 与 API 的 `withToken` 是同一实现的副本；光鸭直链仍是 `StreamURL` 解析出的临时 URL，过期后外部播放器需重新获取链接。

- [x] **BE-I-11｜低｜重复** `actors.ErrNotFound` 转 `KindNotFound` 的逻辑写了 3 处
  - 位置：`internal/api/actors.go:98-100`、`:146-152`、`internal/app/followed_actor.go:22-23`
  - 建议：在 actors 包中直接定义为 `domain.E(domain.KindNotFound, "演员不存在", nil)`。
  - 已处理（2026-12-02）：`actors.ErrNotFound` 改为 `domain.E(domain.KindNotFound, "演员不存在", nil)`，直接携带 404 分类与用户文案；`actorDetailHandler` 删除转换分支、直接 `c.Error(err)`，`followedActor` 直接返回错误。
  - 说明：`writeActorImage` 的缓存 404 特判改用 `domain.IsKind(err, domain.KindNotFound)`；`ErrNotFound.Error()` 从 `"actor not found"` 变为 `"演员不存在"`，内部仅用 `errors.Is` 匹配，不受影响。
  - 测试：新增 `TestErrNotFoundIsDomainNotFound`（kind 与公开文案），既有 avatar 404 缓存头测试与 actors 集成测试通过；`gofmt -l` 无输出、`go vet ./internal/actors/ ./internal/api/ ./internal/app/` 通过、全量 `go test ./internal/... -count=1` 通过。
  - 遗留风险：`writeActorImage` 的判定从精确 sentinel 放宽到 kind 级，今后取图路径返回的其它 NotFound 也会得到 `private, max-age=300` 的空 404。

- [x] **BE-I-12｜低｜参数绑定** bindQuery 与手工解析混用
  - 位置：`internal/api/movie.go:91-109`（`high` 手写 `"true"||"1"`）、`internal/api/actors.go:71`、`internal/api/data.go:31-36`（ETag 拼接的是未经限制的 limit）、`internal/api/offline.go:22`
  - 建议：统一放进 bindQuery 结构体，使用 `binding:"omitempty,min=1,max=2000"`。
  - 已处理（2026-12-02）：四处手工解析统一进 `bindQuery` 结构体：
    - `libraryBrowseHandler` 绑定 `q/sort/source/status/high/actor/maker/series`，默认 `sort=recent`、`page=1`、`limit=20`；`high` 用 bool 绑定（`true`/`1`），数组参数直接绑定 `[]string`。
    - 演员列表绑定 `q`；日志 `limit` 绑定为 `default=500,min=1,max=2000`，ETag 改用受限后的值；离线活动绑定 `code/account_id`。
  - 行为变化：日志 `limit` 非法、0 或超过 2000 现在返回 400（此前非法值回退 500、上限不受限）；`high` 传非法布尔值现在返回 400（此前静默为 false）。前端只发送合法值与重复数组参数，不受影响。
  - 测试：新增 `TestLibraryBrowseBindsFilters`（全部查询参数与数组绑定）、`TestLibraryBrowseAppliesDefaults`、`TestDataLogsHandlerBoundsLimit`（默认/2000/2001/0/非数字），`-count=10` 稳定；`gofmt -l` 无输出、`go vet ./internal/api/` 通过、全量 `go test ./internal/... -count=1` 通过。
  - 遗留风险：`sort`/`status` 仍是无校验的自由字符串（与旧行为一致）；`high` 从"仅 true/1 为真"收紧为 `strconv.ParseBool` 语义（同时接受 `t`/`TRUE` 等），若外部脚本依赖旧的宽松行为需注意。

- [x] **BE-I-13｜低｜响应一致性** 错误和空响应的格式不统一
  - 位置：`internal/api/auth.go:89-94`、`:104-108`、`internal/api/error.go:140`、`internal/api/helpers.go:62-68`
  - 问题：
    - 只有鉴权中间件返回 `code: "UNAUTHORIZED"`；
    - recovery 返回英文的 "internal server error"；
    - `respond(c, nil, err)` 成功时返回 200 和 `null`，而删除字幕返回 `{"deleted":true}`。
  - 建议：统一走 `c.Error` 加 errorMiddleware；无内容的成功响应统一为 `204`。
  - 已处理（2026-12-02）：
    - 鉴权错误统一走 `c.Error` + `c.Abort`，新增 `unauthorizedError`（`DomainKind=KindUnauthorized`、`Code()="UNAUTHORIZED"`），`errorMiddleware` 支持 `codedError` 接口写入 `code`；前端 401 + `UNAUTHORIZED` 的登录跳转行为不变。
    - recovery panic 响应改为 `{"error":"内部服务错误"}`，与 errorMiddleware 的 KindUnexpected 文案一致。
    - `respondWithStatus` 在成功且 value 为 nil 时返回 204（显式 `WriteHeaderNow`）；字幕删除、播放会话释放由 `{"deleted":true}` / `{"released":true}` 改为 204。历史清空返回 `{"removed":n}`、缓存清理返回 `DataInfo`，属有内容响应，保持 200。
    - 前端 `request<T>` 对 204 返回 `undefined`，相关 `apiDelete`/`apiPost` 类型改为 `void`。
  - 测试：新增 `TestContentlessMutationsReturnNoContent`（播放释放/字幕删除 204）、`TestRecoveryUsesStandardErrorBody`、helpers 的 nil→204 用例；`discover_viewed` 成功改为断言 204；前端新增 204 分支测试、viewed mock 改为真实 204；`npm run typecheck`、`npm run lint`、`npm test`（195 个测试）与全量 `go test ./internal/... -count=1` 通过。
  - 遗留风险：204 无 body 改变了几处 API 契约，外部调用方若读取 `{"deleted":true}` / `{"released":true}` 需适配；`abortAccessUnauthorized` 依赖 errorMiddleware（NewRouter 固定安装）；`respond(c, nil, nil)` 统一 204 后无法再显式返回 200 `null`；`respondWithStatus` 的 nil 分支忽略传入的 2xx 状态。

- [x] **BE-I-14｜低｜过度防御** 三处判空永远为真
  - 位置：`internal/api/movie.go:213`、`internal/api/router.go:48-50`、`:109`
  - 问题：`emby`、`Logger`、`Logs` 在 `app/app.go:241`、`:255`、`:257` 一定会注入。
  - 建议：删除这些判空。
  - 已处理（2026-12-02）：删除 `libraryScanHandler` 的 `emby != nil` 判空、`NewRouter` 的 `Logger == nil` 回退与 `Logs != nil` 路由条件；`/api/settings/logs` 现在固定注册。
  - 说明：生产装配 `app.New` 始终注入三者；测试中仅 3 处 `NewRouter` 未传 Logger（`auth_test`、`discover_detail_test`、`removed_routes_test`），已补齐 discard logger。`Dependencies.Logger` 现在隐式必需，nil 会在 `NewRouter` 构造时直接 panic，契约更明确。
  - 测试：`removed_routes_test` 增加 `GET /api/settings/logs` 必须注册的断言；既有 `emby_scan_retry_test` 覆盖手动扫描前重试 Emby；`gofmt -l` 无输出、`go vet ./internal/api/` 通过、全量 `go test ./internal/... -count=1` 通过。
  - 遗留风险：`Logger`/`Emby`/`Logs` 从"可降级"变为隐式必需，未来新增装配路径漏传会在运行时 panic（Logger/Emby）或调用 `/api/settings/logs` 时 panic（Logs），而不是静默降级。

- [x] **BE-I-15｜低｜冗余** `ent.IsNotFound` 特判写了两遍
  - 位置：`internal/api/error.go:353-364`、`:386-393`
  - 建议：让 `mapErrorStatus` 同时返回消息。
  - 已处理（2026-12-02）：`mapErrorStatus` 改为返回 `(status, kind, message)`；bare `ent.NotFound` 的 404 状态与"资源不存在"文案在同一处判定，errorMiddleware 直接使用返回值，删除重复的 `ent.IsNotFound` 特判。
  - 说明：域内自带 NotFound 分类的错误仍保留自定义文案；`requestDiagnosticsMiddleware` 只取 kind。`ent` 依赖保留在 `mapErrorStatus` 一处。
  - 测试：既有 errorMiddleware 用例通过（bare ent not found → 404「资源不存在」、自定义 NotFound 文案保留、其它 kind 映射不变）；`gofmt -l` 无输出、`go vet ./internal/api/` 通过、全量 `go test ./internal/... -count=1` 通过。
  - 遗留风险：无。

- [x] **BE-I-16｜低｜响应头** `Content-Disposition` 直接拼接文件名
  - 位置：`internal/api/mpv_link.go:92`
  - 问题：中文或带引号的文件名会出错。
  - 建议：改用 `mime.FormatMediaType("inline", map[string]string{"filename": name})`。
  - 已处理（2026-12-03）：`subtitleFileHandler` 改用 `mime.FormatMediaType("inline", map[string]string{"filename": text.Name})` 生成 `Content-Disposition`；中文等非 ASCII 文件名按 RFC 2231 编码为 `filename*=utf-8''…`，引号/反斜杠按 quoted-string 转义。
  - 说明：`mpv_bridge.go:23` 的同类拼接使用常量文件名（`install-mpv-bridge.ps1` 等），无用户输入，未改动。
  - 测试：新增 `TestSubtitleFileEncodesContentDispositionFilename`（中文+引号、纯 ASCII 含引号两种文件名，经 `mime.ParseMediaType` 解析后与原文一致）；`gofmt -l` 无输出、`go vet ./internal/api/` 通过、全量 `go test ./internal/... -count=1` 通过。
  - 遗留风险：极旧的播放器/浏览器可能不识别 RFC 2231 的 `filename*`，仅影响下载文件名的显示，不影响内容与播放。

- [x] **BE-I-17｜低｜自研轮子** 手写了完整的 HS256 JWT，限流器也偏复杂
  - 位置：`internal/api/jwt.go`（119 行）、`internal/api/rate_limiter.go`（149 行）
  - 问题：单管理员场景下 iss/sub 从不校验。
  - 建议：可简化为 `HMAC(secret, exp)` 的签名 cookie。限流的"失败锁定"语义 x/time/rate 无法直接替代，可以保留但精简。
  - 已处理（2026-12-03）：`jwt.go` 改用 `github.com/golang-jwt/jwt/v5` 的 HS256 签名/校验（`WithValidMethods(HS256)`、`WithExpirationRequired()`、60s `WithLeeway`），保留 `signToken`/`verifyToken` 接口与 `ErrInvalidToken`/`ErrTokenExpired` 映射；旧 cookie 兼容（签名输入不变），升级无需重新登录。
  - 接受现状：限流器保持原样——失败锁定语义没有合适替代轮子：`x/time/rate` 是令牌桶，不支持失败次数累计、24h 封禁与成功清零；`internal/ttlcache` 是单值固定 TTL，不支持按记录过期、pending 防并发放行与"最早过期优先"淘汰。149 行中四块行为各有测试钉住，改动即行为变化，精简收益为负。
  - 测试：新增 `TestJWT_LegacyTokenRemainsValid`（按旧实现逐字节复刻签名输入，迁移后旧 token 仍通过）；既有 jwt/access_gate/auth/cookie_auth/rate_limiter 用例通过；`gofmt -l` 无输出、`go vet ./internal/api/` 通过、全量 `go test ./internal/... -count=1` 通过。
  - 遗留风险：新增 `github.com/golang-jwt/jwt/v5 v5.4.0` 依赖；缺失 `exp` 的 token（需持有 secret 才能构造）错误类型由 `ErrTokenExpired` 变为 `ErrInvalidToken`，对外 401 文案不变；header 的 `typ` 不再强制校验（无实际影响）。

#### 启动装配与生命周期

- [x] **BE-I-18｜中｜启动顺序** 先启动后台副作用，再监听端口
  - 位置：`internal/app/app.go:328-340`
  - 问题：扫描、增量同步、STRM 重写和任务池都在 `ListenAndServe` 之前启动；端口被占用时，这些副作用已经执行了才失败退出。
  - 建议：Run 开头先 `net.Listen`，失败立即返回，成功后再 `server.Serve(ln)`。
  - 已处理（2026-12-03）：`Run` 开头先 `net.Listen("tcp", cfg.Listen)`，失败立即返回（`listen on %s: %w`），不再执行 `start`、任务池与周期任务；绑定成功后改用 `server.Serve(listener)`，移除 `ListenAndServe`；`defer listener.Close()` 兜底 `Shutdown` 先于 `Serve` 注册监听的竞态。
  - 说明：`serve HTTP: %w` 的错误包装保持不变；`http.Server.Addr` 保留但 `Serve` 不再使用；启动日志仍输出 `cfg.Listen`。
  - 测试：新增 `TestRunFailsBeforeStartingSideEffectsWhenPortIsBusy`（先占用端口，Run 必须立即返回 listen 错误；测试的 App 依赖全为 nil，旧启动顺序会先触发 `start` 而 panic）；`TestAppLifecycle`（`127.0.0.1:0` 启动与取消退出）通过；`gofmt -l` 无输出、`go vet ./internal/app/` 通过、全量 `go test ./internal/... -count=1` 通过。
  - 遗留风险：端口冲突现在在任何启动副作用（含 token 刷新循环、扫描、STRM 重写）之前报错；对原有成功启动路径无行为变化。

- [x] **BE-I-19｜中｜ctx 传递** `New` 用 `context.Background()` 同步跑全量回填
  - 位置：`internal/app/app.go:81`、`:208`、`:215`、`cmd/cmd.go:66`
  - 问题：`BackfillActorAliases` 和 `ReconcileIdentities` 期间无法用 Ctrl+C 或托盘退出，也拖慢启动。
  - 建议：改为 `New(ctx, cfg, logger)`，由 cmd 传入 signal ctx。
  - 已处理（2026-12-03）：`New(ctx, cfg, logger)` 改为接收调用方 ctx，删除内部 `context.Background()`；`cmd.run` 传入 `signal.NotifyContext` 的 signal ctx，Ctrl+C/SIGTERM 现在会取消数据库迁移、设置加载、两个演员回填（`BackfillActorAliases`/`ReconcileIdentities`）及后续服务初始化。
  - 说明：回填仍同步执行（本条目只解决可取消性，未改为异步）；回填失败时仍只记录 warning，保持既有启动容错；`New` 期间托盘尚未启动（`tray.Run` 在其后），故用 signal ctx 覆盖退出场景。
  - 测试：新增 `TestNewAbortsOnCancelledContext`（已取消 ctx 下 `New` 立即返回错误，不再完成启动）；`app_test`/`local_scan_test` 共 5 处调用点适配新签名；`TestAppLifecycle` 等既有用例通过；`gofmt -l` 无输出、`go vet ./internal/app/ ./cmd/` 通过、全量 `go test ./internal/... -count=1` 通过。
  - 遗留风险：`New` 现在会因 ctx 取消而中途失败（错误形如 `open database: ... context canceled`，退出码 1），此前 Ctrl+C 需等全量回填跑完；启动路径的其他行为不变。

- [x] **BE-I-20｜低｜全局状态** 构造函数里修改进程级状态，互斥量用了包级变量
  - 位置：`internal/api/router.go:45`、`internal/tray/tray_windows.go:25`、`cmd/cmd.go:68`
  - 问题：构造函数内调用 `gin.SetMode`；`instanceMutex` 是包级变量。
  - 建议：`SetMode` 移到 cmd；互斥量改为闭包内的局部变量。
  - 已处理（2026-12-03）：`NewRouter` 删除 `gin.SetMode(gin.ReleaseMode)`；`cmd.run` 在构造 App 前显式设置 ReleaseMode。`tray_windows.go` 删除包级 `instanceMutex`，互斥量句柄由 `AcquireInstance` 的局部变量经 release 闭包捕获，释放后置零保持幂等。
  - 说明：api 包测试新增 `TestMain` 统一 `gin.TestMode`——构造函数不再强制 Release 后，避免未自设模式的用例如默认 Debug 模式产生日志噪音；`TestNewRouterKeepsCallerGinMode` 钉住"构造函数不修改全局模式"。
  - 测试：`TestNewRouterKeepsCallerGinMode` 通过；`gofmt -l` 无输出、`go vet ./internal/api/ ./internal/tray/ ./cmd/` 通过、全量 `go test ./internal/... -count=1` 通过。
  - 遗留风险：gin 模式现在由入口负责，未来若有其它入口直接调用 `api.NewRouter`（测试除外），需自行设置模式，否则运行于 Debug 模式。

- [ ] **BE-I-21｜低｜配置** 没有 `MIYABI_PUBLIC_URL`
  - 位置：`internal/config/config.go:182`
  - 问题：PublicURL 只能通过 `OutboundIP()` 推断，Docker 中得到的是 bridge 地址，首次导出的 .strm 会是错的。
  - 建议：增加该环境变量，优先级高于推断值。

#### 自研工具与标准库的重叠

- [ ] **BE-I-22｜低｜自研轮子** `ContextLock` 与 `semaphore.Weighted` 等价
  - 位置：`internal/syncx/lock.go:9-55`（共 7 处使用）
  - 问题：唯一的优势是零值可用。
  - 建议：可以保留，但注释里写明为何不用 `golang.org/x/sync/semaphore`。

- [x] **BE-I-23｜低｜持久性** 原子写入在 rename 前没有 fsync
  - 位置：`internal/atomicfile/write.go:13`、`:52-55`
  - 问题：Linux 上断电后，替换的文件可能为零长度；`writeFile(io.Reader)` 这层间接只有一个调用方。
  - 建议：Close 前加 `temporary.Sync()`；删掉 Reader 这层。
  - 已处理（2026-12-03）：`WriteFile` 直接接收 `[]byte` 写入，删除 `writeFile(io.Reader)` 间接层（唯一调用方就是 `WriteFile`）；`temporary.Close()` 前新增 `temporary.Sync()`，内容落盘后才 rename。
  - 说明：保留原有临时文件清理、权限保留、符号链接跟随与"先写临时文件再替换"语义；失败注入测试 `TestWriteFailureKeepsOldFile` 依赖被删除的 Reader 层，随之移除；替换失败清理、Windows 占用文件导致替换失败、权限/符号链接与 Linux umask 用例保留。
  - 测试：`go test ./internal/atomicfile/ -count=1` 通过（Windows 下 `write_linux_test.go` 不参与）；`gofmt -l` 无输出、`go vet ./internal/atomicfile/` 通过、全量 `go test ./internal/... -count=1` 通过。
  - 遗留风险：目录项本身未 fsync，rename 后断电仍可能回退到旧文件（内容完整），但不会出现零长度新文件；该范围超出本条目。

- [x] **BE-I-24｜低｜仅测试使用** `ProxyManager.Update` 只在测试里用到
  - 位置：`internal/netx/proxy.go:83-93`（`Apply`；`Update` 已删除）
  - 问题：生产代码走的是 `Normalize` 加 `Apply`（`network/service.go:45`、`:54`）。
  - 建议：删除 `Update`，测试改用 Normalize 加 Apply。
  - 已处理（2026-12-03）：删除 `ProxyManager.Update`；13 处测试调用改为 `Normalize` + `Apply`：netx 包内新增 `applyProxy(t, manager, config)` 测试辅助并替换 11 处（`proxy_test.go`、`client_test.go`、`fingerprint_test.go`），并发用例内联改写并保留 `t.Error`；`javbus`、`javdb` 各 1 处内联改写。
  - 说明：`Apply` 仍要求调用方先 Normalize，与生产代码 `network/service.go` 的用法一致；非法配置的校验覆盖仍由 `NewProxyManager`/`Normalize` 用例承担。
  - 测试：`go test ./internal/netx/ -count=1`、`TestClient_ProxyManagerIntegration`、`TestClientRebuildsAndReselectsWhenProxyChanges` 通过；`gofmt -l` 无输出、`go vet ./internal/netx/ ./internal/javbus/ ./internal/javdb/` 通过、全量 `go test ./internal/... -count=1` 通过。
  - 遗留风险：无（测试与生产均先经 `Normalize`，`Apply` 本身不校验）。

- [x] **BE-I-25｜低｜薄包装** `NewDirectRestyClient` 只有一个调用方，且调用方又设了一遍默认超时
  - 位置：`internal/netx/client.go:31-34`（已删除）、`internal/pan/client.go:45`
  - 建议：内联。
  - 已处理（2026-12-03）：删除 `netx.NewDirectRestyClient`；`pan.New` 改为 `netx.NewRestyClient(nil, netx.RestyOptions{}).SetPreRequestHook(preserveEmptyUserAgent)`，并去掉冗余的 `.SetTimeout(0)`（resty 默认超时即为 0，设置是空操作）。
  - 说明：`TestDirectRestyClientIgnoresManager` 改为 `TestRestyClientWithNilManagerIgnoresEnvironmentProxies`，额外断言 `HTTPS_PROXY`/`HTTP_PROXY` 已设置时 nil manager 仍不走环境代理。
  - 测试：`go test ./internal/netx/ ./internal/pan/ -count=1` 通过；`gofmt -l` 无输出、`go vet ./internal/netx/ ./internal/pan/` 通过、全量 `go test ./internal/... -count=1` 通过。
  - 遗留风险：无。

- [x] **BE-I-26｜低｜废弃 API** 使用了已废弃的 `net.Error.Temporary()`
  - 位置：`internal/domain/retry.go:99`
  - 建议：只判断 `Timeout()`。
  - 已处理（2026-12-03）：`RetryDelay` 的 `net.Error` 分支改为只判断 `network.Timeout()`，删除已废弃的 `network.Temporary()`。
  - 说明：常见连接错误都是 `*net.OpError`，在上方分支已按可重试处理；行为变化仅限 `Temporary()` 为 true 但 `Timeout()` 为 false 的错误（主要是带 `IsTemporary` 的裸 `*net.DNSError`），这类错误不再重试。
  - 测试：新增 `dns timeout`（`IsTimeout` 判定重试）与 `dns temporary`（`IsTemporary` 判定不重试）表驱动用例；`go test ./internal/domain/ -count=1` 通过、`gofmt -l` 无输出、`go vet ./internal/domain/` 通过、全量 `go test ./internal/... -count=1` 通过。
  - 遗留风险：裸 `*net.DNSError` 的 `IsTemporary`（如 SERVFAIL）不再触发重试；dial/连接类错误不受影响。

- [x] **BE-I-27｜低｜反爬** TLS 指纹固定为 `profiles.Chrome_120`
  - 位置：`internal/netx/client.go:59`
  - 问题：tls-client v1.15.1 已经提供 `Chrome_146`。
  - 建议：升级 profile，并核对 UA 与之一致。
  - 已处理（2026-12-03）：`NewFingerprintClient` 改用 `profiles.Chrome_146`（go.mod 实际为 tls-client v1.18.1，`Chrome_146` 已确认存在）；经指纹客户端发出的浏览器 UA 同步对齐：`internal/javbus/client.go:27`、`internal/projectjav/client.go:28`、`internal/sukebei/client.go:25`（Chrome/120 → Chrome/146）、`internal/javdb/web.go:24`（Chrome/131 → Chrome/146）。
  - 说明：`javdb` App API 的 `userAgent = "Dart/3.4 (dart:io)"`（`internal/javdb/model.go:14`）是有意模拟官方 Flutter App，不随浏览器 TLS profile 调整，保持不变；非指纹客户端（resty 直连、metadata providers、pan 等）的 UA 未动。
  - 测试：`go test ./internal/netx/ ./internal/javbus/ ./internal/projectjav/ ./internal/sukebei/ ./internal/javdb/ -count=1` 通过；`gofmt -l` 无输出、`go vet` 上述包通过、全量 `go test ./internal/... -count=1` 通过。
  - 遗留风险：TLS 指纹与 UA 均为静态模拟，站点仍可能校验其他浏览器特征；实际反爬效果无法由单元测试验证。

#### SQLite / ent / 工程

- [x] **BE-I-28｜中｜工程** backups/ 被纳入主模块，Docker 构建上下文也会带上它
  - 位置：`backups/`（25 个 .go 文件）、`.dockerignore`
  - 问题：这些文件参与 `go build/vet/test ./...`，`go mod why` 中能看到 `.../backups/dead-code-play-.../internal/api`。`.dockerignore` 没有排除 backups。
  - 依据：`find backups -name '*.go' | wc -l` → 25；`.dockerignore` 中没有 backups ✔已复核
  - 建议：在 `backups/` 下放一个空的 `go.mod`（`module backups`），让 `./...` 排除它（目录位置按 AGENTS.md D1 保留）；`.dockerignore` 加入 `backups`。
  - 已处理（2026-12-03）：新增 `backups/go.mod`（`module backups`、`go 1.27.0`），`./...` 不再扫描备份目录；`.dockerignore` 在 `miyabi.exe` 后新增 `backups`。
  - 说明：`find backups -name '*.go' | wc -l` 现为 163（条目记的 25 已过时，随备份增长）；修复前 `go list ./...` 因备份目录内多包混杂直接报错（如 `found packages library (library.go) and api (movie.go)`），修复后成功列出 73 个包且无 backups 条目；备份目录本身按 D1 保留未删。
  - 测试：`go list ./...` 成功且 `grep backups` 无结果；`go vet ./...` 通过；全量 `go test ./internal/... -count=1` 通过。
  - 遗留风险：`.dockerignore` 排除未实际跑 `docker build` 验证；如需可本地构建确认构建上下文不再包含 backups。

- [x] **BE-I-29｜低｜性能** SQLite 没有设置连接池，WAL 下 synchronous 仍为 FULL
  - 位置：`internal/database/sqlite.go:34`、`:107-112`
  - 问题：默认最多 2 个空闲连接，并发超过 2 时会反复建连，每次都要重跑 3 条 pragma。
  - 建议：`db.SetMaxIdleConns(8)`、`db.SetConnMaxIdleTime(0)`，并加 `_pragma=synchronous(NORMAL)`。
  - 已处理（2026-12-03）：`Open` 在 `sql.Open` 后设置 `db.SetMaxIdleConns(8)`、`db.SetConnMaxIdleTime(0)`；`sqliteDSN` 新增第 4 条 pragma `synchronous(NORMAL)`，每条新连接都会生效。
  - 说明：WAL + synchronous=NORMAL 在应用崩溃时仍保证已提交事务落盘，仅断电可能回退最近提交且不会损坏数据库；`SetConnMaxIdleTime(0)` 与零值默认一致，保留以显式声明空闲连接不过期；`SetMaxOpenConns` 未改动（保持不限）。
  - 测试：新增 `TestSQLiteUsesWALSynchronousNormal`（打开库后断言 `PRAGMA journal_mode` = `wal`、`PRAGMA synchronous` = `1`）；`go test ./internal/database/ -count=1` 通过、`gofmt -l` 无输出、`go vet ./internal/database/` 通过、全量 `go test ./internal/... -count=1` 通过。
  - 遗留风险：连接池参数没有公开读取 API，测试只能覆盖 pragma；`SetMaxIdleConns(8)` 的实际收益取决于并发场景。

- [x] **BE-I-30｜低｜Schema** watch_history.movie_id 没有外键
  - 位置：`internal/ent/schema/watch_history.go`、`internal/library/scan/persist.go:240`
  - 问题：删除影片时，观看记录成为孤儿行。
  - 建议：加 edge 和 `OnDelete(Cascade)`。
  - 已处理（2026-12-03）：`WatchHistory` 新增 `edge.From("movie", Movie.Type).Ref("watch_history").Field("movie_id").Unique().Required()`；`Movie` 新增 `edge.To("watch_history", WatchHistory.Type).Unique().Annotations(entsql.OnDelete(entsql.Cascade))`；`go generate ./internal/ent/` 重新生成代码（17 个文件），生成迁移中 `watch_histories.movie_id` 已带 `ON DELETE CASCADE`。
  - 说明：删除影片（`internal/library/scan/persist.go:240`）现在由 SQLite 外键级联清理观看记录；`playback.SaveProgress` 的 `SetMovieID` upsert 用法不变。旧库升级已实测：用改动前代码生成 fixture（`backups/BE-I-30-20261203-115604/old-db/`），新代码 `Open` 迁移成功加上外键、1 条观看记录保留、删除影片后级联清零。
  - 测试：新增 `TestWatchHistoryCascadesWithMovieDeletion`（新库断言外键存在，删除影片后 `watch_histories` 为 0）；`go test ./internal/database/ ./internal/playback/ ./internal/library/ -count=1` 通过、`gofmt -l` 无输出、`go vet`（含 `./internal/ent/...`）通过、全量 `go test ./internal/... -count=1` 通过。
  - 遗留风险：SQLite 添加外键需重建表，迁移过程中的异常中断（如断电）未覆盖；常规旧库升级已实测通过。

- [x] **BE-I-31｜低｜Schema** actoralias 缺少唯一约束和级联删除
  - 位置：`internal/ent/schema/actoralias.go`、`internal/actors/service.go:1492`、`:2102`
  - 问题：没有 (profile, normalized) 唯一约束，外键也没有 Required 和 Cascade，目前全靠代码去重。
  - 建议：`index.Fields("normalized").Edges("actor").Unique()`，并加级联删除。
  - 已处理（2026-12-03）：`ActorAlias` 索引改为 `index.Fields("normalized").Edges("actor").Unique()`，`actor` 边加 `Required()`；`ActorProfile` 的 `aliases` 边加 `entsql.OnDelete(entsql.Cascade)`；`go generate ./internal/ent/` 重新生成 ent 代码。代码去重同步改为按 normalized：`identity_link.go` 预载已有别名与 `addAlias` 均以 normalized 为 key，`reconcile.go` 合并档案时按 normalized 判重（原行号已过时）。
  - 说明：`database.Open` 在 `Schema.Create` 前新增 `dropConflictingActorAliases`，清理旧库中空外键与 (profile, normalized) 重复行（保留 min(id)），否则非空外键与唯一索引迁移会失败。唯一约束带来语义变化：同一 profile 下仅空格/大小写差异的别名不再重复存储，`TestLinkProfilesGroupsSpellingsIntoCatalog` 的别名数期望由 3 改为 2；`internal/emby/actors_test.go` 的别名创建改为 `SetActorID` 关联（Required 边不允许无 actor 创建）。
  - 测试：新增 `TestActorAliasesEnforceUniqueAndCascade`（重复 (actor, normalized) 被拒、不同 actor 可共用相同 normalized、删除 profile 级联删除别名）；旧库 fixture（含重复 normalized 与空外键记录）实测迁移成功、去重后保留 1 条、唯一约束与级联生效。`go test ./internal/database/ ./internal/actors/ ./internal/emby/ -count=1` 通过、`gofmt -l` 无输出、`go vet ./internal/database/ ./internal/actors/ ./internal/ent/...` 通过、全量 `go test ./internal/... -count=1` 通过。
  - 遗留风险：迁移会删除旧库中的重复别名（保留最早一条）与空外键别名；如需保留被删拼写，应在升级前人工导出。

- [x] **BE-I-32｜低｜Dockerfile** 运行镜像未做最小化
  - 位置：`Dockerfile:41-55`
  - 问题：以 root 运行；`CGO_ENABLED=0` 已经是静态二进制，却仍用 debian-slim 加 apt；没有 HEALTHCHECK。多阶段构建、cache mount、`-trimpath` 已经做得不错。
  - 建议：改用 `gcr.io/distroless/static-debian12:nonroot`，或创建 UID 10001 用户并 `chown /app/data` 后切换过去；增加 HEALTHCHECK。
  - 已处理（2026-12-03）：runtime 阶段改为 `FROM scratch`（避开 gcr.io 可达性风险），只保留静态二进制、LICENSE、从 server-builder 拷贝的 `ca-certificates.crt` 与 `/usr/share/zoneinfo`（代码使用 `time.Local`，TZ 需要）；删除 apt 与 `/app/data` 预创建（`database.Open` 会 `MkdirAll`）。OCI 描述标签同步更新为 `Self-hosted Jav media manager with 115/Guangya playback, scraping, subscriptions and Emby support`（原文案仅提 JavDB/115，已过时）。
  - 说明：按用户决定不做非 root 用户（无 USER/chown）、不加 HEALTHCHECK；未引入新 registry 依赖，基础镜像仍是现有的 node/golang 镜像。程序无 `os/user` 调用，scratch 无需 `/etc/passwd`；临时文件均使用显式目录（如 `internal/image/cache.go:177`）。
  - 测试：本机 Docker 无本地 node/golang 基础镜像，按 A6 未自行拉取或构建；请在联网环境执行 `docker build -t miyabi .` 验证两个 COPY 源存在，并启动容器确认启动日志、`/app/data` 写入、HTTPS 请求与 TZ 生效。本次仅改 Dockerfile，Go 测试不受影响。
  - 遗留风险：首次构建依赖 Docker Hub 拉取现有基础镜像；若 golang:bookworm 中缺少证书或 zoneinfo 文件，构建会在 COPY 阶段直接报错；运行时无 shell，排障只能依赖日志。

---

### 1.4 依赖升级建议（BE-D，仅为建议，未执行）

| 依赖 | 当前版本 | 可用版本 | 结论 |
|---|---|---|---|
| golang.org/x/{net,sync,sys,text,time,image} | 0.58 / 0.23 / 0.48 / 0.42 / 0.15 / 0.46 | 0.63 / 0.25 / 0.50 / 0.44 / 0.16 / 0.48 | 常规升级 |
| modernc.org/sqlite | v1.58.0 | v1.63.0 | 建议升级 |
| bogdanfinn/tls-client + fhttp | v1.15.1 / v0.6.8 | v1.18.1 / v0.7.3 | 两者一起升级；升级后回归测试 javbus、javdb、sukebei、projectjav |
| esimov/pigo | 伪版本 v1.4.7-0.20240801… | v1.5.1（正式 tag） | 换成正式 tag，需核对 API |
| go-resty/resty/v2 | v2.17.2 | v3 仍为 rc.4（模块路径 `resty.dev/v3`） | **保持 v2** |
| disintegration/imaging | v1.6.2（2019 年后停更） | — | 依赖其 `AutoOrientation`、`Fit`、`CropAnchor`，没有直接替代，**暂时保留** |
| Advik-B/cloudscraper | 伪版本 | — | 只有 `actors/minnano.go` 在用，却间接引入了 goja JS 引擎，体积代价大。可以评估改用已有的 tls-client |

- [ ] **BE-D-01** HTTP 客户端有四套：resty（javdb、pan、subtitle）、tls-client（javbus、javdb、projectjav、sukebei）、cloudscraper（minnano）、net/http（gfriends、安全下载）。tls-client 是反爬所必需的；resty 长期可以收敛到 net/http，配合 BE-L-32 和 BE-S-23 一起处理。

升级命令（由你执行；各库的 changelog 没有逐条审阅）：

```
go get golang.org/x/net@v0.63.0 golang.org/x/sync@v0.25.0 golang.org/x/sys@v0.50.0 golang.org/x/text@v0.44.0 golang.org/x/time@v0.16.0 golang.org/x/image@v0.48.0
go get modernc.org/sqlite@v1.63.0
go get github.com/bogdanfinn/tls-client@v1.18.1 github.com/bogdanfinn/fhttp@v0.7.3
go get github.com/esimov/pigo@v1.5.1
go mod tidy
```

---

## 2. 前端

### 2.1 性能与 UI 流畅度（FE-P）

- [x] **FE-P-01｜高｜大列表** 全局搜索把所有分页拉完并全量渲染
  - 位置：`web/src/components/app-search.tsx:81`、`:140-163`、`:225-245`
  - 问题：`fetchAllMovies` 和 `fetchAllActors` 循环取到 `has_more=false` 为止，没有上限，结果全部渲染为 CommandItem，每项带一张 MediaImage。列表还挂着 `useScrollFade(listRef, { blur: 4 })`，它对每个子项调用 `getBoundingClientRect` 和 `getComputedStyle`，并逐项写入 `filter: blur`，同时用 MutationObserver 监听整棵子树。
  - 依据：`for (let page = 1; ; page++) { ... if (!data.has_more) return movies }` ✔已复核
  - 建议：每类只取前 20 条，加一个"查看全部"跳转到列表页；去掉 blur 只保留 mask 渐隐。两个函数顺带合并。
  - 已处理（2026-12-03）：每类只请求首页 `limit=10`（`/api/library/browse`、`/api/actors`），不再循环翻页；组尾在当前数据非占位且 `has_more` 时显示"查看全部影片/演员"，分别跳 `/movies?q=`、`/actors?q=`；空查询不渲染上一关键词的占位结果，列表中央显示"暂无搜索结果"。移除"最近加入"分组及其请求。删除逐项 blur/shrink 的 `useScrollFade` 与 `FadingCommandList` 包装，`CommandList` 改用 shadcn 的 `scroll-fade-y` 工具类（由 `web/src/styles/globals.css` 引入的 `shadcn/tailwind.css` 提供）；组间分隔线改用普通 `div`（cmdk 的 `CommandSeparator` 在搜索词非空时恒返回 `null`）。`web/src/features/movie-detail/dialog.tsx` 的纯遮罩用法（原 `{ shrink: 0, blur: 0 }`）一并改为 `scroll-fade-y`。只读审查后又补：空态在 debounce 未落定期间也显示"搜索中"；移除 `Badge` 的默认 `variant="outline"` 与标签上冗余的 `text-sm`（无视觉变化）；清理 `ui/command.tsx` 的 `top-1/3 translate-y-0` 与重复的 `rounded-xl!`，调用方的定位覆盖同步删除（`cn` 合并前后定位类集合一致，计算样式不变）。
  - 测试：`npm run typecheck`、`npm run lint` 通过；`npm test` 通过（33 个测试文件、195 项）。两个改动文件 `oxfmt --check` 通过；全仓 `fmt:check` 仍报 3 个未触碰的既有文件（`src/api/offline.ts`、`tests/browse-history.test.ts`、`tests/client.test.ts`）。未做浏览器手测。
  - 遗留风险：不支持 `animation-timeline: scroll()` 的浏览器会按 shadcn 的 `@supports` 回退成两端常驻渐隐；未在真实数据量下做视觉核对；`ui/command.tsx` 已移除 shadcn 默认的 `top-1/3` 定位，后续同步上游组件时需确认弹窗仍居中。

- [x] **FE-P-02｜高｜懒加载失效** 封面模糊背景让 `loading="lazy"` 形同虚设
  - 位置：`web/src/components/media-image.tsx:60-71`、`web/src/components/movie/movie-cover.tsx:17`
  - 问题：背景层用 CSS `background-image` 加载同一个 URL，一挂载就发出请求（父层只是 `opacity-0`）；MovieCover 默认开启该背景，所以网格中所有封面首屏就全部请求。每张卡还有一层 `scale-125 blur-xl` 滤镜。
  - 依据：`style={{ backgroundImage: \`url("${imageURL(source, width)}")\` }}`，外层为 `!ready && 'opacity-0'` ✔已复核
  - 建议：`status === 'ready'` 之后再渲染背景层（此时已命中缓存）；或改成第二个 `<img loading="lazy" aria-hidden>`；降为 `blur-md`，或只在 `object-contain` 出现留白时启用。
  - 已处理（2026-12-03）：背景层渲染条件改为 `blurredBackground && ready`，图片就绪后才挂载；此前外层本就是 `opacity-0`，视觉无变化。MovieCover 不传 `original`，背景与 `<img>` 为同一 URL，就绪时已命中缓存，网格封面不再在挂载时抢先请求；未加载卡片也不再承担该滤镜层。同时把 `blur-xl` 降为 `blur-md`，只保留 `object-contain` 留白处的柔和填充。
  - 测试：`npm run typecheck`、`npm run lint` 通过；`npm test` 通过（33 个测试文件、195 项）；改动文件 `oxfmt` 通过。未做浏览器手测。
  - 遗留风险：带 `original` 的 2x 屏场景 `srcSet` 可能选择 2x，背景层就绪后请求 1x 会产生一次延迟的额外请求（仅限已加载的可见卡片，不影响懒加载；MovieCover 网格不受影响）；`blur-md` 的视觉柔和度未经手测，若留白处显得过清晰可单类名回退为 `blur-xl`。

- [x] **FE-P-03｜中｜合成层** 每张卡片叠了多层 filter / backdrop-filter
  - 位置：`web/src/components/movie/movie-card.tsx:35`、`web/src/components/ui/badge.tsx:22`、`web/src/components/movie/movie-cover-overlay.tsx:8`
  - 问题：frosted Badge 的 `backdrop-blur`、遮罩的 `backdrop-blur-sm`，再加上 FE-P-02 的 `blur-xl`，长网格滚动时会掉帧。
  - 建议：封面上的角标和评分胶囊改用实色半透明背景（如 `bg-black/60`）。
  - 已处理（2026-12-03）：`Badge` 的 `frosted` 变体移除 `backdrop-blur`（封面番号、片源/字幕/无码、入库处理中等角标共用；播放器/字幕弹窗中的同款角标也一并生效，这些位置背后是实色背景，视觉差异可忽略）。评分胶囊移除 `backdrop-blur-sm`，背景由 `bg-black/55` 提到 `bg-black/60`；库卡片的悬停播放按钮移除 `backdrop-blur-sm`。
  - 测试：`npm run typecheck`、`npm run lint` 通过；`npm test` 通过（33 个测试文件、195 项）；3 个改动文件 `oxfmt --check` 通过。未做浏览器手测。
  - 遗留风险：FE-P-02 的封面 `scale-125 blur-xl` 仍保留，长网格的全部滤镜成本需等 FE-P-02 处理；frosted 角标去掉 blur 后 15% 透明背景不再被模糊，需在实际页面确认可读性。

- [x] **FE-P-04｜中｜加载闪烁** 订阅页翻页时整块闪成骨架屏，分页按钮也会闪
  - 位置：`web/src/api/subscriptions.ts:48-51`、`:100-115`、`web/src/features/subscriptions/page.tsx:54-56`、`:83-88`
  - 问题：没有 `placeholderData`，每次翻页 `isPending` 都为 true，页面换成 `MovieGridSkeleton`；加载期间 `hasMore` 为 false，"下一页"按钮闪成禁用。
  - 建议：加 `placeholderData: keepPreviousData`，与 `useHistory` 和 `useBrowseLibraryMovies` 保持一致。
  - 已处理（2026-12-03）：`useSubscriptions` 和 `useActorFeed` 共用的 `listOptions` 增加 `placeholderData: keepPreviousData`，翻页/切换演员时保留上一页内容，首次加载仍显示骨架屏；`ListPagination` 的 `hasMore` 在占位数据期间保持为真，避免从非满页返回第 1 页时分页控件短暂消失，加载期间按钮仍由 `isFetching` 禁用。
  - 测试：`npm run typecheck`、`npm run lint` 通过；`npm test` 通过（33 个测试文件、195 项）；改动文件 `oxfmt --check` 通过。未做浏览器手测。
  - 遗留风险：翻页窗口内页码来自 URL、内容来自上一页占位数据，可能短暂不一致；切换演员且上一条结果为空时会短暂保留旧空态提示。

- [x] **FE-P-05｜低｜加载闪烁** 网盘目录选择器翻页时闪 spinner
  - 位置：`web/src/api/pan.ts:173-186`、`web/src/features/settings/directory-list.tsx:17-21`
  - 建议：同 FE-P-04。
  - 已处理（2026-12-03）：`usePanAccountFiles` 增加 `placeholderData: keepPreviousData`，翻页时保留上一页目录内容，首次加载仍显示 spinner；目录切换时同样会短暂保留旧目录内容。
  - 测试：`npm run typecheck`、`npm run lint` 通过；`npm test` 通过（33 个测试文件、195 项）；改动文件 `oxfmt --check` 通过。未做浏览器手测。
  - 遗留风险：目录切换期间旧目录内容会短暂保留，列表项仍可点击（当前仅 `select.isPending` 时禁用），面包屑路径也来自占位数据；如需严格禁止交互，可再按 `files.isPlaceholderData` 控制。

- [x] **FE-P-06｜中｜布局跳动** 媒体库首页的货架没有骨架屏，部分错误被吞
  - 位置：`web/src/features/library/page.tsx:38-47`、`web/src/features/library/movie-shelf.tsx:18`
  - 问题：`itemCount === 0` 时直接 `return null`，首屏空白，之后各货架依次弹出。recent 和 topRated 的错误没有任何提示。
  - 建议：pending 时渲染横向的卡片骨架；处理这两个查询的错误。
  - 已处理（2026-12-03）：`MovieShelfSection` 增加 `isPending`/`isError`/`onRetry`/`retrying`，pending 时用 `MovieCardSkeleton` 渲染 4 张横向骨架，标题与货架布局保持不变；error 时保留标题并显示带重试的 `InlineError`（`最近加入加载失败…` / `高分影片加载失败…`）。页面把 `useRecentMovies`、`useTopRatedMovies` 的状态传入；`MovieShelf` 的 `itemCount === 0` 早退保留，用于查询成功但结果确实为空的情况。
  - 测试：`npm run typecheck`、`npm run lint` 通过；`npm test` 通过（33 个测试文件、195 项）；2 个改动文件 `oxfmt --check` 通过。未做浏览器手测。
  - 遗留风险：骨架固定 4 张，窄屏加载时可能出现滚动箭头；查询成功但结果为空时货架仍隐藏，会有一次纵向收起；后台刷新失败且已有缓存时会用错误提示替换旧内容。

- [x] **FE-P-07｜低｜请求量** 扫描期间每 2 秒刷新整个 library 和 actors 命名空间
  - 位置：`web/src/features/tasks/task-events.tsx:46-58`
  - 问题：filter-options、scrape-failed、pending 和打开中的影片详情都会被一并重拉。
  - 建议：只刷新 `libraryKeys.cards`、`actorKeys.all` 和计数类 key。
  - 已处理（2026-12-03）：library 刷新集合改为 `libraryKeys.cards`（movies/browse/top-rated 前缀）、`libraryKeys.pending`、`libraryKeys.scrapeFailed` 与 `actorKeys.all`；`filter-options` 和 `libraryKeys.detail` 不再随每次扫描 revision 失效。`pending`/`scrape-failed` 的查询 key 收进 `libraryKeys`，定时刷新与卸载收尾两条路径共用同一集合。同步更新 `tests/task-events.test.tsx` 的 key 期望，并补充 filter-options 与影片详情不被失效的断言。
  - 测试：`npm run typecheck`、`npm run lint` 通过；`npm test` 通过（33 个测试文件、195 项）；3 个改动文件 `oxfmt --check` 通过。未做浏览器手测。
  - 遗留风险：filter-options 不再随扫描刷新，新演员/片商/系列筛选最多延迟到自身 staleTime（5 分钟）或重新挂载/窗口聚焦时更新；打开中的影片详情也不再每 2 秒重拉，需重开或等待 staleTime。

- [x] **FE-P-08｜低｜渲染开销** `useIsMovieViewed` 每张卡都做 O(n) 查找，select 不稳定
  - 位置：`web/src/api/browse-history.ts:62-77`
  - 问题：`select: ids => ids.includes(cleanID)` 是内联函数，列表上限 5000 条。
  - 建议：共享一个模块级的 `new Set(ids)` select，然后用 `.has`。
  - 已处理（2026-12-03）：新增模块级 `selectViewedIds`，按数组引用缓存同一份 `Set`（列表最多 5000 条），所有卡片 observer 共享；select 函数引用稳定，不再因内联函数每次渲染重算。`useIsMovieViewed` 改为 `viewed.data?.has(cleanID)`，返回类型不变；记录浏览的 mutation 乐观态逻辑未动。
  - 测试：`npm run typecheck`、`npm run lint` 通过；`npm test` 通过（33 个测试文件、195 项）；改动文件 `oxfmt` 通过。未做浏览器手测。
  - 遗留风险：模块级缓存只保留最近一份数据引用的 Set，查询数据被回收时缓存数组会短暂多存活一份（同一引用，无额外拷贝）；`useRecordMovieView` 中的一次性 `includes` 未改，属详情页单次开销。

- [x] **FE-P-09｜低｜小开销** `use-mobile` 每次 getSnapshot 都新建一个 matchMedia
  - 位置：`web/src/hooks/use-mobile.ts:6-26`
  - 建议：在模块级缓存 MediaQueryList。
  - 已处理（2026-12-03）：`MOBILE_QUERY` 与 `mobileQuery` 提升到模块级，`getMobileQuery()` 惰性创建并复用同一个 `MediaQueryList`（不在模块导入时触碰 `window`）；`subscribe`/`getSnapshot`/`getServerSnapshot` 同时改为模块级函数，引用稳定，顺带消除每次渲染重订阅。`useIsMobile` 对外行为不变。
  - 测试：`npm run typecheck`、`npm run lint` 通过；`npm test` 通过（33 个测试文件、195 项）；改动文件 `oxfmt` 通过。未做浏览器手测。
  - 遗留风险：缓存后的 MediaQueryList 会跨测试用例存活，若未来测试在 import 之后再替换 `window.matchMedia` 桩，需要先重置缓存（当前无此类测试）；外部尺寸变化仍由原生 `change` 事件驱动，无其他影响。

### 2.2 数据层：TanStack Query / Router / API（FE-Q）

- [x] **FE-Q-01｜高｜竞态** 关闭播放器时，进度保存与刷新之间有竞态
  - 位置：`web/src/features/library/player-dialog.tsx:328-344`、`:393-411`
  - 问题：`saveProgress()` 内的 POST 被 `void` 丢弃、没有返回值，cleanup 紧接着就 invalidate history 和 cards。媒体库页的 ContinueWatching 查询处于活跃状态，会立即重拉，GET 可能先于 POST 完成。
  - 依据：`void savePlaybackProgress(...).catch(() => {})`，随后 `saveProgress(); void queryClient.invalidateQueries(...)` ✔已复核
  - 建议：`saveProgress` 返回 Promise，在 cleanup 中 `.finally(refresh)`；或者改用 `useMutation` 的 `onSettled`。
  - 已处理（2026-12-03）：`saveProgress` 改为 `async`，内部 `await savePlaybackProgress(...)` 并继续吞掉错误，因此总是 resolve；卸载 cleanup 改为 `void saveProgress().finally(() => { ...invalidate historyKeys.all / actorKeys.details / libraryKeys.cards })`，进度 POST 落库后才触发重拉。心跳、设置变更、暂停三处调用点补 `void`，行为不变。
  - 测试：`npm run typecheck`、`npm run lint` 通过；`npm test` 通过（33 个测试文件、195 项）；改动文件 `oxfmt` 通过。未做浏览器手测。
  - 遗留风险：关闭对话框后的列表/角标刷新会延后到 POST 完成（正常网络下通常不足 100ms）；POST 失败也会刷新，此时展示服务器旧进度，与原来“写入失败静默”的策略一致。cleanup 在 `fileID`/`player` 变化时同样执行并串行刷新；若页面在 POST 完成前整体卸载，刷新可能随请求中断而不发生，原实现也无法保证。
  - 后续（2026-12-03）：修复关闭时最后一次进度未保存的回归。`PlaybackSync` 新增 `lastProgress` ref，通过 `player.subscribe` 记录最后一个 `currentTime > 0 && duration > 0` 的播放快照（只写 ref，不触发渲染）；`saveProgress` 在 live `duration` 已归零时回退到该快照，并在心跳/cleanup 中显式传入当时的 `fileID`/`movieId`，避免 `useEffectEvent` 读到切换后的新值。
  - 后续验证（2026-12-03）：`npm run typecheck`、`npm run lint` 通过；`npm test` 通过（33 个测试文件、195 项）；`oxfmt --check` 通过。未做浏览器手测。

- [x] **FE-Q-02｜中｜重复 / 遗漏** "卡片角标相关查询"的刷新逻辑手写了 4 处且不一致
  - 位置：`web/src/api/history.ts:43-47`、`web/src/api/subtitles.ts:108-123`、`web/src/features/library/player-dialog.tsx:400-401`
  - 问题：两处用 `refreshQueries`，两处用 `invalidateQueries` 循环；`useClearHistory` 漏刷了 `actorKeys.details`（`actors.ts:57` 的注释说明演员页内嵌卡片也需要刷新）。
  - 依据：`useClearHistory` 的 onSuccess 只刷新 history 和 cards ✔已复核
  - 建议：在 api 层导出 `refreshCardBadges(client)`，4 处统一调用。
  - 已处理（2026-12-03）：在 `api/history.ts` 导出 `refreshCardBadges(client)`，内部用 `refreshQueries` 统一刷新 `historyKeys.all`、`actorKeys.details` 与 `...libraryKeys.cards`；字幕保存、字幕删除、播放器关闭清理、清空历史四处均改为调用它。`useClearHistory` 由此补上遗漏的 `actorKeys.details`，并和其它三处一样先 cancel 在途读取再失效。helper 放在 `history.ts` 是为了保持依赖无环：它需要 `historyKeys`，若独立成 `card-badges.ts` 会与 `history.ts` 形成循环导入。
  - 测试：`npm run typecheck`、`npm run lint` 通过；`npm test` 通过（33 个测试文件、195 项）；3 个改动文件 `oxfmt` 通过。未做浏览器手测。
  - 遗留风险：`useClearHistory` 的 `onSuccess` 现在返回刷新 Promise，mutation 的 pending 状态可能延长到历史/卡片重拉结束（与两处字幕 mutation 的原行为一致）；播放器关闭清理仍由 FE-Q-01 保证在进度 POST 之后才调用该 helper。

- [x] **FE-Q-03｜中｜Query key** 多处使用字面量 key，没走工厂
  - 位置：`web/src/api/keys.ts:1-107`、`web/src/api/play.ts:65`、`:93`、`web/src/api/actors.ts:66`、`web/src/api/pan.ts:79-80`
  - 建议：补进 `libraryKeys`，新建 `playKeys`；所有 keys 收拢到一个无依赖的 `api/keys.ts`，避免循环导入。
  - 已处理（2026-12-03）：新建无依赖的 `web/src/api/keys.ts`，集中 `actorKeys`、`authKeys`、`browseHistoryKeys`、`discoverKeys`、`headerSearchKeys`、`historyKeys`、`libraryKeys`、`movieStateKeys`、`offlineKeys`、`panKeys`、`playKeys`、`subscriptionKeys`、`subtitleKeys`、`taskKeys` 全部 key 工厂；原 API 模块改为 import + `export`，现有 `@/api/xxx` 导入路径不变。`play.ts` 两处字面量改用新增的 `playKeys.qualities/start`；`actors.ts` 的 `['subscriptions']` 改用 `subscriptionKeys.all`；`pan.ts` 的 `['library']`/`['offline']` 改用 `libraryKeys.all`/`offlineKeys.all`；`app-search.tsx` 的 header-search 字面量（FE-P-01 新增）收进 `headerSearchKeys`。`library.ts:203/:212` 的 scrape-failed/pending 字面量已在 FE-P-07 收进 `libraryKeys`，本次确认无残留。keys.ts 保持零依赖：`SUBSCRIPTION_PAGE_SIZE` 与 `SubscriptionKind` 移入并从 `subscriptions.ts` 重新导出；`libraryKeys.browse` 参数类型放宽为 `unknown`（仅 key 工厂）。settings 相关 key（data/emby/network/metadata/sources/subscription-settings/magnet-sources）保留原位，留给 FE-Q-04 统一。
  - 测试：`npm run typecheck`、`npm run lint` 通过；`npm test` 通过（33 个测试文件、195 项）；15 个改动文件 `oxfmt` 通过。未做浏览器手测。
  - 遗留风险：`libraryKeys.browse` 的参数失去静态约束（调用方 `useBrowseLibraryMovies` 仍有 `BrowseLibraryParams` 类型）；原模块的 re-export 兼容现有导入，但 keys.ts 要等 FE-Q-04 处理 settings key 后才算唯一 key 来源；未做 import-cycle 工具级检查，已人工确认新依赖均指向 keys.ts 且无回边。

- [x] **FE-Q-04｜低｜Query key** settings 相关 key 分散，`sourcesKey` 同名却指向不同的 key
  - 位置：`web/src/api/keys.ts:89-99`、`web/src/api/metadata.ts`、`web/src/api/sources.ts`、`web/src/api/data.ts`、`web/src/api/emby.ts`、`web/src/api/network.ts`、`web/src/api/subscription-settings.ts`、`web/src/api/magnet-sources.ts`
  - 建议：统一为一个 `settingsKeys = { scraping, sources, emby, ... }`。
  - 已处理（2026-12-03）：在 `api/keys.ts` 新增 `settingsKeys`，收拢 `system`、`logs`、`scraping`、`actorSources`、`sources`、`magnetSources`、`emby`、`network`、`subscription` 九个 settings key。各模块删除本地/重名定义并改用 `settingsKeys`：`metadata.ts` 原私有的 `sourcesKey`（scraping）与 `actorSourcesKey`、`sources.ts` 导出的 `sourcesKey`、`magnet-sources.ts` 的 `magnetSourcesKey`、`data.ts` 的 `dataKeys`、`emby.ts` 的 `embyKeys`、`network.ts` 的 `networkKeys`、`subscription-settings.ts` 的 `subscriptionSettingsKey`。同名 `sourcesKey` 指向不同 key 的问题消除。`tests/emby-settings.test.ts` 改为直接引用 `settingsKeys.emby`；确认无其他外部消费者。
  - 测试：`npm run typecheck`、`npm run lint` 通过；`npm test` 通过（33 个测试文件、195 项）；9 个改动文件 `oxfmt` 通过。未做浏览器手测。
  - 遗留风险：本次只统一 key 本身，未新增跨 settings 的整体失效逻辑；后续若需要“保存任一设置后刷新全部设置页”，可在 `settingsKeys` 之外用 `['settings']` 前缀失效，因为所有 settings key 已共享同一前缀。

- [x] **FE-Q-05｜低｜死配置 / 重复** play.ts 的公共 staleTime 被覆盖，卸载释放的 effect 写了两遍
  - 位置：`web/src/api/play.ts:55-77`、`:89-97`
  - 问题：公共配置是 `staleTime: Infinity`，两处使用方都改成了 `0`；卸载时 DELETE 的 effect 两处一字不差；`fileID ?? undefined` 多余。
  - 建议：删掉公共 staleTime，抽出 `useReleasePlayback(id)`。
  - 已处理（2026-12-03）：公共 `options` 中删除被覆盖的 `staleTime`（默认即 0，与两处原覆盖值一致），两个 hook 的局部覆盖值一并删除；抽出 `useReleasePlayback(query.data?.id)` 复用卸载时删除 `/api/play/{id}` 的 effect；`file_id: fileID ?? undefined` 改为 `file_id: fileID`。`movie_id: movieID ?? undefined` 保留：`movieID` 是 `number | null`，而 `apiGet` 只跳过 `undefined`/空串，`null` 必须转换。
  - 测试：`npm run typecheck`、`npm run lint` 通过；`npm test` 通过（33 个测试文件、195 项）；改动文件 `oxfmt` 通过。未做浏览器手测。
  - 遗留风险：`options` 仍保留 `gcTime: 0` 与 `refetchOnReconnect: false`；本次只改配置归属与 effect 复用，播放会话的创建/释放时序未变。

- [x] **FE-Q-06｜低｜死代码** 未使用的 key、函数和参数（已 grep 确认）
  - 位置：`web/src/api/keys.ts:70-77`、`web/src/api/movie-states.ts:80`、`web/src/api/movie-detail-cache.ts:38-48`、`web/src/api/subscriptions.ts:69`、`:86`
  - 建议：删除。
  - 已处理（2026-12-03）：删除 `panKeys.files`（唯一引用在 `tests/query-errors.test.ts`，改用生产在用的 `panKeys.accountFiles`）；删除 `invalidateMovieStates`（仅测试引用，测试改用等价的 `refreshQueries(client, movieStateKeys.all)`）；删除 `findCachedMovieCard` 的 `freshOnly` 参数与 `detailStaleTime`，函数简化为返回最新缓存卡，对应测试断言移除并改名为“invalidated card data stays displayable”；删除 `useSubscriptions`/`useActorFeed` 的 `enabled` 参数及 `useActorFeed` 的 `limit` 参数。**`useSubscriptions` 的 `limit` 未删**：`features/subscriptions/page.tsx:27` 用 `ACTOR_LIMIT` 传入了该参数，属于真实使用，与条目描述不一致，按证据保留。
  - 测试：`npm run typecheck`、`npm run lint` 通过；`npm test` 通过（33 个测试文件、195 项）；7 个改动文件 `oxfmt` 通过。未做浏览器手测。
  - 遗留风险：均为未使用代码/参数，生产行为无变化；`useActorFeed` 省略 `limit` 后由 key 工厂与 hook 默认值 `SUBSCRIPTION_PAGE_SIZE` 提供，等价；`invalidateMovieStates` 的测试覆盖转移到 `refreshQueries` 本身。

- [x] **FE-Q-07｜中｜一致性** mutation 的错误提示有三套写法
  - 位置：`web/src/api/network.ts:23`、`web/src/api/emby.ts:39`、`:67`、`web/src/api/subscription-settings.ts:36`、`web/src/api/sources.ts:28`、`web/src/api/actors.ts:61`、`web/src/api/library.ts:183`；调用处 `settings/network-section.tsx`、`settings/emby-section.tsx`、`settings/download-section.tsx`、`sources/sources-section.tsx`、`settings/media-sync-section.tsx`
  - 问题：有的带标题有的不带，容易重复弹出或漏弹。
  - 建议：统一用 `meta: { errorTitle }`，调用处只保留 onSuccess。
  - 已处理（2026-12-03）：为 7 个 mutation 补 `meta.errorTitle`——网络代理保存、Emby 保存、Emby 连接测试、下载设置保存、存储源保存、重建演员数据、提交重新刮削；删除 5 个组件文件里 8 处调用点手写的 `toast.error(describeApiError(error))`。网络/Emby 的开关失败仍需 `setForm(initial)`，因此保留不含 toast 的 `onError`，其余调用处只保留 `onSuccess`。`notifyTaskError` **有意保留**：三处任务提交错误（扫描/重建任务、影片刮削、加入网盘）使用稳定 sonner `id` 去重并带任务操作按钮，标题还随动作动态变化（如“扫描/重建”），静态 `MutationMeta` 无法表达；强行迁移会重新引入重复弹窗。统一后只剩两种机制：通用 mutation 走 meta，任务提交走 notifyTaskError。
  - 测试：`npm run typecheck`、`npm run lint` 通过；`npm test` 通过（33 个测试文件、195 项）；11 个改动文件 `oxfmt` 通过。未做浏览器手测。
  - 遗留风险：全局 toast 没有稳定 id，同一 mutation 短时间连续失败仍可能堆叠（与原先手写 toast 一致）；错误提示现在带标题，且全局 handler 会跳过 `UNAUTHORIZED` 与 `AbortError`，这两类错误不再出现在 mutation toast 中（前者由鉴权门槛处理，后者是主动取消）；`notifyTaskError` 仍是独立机制。

- [x] **FE-Q-08｜中｜Router 最佳实践** 没有使用 loader，intent 预加载只预载了代码
  - 位置：`web/src/router.tsx:7-16`、各 `web/src/routes/*.tsx`（如 `routes/movies.tsx:6-9`）
  - 问题：没有注入 `context: { queryClient }`，数据都在组件挂载后才请求，悬停预加载拿不到数据。
  - 建议：用 `createRootRouteWithContext<{queryClient}>()`，列表和详情路由写 `loader: ({context, deps}) => context.queryClient.ensureQueryData(xxxOptions(deps))`，配合 `loaderDeps`。前提是 api 层把 hook 拆成 `xxxOptions`。
  - 已处理（2026-12-03）：API 层拆出可复用查询配置——`libraryMoviesOptions`/`browseLibraryMoviesOptions`、`actorCatalogOptions`/`actorDetailOptions`、`historyPageOptions`、`subscriptionListOptions`/`actorFeedOptions`、`discoverMoviesOptions`/`discoverTagsOptions`，原 hooks 全部改为 `useQuery(xxxOptions(...))`，缓存语义（staleTime、placeholderData、refetchInterval、refetchOnMount）原样保留。`api/query-client.ts` 新增单例 `appQueryClient`，`main.tsx` 与 `router.tsx` 共用。`routes/__root.tsx` 改用 `createRootRouteWithContext<RouterContext>()`，`router.tsx` 注入 `context: { queryClient: appQueryClient }`。为 `/`、`/movies`、`/actors/`、`/actors/$key`、`/history`、`/discover` 六条列表/详情路由加 `loader` + `loaderDeps` 预取；`/actors/$key` 直接读 `params`（当前版本 `loaderDeps` 的 opts 不含 params）。所有 loader 统一 `.catch(() => undefined)`，预取失败不阻塞导航，页面内联 ErrorState/重试保持不变。`/subscriptions` **不加 loader**：两个查询都带 `refetchOnMount: 'always'`，预取完成后组件挂载仍会无条件重发请求，冷缓存下必然双发（子代理 review 确认）。discover 抽出 `categorySelection`/`categoryMovieParams`/`viewBrowseParams` 纯函数，loader 与组件共用同一参数构造；taxonomy 预取失败时跳过电影预取。`features/movies/page.tsx` 的本地 `PAGE_SIZE` 改用 `LIBRARY_PAGE_SIZE`，避免 loader 与组件 limit 漂移。
  - 测试：`npm run typecheck`、`npm run lint` 通过；`npm test` 通过（33 个测试文件、195 项）；22 个改动文件 `oxfmt` 通过。子代理已对交付做只读 review，确认问题已修复；未做浏览器手测。
  - 遗留风险：TanStack Router 在根组件（含 AccessGate）之前执行子路由 loader，硬加载时未登录会先发出受保护请求（401 由全局处理，不弹 toast）；项目未配置 `pendingComponent`，后端慢或挂起时首屏可能空白（旧行为是立即渲染页面骨架），review 建议后续用 `defaultPendingComponent` 或根路由 `beforeLoad` 先做鉴权来缓解。首页只预取 `libraryMoviesOptions(1)`（recent 复用同一缓存做 select 切片），`topRated` 仍由组件加载。stale 缓存（默认 30s）下 `ensureQueryData` 会重新请求，可能略微延长导航。discover 分类页需先取 taxonomy 再取电影，首屏比原先并行请求多一轮串行。历史页越界重定向仍留给 FE-Q-09。

- [x] **FE-Q-09｜中｜过度复杂** 历史页的越界回退逻辑过于复杂
  - 位置：`web/src/features/history/page.tsx:37-48`、`:69-70`、`web/src/routes/history.tsx:17`
  - 问题：用 useEffect、`isPlaceholderData` 和 `dataPage` 组合判断后重定向，还要渲染一个中间态；内联的 `onPageChange` 导致 effect 每次渲染都重跑。
  - 建议：放进 loader，越界时 `throw redirect({ search: { page: last } })`，删除组件内这套逻辑。
  - 已处理（2026-12-03）：`routes/history.tsx` 的 loader 在 `ensureQueryData(historyPageOptions(deps.page))` 成功后计算 `lastPage = max(1, ceil(total / HISTORY_PAGE_SIZE))`，`deps.page > lastPage` 时 `throw redirect({ search: lastPage > 1 ? { page: lastPage } : {}, replace: true })`，与原先 `onPageChange` 在 `page > 1` 时携带 `page`、否则用空 search 的约定一致。预取失败（返回 `undefined`）时跳过重定向，保留页面内联错误与重试 UI。`features/history/page.tsx` 删除 `useEffect`、`dataPage`、`pageOutOfRange`、`redirecting` 计算和“正在返回最后一页…”中间态；列表、分页与清空历史逻辑不变。
  - 测试：`npm run typecheck`、`npm run lint` 通过；`npm test` 通过（33 个测试文件、195 项）；2 个改动文件 `oxfmt` 通过。未做浏览器手测（未实际访问越界 URL，也未验证 hover 预加载时的重定向行为）。
  - 遗留风险：越界判断依赖 loader 预取成功；若首次请求失败、用户再通过页面内联重试成功，重试只 refetch 当前页、不会重新执行 loader，因此越界页会显示空列表而不是回退（原 effect 逻辑在这种“先失败后重试”场景下会回退）。总数在两次请求之间变化仍可能触发二次重定向，但每次页码递减，最终收敛。重定向现在发生在路由匹配阶段，旧页不会先渲染再跳转。

- [x] **FE-Q-10｜低｜重复校验** validateSearch 抛错后又重复判断一次
  - 位置：`web/src/features/actors/search.ts:9-14`、`web/src/features/movies/search.ts:39-52`、`web/src/router.tsx:11-15`
  - 问题：URL 参数非法时会进入全页错误。
  - 建议：抛错后直接 `as` 收窄类型；或者对非法值静默回退到默认值。
  - 已处理（2026-12-03）：采用建议中的“抛错后直接 `as` 收窄类型”，保留现有非法参数报错行为。`validateActorsSearch` 删除 throw 后对 `follow` 的重复三元判断，改为 `follow as ActorFollowFilter | undefined`。`validateMoviesSearch` 删除 `source`/`status` 的重复判断，直接 `as` 到对应字面量联合；`sort` 保留 `'recent' → undefined` 的归一（合法但属于默认值，不写入 URL），其余值 `as 'rating' | 'release' | undefined`。`router.tsx` 的 `defaultErrorComponent` 未改动。
  - 测试：`npm run typecheck`、`npm run lint` 通过；`npm test` 通过（33 个测试文件、195 项）；2 个改动文件 `oxfmt` 通过。未做浏览器手测（未实际访问非法 URL）。
  - 遗留风险：非法 URL 参数仍会进入全页错误（未采用“静默回退默认值”方案，与其它 `validateSearch` 的抛错行为保持一致）。`as` 断言的正确性依赖紧邻的 throw 条件：以后若给 `follow`/`sort`/`source`/`status` 增加合法值，必须同步修改 throw 判断，否则新值会被错误收窄为 `undefined`。

- [x] **FE-Q-11｜低｜一致性** 路由与页面的衔接方式有两种
  - 位置：`web/src/features/discover/page.tsx:10-14`（`getRouteApi`）对比 `web/src/routes/movies.tsx:11-21`（通过 props 传入）
  - 建议：统一为一种。
  - 已处理（2026-12-03）：统一为 props 传参——项目中 movies、actors、history、subscriptions 等页面均由路由取 `search`/`navigate` 后以 props 传入，discover 是唯一的 `getRouteApi`。`features/discover/page.tsx` 删除 `getRouteApi('/discover')`，`DiscoverPage` 改为接收 `search: DiscoverSearch` 与 `onSearchChange(next, options?)`；`routes/discover.tsx` 新增 `DiscoverRoute`，用 `Route.useSearch()`/`Route.useNavigate()` 取路由状态并传入，`onSearchChange` 负责 `replace` 选项。view 切换、分页写入 `${view}Page`（page=1 时清除）、分类筛选经 `updateCategorySearch` 且 `replace: true` 的行为保持不变；`resetScroll` 与原先一致未设置。
  - 测试：`npm run typecheck`、`npm run lint` 通过；`npm test` 通过（33 个测试文件、195 项）；2 个改动文件 `oxfmt` 通过。未做浏览器手测。
  - 遗留风险：导航从路由的函数式 search 更新改为页面基于当前渲染的 `search` 对象 spread（与其它页面一致）；每次导航都会触发重新渲染，现有交互下未发现连续操作相互覆盖的风险，但未做手测验证快速切换 tab 后立即翻页的场景。

- [x] **FE-Q-12｜中｜类型冲突** `ActorSource` 在两个文件中导出，结构不同
  - 位置：`web/src/api/actors.ts:6-11` 对比 `web/src/api/metadata.ts:55`
  - 建议：后者改名为 `ActorSourceToggle`，或与 FE-Q-13 一起合并。
  - 已处理（2026-12-03）：`api/metadata.ts` 的设置开关类型重命名为 `ActorSourceToggle`，并与新增的共享类型 `ToggleSource`（`api/toggle-list.ts`）合并；`ScrapingSource` 同样改为 `ToggleSource` 的类型别名。`api/actors.ts` 的 `ActorSource`（演员资料源，含 `provider`/`source_id`/`name`/`avatar`）保持不变。已确认设置页只引用 hooks，未直接导入旧类型名。
  - 测试：`npm run typecheck`、`npm run lint` 通过；`npm test` 通过（33 个测试文件、195 项）；5 个改动文件 `oxfmt` 通过。未做浏览器手测。
  - 遗留风险：`ScrapingSource`/`ActorSourceToggle`/`MagnetSource` 现在都是 `ToggleSource` 的别名；若以后设置开关列表需要与演员资料源不同的字段，需要拆回独立类型。`ActorSource`（演员资料源）与 `ActorSourceToggle`（设置开关）名称相近，检索时需注意区分。

- [x] **FE-Q-13｜低｜重复** "开关列表"类 API 写了 4 份
  - 位置：`web/src/api/metadata.ts:37-53`、`:64-80`、`web/src/api/magnet-sources.ts:13-30`、`web/src/api/sources.ts:17-32`、`web/src/features/settings/source-toggle-list.tsx:5-18`
  - 建议：抽工厂函数 `toggleListApi(path, key)`；组件 props 直接使用 `UseQueryResult` 和 `UseMutationResult`。
  - 已处理（2026-12-03）：新增 `api/toggle-list.ts`，导出 `ToggleSource` 与 `toggleListApi<T extends ToggleSource>(path, queryKey, options?)`；工厂返回 `useList`/`useUpdate`，统一 GET、PUT、`setQueryData` 逻辑，options 支持 `meta` 与 `invalidateOnError`。`metadata.ts`（刮削源、演员源）、`magnet-sources.ts`、`sources.ts` 共四份重复实现全部改为调用工厂；`sources.ts` 通过 options 保留 `meta.errorTitle: '存储源保存失败'` 与失败时 invalidate 的既有行为。`features/settings/source-toggle-list.tsx` 删除手写的 `ToggleSource`/`ToggleQuery`/`ToggleUpdate` 局部类型，props 改为 `UseQueryResult<ToggleSource[]>` 与 `UseMutationResult<ToggleSource[], Error, ToggleSource[]>`；乐观开关、加载态、错误重试逻辑不变。
  - 测试：`npm run typecheck`、`npm run lint` 通过；`npm test` 通过（33 个测试文件、195 项）；5 个改动文件 `oxfmt` 通过。未做浏览器手测。
  - 遗留风险：工厂生成 hooks 后以 `export const useXxx = api.useList` 的别名方式导出，调用方名称仍符合 hooks 约定，当前 lint/类型检查通过；若以后要接入更严格的静态 hooks 分析，可能需要改成显式包装函数。工厂 options 目前只覆盖 `meta` 与 `invalidateOnError`，新增其它 mutation 行为时需同步扩展工厂。设置页的开关交互未做手测。

- [x] **FE-Q-14｜低｜类型重复** 同一结构定义了多个类型
  - 位置：`api/library.ts:26` 的 `LibraryEntity`、`features/movie-detail/metadata.tsx:6` 的 `MetadataEntity`、`api/history.ts:15` 的内联类型；`api/play.ts:30-34` 与 `api/tasks.ts:9-13` 的 `LibrarySource`
  - 建议：复用已有类型。
  - 已处理（2026-12-03）：`features/movie-detail/metadata.tsx` 删除 `MetadataEntity`，`MovieMetadataValues` 与 `EntityLink` 改用 `api/library.ts` 的 `LibraryEntity`；`api/history.ts` 的 `actors` 内联类型改为 `LibraryEntity[]`；`api/play.ts` 的 `Playback.source` 内联类型改用 `api/tasks.ts` 的 `LibrarySource`（`directory` 为 `PanDirectory = { id; name; path }`，与原内联结构一致）。`LibrarySource` 的唯一定义保留在 `tasks.ts`，`offline.ts`、`library.ts` 等既有引用不变。
  - 测试：`npm run typecheck`、`npm run lint` 通过；`npm test` 通过（33 个测试文件、195 项）；3 个改动文件 `oxfmt` 通过。未做浏览器手测。
  - 遗留风险：`metadata.tsx` 现在依赖 `api/library` 的 `LibraryEntity`，该类型名偏“媒体库”但结构是通用实体；若将来 discover 元数据与媒体库实体结构分化，需要拆成独立类型。`Playback.source` 与任务系统共享 `LibrarySource`，后端任一侧字段变化会同时影响播放与任务类型。

- [x] **FE-Q-15｜低｜过度防御** 对类型上必填的字段使用 `?? []` 和 `?.`
  - 位置：`movie-detail/metadata.tsx:18-19`、`recommendations.tsx:13`、`previews.tsx:12`、`actors/detail-page.tsx:96`、`:135`
  - 建议：类型是必填就直接使用；后端确实可能缺省时再改类型。
  - 已处理（2026-12-03）：按类型定义的必填字段直接读取。`movie-detail/metadata.tsx` 删除 `actors`/`tags` 的 `?? []` 局部变量，改为直接使用 `movie.actors`/`movie.tags`；`recommendations.tsx` 改为 `movies.slice(0, 4)`；`previews.tsx` 删除 `const items = images ?? []`，直接使用 `images`；`actors/detail-page.tsx` 的 `actor.films?.movies ?? []` 改为 `actor.films.movies`，`actor.aliases?.length` 改为 `actor.aliases.length`（`ActorDetail.films`、`aliases` 在 `api/actors.ts` 中均为必填）。
  - 测试：`npm run typecheck`、`npm run lint` 通过；`npm test` 通过（33 个测试文件、195 项）；4 个改动文件 `oxfmt` 通过。未做浏览器手测。
  - 遗留风险：本次以 TS 类型为唯一事实来源，未逐一核对后端响应。若旧版后端确实会省略 `films`/`aliases`/`preview_images`/`actor_movies` 等字段，详情页会从“降级为空”变为运行时报错；届时应把这些字段改为可选类型并恢复对应兜底，而不是重新加防御代码。

### 2.3 shadcn 组件偏离上游与调用处覆盖（FE-U）

以下结论都与 shadcn base-nova 官方 registry 逐文件比对过。

- [ ] **FE-U-01｜中｜偏离上游** Card 被改过，调用处又反向覆盖
  - 位置：`web/src/components/ui/card.tsx:14`、`web/src/components/movie/movie-card.tsx:28`、`:43`、`web/src/components/movie/movie-grid-skeleton.tsx:25`、`:28`
  - 问题：圆角从 xl 改成 2xl，间距从 4/3 改成 6/4，CardFooter 去掉了边框和背景，CardTitle 去掉了 leading 和字号；调用处再用 `gap-0 py-0`、`p-3` 覆盖，而且两处重复写。
  - 建议：恢复上游；或者加一个"零间距封面卡"变体。

- [x] **FE-U-02｜中｜偏离上游** Skeleton 圆角被改，9 处调用在反向覆盖
  - 位置：`web/src/components/ui/skeleton.tsx:7`；调用处 `features/actors/catalog-page.tsx:91`、`features/actors/detail-page.tsx:61`、`:70`、`:75`、`features/discover/category-filters.tsx:61-63`、`features/library/scan-button.tsx:26`、`components/movie/movie-grid-skeleton.tsx:26`
  - 建议：恢复上游的 `rounded-md`。
  - 已处理（2026-12-03）：`components/ui/skeleton.tsx` 的默认圆角由 `rounded-xl` 恢复为上游的 `rounded-md`。9 处调用覆盖的是各元素的固有形状（头像 `rounded-full`、演员页标签位 `rounded-2xl`、海报/筛选项/按钮位 `rounded-lg`、影片封面 `rounded-none`），与默认值无关，保持不变。
  - 测试：`npm run typecheck`、`npm run lint` 通过；`npm test` 通过（33 个测试文件、195 项）；1 个改动文件 `oxfmt --check` 通过。未做浏览器手测。
  - 遗留风险：未显式覆盖圆角的骨架（演员/详情文字条、`SettingsLoading` 等）圆角由 12px 变为 6px，属预期视觉变化；9 处按用途指定的圆角仍保留，未进一步统一。

- [ ] **FE-U-03｜中｜风格不一致** 浮层圆角不统一，下拉菜单缺少进出场动画
  - 位置：`web/src/components/ui/tooltip.tsx:38`（`rounded-2xl`）、`web/src/components/ui/dropdown-menu.tsx:38-40`、`web/src/components/ui/popover.tsx:34`
  - 问题：DropdownMenuContent 和 SubContent 删掉了 `data-open:animate-in … zoom-in-95 duration-100`，而 Popover、Select、Tooltip 都保留了。
  - 建议：恢复 dropdown 的动画类，浮层圆角统一为一个 token。

- [ ] **FE-U-04｜低｜偏离上游** Badge 默认变体与 destructive 语义被改
  - 位置：`web/src/components/ui/badge.tsx:15-16`、`:30-37`、`web/src/components/ui/button.tsx:17-18`
  - 问题：默认 variant 改成了 `outline`，所以 `app-search.tsx:126` 显式写的 outline 是多余的；Badge 的 destructive 是实色，Button 的是浅色；删掉了 `aria-invalid:*`。
  - 建议：恢复上游的 destructive 和 aria-invalid；自定义的 library、downloading、frosted、success 变体保留。

- [ ] **FE-U-05｜低｜偏离上游** Button 和 Pagination 有小改动
  - 位置：`web/src/components/ui/button.tsx:6`（追加 `cursor-pointer`）、`:14`（secondary hover 改为 color-mix）、`web/src/components/ui/pagination.tsx:9-13`（删掉了 `aria-label`）
  - 建议：在 `globals.css` 的 base 层统一给 button 设置 `cursor: pointer`；分页补回 aria-label。

- [x] **FE-U-06｜低｜调用处覆盖** Avatar 用 className 设置尺寸
  - 位置：`web/src/components/app-search.tsx:112`
  - 问题：写的是 `className="size-10"`，组件已有 `size="lg"`，效果相同。
  - 建议：改为 `size="lg"`。
  - 已处理（2026-12-03）：核对当前代码，`app-search.tsx` 的演员头像已是 `<Avatar size="lg">`；该问题已在提交 `f2e88c72` 中顺带修复（原为 `className="size-10 shrink-0"`，其中 `shrink-0` 也已包含在 Avatar 基础样式中），本次无需再改代码。全库搜索 `size-10` 仅剩 `components/ui/avatar.tsx` 内部的 `data-[size=lg]:size-10` 定义。
  - 测试：本次无代码改动，未重新运行测试。未做浏览器手测。
  - 遗留风险：无；条目中的行号仍为历史值。

- [ ] **FE-U-07｜低｜调用处覆盖** CommandDialog 和 CommandList 的位置、高度被反向覆盖
  - 位置：`web/src/components/app-search.tsx:86`、`:274`
  - 建议：要全局居中就直接改 `components/ui/command.tsx:49`；否则接受上游的默认定位。

- [x] **FE-U-08｜低｜冗余 class** Button 内的图标手写 `size-4`
  - 位置：`web/src/components/error-state.tsx:20-21`、`features/settings/pan-login-dialog.tsx:165`、`guangya-login-dialog.tsx:169`、`pan-directory-dialog.tsx:94`、`:105`
  - 问题：Button 已有 `[&_svg:not([class*='size-'])]:size-4`；在 `size="sm"` 下手写 `size-4` 反而把图标放大了。
  - 建议：删掉 `size-4`，统一用 `data-icon="inline-start"`。
  - 已处理（2026-12-03）：`error-state.tsx` 的重试图标去掉 `size-4`、补 `data-icon="inline-start"`；`qr-login-dialog.tsx` 的「重新获取二维码」同样处理（`pan-login-dialog.tsx`/`guangya-login-dialog.tsx` 已按 FE-R-04 合并进该文件）；`pan-directory-dialog.tsx` 的上一页/下一页图标去掉冗余 `size-4`（纯图标按钮不需要 `data-icon`）。
  - 测试：`npm run typecheck`、`npm run lint` 通过；`npm test` 通过（33 个测试文件、195 项）；3 个改动文件 `oxfmt --check` 通过。未做浏览器手测。
  - 遗留风险：`size="sm"` 的重试图标由 16px 变为 14px；带 `data-icon="inline-start"` 的按钮左内边距变紧（sm 10px→6px、default 10px→8px，与其它内联图标按钮一致）；图标尺寸现依赖 Button 的基础规则，脱离 Button 使用时仍需自行指定。

- [x] **FE-U-09｜低｜调用处覆盖** 返回按钮硬造了一个尺寸，并且写了两遍
  - 位置：`web/src/components/page-back-button.tsx:17`、`web/src/features/actors/detail-page.tsx:101`
  - 问题：`className="h-11 gap-2 self-start px-3 text-base"`。
  - 建议：与 FE-R-01 一起处理；确实需要的话，在 buttonVariants 中加一个 `xl` 档。
  - 已处理（2026-12-03）：`PageBackButton` 改用 `<Button size="lg" className="self-start">`，删除 `h-11 gap-2 px-3 text-base` 与图标上的 `size-5`，尺寸完全由 Button 的 `lg` 变体提供；`self-start` 保留用于 `AppPage` 的纵向 flex 布局。核对 `PageBackButton` 仅被 `features/actors/detail-page.tsx:101` 一处引用，原先复制到详情页的第二份实现已由 FE-R-01 消除。
  - 测试：`npm run typecheck`、`npm run lint` 通过；`npm test` 通过（33 个测试文件、195 项）；1 个改动文件 `oxfmt --check` 通过。未做浏览器手测。
  - 遗留风险：返回按钮高度由 44px 降为 `lg` 的 36px，字号由 `text-base` 变为 `text-sm`，图标由 20px 变为 16px，页面顶部视觉会变小；这是按“直接使用 lg”预期产生的变化。

- [x] **FE-U-10｜低｜调用处覆盖** 全屏预览把 DialogContent 的默认样式全部推翻
  - 位置：`web/src/features/movie-detail/preview-viewer.tsx:90`
  - 问题：`inset-0 max-w-none translate-x-0 translate-y-0 rounded-none ring-0 sm:max-w-none`。
  - 建议：给 Dialog 加一个 `fullscreen` 变体。
  - 已处理（2026-12-03）：`components/ui/dialog.tsx` 用 `cva` 为 `DialogContent` 增加 `variant: 'default' | 'fullscreen'`，两套布局互斥；默认变体保持原有居中卡片样式，`preview-viewer.tsx` 改用 `variant="fullscreen"`，`className` 仅保留 `dark bg-background/70 backdrop-blur-2xl`。全屏变体不渲染 `DialogOverlay`，避免与内容层的 `backdrop-blur-2xl` 叠加。
  - 测试：`npm run typecheck`、`npm run lint` 通过；`npm test` 通过（33 个测试文件、195 项）；2 个改动文件 `oxfmt --check` 通过。未做浏览器手测。
  - 遗留风险：全屏预览少了 `DialogOverlay` 的 `bg-black/10` 暗色底，背景观感会略亮；其它 `DialogContent` 调用点仍使用默认变体，`variant` 暂未迁移到其他场景。

- [x] **FE-U-11｜低｜调用处覆盖** Badge 上覆盖了尺寸
  - 位置：`web/src/features/movie-detail/magnets.tsx:286`（条目原记 293 行，因近期重构行号漂移）
  - 问题：`px-1.5 py-0 text-[10px]`。
  - 建议：用现有的变体，或者新增一个 `xs` 尺寸。
  - 已处理（2026-12-03）：按用户决定直接采用默认尺寸，`magnets.tsx` 的 provider 标签改为 `<Badge variant="secondary">`，删除 `shrink-0 px-1.5 py-0 text-[10px]` 覆盖（`shrink-0` 与 `px-2 py-0.5 text-xs` 均为 Badge 基础样式自带），未新增 `xs` 尺寸。
  - 测试：`npm run typecheck`、`npm run lint` 通过；`npm test` 通过（33 个测试文件、195 项）；改动文件 `oxfmt --check` 通过（仓库中 `tests/browse-history.test.ts`、`tests/client.test.ts` 存在既有格式问题，与本次无关，未处理）。未做浏览器手测。
  - 遗留风险：该标签从 `text-[10px]`、`py-0` 变为 Badge 默认的 `text-xs`、`py-0.5`（高度 20px），下拉菜单项内的视觉略变大，需要浏览器确认观感。

- [ ] **FE-U-12｜低｜冗余 / 无效 class** app-shell 中的冗余 class
  - 位置：`web/src/components/app-shell.tsx:35`、`:36`、`:62`、`:67`
  - 问题：
    - SidebarProvider 本身已是 flex（`sidebar.tsx:131`），`flex-row` 多余，外面又多包了一层 flex div；
    - 空的占位 div 上写了 `flex items-center`；
    - Separator 用的是 `data-[orientation=vertical]:`，组件内部用的是 `data-vertical:`，tailwind-merge 识别不出两者等价。
  - 建议：去掉多余的类和包裹层；右侧分组改用 `ml-auto`；改用 `data-vertical:h-4 data-vertical:self-center`。

### 2.4 重复组件与死代码（FE-R）

- [x] **FE-R-01｜中｜未使用 + 重复** `PageBackButton` 没有任何引用，演员详情页复制了同样的逻辑
  - 位置：`web/src/components/page-back-button.tsx`、`web/src/features/actors/detail-page.tsx:105-117`
  - 依据：`grep page-back-button src` 没有结果 ✔已复核
  - 建议：给 PageBackButton 加 `fallback` 参数，在详情页中复用。
  - 已处理（2026-12-03）：`PageBackButton` 增加必填 `fallback` 参数（类型为 `FileRouteTypes['to']`，来自 `routeTree.gen.ts`），无历史可回退时跳转该路径；演员详情页删除复制的 `useRouter`/`useCanGoBack`/`ArrowLeftIcon` 与按钮实现，改为 `<PageBackButton fallback="/actors" />`。原写死的 `/discover` 回退随之移除（组件此前无引用）。
  - 测试：`npm run typecheck`、`npm run lint` 通过；`npm test` 通过（33 个测试文件、195 项）；2 个改动文件 `oxfmt --check` 通过。未做浏览器手测。
  - 遗留风险：`FileRouteTypes['to']` 依赖 `routeTree.gen.ts` 的生成类型，增删路由后自动更新。按钮的自定义尺寸类 `h-11 gap-2 self-start px-3 text-base` 现在只存在于 `PageBackButton` 一处，FE-U-09 的「写了两遍」已消除；是否进一步在 `buttonVariants` 中抽 `xl` 档仍按 FE-U-09 单独决定。

- [x] **FE-R-02｜中｜死分支** MovieCard 的内容区分支从未被用到
  - 位置：`web/src/components/movie/movie-card.tsx:10-23`、`:42-50`、`web/src/components/movie/movie-grid-skeleton.tsx:9`、`:27-32`
  - 问题：仅有的两个调用方（`features/discover/movie-card.tsx:27`、`features/library/movie-card.tsx:58`）都传了 `hideContent`；`description`、`titleTooltip`、`children`、CardContent 分支以及 `withContent` 都是死代码。
  - 建议：删掉这些参数和分支，只保留封面形态。
  - 已处理（2026-12-03）：`MovieCard` 只保留 `movie`/`coverOverlay`/`state` 三个参数，删除 `description`、`titleTooltip`、`children`、`hideContent` 及整个 `CardContent` 内容分支（`title`/`heading` 与 `OverflowTooltip` 引用随之移除）；`movie-grid-skeleton.tsx` 删除 `withContent` 参数、内容骨架分支和 `CardContent` 导入；两个调用方（discover、library 的 movie-card）同步去掉 `hideContent`。
  - 测试：`npm run typecheck`、`npm run lint` 通过；`npm test` 通过（33 个测试文件、195 项）；4 个改动文件 `oxfmt --check` 通过。未做浏览器手测。
  - 遗留风险：`MovieCard` 的 `movie` 入参类型仍带 `title` 字段（调用方数据结构本身就有），未进一步收窄；`OverflowTooltip` 仍被 `features/tasks/scan-progress.tsx` 使用，未变成死代码。`components/movie/index.ts` 的导出保持不变，骨架组件签名变化无其他调用方受影响。

- [x] **FE-R-03｜低｜未使用** `components/ui/checkbox.tsx` 没有任何引用
  - 位置：`web/src/components/ui/checkbox.tsx`
  - 依据：`grep ui/checkbox src` 没有结果 ✔已复核
  - 建议：移到回收站，需要时再执行 `shadcn add`。
  - 已处理（2026-12-03）：全仓（排除 `node_modules`）搜索 `checkbox` 仅命中文件自身定义、`dropdown-menu.tsx` 自带的 `CheckboxItem`、`field.tsx` 的 data-slot 字符串与测试中的 `role="checkbox"`，无任何 import；确认该文件是普通 git 跟踪文件（非符号链接/硬链接）后，已用 `SendToRecycleBin` 移入回收站，未做永久删除。
  - 测试：`npm run typecheck`、`npm run lint` 通过；`npm test` 通过（33 个测试文件、195 项）；`git status` 显示 `D web/src/components/ui/checkbox.tsx`。未做浏览器手测。
  - 遗留风险：Git 仍跟踪该文件（工作区为删除状态），需要随本次改动提交删除；若之后需要复选框，执行 `shadcn add checkbox` 重新生成（不自动安装）。

- [x] **FE-R-04｜中｜重复** 115 与光鸭的扫码登录几乎完全复制
  - 位置：`web/src/features/settings/pan-login-dialog.tsx`、`web/src/features/settings/guangya-login-dialog.tsx`（全文约 90% 相同）、`web/src/api/pan.ts:101-149`
  - 问题：`completeLogin` 先在 `:48` 刷新一次 accounts，`changeOpen(false)` 又在 `:43` 刷新一次。
  - 建议：合并为 `<QrLoginDialog provider>`，二维码渲染方式和文案作为参数；api 层合并为 `loginStatusOptions(provider, id)`。
  - 已处理（2026-12-03）：新建 `web/src/features/settings/qr-login-dialog.tsx`，以 `provider: 'pan' | 'guangya'` 驱动标题/描述/过期与取消文案、二维码渲染（115 用 `<img qr_code>`，光鸭用 `QRCodeSVG qr_code_url`）以及两条差异行为（115 过期自动刷新并 toast；光鸭在 `onOpenChangeComplete` 后再回调 `onAuthorized`）。`api/pan.ts` 合并为 `useBeginLogin(provider)`、`loginStatusOptions(provider, id)`、`useLoginStatus`，用 `LoginSession` 判别联合会话来源，轮询保持 115 1500ms、光鸭 2000ms 与 4 次重试预算；`sources-section.tsx` 改用 `<QrLoginDialog provider=…>`；删除重复的 `useBeginPanLogin`/`useBeginGuangyaLogin`/`panLoginOptions`/`guangyaLoginOptions`/`usePanLoginStatus`/`useGuangyaLoginStatus` 导出，`tests/pan-login-poll.test.ts` 改调 `loginStatusOptions('pan', id)`。`completeLogin` 里重复的 accounts 失效已删除，现在只由 `changeOpen(false)` 失效一次。
  - 测试：`npm run typecheck`、`npm run lint` 通过；`npm test` 通过（33 个测试文件、195 项）；4 个改动/新增文件 `oxfmt --check` 通过；只读子代理对照两个旧实现复核行为一致性，未发现问题。未做浏览器手测。
  - 遗留风险：`pan-login-dialog.tsx`、`guangya-login-dialog.tsx` 已移入回收站，Git 中为删除状态，需随本次改动提交；FE-U-08 的「位置」仍指向这两个旧文件（`size-4` 图标问题现位于 `qr-login-dialog.tsx` 的「重新获取二维码」按钮），处理 FE-U-08 时需改指新文件；FE-A-01 的条目文本为历史记录，保留原文件名。

- [x] **FE-R-05｜中｜重复 / 行为不一致** 确认对话框手写了 4 遍
  - 位置：`web/src/features/history/page.tsx:98-122`、`features/settings/data-section.tsx:152-191`、`features/sources/sources-section.tsx:184-217`、`features/settings/media-sync-section.tsx:131-171`
  - 问题：四处对"进行中能否关闭"的处理各不相同。
  - 建议：抽出 `ConfirmDialog({title, description, confirmLabel, pending, onConfirm})`。
  - 已处理（2026-12-03）：新增 `web/src/components/confirm-dialog.tsx`（受控 `open`/`onOpenChange`，另有 `children` 插槽用于错误提示），统一规则为 `pending` 期间忽略所有关闭请求（Escape/遮罩/关闭按钮）、隐藏 X、取消禁用、确认禁用并显示 Spinner。四处改用后：history 清空历史、data-section 清理缓存（`InlineError` 走 children）、sources 删除存储源（`pending={save.isPending}`，`remove` 成功后同时关闭编辑框与确认框）、media-sync 重建演员数据（改为受控 state 打开，成功回调关闭并 toast）。
  - 测试：`npm run typecheck`、`npm run lint` 通过；`npm test` 通过（33 个测试文件、195 项）；6 个改动/新增文件 `oxfmt --check` 通过；`tests/media-sync-section.test.tsx` 因直接调用组件而补了 `react.useState` 的 no-op mock，并把重建用例改为触发 `ConfirmDialog.onConfirm`；只读子代理复核关闭/待处理/错误路径，未发现问题。未做浏览器手测。
  - 遗留风险：行为有意统一为「pending 期间不可关闭」——history 之前允许清空进行中关闭、media-sync 之前点确认立即关闭，现在都会保持打开直到成功；data-section 确认按钮不再显示 Trash2 图标（pending 时统一 Spinner）；sources 的确认框仍是条件渲染，关闭时没有退出动画（与旧实现一致）。

- [x] **FE-R-06｜中｜重复** 来源标签"115 / 光鸭"的映射散落在 6 处
  - 位置：`library/movie-card.tsx:61-62`、`library/player-dialog.tsx:443-444`、`movie-detail/magnets.tsx:101`、`:192-196`、`:294`、`movies/filter-bar.tsx:24-29`、`sources/sources-section.tsx:60-65`
  - 建议：在 `lib` 中放一个 `providerLabel(kind)`。
  - 已处理（2026-12-03）：`web/src/lib/source.ts` 新增 `PanProvider` 类型与 `panProvider(provider?)`（后端 provider 归一化）、`providerLabel`（短标签 115/光鸭）、`providerName`（长名称 115 网盘/光鸭云盘）。替换 `library/movie-card.tsx` 与 `library/player-dialog.tsx` 的徽标、`movie-detail/magnets.tsx` 的 provider 归一化 + 「加入 …」按钮 + 账号徽标、`movies/filter-bar.tsx` 的来源选项、`sources/sources-section.tsx` 的 `KIND_LABELS`。
  - 测试：`npm run typecheck`、`npm run lint` 通过；`npm test` 通过（33 个测试文件、195 项）；6 个改动文件 `oxfmt --check` 通过。未做浏览器手测。
  - 遗留风险：`qr-login-dialog.tsx` 的登录标题仍写死「登录 115 网盘」「登录光鸭云盘」（属于登录文案而非来源标签，未改）；`providerLabel`/`providerName` 只覆盖 115/光鸭，本地与 PikPak 仍使用各自标签。

- [x] **FE-R-07｜中｜重复** 影片角标和 MovieStats 各重复了一份
  - 位置：`library/movie-card.tsx:61-68` 对比 `library/player-dialog.tsx:443-447`；`movie-detail/hero.tsx:55-79` 对比 `library/player-dialog.tsx:529-549`
  - 建议：抽出 `LibraryMovieBadges` 和 `MovieStats`。
  - 已处理（2026-12-03）：`components/movie/movie-badges.tsx` 新增 `LibraryMovieBadges`（来源/中文/无码），`components/movie/movie-stats.tsx` 新增 `MovieStats`（发行日期/片长/评分，结构化 props）。`library/movie-card.tsx` 的角标改为共享组件并保留卡片独有的「已看完」；`library/player-dialog.tsx`、`movie-detail/hero.tsx` 删除各自的 `MovieStats` 定义并复用共享组件；同步清理不再使用的 lucide 图标、`LucideIcon`/`StatList`/`LibraryMovieDetail` 导入。
  - 测试：`npm run typecheck`、`npm run lint` 通过；`npm test` 通过（33 个测试文件、195 项）；5 个改动/新增文件 `oxfmt --check` 通过。未做浏览器手测。
  - 遗留风险：`LibraryMovieBadges` 只覆盖两个调用点共有的三枚角标，「已看完」仍只出现在库卡片；`MovieStats` 采用 `{ release_date?, duration, rating, rating_max? }` 结构化入参，后端字段类型变化时需同步更新该类型；角标顺序与图标/文案保持不变。

- [x] **FE-R-08｜中｜重复 / 不一致** Select 样板代码写了 6 遍以上，而通用封装已经存在
  - 位置：`movies/filter-bar.tsx:78-145`、`actors/catalog-page.tsx:62-85`、`discover/category-filters.tsx:38-116`、`discover/common-filter-select.tsx`；现成封装在 `settings/download-section.tsx:35-67`（`PreferenceSelect<T>`）
  - 问题：SelectTrigger 的宽度各不相同。
  - 建议：把 `PreferenceSelect` 提升为共享的 `OptionSelect`。
  - 已处理（2026-12-03）：新增 `web/src/components/option-select.tsx` 的泛型 `OptionSelect`，统一处理 `items`、选项渲染与空值过滤，并用 `className`/`align`/`placeholder`/`disabled` 保留各调用点的布局差异；替换 `settings/download-section.tsx` 的本地 `PreferenceSelect`（3 处）以及 `movies/filter-bar.tsx`（3 个）、`actors/catalog-page.tsx`（1 个）、`discover/category-filters.tsx`（3 个）、`discover/common-filter-select.tsx`（1 个）的手写 Select。
  - 测试：`npm run typecheck`、`npm run lint` 通过；`npm test` 通过（33 个测试文件、195 项）；6 个改动/新增文件 `oxfmt --check` 通过；只读子代理复核宽度、对齐、占位符、选项顺序与 `all` 映射，未发现问题。未做浏览器手测。
  - 遗留风险：`OptionSelect` 统一用 `SelectGroup` 包裹选项，设置页下拉的内边距与其他页面一致（轻微视觉归一）；宽度仍由各调用点的 `className` 决定（业务上确实不同），如要完全统一仍需逐个调整；`null` 值现在被忽略（原 `PreferenceSelect` 亦如此，filter-bar 的 `next ?? 'recent'` 属不可达兜底）。

- [x] **FE-R-09｜低｜重复 / 不一致** 演员头像渲染重复，订阅页没走图片代理
  - 位置：`actors/catalog-page.tsx:117-124`、`actors/detail-page.tsx:120-127`、`subscriptions/actor-strip.tsx:57-64`
  - 问题：订阅页直接用 `src={actor.cover}`，还用 `key={actor.cover}` 强制重新挂载。
  - 建议：抽出 `ActorAvatar`。
  - 已处理（2026-12-03）：新增 `web/src/components/actor-avatar.tsx`（`name`/`avatar`/`className`/`fallback`），统一走 `imageURL` 图片代理、`keepMounted` 与 loading/error 隐藏；`actors/catalog-page.tsx`、`actors/detail-page.tsx`、`subscriptions/actor-strip.tsx` 均改用它。订阅页头像不再直接使用 `actor.cover`，并移除 `key={actor.cover}` 的强制重挂载；fallback 仍为 `UserRoundIcon`。
  - 测试：`npm run typecheck`、`npm run lint` 通过；`npm test` 通过（33 个测试文件、195 项）；4 个改动/新增文件 `oxfmt --check` 通过。未做浏览器手测。
  - 遗留风险：订阅页头像现在经过后端图片代理，代理不可用时由 `UserRoundIcon` 兜底；`ActorAvatar` 只覆盖演员头像，演员图集仍使用 `MediaImage`，二者未合并。

- [x] **FE-R-10｜低｜重复** 可点击卡片的键盘处理写了两份
  - 位置：`library/movie-card.tsx:43-55`、`movie-detail/detail-trigger.tsx:21-39`
  - 建议：复用 detail-trigger 的实现。
  - 已处理（2026-12-03）：新增 `web/src/lib/keyboard.ts` 的 `activateOnKeyDown`（仅处理 Enter/Space，忽略 `defaultPrevented`、子元素冒泡与 `repeat`，经 `currentTarget.click()` 复用点击逻辑）；`movie-detail/detail-trigger.tsx` 保留 `disabled` 判断与用户 `onKeyDown` 前置处理后调用它，`library/movie-card.tsx` 的键盘处理直接复用它，删除原有重复实现。
  - 测试：`npm run typecheck`、`npm run lint` 通过；`npm test` 通过（33 个测试文件、195 项）；3 个改动/新增文件 `oxfmt --check` 通过。未做浏览器手测。
  - 遗留风险：库卡片键盘激活现在也会忽略来自子元素的键盘事件并检查 `defaultPrevented`（此前没有这两个判断，但卡片内无可聚焦子控件，实际行为不变）；仅合并键盘处理，外框的 `role`/`tabIndex`/`onClick` 仍由各调用点自行书写。

- [x] **FE-R-11｜低｜重复 + 缺陷** Network 与 Emby 设置表单的骨架重复，Network 少了一个短路判断
  - 位置：`web/src/features/settings/network-section.tsx:23-80`、`web/src/features/settings/emby-section.tsx:34-100`
  - 问题：代理原本是关闭的，用户先开再关，会多发一次关闭请求，并弹出"已关闭网络代理"提示。Emby 有 `if (!config.enabled) return` 这个短路，Network 没有。
  - 依据：network-section.tsx 的 `handleToggle` 在关闭分支中直接 `mutate` ✔已复核
  - 建议：Network 补上同样的判断；可以抽出 `useSettingsForm`。
  - 已处理（2026-12-03）：`network-section.tsx` 的 `handleToggle` 在 `mutate` 前补上 `if (!config.enabled) return`，与 Emby 一致，代理未实际启用时不再发关闭请求或弹出提示；新增 `web/src/features/settings/use-settings-form.ts` 的 `useSettingsForm(config, configToFormData)`，统一 `initial`/`form`/`setForm`/`isDirty`（浅比较）/`updateField`，Network 与 Emby 两个表单改用它，删除各自的 `useMemo`/`useState`、`updateField` 与手写 `isDirty`。
  - 测试：`npm run typecheck`、`npm run lint` 通过；`npm test` 通过（33 个测试文件、195 项）；3 个改动/新增文件 `oxfmt --check` 通过。未做浏览器手测。
  - 遗留风险：`isDirty` 为字段浅比较，仅适用于原始值或整体替换的字段；短路判断仍以服务器 `config.enabled` 为准（与 Emby 相同），本地先开再关不会提示；外层 section 的加载/错误/keyed form 骨架仍重复，未纳入本次改动。

- [x] **FE-R-12｜低｜重复** `sameSource` 和 `sourceKey` 各写了一遍取目录 ID 的分支
  - 位置：`web/src/lib/source.ts:7-8`、`:14`
  - 建议：抽出 `dirOf(source)`。
  - 已处理（2026-12-03）：`web/src/lib/source.ts` 新增模块内 `dirOf(source)`，统一从 `directory_id` / `directory.id` 两种形态取目录 ID；`sameSource` 与 `sourceKey` 改用它，删除各自的条件分支。
  - 测试：`npm run typecheck`、`npm run lint` 通过；`npm test` 通过（33 个测试文件、195 项）；1 个改动文件 `oxfmt --check` 通过。未做浏览器手测。
  - 遗留风险：`dirOf` 保持模块私有（调用点都在本文件），如后续其他模块需要取目录 ID 再导出；`sameSource`/`sourceKey` 的入参类型与空值语义保持不变。

- [x] **FE-R-13｜低｜重复** app-search 自写了 `useDebounced`，与 hooks 目录中的防抖重叠
  - 位置：`web/src/components/app-search.tsx:52-59`
  - 建议：移入 `hooks/` 复用。
  - 已处理（2026-12-03）：新增 `web/src/hooks/use-debounced.ts` 的通用 `useDebounced(value, delay)`（行为与原实现一致），`app-search.tsx` 删除本地定义并改为导入，同时移除不再使用的 `useEffect` 导入。
  - 测试：`npm run typecheck`、`npm run lint` 通过；`npm test` 通过（33 个测试文件、195 项）；2 个改动/新增文件 `oxfmt --check` 通过。未做浏览器手测。
  - 遗留风险：`hooks/use-debounced-search.ts` 是「URL 同步 + 提交回调」的专用防抖，与本通用值防抖语义不同，未合并；`useDebounced` 目前仍只有 app-search 一个使用点。

### 2.5 React 写法、UI 一致性与可访问性（FE-A）

- [x] **FE-A-01｜低｜React 19** 用 ref 加 effect 同步"最新值"
  - 位置：`library/player-dialog.tsx:305-323`、`settings/pan-login-dialog.tsx:103-112`、`guangya-login-dialog.tsx:112-121`
  - 问题：项目中已经在用 `useEffectEvent`（`hooks/use-debounced-search.ts:27`）。
  - 建议：改用 `useEffectEvent`，删掉这些 ref。
  - 已处理（2026-12-03）：`player-dialog.tsx` 的 `saveProgress` 改为 `useEffectEvent`，直接读取最新的 `quality`/`subtitle`/`subtitleOffset`，删除 `qualityRef`/`subtitleRef` 及两个同步 effect，三个调用它的 effect 依赖中移除 `saveProgress`；`pan-login-dialog.tsx`、`guangya-login-dialog.tsx` 改用 `useEffectEvent(onAuthorized)`，删除 `authorizedSessionId` 守卫 ref——登录状态查询在 `authorized/expired/canceled` 后停止轮询（`api/pan.ts:105-109`、`:131-135`），`state`、`account_id`、`session.id` 三个原始值依赖足以保证每个会话只回调一次；pan 的 `refreshedSessionId` 属于另一条过期刷新 effect，未动。
  - 测试：`npm run typecheck`、`npm run lint` 通过；`npm test` 通过（33 个测试文件、195 项）；3 个改动文件 `oxfmt --check` 通过。未做浏览器手测。
  - 遗留风险：`saveProgress` 作为 effect event 只能在 effect 及其派生的定时器/清理中调用（现有调用点均满足），若将来需要在事件处理或渲染期直接调用，需改回普通函数方案。登录对话框的「只回调一次」依赖状态查询授权后停止轮询这一行为，若该行为改变（授权后继续轮询且 `account_id` 变化），可能重复调用 `onAuthorized`。

- [ ] **FE-A-02｜低｜冗余状态｜⚠待实测** 字幕对话框的 `closing` 和 `showBody` 状态可能多余
  - 位置：`web/src/features/library/subtitle-dialog.tsx:74-94`
  - 问题：Base UI 的 Dialog.Portal 默认在退出动画结束后才卸载。
  - 建议：直接渲染 `<SubtitleManager />`，然后在浏览器中确认关闭动画正常。

- [x] **FE-A-03｜低｜绕法可能多余** `cueSignature` 加 eslint-disable
  - 位置：`web/src/features/library/player-subtitles.tsx:51-67`、`:139-142`
  - 问题：`combineCues` 是模块级的稳定引用，TanStack v5 对 combine 有记忆化。
  - 建议：先在浏览器中确认引用确实稳定，再恢复为正常的依赖数组。
  - 已处理（2026-12-03）：删除 `cueSignature` 函数及其 eslint-disable，`PlayerSubtitles` 的轨迹添加 effect 恢复为直接依赖 `[player, tracks, cues.data, offset, attached, cues.settled]`。依据：本地 `@tanstack/query-core@5.108.4` 的 `queriesObserver.js` 中 `#combineResult` 只在 per-query 结果数组引用变化、queryHash 变化或 combine 引用变化时重算，并用 `replaceEqualDeep` 做结构共享；`useQueries` JSDoc 亦承诺结果尽可能保持引用稳定。`combineCues` 是模块级稳定引用；`tracks` 来自 `useMovieSubtitles().data`（react-query 结构共享），且 `PlayerSubtitles` 只在 `data` 已定义时渲染。
  - 测试：`npm run typecheck`、`npm run lint` 通过；`npm test` 通过（33 个测试文件、195 项）；改动文件 `oxfmt --check` 通过。另用内联 Node 脚本对 5.108.4 的 `QueriesObserver.getOptimisticResult` 模拟连续两次渲染，combine 产物与 `data` 数组均返回同一引用（`sameCombined: true, sameData: true`）。未做浏览器手测。
  - 遗留风险：稳定性依赖 TanStack Query 的结构共享保证——若升级后该行为改变，或父组件将来对 `tracks` 做内联 map/filter 产生新数组，effect 会在无关重渲染中重跑并重新添加字幕轨（可能丢失当前选择）。`cueSignature` 的旧写法对「首尾时间与条数不变、中间内容变化」不敏感；新写法按内容引用变化重加，行为更正确。

- [x] **FE-A-04｜低｜无效 memo** useCallback 没有效果
  - 位置：`web/src/features/movies/page.tsx:38-50`
  - 问题：`MovieFilterBar` 没有用 memo，缓存回调没有收益。
  - 建议：删除。
  - 已处理（2026-12-03）：`MoviesPage` 的 `handleFiltersChange`、`handlePageChange` 改回普通函数声明，删除 `useCallback` 导入。两者都没有 memo 化的接收方：`MovieFilterBar`（`filter-bar.tsx:38`）与 `ListPagination`（`list-pagination.tsx:12`）都是普通函数组件；`MovieFilterBar` 内的 `useDebouncedSearch` 通过 `useEffectEvent` 读取最新回调，也不依赖 `onChange` 引用稳定。
  - 测试：`npm run typecheck`、`npm run lint` 通过；`npm test` 通过（33 个测试文件、195 项）；改动文件 `oxfmt --check` 通过。未做浏览器手测。
  - 遗留风险：若将来给 `MovieFilterBar`/`ListPagination` 加 `memo`，需要重新恢复稳定回调（届时再引入 `useCallback`）；当前删除不影响筛选与分页行为。

- [x] **FE-A-05｜低｜冗余逻辑** 导航激活状态判断了两套
  - 位置：`web/src/components/app-navigation.tsx:43-58`
  - 问题：手动计算了 `active`，同时又给 Link 传了 `activeOptions`。
  - 建议：保留其一。
  - 已处理（2026-12-03）：保留 Link + `activeOptions` 为唯一激活来源，删除 `useLocation`、手动 `pathname` 判断与 `isActive`。Link 激活时通过 `activeProps={{ 'data-active': '' }}` 输出侧边栏样式钩子——Base UI 的 `getStateAttributesProps` 在 `state.active` 为 true 时输出 `data-active=""`、false 时省略，`sidebar.tsx` 的 cva 使用 `data-active:` 变体，两者属性值一致；同时保留 Link 自身的 `data-status="active"` 与 `aria-current="page"`。路径匹配语义不变：`resolveIsActive` 的非精确匹配已含段边界判断（`link.js:35`），`includeSearch: false` 与原先只比较 pathname 等价。
  - 测试：`npm run typecheck`、`npm run lint` 通过；`npm test` 通过（33 个测试文件、195 项）；改动文件 `oxfmt --check` 通过。未做浏览器手测。
  - 遗留风险：激活样式依赖「Link 的 `activeProps` 输出 `data-active` + 侧边栏 cva 的 `data-active:` 变体」这一约定；若升级 TanStack Router 改变 activeProps 合并行为，或侧边栏改为按取值（如 `data-active="true"`）匹配，需要同步调整。切换路由时不再订阅 pathname 的 `useLocation`，改为每个 Link 内部订阅，行为等价。

- [x] **FE-A-06｜低｜写法** 回调 ref 等价于直接传 ref
  - 位置：`web/src/components/overflow-tooltip.tsx:28-30`
  - 建议：改为 `ref={triggerRef}`。
  - 已处理（2026-12-03）：`TooltipTrigger` 改为直接传 `ref={triggerRef}`，删除内联回调。因本地 `components/ui/tooltip.tsx` 的包装把 Trigger 的 ref 类型声明为 `Ref<HTMLButtonElement>`（Base UI 的 `Trigger.Props` 含 `ComponentPropsWithRef<'button'>`），`triggerRef` 相应由 `HTMLElement` 收窄为 `HTMLButtonElement`；该 ref 仅用于读取 `scrollWidth`/`scrollHeight`/`clientWidth`/`clientHeight`，对所有元素均有效。
  - 测试：`npm run typecheck`、`npm run lint` 通过；`npm test` 通过（33 个测试文件、195 项）；改动文件 `oxfmt --check` 通过。未做浏览器手测。
  - 遗留风险：`OverflowTooltip` 的 children 可以是非 button 元素（现有调用处为 `<p>` 与卡片标题元素），而 ref 类型按 Base UI 包装声明为 `HTMLButtonElement`；当前只读通用布局属性，若将来读取 button 专有属性会在非 button 元素上失效。

- [x] **FE-A-07｜低｜一致性** 加载、空、错误状态的表现不统一
  - 位置：
    - `movie-detail/magnets.tsx:51`、`:258` 用 `LoaderCircleIcon animate-spin`，其他地方用 `Spinner`；
    - EmptyState 只有 `history/page.tsx:70`、`:72` 和 `library/page.tsx:73` 传了自定义尺寸；
    - `player-dialog.tsx:255` 加载时只有纯文字；
    - `subtitle-dialog.tsx:139` 是一个裸 Spinner；
    - 演员详情页没有 PageHeader。
  - 建议：统一使用 Spinner，EmptyState 统一尺寸或做成变体。
  - 已处理（2026-12-03）：`movie-detail/magnets.tsx` 两处 `LoaderCircleIcon animate-spin` 改为 `Spinner` 并删除该图标导入；`components/empty-state.tsx` 新增 `fill` 变体（`min-h-0 flex-1 py-12`），`history/page.tsx`、`library/page.tsx` 改用 `fill` 并删除重复的自定义 className；`player-dialog.tsx` 的「正在加载播放地址」改为 `Spinner` + 文案横排；`subtitle-dialog.tsx` 的裸 `Spinner` 改为与搜索状态一致的「Spinner + 正在加载字幕…」。演员详情页未改：页面已有完整 hero 头部（`h1` + 头像 + 关注按钮），强行套 `PageHeader` 会重复标题并改变布局，留待产品层面确认是否需要标准页头。
  - 测试：`npm run typecheck`、`npm run lint` 通过；`npm test` 通过（33 个测试文件、195 项）；6 个改动文件 `oxfmt --check` 通过。未做浏览器手测。
  - 遗留风险：演员详情页仍未使用 `PageHeader`，与其他页面的标题区结构不一致；`EmptyState` 的 `fill` 变体依赖 `cn`（tailwind-merge）把 `min-h-80` 合并为 `min-h-0`，与原 `className` 覆盖方式一致。`Spinner` 自带 `role="status"`/`aria-label="Loading"`，嵌入按钮时与既有用法（登录、扫描、设置等按钮）一致。

- [x] **FE-A-08｜低｜一致性 / 可访问性** 封面提示方式混用，图片缺少 alt
  - 位置：`web/src/components/movie/movie-cover-overlay.tsx:28`、`web/src/components/movie/movie-cover.tsx:13-19`、`web/src/components/media-image.tsx:69-70`
  - 问题：遮罩用原生 `title=`，卡片用 OverflowTooltip；MovieCover 没有传 alt，渲染出的 `<img>` 没有 alt 属性。
  - 建议：装饰性图片显式写 `alt=""`；提示方式统一为一种。
  - 已处理（2026-12-03）：`MediaImage` 的 `alt` 参数默认 `''`，所有未显式传 alt 的调用（含 `MovieCover`）现在都渲染出 `alt=""`；`MovieCoverCaption` 删除原生 `title` 属性——caption 容器是 `pointer-events-none`（让点击穿透到卡片），原生 title tooltip 实际不会触发，删除后提示机制统一为 `OverflowTooltip`。
  - 测试：`npm run typecheck`、`npm run lint` 通过；`npm test` 通过（33 个测试文件、195 项）；改动文件 `oxfmt --check` 通过。未做浏览器手测。
  - 遗留风险：discover/library 的封面卡片都传了 `hideContent`，正文标题（OverflowTooltip 所在处）不渲染，因此封面标题截断后没有 tooltip；若要补上，需要一个可交互的触发器（caption 当前是 pointer-events-none），本次未做。

- [x] **FE-A-09｜低｜硬编码颜色** 评分星标的黄色是写死的
  - 位置：`web/src/components/movie/movie-cover-overlay.tsx:8-9`、`:28`、`:31`
  - 问题：`fill-yellow-400 text-yellow-400`，而 globals 中的 `--warning` 一直没被使用。
  - 建议：改用 `text-warning`，或新增 `--rating` token。
  - 已处理（2026-12-03）：`StarIcon` 改为 `fill-rating text-rating`；`globals.css` 的 `@theme inline` 增加 `--color-rating: var(--rating)`，`:root`/`.dark` 中设置 `--rating: var(--color-yellow-400)`，恢复原来的纯黄色。原 `--warning` 因不再使用已删除（含 `--color-warning` 映射与两套主题定义）。
  - 测试：`npm run typecheck`、`npm run lint` 通过；`npm test` 通过（33 个测试文件、195 项）；`npm run build` 通过（仅有既有的 chunk 体积警告），构建产物中已生成 `.fill-rating`/`.text-rating`；改动文件 `oxfmt --check` 通过。未做浏览器手测。
  - 遗留风险：`--rating` 固定为 `yellow-400`，当前只用于黑底评分胶囊，视觉与改动前一致；若以后用于浅色背景的评分图标，需重新评估对比度，必要时按主题分别取值。

- [x] **FE-A-10｜低｜无效 token** CSS 变量定义了却没有使用
  - 位置：`web/src/styles/globals.css:12-16`、`:19`、`:170-173`、`:181`、`:215-221`
  - 问题：`--chart-1..5` 和 `--warning` 没有被使用（已 grep 确认）。
  - 建议：在 FE-A-09 中用上，或者删除。
  - 已处理（2026-12-03）：`--warning` 已由 FE-A-09 使用，保留；删除 `--chart-1..5`——包括 `@theme inline` 中的 `--color-chart-*` 映射与 `:root`、`.dark` 两套定义。删除前重新 grep：`src` 内与 `shadcn` 基础 CSS 均无引用。
  - 后续（2026-12-03）：FE-A-09 改为使用专用 `--rating` token 后，`--warning` 不再有引用，已删除 `@theme inline` 的 `--color-warning` 映射及 `:root`、`.dark` 中的 `--warning` 定义。
  - 测试：`npm run typecheck`、`npm run lint` 通过；`npm test` 通过（33 个测试文件、195 项）；改动文件 `oxfmt --check` 通过。未跑 `npm run build`、未做浏览器手测。
  - 遗留风险：`--chart-*` 是 shadcn 默认主题的一部分，本次按「未使用即删除」处理；若将来引入图表组件，需要恢复这些 token 及映射。

- [x] **FE-A-11｜低｜可访问性** 图标按钮缺少 aria-label
  - 位置：`movie-detail/preview-viewer.tsx:93`、`settings/pan-directory-dialog.tsx:87-106`、`tasks/task-toast-actions.tsx:28-34`、`:56-62`
  - 建议：补上 aria-label。
  - 已处理（2026-12-03）：`preview-viewer.tsx` 关闭按钮补 `aria-label="关闭预览"`；`pan-directory-dialog.tsx` 翻页按钮补 `aria-label="上一页"`/`"下一页"`（与 `ListPagination` 的按钮文案一致）；`task-toast-actions.tsx` 取消、关闭按钮分别补 `aria-label="取消任务"`/`"关闭通知"`（与 Tooltip 文案一致）。
  - 测试：`npm run typecheck`、`npm run lint` 通过；`npm test` 通过（33 个测试文件、195 项）；改动文件 `oxfmt --check` 通过。未做浏览器手测。
  - 遗留风险：`task-toast-actions.tsx` 的 Tooltip 文案与 `aria-label` 现在是两处独立字符串，未来改文案需同步。

### 2.6 videojs 目录（FE-V）

结论：该目录是 registry 10.7.0 的原样拷贝，加了少量合理的定制（移除 Cast、AirPlay、PiP，增加清晰度和字幕偏移菜单、MPV 回退、字幕背景，标题去掉 blur）。从 `video/skin.tsx` 出发，42 个文件全部可达，没有死文件。

- [x] **FE-V-01｜中｜可维护性** 拷贝来的 registry 代码被格式化工具重排
  - 位置：`web/src/components/videojs/**`（约 30 个 tsx）、`web/src/lib/resolve-class-name.ts`、`web/.oxfmtrc.json`
  - 问题：与上游的差异大多只是 oxfmt 的 `sortTailwindcss` 重排类名、引号和分号，以及去掉了 `@jsxImportSource`。以后跟进上游时，diff 全是噪音。
  - 依据：`.oxfmtrc.json` 中 `ignorePatterns` 只有 `node_modules` 和 `routeTree.gen.ts` ✔已复核
  - 建议：在 `.oxfmtrc.json` 的 `ignorePatterns` 中加入 `src/components/videojs/**` 和 `src/lib/resolve-class-name.ts`；下次重新拉取时只保留有语义的改动。
  - 已处理（2026-12-01）：在 `web/.oxfmtrc.json` 的 `ignorePatterns` 中加入 `src/components/videojs/**` 与 `src/lib/resolve-class-name.ts`。该字段为相对配置文件所在目录的 gitignore 风格匹配（已查本地 `oxfmt/configuration_schema.json` 确认），`npm run fmt` / `fmt:check` 不再重排拷贝代码。
  - 测试：`npm run fmt:check` 通过（222 files）；`npx oxfmt "src/components/videojs/**" src/lib/resolve-class-name.ts --check` 返回 "All matched files may have been excluded by ignore rules"，确认两条规则均生效。纯格式化配置变更，未跑构建/类型检查。
  - 遗留风险：videojs 代码不再受项目格式化约束，重新拉取上游后仍需人工只保留语义改动；清单中提到的 `@jsxImportSource` 差异仍存在，本次未处理（忽略规则不会消除已有差异，只是防止未来 `fmt` 再改写）。

- [x] **FE-V-02｜低｜可访问性回退** 播放器容器的焦点环被去掉
  - 位置：`web/src/components/videojs/ui/container.tsx:21`、`web/src/lib/resolve-class-name.ts:27`、`web/src/components/videojs/video/layout/controls.tsx:145-149`
  - 问题：为了解决"拖动后归还焦点时出现焦点环"，直接改成了 `outline-none`，键盘用户看不到焦点位置。
  - 建议：保留 `focus-visible` 焦点环，在 `controls.tsx:148` 改为 `focus({ focusVisible: false })`。
  - 已处理（2026-12-01）：按产品要求不恢复容器焦点环——播放器获得焦点（打开即聚焦、点击/拖动后归还焦点）时出现整块 outline 对观影干扰大。改为把播放器容器移出 Tab 顺序：`Container` 默认 `tabIndex=-1`（上游默认 0），仍保留脚本聚焦能力，打开播放器与拖动进度条后的 `focus()` 照常工作、热键不受影响；Tab 不再停在不可见的容器焦点上，而是直接进入带 `focus-ring-media` 的控件，键盘用户可通过控件自身的 `focus-visible` 焦点环定位。`outline-none` 继续保留。
  - 测试：`npm run typecheck` 通过；`npm test -- --run` 通过（33 个测试文件、194 项）。videojs 目录已被 FE-V-01 的 `ignorePatterns` 排除，`fmt:check` 不受影响。
  - 遗留风险：容器不再参与 Tab 顺序，打开播放器时焦点落在容器上但无视觉提示（按 Tab 后才进入可见控件）；这是"观影时不出现焦点环"的产品取舍，清单原建议的 focus-visible 方案未采用。`controls.tsx` 的 `focus()` 未加 `focusVisible: false`，目前依赖 `outline-none` 抑制；若未来移除该 class，需要在归还焦点处显式关闭 focus-visible。

- [x] **FE-V-03｜低｜命名 / 文案** `CustomQualityMenu` 被当作通用子菜单使用
  - 位置：`web/src/components/videojs/ui/custom-quality-menu.tsx:22`、`:26`、`:30`
  - 问题：字幕偏移菜单也在用它，名字有误导；找不到当前值时固定显示 `'原画'`，在字幕偏移菜单里是错误的。
  - 建议：改名为 `ChoiceSubmenu` / `Choice`，回退文案由调用方传入。
  - 已处理（2026-12-01）：`CustomQualityMenu` → `ChoiceSubmenu`，`QualityChoice` → `Choice`，文件重命名为 `web/src/components/videojs/ui/choice-submenu.tsx`；去掉 `title = '清晰度'` 与 `icon = QualityIcon` 的默认值，由 `settings-menu.tsx` 的调用方显式传入；新增必填 `fallbackLabel`，当前值匹配不到选项时显示调用方文案——清晰度传 `'原画'`，字幕偏移传 `'不偏移'`。同步更新 `settings-menu.tsx` 与 `controls.tsx` 的类型引用。
  - 测试：`npm run typecheck` 通过；`npm test -- --run` 通过（33 个测试文件、194 项）。videojs 目录在 FE-V-01 的 `ignorePatterns` 内，`fmt:check` 不受影响。
  - 遗留风险：无（纯重命名 + 文案参数化）。`controls.tsx:17` 仍是行内 `import('...')` 类型写法，留给 FE-V-05。

- [x] **FE-V-04｜低｜重复** error-dialog 中有重复分支和重复 class
  - 位置：`web/src/components/videojs/ui/error-dialog.tsx:60-75`、`:83-85`、`:92-94`
  - 问题：Title 和 Description 按 `undecodable` 各写了两个分支；MPV 按钮复制了 Close 按钮那一长串 `!` class。
  - 建议：每个只写一份，用 children 区分；按钮 class 抽成常量。
  - 已处理（2026-12-01）：Title 与 Description 各合并为一个元素，`undecodable` 时传入自带文案，否则传 `null`。已核对上游是 `children ?? 默认文案`（`@videojs/react` 的 `title.js:13`、`description.js:16`），`null` 与无 children 走同一默认分支，行为不变。两个按钮共用的 class 串抽成模块级常量 `primaryButtonClass`。
  - 测试：`npm run typecheck` 通过；`npm test -- --run` 通过（33 个测试文件、194 项）。videojs 目录在 FE-V-01 的 `ignorePatterns` 内，`fmt:check` 不受影响。简单等价重构，按 D2 免 review。
  - 遗留风险：无。

- [x] **FE-V-05｜低｜过时注释 / 写法**
  - 位置：`web/src/lib/resolve-class-name.ts:10`、`web/src/components/videojs/video/layout/controls.tsx:17`
  - 问题：注释中提到的 `styles/tailwind.css` 并不存在；`controls.tsx` 用了行内 `import('...')` 类型写法。
  - 建议：更新注释，改用顶部 `import type`。
  - 已处理（2026-12-01）：`mediaTheme` 注释改为指向实际来源 `web/src/styles/globals.css` 的 `@theme inline`，并注明新增 `media` token 时要同步；原注释"Tests keep it equal…"一并删除，仓库内没有维护该表的测试（已 grep 确认）。`controls.tsx` 增加顶部 `import type { Choice } from '@/components/videojs/ui/choice-submenu'`，`qualityOptions` 改用 `Choice[]`。
  - 测试：`npm run typecheck` 通过；`npm test -- --run` 通过（33 个测试文件、194 项）。videojs 目录在 FE-V-01 的 `ignorePatterns` 内，`fmt:check` 不受影响。简单单点修改，按 D2 免 review。
  - 遗留风险：无。

- [x] **FE-V-06｜低｜无效 CSS（来自上游）** 所有 ui 组件都 import 了 audio 主题
  - 位置：各 `web/src/components/videojs/ui/*.tsx` 第 4 行的 `import '../styles/audio/theme.css'`
  - 问题：样式只对 `data-preset='audio'` 生效，而 skin 固定为 `video`（`skin.tsx:53`）。
  - 建议：保持与上游一致即可，影响很小。
  - 已处理（2026-12-01，维持现状）：按条目建议不改代码。核实：`ui/` 下 25 个组件的第 4 行 import 了该文件；`styles/audio/theme.css` 的规则全部限定在 `.media-skin:is([data-preset='audio'], [data-preset='live-audio'])`；全前端只有 `video/skin.tsx:53` 写入 `data-preset="video"`，没有调用方覆盖，规则不会命中。删除 import 需改动 25 个 vendor 文件并扩大与上游的差异（与 FE-V-01 的初衷相反），收益仅是少量永不命中的 CSS，故保留。
  - 测试：未改代码，未运行测试。videojs 目录在 FE-V-01 的 `ignorePatterns` 内，不受格式化影响。
  - 遗留风险：无。若将来启用 audio preset，这些 import 正好符合上游预期。

---

## 3. 审计中确认没有问题的部分

- **后端**
  - 优雅关停：`BaseContext` 绑定 Run 的 ctx，Shutdown 后 `workers.Wait`。
  - 中间件顺序合理。
  - 绝大多数参数绑定使用 `binding` 标签。
  - SQLite 已开启 WAL、`busy_timeout`、`foreign_keys` 和 `_txlock=immediate`。
  - embed 的 dev/!dev 构建标签分离正确。
  - 范围内的正则都是包级变量。
  - offline 的 keyed lock 加引用计数、movieflags 的按页批量查询、subtitle Save 的锁外下载都合理。
  - `go vet`（审计范围内的包）通过。
- **前端**
  - zustand 只存 UI 偏好，使用单字段 selector，没有多余的重渲染。
  - 列表都已分页（20-40 条），日志固定 500 行，除 FE-P-01 外不需要虚拟化。
  - `cn` 包是 shadcn 官方的 clsx 加 tailwind-merge 替代品，用法正确。
  - videojs 目录没有死文件。

## 4. 未覆盖或只部分覆盖的范围

以下模块没有逐行审阅，相应问题不在本清单中：

- `internal/catalogue`
- `internal/magnet`（只确认了正则）
- `internal/export`
- `internal/offline/control.go`
- `internal/emby` 的 actors 和 client
- `internal/library/scan` 的 parts.go 和 nfo.go
- `internal/drive` 的 accounts、login、media、pagination
- `internal/pan` 的 file、play、offline
- 生成的 `internal/ent` 代码（不在审计范围内）
