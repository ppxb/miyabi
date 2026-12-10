# CHECKLIST

> 审查日期：2026-12-08
> 基线：`master` @ `c54e7ae9`（工作区 clean）
> 范围：`internal/`（排除 `internal/ent` 生成代码）、`cmd/`、`web/src/`、`web/package.json`、`Dockerfile`、`.github/`
> 方法：6 个只读子代理按维度并行审查 + 人工复核全部 P1 与关键 P2
> 图例：**P1** = 数据丢失/崩溃/安全/明显错误；**P2** = 流程卡死或明显不一致但可恢复；**P3** = 隐患或维护性问题
> 统计：共 91 条 —— P1 × 7、P2 × 38、P3 × 46
> 编号规则：按分类固定编号（FLOW / PERF / UI / DUP / BUILD）。已分配的编号不复用、不重排；新增条目使用对应分类的下一个序号，删除条目保留空号。
> 说明：标注「待确认」的条目依赖运行时行为或上游接口约定，需实测后再动手；其余条目均有直接代码证据。

---

## 一、业务流程

### 1.1 订阅 / 任务 / 下载（后端）

- [x] **FLOW-01｜P1｜401 自动路径复用了「删除账号」逻辑，触发本应仅由用户确认的清库**
  - 位置：`internal/drive/account_session.go:111-118`（401 分支）、`internal/drive/accounts.go:292-296, 359-371`（自动刷新入口）、`internal/drive/account_ops.go:181-187`（用户确认的 `DisconnectAccount`）、`internal/drive/accounts.go:182-223`、`internal/drive/library_cleanup.go:15-61`
  - 问题：用户确认的「断开账号」`DisconnectAccount` → `removeAccount` → `removeAccountLibraryData` 清库，这是预期行为。但 `refreshAccountTokens` 在刷新令牌返回 `pan.ErrUnauthorized` 时也直接 `_ = d.removeAccount(...)`，而该函数由 `StartAccountRefresh` 定时器和 `Accounts` 列表加载自动调用；错误被丢弃，也没有用户确认。未区分永久失效与临时 401。
  - 影响：一次上游临时 401 即可经自动刷新路径触发与「删除账号」相同的清库逻辑（该账号文件索引、失去全部文件的影片及级联数据、导出、账号与挂载），违反「清库只能由用户确认的删除账号动作触发」的规则；删除失败无日志，可能留下半删除状态。
  - 改法（2026-12-08）：401 分支不再调用 `removeAccount`，改为调用新增的 `markAccountInvalid`：清空 access/refresh token 与 expires_at，保留账号行、挂载和库数据，停止后续同步；标记失败写入 warn 日志。`DisconnectAccount` 仍是唯一清库入口。
  - 并发修正（review 后）：`markAccountInvalid` 与 `updateAccountTokens` 均以「本次被拒绝/使用的 refresh token」为更新条件，避免旧刷新结果覆盖并发重登写入的新令牌；`updated == 0` 时保留新状态并跳过状态缓存失效/凭证版本递增。
  - 空令牌短路：`Accounts` 对 `AccessToken == ""` 的失效账号直接返回 `Connected:false`，不再用空令牌请求上游。
  - 文件：`internal/drive/account_session.go`（401 分支、import、调用参数）、`internal/drive/accounts.go`（`markAccountInvalid`、`updateAccountTokens`、`Accounts`）、`internal/drive/accounts_test.go`（`TestUnauthorizedRefreshKeepsAccount`、`TestRefreshRejectedAfterReloginKeepsNewCredentials`、`TestInvalidAccountRejectsInFlightCommit`）
  - 测试：`go vet ./internal/drive/` 通过；`go test ./internal/drive/ -count=1` 通过；定向 5 个账号用例通过。`-race` 因本机未启用 CGO 未执行，并发用例使用 channel 同步。
  - 遗留风险：按约定不处理 P3-3——失效前已打开的 session 若正在 `Commit`，仍存在有限在途写库窗口（读取已在令牌清空后立即失败）；如需严格即时阻断，可在 `markAccountInvalid` 中补 `bumpAccountAuthorization`。失效账号在 UI 上显示为未连接，需通过现有登录入口重新授权；已按旧逻辑自动删除的历史账号无法恢复。

- [x] **FLOW-02｜P2｜离线任务切换候选前未检查远端是否已有可用视频**
  - 位置：`internal/offline/control.go:156-260`、`internal/offline/submit.go:76-94,150-200`、`internal/pikpak/client.go:710-721`
  - 问题：切换分支先 `RemoveOffline` 再提交下一候选，没有像提交重复历史那样调用 `remoteHasVideo`。
  - 影响：远端实际已完成但本地同步尚未看到时，可能丢弃已完成任务或换 hash 重下，造成文件丢失/重复。
  - 改法（2026-12-08，review 后修订）：`removeCurrent` 先处理「进展恢复 / 影片已入库 / 候选占用」三个无删除结案分支，再确认远端：`FileID` 为空返回 `KindConflict`，不删除；`remoteHasVideo` 确认存在可用视频则走 `completeTask`（标记完成并触发定向扫描），确认不存在才删除旧任务并提交下一候选。删除重试（`RemovalStarted=true`）在远端任务仍存在时也会重新确认视频，避免删除失败后视频落地却被重试直接删除；`!found` 仍按「删除已生效但响应丢失」继续换源。`remoteHasVideo` 只把 `pan.ErrNotFound` 视为「目标不存在」；PikPak 的 `getFile` 将目标缺失包装为可被 `errors.Is(err, pan.ErrNotFound)` 识别的错误，父目录查询失败等其他 `KindNotFound` 不再被当作「视频不存在」。视频有效性按「视频扩展名且大小 ≥ `domain.MinVideoSize`（100MB）」判定，避免预览/未完成分片被误判为成品。
  - 文件：`internal/offline/control.go`（`removeCurrent` 的检查顺序、FileID 策略与删除重试确认）、`internal/offline/submit.go`（`remoteHasVideo`）、`internal/pikpak/client.go`（`getFile` 目标缺失哨兵）、`internal/offline/recovery_test.go`（切换/重试/目录用例与远端夹具）、`internal/offline/concurrency_test.go`（重复历史视频夹具补大小）、`internal/pikpak/client_test.go`（目标缺失与父目录失败区分）
  - 测试：`go vet ./internal/offline/ ./internal/pikpak/` 通过；`go test ./internal/offline/ ./internal/pikpak/ -count=1` 通过；定向用例 `TestSwitchCompletesWhenUnfinishedTaskAlreadyHasVideo`（Failed/Running）、`TestSwitchReplacesTaskWhenRemoteVideoMissing`（ErrNotFound/小于 100MB）、`TestSwitchKeepsTaskWhenRemoteOutputUnconfirmed`（FileID 空/Info 报错/普通 KindNotFound）、`TestSwitchRetryCompletesWhenVideoLandedAfterFailedRemoval`、`TestSwitchChecksVideoSizeInsideRemoteDirectory`、PikPak `TestGetFileMapsMissingFileToPanNotFound`、`TestInfoParentLookupFailureIsNotMissingOutput` 通过；`TestRecoveryStopsSwitchingWhenMovieWasIndexed` 覆盖「已入库优先于 FileID 检查」。
  - 遗留风险：`FileID` 为空时不再自动删除，而是返回冲突并退避，需用户在网盘确认（不返回 `file_id` 的 provider/阶段可能无法自动换源）；升级前已持久化 `RemovalStarted=true` 且 `FileID` 为空的任务重试时会停在冲突，需手工处理；小于 100MB 的合法短片会被视为不可用，需人工处理；每次切换多一次 `Info`/目录列举调用；`remoteHasVideo` 返回「资源在媒体目录之外」时仍会阻止删除并提示用户。

- [x] **FLOW-03｜P2｜取消时远端任务未找到仍直接置为 Cancelled**
  - 位置：`internal/offline/control.go:218-224`
  - 问题：取消分支只在 `found` 时 `RemoveOffline`；`!found` 时跳过删除但事务仍写入取消状态，未依据 `SubmissionStarted` 判断远端是否真的没有任务。
  - 影响：远端列表延迟或分页截断时，远端继续下载而本地显示已取消并停止跟踪，形成幽灵任务。
  - 改法（2026-12-08，review 后修订）：`removeCurrent` 的取消分支在远端列表未找到任务时，仅在 `SubmissionStarted=false`（提交结果已确认或从未开始）或 `RemovalStarted=true`（删除已发起，按响应丢失处理）时才置 `Cancelled`；`SubmissionStarted=true` 且未开始删除时返回 `KindConflict`，保持 Running + `action=cancel`，由 `deferAction` 退避重试。新增 `Recovery.CancellingAt` 记录取消发起时间；超过 `cancelForceAfter`（10 分钟）后，用户显式再次取消才允许强制置为 `Cancelled`，自动恢复重试（`requested` 为空）永不强制；旧记录若已处于 `action=cancel` 且无 `CancellingAt`，在首次观察到时补记时间。取消成功时清空 `RetryAt`/`CancellingAt`。
  - 文件：`internal/offline/control.go`（`removeCurrent` 取消确认条件、`CancellingAt` 起点与清理）、`internal/offline/recovery.go`（`cancelForceAfter`）、`internal/domain/download/recovery.go`（`CancellingAt` 持久化字段）、`internal/offline/recovery_test.go`（新增用例与既有用例调整）
  - 测试：`go vet ./internal/offline/ ./internal/domain/download/` 通过；`go test ./internal/offline/ ./internal/domain/download/ -count=1` 通过；定向用例 `TestCancelWaitsForUnconfirmedSubmission`、`TestExplicitCancelForcesAfterGracePeriod`、`TestAutomaticRecoveryNeverForcesCancel`、`TestLegacyPendingCancelStartsGraceClock`、`TestCancelTreatsMissingConfirmedTaskAsRemoved`、更新后的 `TestCancelBetweenSwitchAndSubmissionDoesNotStartNext` 通过；`-race` 因本机未启用 CGO 未执行。
  - 遗留风险：已确认过的任务（`SubmissionStarted=false`）若恰因列表延迟/截断而不可见，仍会直接置为 `Cancelled`，可能残留远端任务（与 FLOW-08 的截断问题同源）；`RemovalStarted=true` 但 `RemoveOffline` 实际未到达上游且列表同时缺失时，仍按删除已生效处理；退避重试期间 UI 显示「等待重试」而非「正在取消」，且每次自动重试都会把冲突错误写入任务错误字段；必须显式再次取消且距首次取消满 10 分钟才能强制结束。

- [ ] **FLOW-04｜P2｜切换候选在「未找到且未开始删除」时永久冲突**
  - 位置：`internal/offline/control.go:177-180`
  - 问题：`!found && !RemovalStarted` 直接返回 `KindConflict`，周期恢复每次重试都走同一分支，条件不会自行改变；而取消分支对同一 `!found` 按成功处理，业务规则不一致。
  - 影响：记录卡在切换状态反复报冲突，后续候选永不提交。
  - 建议：区分「提交尚未确认」与「远端已消失」；连续多次观察不到后视为已移除并继续切换，或将冲突暴露为可操作的终态。

- [x] **FLOW-05｜P2｜单条同步错误导致整账号恢复决策跳过**
  - 位置：`internal/offline/sync.go:137-140`、`internal/offline/sync.go:198-201`
  - 问题：`syncSource` 收集 `syncErrors`，仅当 `len(syncErrors)==0` 才调用 `recoverSource`；未知状态的分支会返回错误。
  - 影响：一条坏记录或一次接口错误即可让该账号所有任务的停滞检测、自动切换与恢复全部停摆，错误只落日志。
  - 建议：恢复决策与同步错误解耦，至少对成功同步的任务执行恢复；未知状态隔离处理。
  - 修复：`syncSource` 不再以 `len(syncErrors)==0` 作为恢复前提，列表完整时始终调用 `recoverSource`，再与同步错误 `errors.Join` 一并返回；恢复基于已持久化的观测状态，单条记录的未知状态或更新失败只隔离在该记录，不再让同账号其他任务的停滞检测与自动切换停摆。列表遍历失败的分支保持原样提前返回，避免用不完整列表驱动恢复；未知状态仍作为错误上报（便于发现网盘状态契约变化），但不再阻塞恢复。修改文件：`internal/offline/sync.go`、`internal/offline/recovery_test.go`（新增 `TestSyncRunsRecoveryDespiteIndividualSyncErrors`：未知状态记录产生同步错误时，另一停滞任务仍被标记 `Stalled`，未知状态记录本身不被写入；并按只读 review 建议补充 `TestSyncRecoveryDefersDestructiveActionOnUnknownStatus` 锁定未知状态在删除前被 `removeCurrent` 复核拒绝并退避、无 remove/add 事件，`TestSyncListingErrorDoesNotDriveRecovery` 锁定列表失败仍不驱动恢复）。`go test ./internal/offline/ -count=1`、`go vet ./internal/offline/`、`go build ./...` 通过，`gofmt -l` 无输出。遗留：恢复使用持久化状态，本次更新失败的记录按上次观测判断（停滞检测自带 `observationGap` 新鲜度保护；破坏性动作前都会用本次 cache 复核远端，未知状态被拒绝）；列表不完整时仍整体跳过恢复，属既有设计；若恢复返回 `ErrSourceChanged`/`pan.ErrUnauthorized`，`Sync` 的账户级 `continue` 会连带静默丢弃同一 joined error 中的普通同步错误（既有 join 路径同样存在，仅影响日志可见性，下一轮会重新上报）。只读子代理 review 未发现高/中危问题，上述两项低优先级建议均已补测；信息级的 joined error 吞掉普通错误问题按 review 建议不在本任务处理。

- [ ] **FLOW-06｜P2｜恢复只查询当前挂载目录，换目录后旧任务永久悬挂**
  - 位置：`internal/offline/recovery.go:85-142`
  - 问题：`recoverSource` 查询条件包含 `AccountID` + `DirectoryID`，换挂载目录后旧 `DirectoryID` 不再对应任何 source。
  - 影响：旧任务远端继续运行，本地永远停在 Running/Failed，不完成、不切换、不取消。
  - 建议：恢复按账号维度执行（目录只决定扫描位置），或换目录时迁移/显式处理旧记录。

- [ ] **FLOW-07｜P2｜光雅空 DirectoryID 任务被推断为当前挂载目录（待确认）**
  - 位置：`internal/drive/account_session.go:218-226`
  - 问题：光雅任务列表为账号级，代码把所有空 `DirectoryID` 的远端任务填入当前 `source.Directory.ID`；未持久化提交时目录，也未按 hash 反查记录。
  - 影响：其他/历史目录提交的任务会被当作当前目录任务，完成时可能触发错误目录的扫描或错误纳入恢复流程。
  - 建议：删除该推断；提交时持久化目录，或按 hash 反查本地记录，不能归属的任务不要自动分配目录。

- [ ] **FLOW-08｜P3｜PikPak 离线任务分页 1000 页后静默截断**
  - 位置：`internal/pikpak/client.go:981-1029`、对照 `internal/pikpak/client.go:784-786`
  - 问题：`offlineTasks` 到达页数上限直接返回已收集结果；同文件 `listFiles` 对同一情况返回错误。
  - 影响：上层可能把未返回的任务误判为远端不存在，触发错误的状态推进。
  - 建议：与 `listFiles` 一致返回截断错误或显式 truncated 标志，调用方不得据此做缺失判定。

- [ ] **FLOW-09｜P3｜PikPak 目录缓存以 token 拼接为键且永不过期**
  - 位置：`internal/pikpak/client.go:44-59, 733-792`
  - 问题：缓存 key 为 `accessToken+"|"+directoryID`，token 刷新后旧 key 永久残留。
  - 影响：长期运行内存持续增长，每个账号每代 token 的每个目录都保留一份列表。
  - 建议：按目录 ID 覆盖缓存并校验 token；token 更换时清空该账号旧项；设置容量上限或 LRU。

- [ ] **FLOW-10｜P3｜订阅监控使用开始时的快照，运行中删除/停用关注不生效（待确认）**
  - 位置：`internal/monitor/check.go:25-64, 135-198`
  - 问题：`Check` 先取订阅列表再分批串行处理（每批 5 个、间隔 2 秒），批次间不重读订阅状态，也无取消信号；`checkActor` 直接按快照写入新订阅。
  - 影响：用户刚删除关注，检查结束时仍可能出现该演员的新片条目或反复报错。
  - 建议：写入前在事务内重读并校验订阅仍存在且启用；为长批次传入可取消 context。

- [ ] **FLOW-11｜P3｜候选 hash 查重与提交非原子（待确认）**
  - 位置：`internal/offline/recovery.go:169-206`、`internal/offline/control.go:238-247, 271-295`
  - 问题：`nextCandidate` 仅依据已落库记录与活动任务排除 hash 并写入 `state.NextHash`，真正提交在后续步骤；若另一记录已选中同一 hash 但尚未建记录，双方都可能提交。
  - 影响：同一 hash 可能产生两条下载或两个远端任务，重复占用空间。
  - 建议：候选占用与记录创建放入同一事务，或为 `(账号, hash)` 建持久唯一约束，提交前锁内二次校验。

- [ ] **FLOW-12｜P3｜关闭流程与 Add 存在竞态（待确认）**
  - 位置：`internal/offline/service.go:81-96`、`internal/offline/add.go:39-51`
  - 问题：`Close` 等待后台工作结束后，`Add` 仍可能启动新工作；未见 `Add` 入口检查服务是否已关闭。
  - 影响：关闭窗口内新增任务可能在 `Wait` 返回后继续运行或被进程退出截断，留下部分提交的 Recovery 状态。
  - 建议：关闭时先置 closed 再 `Wait`，`Add` 在锁内检查 closed 并拒绝新工作。

- [ ] **FLOW-13｜P3｜取消请求后后台 goroutine 仍持有抓取锁**
  - 位置：`internal/actors/minnano.go:123-159`
  - 问题：`get` 启动 goroutine 执行带 `getMu` 的抓取，调用方通过 select 等待结果或 `ctx.Done()`；取消时调用方返回，但后台 HTTP 请求未绑定调用方 ctx，锁要等网络超时才释放。
  - 影响：上游变慢时，一次取消会阻塞该 provider 后续所有抓取，演员补全队列停滞。
  - 建议：把 ctx 传入 HTTP 请求，取消时中断并释放锁；或为后台抓取设置独立超时并在锁内检查取消。

- [ ] **FLOW-14｜P3｜movieflags 推断未排除文件夹占位行（待确认）**
  - 位置：`internal/movieflags/flags.go:37-68`
  - 问题：推断字幕、磁力等标志时只看名称等字段，未见 `IsFolder` 过滤；需确认调用方是否已在入参前过滤。
  - 影响：名称含「字幕」「破解」等词的文件夹可能让相关影片得到错误标志，影响筛选与展示。
  - 建议：推断前过滤 `IsFolder` 行，只用真实影片记录参与名称匹配。

- [ ] **FLOW-15｜P3｜空 Attempts 时直接取末项可能越界（待确认）**
  - 位置：`internal/offline/control.go:227, 275`
  - 问题：切换收尾与 `recordSubmission` 直接访问 `state.Attempts[len-1]`；schema 的 recovery 为 Optional JSON、默认 `{}`，历史数据可能为空。
  - 影响：对这类记录执行切换或恢复会 panic；发生在后台同步 goroutine 时可能终止进程。
  - 建议：取末项前保证至少存在一条（缺失则追加），或启动时迁移空 Recovery。

### 1.2 库扫描 / 刮削 / 导出 / 播放（后端）

- [ ] **FLOW-16｜P1｜本地扫描把目录中唯一 NFO 无条件匹配给所有媒体并可改写番号**
  - 位置：`internal/library/scan/local.go:145-153, 254-270`、`internal/library/scan/local_ingest.go:176-187`、`internal/library/scrape/mapping.go:86-88`
  - 问题：`findMatchingNFO` 在文件名/番号名都不匹配时，只要 `len(nfoFiles)==1` 就返回该 NFO，不检查目录内媒体数量；每个媒体都会调用。`prepareMedia` 保留 NFO 自带 code（仅空时填媒体 code），`SaveMovieMetadata` 无条件 `SetCode(doc.Code)`。云端逻辑（`identity.go:112-113,133,157-163`）明确只在未共享目录、且番号一致时使用。
  - 影响：目录内有影片 A、B 和只属于 A 的 NFO 时，B 也会读取 A 的 NFO：A 番号未被占用则 B 的影片行被改成 A 的番号并覆盖标题/演员/标签；已占用则唯一约束失败，NFO 签名保持为空并每次扫描重试告警。造成番号或元数据错配或长期不收敛。
  - 建议：复用云端规则：单 NFO 只能用于目录中唯一可识别媒体，或无番号且目录不共享的媒体；番号不等价按冲突处理，禁止静默覆盖已有 `code`；补「两个媒体 + 一个 NFO」回归测试。

- [ ] **FLOW-17｜P1｜导出清理未校验图片来源，可能删除用户自定义海报/背景与同前缀 STRM**
  - 位置：`internal/export/cleanup.go:12-14, 32-45, 87-100`、`internal/export/media.go:96-111`、`internal/library/scrape/rename_export.go:41-50`
  - 问题：`generatedExportName` 把 `poster.jpg`、`fanart.jpg` 视为生成物；`hasMiyabiMarker` 只对 `.nfo`/`.strm` 检查标记，图片永远返回 false；未标记的图片不会使 `allRecognized=false`。因此只要目录里有一个带标记的 NFO/STRM，就执行 `os.RemoveAll(dir)`，连用户同名图片一起删除。`media.go` 按前缀删除非预期 `.strm`；改号清理无条件删除旧目录图片。
  - 影响：用户替换/新增的海报、背景图与同前缀 STRM 会实际丢失，与 `RemoveMovieExport`「unknown files are preserved」的注释承诺相反。
  - 建议：删除图片前用缓存/数据库中的内容或哈希确认来源，无法确认则保留；STRM 仅按精确生成名并在有 marker 时删除；改号清理同样校验 marker；补自定义 poster 与额外 strm 测试。

- [x] **FLOW-18｜P2｜Emby 头像上传误用 base64 编码请求体**
  - 位置：`internal/emby/client.go:130-135`
  - 问题：请求体为 `base64.StdEncoding.EncodeToString(image.Body)`，但 `Content-Type` 仍是图片类型；仓库测试按 base64 文本断言，未验证服务端行为。
  - 影响：Emby/Jellyfin `POST /Items/{id}/Images/Primary` 通常接收原始图片二进制；若服务端不支持 base64，头像解析失败或存成损坏图片，而接口返回 204 时日志仍显示成功。
  - 建议：改为直接发送 `image.Body` 并保留图片 Content-Type；用 httptest 校验请求体等于原图；若确需 base64，应在接口约定中确认并注明。
  - 修复：`internal/emby/client.go` 的 `uploadAvatar` 改为 `bytes.NewReader(image.Body)`，直接发送原始图片二进制并保留 `image.ContentType`，移除 `encoding/base64` 编码与 import。
  - 测试：`internal/emby/client_test.go` 与 `internal/emby/actors_test.go` 的上传断言从 base64 文本改为原始字节 + 图片 `Content-Type`，保留 `png.Decode` 校验；`go test ./internal/emby/ -count=1`、`go vet ./internal/emby` 通过。
  - 遗留：httptest 仅验证客户端请求格式，未在真实 Emby/Jellyfin 实例上验证头像落库；公开 API 契约为原始二进制，若特定旧版本确需 base64，再按版本分支处理。

- [ ] **FLOW-19｜P2｜目录内唯一字幕回退分配给所有媒体**
  - 位置：`internal/library/scan/local.go:326-340, 164`、`internal/library/scan/local_ingest.go:309-313, 323-327`
  - 问题：注释写「A lone subtitle belongs to the lone media file」，实现只判断 `len(matches)==0 && len(subFiles)==1`，不检查目录媒体数量；`local.go:164` 对每个媒体调用。
  - 影响：一个目录有两部影片且字幕与两者都不匹配时，两部影片关联同一条字幕，导出时复制到两个目录，播放时显示错误字幕。
  - 建议：把目录媒体数量传入，仅当目录内恰好一个媒体时启用单字幕回退；歧义时警告并跳过。

- [ ] **FLOW-20｜P3｜metadata 并发刮削存在数据竞争**
  - 位置：`internal/metadata/service.go:157-162, 164-171, 188-190`
  - 问题：各 goroutine 写入 `outcomes[index].result/.err` 后向 `completed` 发送；`collect` 在权威来源全部完成时提前遍历 `outcomes`，未完成索引仍可能被并发写入。
  - 影响：Go 数据竞争与未定义行为，`-race` 可复现；当前 `finished` 门控通常避免合并未完成值，但重构风险高。
  - 建议：互斥锁保护 `outcomes`，或 goroutine 只经 channel 返回结果由主 goroutine 汇总；补并发测试并用 `-race` 运行。

- [ ] **FLOW-21｜P3｜手动改号影片被整体跳过，新字幕与封面不会导入**
  - 位置：`internal/library/scan/local_ingest.go:141-144, 302-305, 374-379`
  - 问题：`ManualCode != ""` 的影片直接标记 `unchanged` 且不解析 sidecar；ingest 检测到 `manualMovies` 后 `continue`，后续字幕索引与 artwork 更新都不执行。
  - 影响：用户手动改号后新增字幕或替换海报会被静默忽略，表现为「新字幕偶尔识别不到」。
  - 建议：只跳过来自 NFO 的元数据/番号覆盖，仍索引本地字幕并允许图片更新；若产品确实要冻结全部 sidecar，需在 UI/文档明确。

- [ ] **FLOW-22｜P3｜本地扫描没有目录分卷解析，与云端行为不一致（待确认）**
  - 位置：`internal/library/scan/local.go:141-145`、对照 `internal/library/scan/walker.go:470-471`、`internal/library/scan/parts.go:15-57`
  - 问题：本地只按文件名、再按目录名执行 `codeid.Parse`，没有 `resolveDirectoryParts`；云端会归并 `<番号>A/B` 分卷。
  - 影响：本地同一影片的分卷可能被拆成多个条目，刮削与导出重复。
  - 建议：若本地应支持分卷，复用 `directoryPartCode` 或共享解析；否则在文档中明确命名要求。

- [ ] **FLOW-23｜P3｜改号后旧字幕导出成为孤儿**
  - 位置：`internal/library/scrape/rename_export.go:41-50`、`internal/subtitle/service.go:257-263, 277-297`
  - 问题：改号清理只匹配 NFO/STRM/图片，不匹配 `旧stem.语言.srt/.ass`；字幕同步与删除都只按当前 code 计算路径。
  - 影响：旧导出目录残留字幕文件，Emby 可能仍看到旧条目；多次改号持续累积孤儿文件。
  - 建议：改号清理同时匹配旧 stem 的字幕导出名并删除或迁移，或由字幕服务记录导出路径并按旧 code 清理；补「有字幕时改号」测试。

- [ ] **FLOW-24｜P3｜Sukebei / ProjectJav 超限响应被静默截断**
  - 位置：`internal/sukebei/client.go:158`、`internal/projectjav/client.go:134`
  - 问题：使用 `io.ReadAll(io.LimitReader(body, maxBodyBytes))` 且无长度检查；对照 `netx/polite.go:53-58` 与 `javdb/transport.go:72-79` 都读 `max+1` 并显式报错。
  - 影响：响应超限时 HTML/JSON 被截断，解析报无关错误或只解析部分列表，调用方无法区分「上游返回过大」与普通解析失败。
  - 建议：统一读 `maxBodyBytes+1` 并返回明确错误，复用 netx 辅助函数，补边界测试。

### 1.3 前端业务流程与数据一致性

- [x] **FLOW-25｜P2｜Emby/网络设置的启用开关只保存已保存配置，未保存输入不提交（复核为预期行为）**
  - 位置：`web/src/features/settings/emby-section.tsx:61-86, 135-140`、`web/src/features/settings/network-section.tsx:50-95`
  - 现状：`handleToggle` 以服务端 `config` 而非本地 `form` 构造请求；保存成功后递增 `resetToken` 作为表单 `key`，使 `useState(initial)` 重新初始化。
  - 结论：用户未点击保存时，地址、端口等改动本就不应生效，开关保存只提交已保存配置符合预期；随后表单回到服务端配置也是「未保存不生效」的一致表现，不作为缺陷处理，无需修改。若后续希望保留未保存草稿，属独立 UX 优化项。

- [ ] **FLOW-26｜P3｜「继续观看」只取最近一页历史后前端过滤，会漏片**
  - 位置：`web/src/features/library/continue-watching.tsx:14-18`
  - 问题：只使用 `useHistory()` 第一页（20 条），再过滤 `position > 0` 且未完成条目；没有服务端「进行中」查询，也不继续翻页。
  - 影响：历史超过 20 条后，较早的未看完影片不会出现在「继续观看」，用户无法从该入口续播。
  - 建议：增加服务端「进行中」历史查询（带分页/上限），或继续取页直到填满货架。

- [x] **FLOW-27｜P3｜非第一页清空历史后停在无法操作的空白页**
  - 位置：`web/src/features/history/page.tsx:62-83`
  - 问题：清空成功只失效历史与徽标，未更新页码；`ListPagination` 仅在 `items.length > 0` 时渲染。
  - 影响：在第 2/3 页清空后停在空页，没有分页可点，只能改 URL 或后退。
  - 建议：清空成功后导航回 `/history`（第一页），或空状态提供「回到第一页」并允许 `page > 1` 时渲染分页。
  - 修复：`clear.mutate` 的成功回调在关闭确认框后，若 `page > 1` 调用 `onPageChange(1, { replace: true })` 回到第一页；使用 `replace` 避免浏览器后退再次回到已失效的分页，第一页清空保持原行为。修改文件：`web/src/features/history/page.tsx`、`web/tests/history-clear.test.tsx`。
  - 测试：新增 `web/tests/history-clear.test.tsx` 覆盖第 2 页清空后回到第一页、第一页清空不跳转；`pnpm --dir web typecheck`、`pnpm --dir web lint`、`pnpm --dir web test`（41 文件 220 用例）、`pnpm --dir web build` 通过（仅有原有 chunk 体积提示）。
  - 遗留：无。

- [x] **FLOW-28｜P3｜播放进度保存失败被吞，关闭播放器时进度可能静默丢失**
  - 位置：`web/src/features/library/player-dialog.tsx:307-335, 384-395`
  - 问题：心跳与清理阶段调用进度保存时未处理 rejected promise，错误不进入 toast 或状态。
  - 影响：网络抖动或会话失效时，用户以为已记住位置，下次打开回到旧进度。
  - 建议：保存失败至少提示一次并保留待重试进度；关闭/离开页面时用 `keepalive` 或 `sendBeacon` 提高成功率。
  - 修复：`saveProgress` 统一返回保存结果，失败时保留 `lastProgress` 并在暂停状态按 5s 起、指数退避至 60s 的间隔重试；仅首次失败通过固定 sonner toast id `playback-progress-<movieId>-<fileId>` 提示，成功保存后自动关闭；保存请求串行化并合并等待中的更新，避免慢请求覆盖较新进度。播放器清理和 `pagehide` 均以 `keepalive: true` 发送最终进度，`apiPost` 增加可选 `keepalive` 透传。修改文件：`web/src/features/library/player-dialog.tsx`、`web/src/api/play.ts`、`web/src/api/client.ts`、`web/tests/client.test.ts`、`web/tests/play-progress.test.ts`。
  - 测试：`web/tests/client.test.ts` 新增 `keepalive` 传递断言，`web/tests/play-progress.test.ts` 覆盖请求体与 `keepalive` 透传；`pnpm --dir web typecheck`、`pnpm --dir web lint`、`pnpm --dir web test`（40 文件 218 用例）、`pnpm --dir web build` 通过（仅有原有 chunk 体积提示）。
  - 遗留：`keepalive` 受浏览器支持及约 64KB 请求体限制；页面被系统强杀或长期离线时仍可能丢失，属浏览器侧边界；`PlaybackSync` 的 toast/退避状态机暂无组件级测试（仓库测试环境为 node，无 DOM 渲染器），本次由 typecheck/lint 与 API 层单测覆盖。

- [ ] **FLOW-29｜P3｜保存源配置整表 PUT，并发写入可能互相覆盖（待确认）**
  - 位置：`web/src/features/settings/sources-section.tsx:84-123`
  - 问题：`persist(next, ...)` 用当前 `sources.data` 快照拼整个数组 PUT；QR 登录授权后的 `bindAccount` 与手动保存共用该路径，无串行化或版本校验。
  - 影响：后完成的请求可能回滚先前的修改或账号绑定，而界面显示保存成功。
  - 建议：改为按源 id 局部更新，或串行化保存并在提交前重读最新数据，必要时带版本号/ETag。

---

## 二、性能

### 2.1 后端

- [x] **PERF-01｜P1｜files 表缺目录索引，增量扫描每个文件夹执行一次带前缀 LIKE 的 EXISTS**
  - 位置：`internal/library/scan/catalog.go:178-182`、`internal/library/scan/walker.go:313`、`internal/ent/schema/file.go:72`
  - 问题：`files` 仅有 `(account_id, root_id, scan_id)` 与 `(movie_id, account_id, root_id)` 索引；`catalogFolder` 对每个影片文件夹执行 `parent_id = ? OR path LIKE 'prefix%'` 的 EXISTS，`retainSkippedDirectories` 对每个目录各发一条同条件 UPDATE（同批共用一个事务）。
  - 影响：每次增量扫描 O(文件夹数 × 该源文件行数)，数万文件时即数万次行过滤与 N 条 UPDATE。
  - 建议：新增 `(account_id, root_id, parent_id, is_folder)` 复合索引；catalog 一次查询取回 parent_id 集合后内存判断；retain 按 scan_id 批量 UPDATE。
  - 修复：`files` 新增 `(account_id, root_id, parent_id, is_folder)` 复合索引（`internal/ent/schema/file.go`，`go generate ./internal/ent` 同步 `internal/ent/migrate/schema.go`，旧库启动 `Schema.Create` 自动补建）。`internal/library/scan/catalog.go` 新增 `catalogIndex`：扫描开始时按该账号/根目录读取 `is_folder=false` 的 `parent_id` 去重集合与 `path` 列表，按 parent 集合 O(1) 判断、路径列表排序后二分前缀判断，替换 `catalogFolder` 每个影片文件夹一次的 `parent_id = ? OR path LIKE 'prefix%'` EXISTS；增量目录跳过仍使用原 `indexedParentSet`（保留占位符父目录语义）。`internal/library/scan/walker.go` 的 `retainSkippedDirectories` 改为每 100 个目录一批、每批一条 OR 条件 UPDATE（`retainBatchSize`），避免逐目录一条 UPDATE。
  - 测试：新增 `internal/database/file_indexes_test.go`（DROP 索引模拟旧库、重开后断言索引存在，`parent_id` 查询命中 `file_account_id_root_id_parent_id_is_folder`，且 `GROUP BY parent_id` 无临时 B-Tree）；`internal/library/scan/catalog_test.go` 覆盖直接子文件、嵌套路径、占位符不算文件、跨账号/根目录与本轮已写入文件计入；`internal/library/scan/indexed_parents_test.go` 覆盖占位符父目录计入增量跳过，新增 `TestRetainSkippedDirectoriesCoversEveryBatch`（101 个目录跨批次、中间/末尾目录、嵌套路径与占位符命中、无关文件保留）。`go test ./internal/database/ ./internal/library/... -count=1`、`go vet ./internal/library/scan ./internal/database ./internal/ent/...`、`go build ./cmd/... ./internal/...` 通过。
  - 遗留：`catalogIndex` 每次目录扫描会一次性载入该源全部非文件夹路径，内存为 O(文件数)，数万文件可接受；`retainSkippedDirectories` 的 path 前缀分支仍无法走索引，仅通过批量化把全表过滤次数降到约 1/100，且批量 UPDATE 仍共用一个事务，只减少语句数、不缩短锁持有时间；索引快照在扫描开始时载入，扫描期间由其他写入产生的新文件要到下一次扫描才计入；路径前缀判断由 SQLite `LIKE` 改为 Go `HasPrefix`（大小写敏感），依赖网盘返回路径大小写稳定。

- [x] **PERF-02｜P1｜演员富化每轮全量加载未富化 profile，再在内存截批**
  - 位置：`internal/actors/enrich.go:265-276, 289-320`、`internal/app/app.go:375, 380`
  - 问题：`pendingProfileIDs` 查询 `EnrichedAtIsNil` 后直接 `.All(ctx)`，无 `Limit`；取回全部行后在内存过滤、排序、轮转，只用 `enrichBatchSize` 条。两个 2 分钟周期任务（EnrichPending / EnrichSlowProviders）各执行一次。`followingActorIDs` 用 `actor.SourceIDIn(...)` 无法命中 `(provider, source_id)` 唯一索引。
  - 影响：演员上万时每 2 分钟两次全量 profile 读取加 actors 全表扫描，内存与 SQLite 读放大随数据线性增长。
  - 建议：富化状态落字段/队列，`Limit(batch)` + keyset 分页；following 改 `(provider, source_id)` 成对 IN 或按 provider 分组查询。
  - 修复：`pendingProfileIDs` 把「仍缺本队列 provider」与「所有启用 provider 已咨询、只差完成标记」两个条件下推到 SQL（`enriched_providers` 逗号列表按 EQ/前缀/中段/后缀四种位置精确匹配，避免 provider 名互为子串时误判），过滤、排序与 `Limit(enrichBatchSize)` 全部在 SQL 完成；轮转状态改为「阶段 `enrichRest` + 上一轮最后服务的 profile id」，队列按「followed 升序、其余升序」循环，每轮取「当前阶段 > cursor、另一阶段从头、当前阶段 ≤ cursor」三个互斥片段，保持 followed 全局优先、每轮满 20 且失败项每周期重试一次，不再 `.All` 全量加载与内存排序（`internal/actors/enrich.go`）。`followingActorIDs` 将 `fanza_id`/`javdb_id` 改为 `(provider, source_id)` 成对条件，legacy `target_id` 仅在不是既有 profile 时走任意 provider 回退查询，成对条件可命中 `(provider, source_id)` 唯一索引（`EXPLAIN QUERY PLAN` 为 MULTI-INDEX OR + 两次 `COVERING INDEX actor_provider_source_id (provider=? AND source_id=?)`）（`internal/actors/catalog.go`）；同步 `enrichCursor`/`enrichRest` 注释（`internal/actors/service.go`），删除不再使用的 `consultedAll`。新增 `TestPendingProfileIDsSkipsOtherQueueProviders` 覆盖跨队列归属、`TestPendingProfileIDsFollowedDoesNotRepeat` 覆盖 followed 不重复投喂且批次不缩水；既有 `TestPendingProfileIDsFollowsFirstAndCapsBatch`、`TestPendingProfileIDsRotatesQueue`、`TestPendingProfileIDsRequiresMovieActors`、`TestEnrichPendingCompletesProfilesWhenTheirProviderIsDisabled`、`TestCatalogFollowingResolvesLegacySubscriptions`、`TestCatalogFollowingPrefersProfileTargetOverSourceCollision` 等通过；`go build ./...`、`go vet ./internal/actors/`、`go test ./internal/actors/ ./internal/app/ -count=1` 通过。只读子代理 review 发现 1 个 medium：初版 followed 子查询与普通窗口共用游标，会每轮重复投喂 followed、批次可能不足 20、游标推进变慢；已改为上述三段式循环队列并补回归测试，其余谓词等价性、following 解析优先级与去重、Go 细节均未发现问题。遗留：①`enriched_providers` 无索引，SQLite 仍按 id 范围扫描 actor_profiles 过滤，但不再回传/排序全量行；极端「本队列零候选」时每轮仍会扫完候选区间（仅引擎内过滤）。②`followed` 以 `id IN (...)` 传入，订阅规模极大时绑定参数增多，常规规模无影响。

- [x] **PERF-03｜P2｜ActorImage 无任何索引，ActorAlias 前缀不含 profile**
  - 位置：`internal/actors/images.go:47, 197, 313, 330, 420`、`internal/ent/schema/actorimage.go`
  - 问题：`actor_images` 无索引；`actor_aliases` 仅有 `(normalized, actor_profile)` 复合唯一索引，前缀不含 `actor_profile`；按 `actor_profile_id` 的查询全部全表扫描。
  - 影响：演员详情、头像抓取、图集持久化随演员与图片数线性恶化。
  - 建议：ActorImage 增加 `(actor_profile_id)` 或 `(actor_profile_id, kind/position)` 索引；ActorAlias 增加 `(actor_profile)` 单列索引。
  - 修复：为 `actor_images` 增加 profile 单列索引 `actorimage_actor_profile_images`（`internal/ent/schema/actorimage.go` 新增 `Indexes()`，`index.Edges("actor")`），`actor_alias` 保留原 `(normalized, actor_profile_aliases)` 唯一索引并新增 `actoralias_actor_profile_aliases`（`internal/ent/schema/actoralias.go`）；手工同步 `internal/ent/migrate/schema.go`（FK 列序号 8/5，命名与既有 `actor_actor_profile` 同规则，可由 ent v0.14.6 生成器复现）。未采用建议的 `(actor_profile_id, position)` 复合索引：ent v0.14.6 的 AddIndex 固定先 Fields 后 Edges 列，无法表达 actor 前缀在前的顺序，而 `(position, actor_profile)` 无法服务 profile 过滤；单列索引已覆盖 `internal/actors/images.go` 全部 `HasActorWith(profileID)`（可选 provider/role、Count）及 `identity_link.go`/`reconcile.go` 的 `HasActorWith`/`IDIn` 查询，单演员图片集小，`ORDER BY position` 在内存完成。旧库启动 `client.Schema.Create` 时自动补建。新增 `internal/database/actor_profile_indexes_test.go`：DROP 两索引模拟旧库、重开后断言 `pragma_index_list` 存在，且 `WHERE actor_profile_images = ?` / `WHERE actor_profile_aliases = ?` 的计划为 `SEARCH ... USING [COVERING] INDEX` 命中新索引（排除整索引 SCAN 假阳性；alias 等值查询无法使用 normalized 前缀的唯一索引）。`go build ./...`、`go test ./internal/database/ ./internal/actors/ ./internal/emby/ -count=1` 通过，新测试 `-count=10` 稳定；只读子代理 review 无 high/medium 问题，按 low 建议强化了计划断言。遗留：①图片/别名写入增加索引维护成本，属预期权衡；②provider/role 过滤未建复合索引，单演员行数小、收益可忽略。

- [x] **PERF-04｜P2｜actor.name 无索引，演员筛选与 Emby 同步全表扫描**
  - 位置：`internal/library/library.go:874`、`internal/emby/actors.go:232, 325`、`internal/ent/schema/actor.go`
  - 问题：演员筛选 `NameIn(names...)`、Emby 同步 `NameEQ`/`AvatarNEQ` 均无可用索引。
  - 影响：每次带演员筛选的列表、演员详情、Emby 同步都扫 actors 全表，演员越多越慢。
  - 建议：为 name 建索引（大小写不敏感则统一归一化列），或改走 profile/match_key 关联。
  - 修复：为 `actors.name` 增加非唯一索引 `actor_name`（`internal/ent/schema/actor.go` 的 `index.Fields("name")`；手工同步 `internal/ent/migrate/schema.go`，命名与顺序可由 ent v0.14.6 生成器复现；非唯一符合同名跨 provider 多行的数据语义）。受益路径（review 实测计划）：①列表演员筛选 `actor.NameIn(names...)`（`internal/library/library.go:876`）变为 `SEARCH actors USING COVERING INDEX actor_name (name=?)`；②推荐流 `actorPredicate` 的 `actor.NameEQ(...)` 与 `(provider, source_id)` 组成的 OR（`internal/catalogue/recommend.go:175-187`）规划为 MULTI-INDEX OR，三个分支分别命中 `actor_provider_source_id` 唯一索引、`actor_name`、`actor_actor_profile` 索引，无需复合索引。旧库在启动 `client.Schema.Create` 时自动补建索引。Emby 同步现状已无按人名的逐次查询（`loadCatalog` 一次全量快照 + map 查询，索引无法加速全量读取），仅修正其声称“actor names are not indexed”的过时注释，逻辑未动。新增 `internal/database/actor_name_indexes_test.go`：DROP INDEX 模拟旧库、重开后断言索引存在且 `WHERE name IN (?, ?)` 的计划命中 `actor_name`（复用既有 `queryPlan` helper）。`go test ./internal/database/ ./internal/library/... ./internal/catalogue/ ./internal/emby/ -count=1`、`go vet`、`go build ./...` 通过，`gofmt -l` 无输出；review 在空表/2 万行、有/无 ANALYZE 下计划一致，测试重复 10 次无抖动。只读子代理 review 未发现问题（生成一致性、OR 形态、非唯一语义、自动迁移、测试稳定性均确认）。遗留：①`FilterOptions` 的 `DISTINCT name ORDER BY name` 由 join 驱动，规划器仍扫 actors + 临时 B-Tree，不选 `actor_name`（该结果有 10 分钟缓存，复合索引也无法改变该形态，未扩大改动）；②Emby 头像同步的 `loadCatalog` 仍为一次全表读取（收益来自“每次同步一次查询”而非索引）；③索引给每次 actor 写入增加维护成本，属预期权衡。

- [x] **PERF-05｜P2｜任务列表对全部 scan 任务 payload 做 json_each，且 scan 任务永不清理**
  - 位置：`internal/library/workflow.go:46-51`、`internal/maintenance/service.go:154-159`
  - 问题：`ListTasks` 每次都执行 `EXISTS (SELECT 1 FROM json_each('$.reused_tasks') refs JOIN tasks ...)`；`PruneTasks` 只清理 `KindScrape` 的 done/failed，scan 任务历史无界增长。
  - 影响：任务面板每次快照成本随历史线性上升，JSON 展开无法走索引。
  - 建议：为 scan 任务定义保留/归档策略；把 reused_tasks 引用关系落到独立表或列。
  - 修复：两部分。①`ListTasks` 的“被复用活跃子任务所属 scan”查询增加 `status IN (done, failed)` 限定：queued/running 的 scan 已由前一条 active 查询（含按 `scan_task_id` 解析出的父 scan）覆盖，只有已结束的 scan 才需要通过 `json_each` 解析 payload；运行中（payload 可能因批量复用而很大、又被频繁改写）的任务不再在每次快照被解析，列表结果无可见变化。②`PruneTasks` 拆出通用 `pruneTasks(ctx, cutoff, scope)` 批删助手（每批 500，删除时重复同一 scope 与 cutoff 复查），原 scrape 规则不变，新增清理 `done` 的 scan 任务，保留：被任一 `offline_downloads.scan_task_id` 引用的 scan（离线投影对缺失 scan 会硬报错）、仍有 queued/running/failed 刮削子任务以其为 `scan_task_id` 的 scan（近期 failed 子任务在 scrape 清理中保留，因而父行保留；超期 failed 子任务先被第一趟删除，父行同一轮可删，首趟出错则 scan 趟不执行）、以及所有 failed scan（重试与待清理导出）。保留条件用两个非相关 `NOT IN` 子查询（`COALESCE(json_extract(payload,'$.scan_task_id'),0)` 防止 NULL 使 NOT IN 失效；消除逐候选全扫，review 实测 5 万 tasks + 2 万 downloads/500 候选从约 2.0s 降至 0.0035s），离线引用子查询一次物化；同一 scope 谓词在 DELETE 中重复使用。修改文件：`internal/library/workflow.go`、`internal/maintenance/service.go`；测试：`internal/maintenance/service_test.go` 原测试改名并覆盖 done 无引用 scan 删除、offline 引用保留、queued 子任务保留、近期 failed 子任务保留、failed/running scan 保留、done 子任务不保护父行，新增 `TestPruneTasksBatchesOldScans`（505 条跨批）。`go test ./internal/maintenance/ ./internal/library/... -count=1`、`go vet`、`go build ./...` 通过，`gofmt -l` 无输出。只读子代理 review：首轮指出 failed 子任务孤儿与 NOT EXISTS 逐行全扫（均已修复），复核确认 NOT IN 语义、子查询物化性能、COALESCE 必要性、failed 保护与测试覆盖成立。遗留：①未把 scan 自身 payload 的 `reused_tasks` 引用纳入保留条件：被复用子任务的数据由子任务本身及其 owner scan 保留，无数据错误；但若 done 复用方已超 30 天、owner 不在最近 20 条且没有活跃/失败子任务把 owner 带出，会失去 UI 上的一处重试入口（仅入口，且需扫描活动稀少才出现）；②“选择与删除之间状态变化”的竞态靠 DELETE 重复 scope 谓词兜底，无注入钩子难以单测；③保留条件依赖 `task_scan_workflow` 表达式索引的覆盖扫描（再按 type/status 过滤），未新增 `offline_downloads(scan_task_id)` 索引；每日一次运行且子查询已物化，未扩大改动；④scan 清理未处理 `scan_checkpoints` 之外的其它历史（依赖外键级联，已完成 scan 通常已无 checkpoint）。

- [x] **PERF-06｜P2｜列表计数/筛选项缓存共用任务版本，任务进度使缓存不断失效**
  - 位置：`internal/library/library.go:544-549, 952-981`、`internal/tasks/bus.go:139-153`
  - 问题：列表计数与 `FilterOptions` 缓存的版本取全局 `tasks.Version()`，任何任务进度通知都递增版本。
  - 影响：扫描/刮削期间每次进度更新都会使 1 分钟计数缓存和 10 分钟筛选项缓存立即失效，持续重算 COUNT。
  - 建议：拆分任务版本与库版本，仅在扫描完成/影片写入时递增库版本；缓存键使用库代次。
  - 修复：`listingVersion()` 由 `s.tasks.Version()`（任何 UI 通知包括任务进度都递增）改为 `s.tasks.Revisions().Library`——bus 里本就存在、仅 `NotifyLibraryChanged` 递增的库修订号，因此计数缓存（`listingCountEntry.version`）与 `FilterOptions` 缓存（`filterOptionsEntry.version`）只在已提交的库数据变化时失效，任务进度/暂停/检查点等 `NotifyUI` 不再击穿；singleflight 的 flightKey 仍携带该版本号，语义自洽（进程重启后内存缓存与修订号同时归零，无跨重启一致性问题）。为使“库写入必递增 Library”成立，补齐两处原先依赖全局版本兜底的路径：①本地扫描器没有 task bus，`scanLocal` 在启动本地扫描前注册 `defer s.tasks.NotifyLibraryChanged()`，覆盖成功、部分批次已提交后失败、`applyLocalMetadataMode` 失败等所有已提交写入（`library.Finished` 对本地扫描另返回 ChangeLibrary，重复一次无害）；②云目录扫描 `catalogFolder` 创建 Movie + 文件夹占位后，在提交闭包内调用 `r.notifyAfterCommit(tx, tasks.ChangeLibrary, false)`，回滚不误发、占位已存在时仅多一次失效。修改文件：`internal/library/library.go`（版本来源、两处注释、TTL 常量注释）、`internal/library/local.go`、`internal/library/scan/catalog.go`；测试：`internal/library/library_test.go` 两个缓存测试改名并新增断言——`NotifyUI()` 后仍返回缓存值、`NotifyLibraryChanged()` 后立即重算；`internal/library/scan_catalog_test.go` 在 `TestCatalogScanDefersMovieFolderContents` 断言占位提交后 `Revisions().Library == 1`。`go test ./internal/library/... -count=1`（library/scan/scrape 全过）、`go vet ./internal/library/...`、`go build ./...` 通过，`gofmt -l` 无输出。只读子代理 review：首轮发现 catalogFolder 漏发库变更（已修复），复核确认 OnCommit 回滚不误发、existed 时多一次失效无害、测试断言可靠。遗留：①`RescrapeFailed` 若中途某页失败，已提交页的 failed→pending 状态不发布任何通知，缓存最多滞后 TTL（计数 1 分钟、PendingCount 30 秒；筛选项不受影响）——该路径在新旧实现下自身都不通知，非本次回归，未扩大改动；②`FilterOptions` 在耗时加载期间若库版本推进，会以旧版本写回缓存，效果仅是下次请求多一次重载，不会持续返回新数据；③云目录扫描每次遇到已存在占位但无真实文件的文件夹都会发一次库变更通知，属扫描级失效，可接受。

- [x] **PERF-07｜P2｜清理失效本地文件先全量加载再串行 os.Stat**
  - 位置：`internal/library/scan/local.go:209-221`
  - 问题：`Select(ID, Path).All(ctx)` 加载该账户/根下全部本地文件记录，再逐条 `os.Stat`。
  - 影响：大库每次扫描产生 F 次串行磁盘 syscall，机械盘/网络盘上线性放大，峰值持有全部路径。
  - 建议：分批 + 并发受限的 Stat（errgroup 加信号量），或直接用目录遍历结果做集合差。
  - 修复：`removeStaleLocalFiles` 改为按主键游标分批处理：每批 `Where(indexed, file.IDGT(afterID)).Order(ent.Asc(file.FieldID)).Limit(staleFileBatchSize=256)` 只取 `ID/Path`，批内最多 `staleStatWorkers=8` 个 goroutine 并发 `os.Stat`，用容量 8 的信号量限流并由 `sync.WaitGroup` 汇总，结果写入按批内下标预分配的 `absent` 切片后回填 `missing`；不满一批即结束，避免小库多一次空查询（既有查询计数测试 `fileQueries == 7` 保持通过），恰好整数倍时由空结果 break 收尾。删除判定与旧实现逐条件一致：仅 `os.IsNotExist` 或 stat 成功且为目录才删除，其它 stat 错误保留文件；`mediaSeen==0` 守卫、单条 `ent.WithTx` 删除事务、错误文案与删除集均未变。修改文件：`internal/library/scan/local.go`；`internal/library/scan/local_batch_test.go` 新增表驱动 `TestRemoveStaleLocalFilesChecksEveryBatch`（256 行整数倍、515 行跨三批；每例首尾各保留真实文件，缺失行应全部删除、保留行不可误删）。`go test ./internal/library/scan/ -count=1`、`go vet ./internal/library/scan/`、`go build ./...` 通过，`gofmt -l` 无输出。只读子代理 review 未发现高/中危问题（确认游标不漏不重、闭包与下标写入无竞态、信号量跨批不超 8、删除语义逐条件一致、小库查询次数不变）。遗留：①分批查询不再是单一快照，若扫描期间另一写者删除 ID 靠前的行导致某批不足 256，`!fullBatch` 会提前结束并跳过其后仍存在的行；只会漏清理到下次扫描，不会误删（被 stat 到的行判定未变，`mediaSeen` 守卫仍在）；②`ctx.Err()` 只在每批 Wait 后检查，慢盘取消最多延迟一批（≤256 次 stat / 8 并发）的时长，且取消但无缺失行时现在返回取消错误（旧实现返回 nil 成功）；③`missing` 仍全量累积并一次性传入 `IDIn`，与旧实现相同，未扩大范围。

- [x] **PERF-08｜P2｜SubtitleCat 串行抓取最多 5 个详情页，最坏约 75 秒**
  - 位置：`internal/subtitle/subtitlecat.go:60-74`
  - 问题：搜索页取最多 5 条后串行请求详情页，客户端超时 15s。
  - 影响：最坏约 75s 才返回字幕结果，长时间占用连接，并发时放大。
  - 建议：限制详情探测数或并发抓取并设总超时，先按标题/番号匹配再取详情。
  - 修复：`Search` 中最多 5 个详情页由串行 `Get` 改为 `sync.WaitGroup.Go` 并发抓取，结果写入按搜索页下标预分配的 `results` 切片（各 goroutine 只写自己的下标），`wg.Wait()` 后按 `entries` 顺序聚合，候选顺序与搜索页一致；最坏耗时从约 5×15s 降为约 1×15s。单个详情页请求失败或非 200 时仍跳过，与旧的 `continue` 一致，短路求值也避免 err 非 nil 时解引用 resp；`Wait` 后若 `ctx.Err()` 非 nil 则返回已聚合候选与该错误，下游 `finder` 按既有策略记 warning 并保留部分结果。核查：`go.mod` 为 go 1.27（每迭代变量），闭包捕获 `i`/`entry` 安全；`netx.NewRestyClient` 返回共享 `*resty.Client`，`R()` 每次新建请求、底层为克隆的 `http.Transport`，并发安全；`wg` 为局部变量且以指针方法调用，未被复制。修改文件：`internal/subtitle/subtitlecat.go`；新增 `internal/subtitle/subtitlecat_test.go`（httptest：3 个详情链接，barrier 要求 3 个请求同时在场才放行、1 秒内未齐即判定串行；2 号返回 502 验证失败页不隐藏其它候选；1 号延迟 50ms 完成，使完成顺序与搜索顺序相反，验证按索引而非完成顺序聚合）。`go test ./internal/subtitle/ -count=1`、`go vet ./internal/subtitle/`、`go build ./...` 通过，`gofmt -l` 无输出。只读子代理 review 未发现高/中严重度缺陷（确认闭包捕获、results 下标写入、resty 并发、WaitGroup.Go 用法、单页失败跳过与结果顺序均正确）。遗留：①取消检查从“每轮循环前”改为“Wait 后统一检查”：若取消恰好发生在所有详情页成功之后，会比串行版多返回一次取消错误，下游 `finder` 仅记 warning 且仍保留候选，无用户可见影响；②未额外设置详情阶段总超时——详情阶段是一批并发请求，已由每个请求 15s 客户端超时约束，再加总超时属于过度设计；③ctx 取消分支未单独加测试（需在详情请求进行中精确取消，成本高于收益，该分支仅返回部分结果与错误）。

- [x] **PERF-09｜P2｜播放列表/刮削对每个目录串行执行远端列举**
  - 位置：`internal/playback/files.go:105-127`、`internal/library/scrape/scrape.go:361-377`
  - 问题：循环内逐个远端调用，未并发。
  - 影响：延迟 = 目录数 × 单次远端 RTT，云盘限速时明显。
  - 建议：并发受限并行列举（3-5 并发），或先列父目录再本地分组。
  - 修复：两处改为 `errgroup.WithContext` + `SetLimit(4)` 的有界并发。刮削 `movieDirectories`（`directoryListWorkers=4`）：每个影片目录的 `loadDirectoryEntries` 及“缓存不完整时 refresh 一次”两阶段逻辑在各自 goroutine 内完成，按目录下标写回 `MovieDirectory.Files`；目录 ID 由 ParentID 分组保证唯一，dirCache 仍由 `dirMu` 保护。播放 `playback.resolveMovieFolders`（`folderResolveWorkers=4`）：每个文件夹占位符的 `OpenFileSource` + `ResolveFolder` 并发执行，结果按原记录下标收集后按顺序拼接；无文件夹时仍原样返回，存在文件夹时仍只返回解析文件。底层核查：`accountSession` 构造后字段只读，`readAccount`/`checkSource` 只读受 `d.mu` 保护的版本表，token 刷新经 singleflight；`pan.Client` 每请求新建 request，transport 节流有同步保护；`ResolveFolder` 写事务经 `drive.commit` 全局锁串行化，SQLite 为 WAL + busy_timeout(5s) + `_txlock=immediate`，取消时事务整体回滚；errgroup 返回首个错误并取消其余请求。修改文件：`internal/library/scrape/scrape.go`、`internal/playback/files.go`；新增 `internal/library/scrape/directories_test.go`（两目录各自写入正确文件、List 两次）。`go test ./internal/library/scrape/ ./internal/playback/ -count=1`、`go vet ./internal/library/scrape/ ./internal/playback/`、`go build ./...` 通过，`gofmt -l` 无输出。只读子代理 review 未发现真实缺陷（逐项核对结果下标写入、dirCache 锁、Session/pan.Client 并发、ResolveFolder 事务串行与取消回滚、顺序与错误语义）。遗留：①多错误时返回最先完成的失败（旧实现按记录顺序返回第一个），且同一次调用中其它文件夹可能已完成解析并提交；两者均幂等自愈，仅影响错误文案与已提交集合；②`resolveMovieFolders` 未新增直接单测——`Service.drive` 为具体 `*drive.Drive`，构造 fake session 需完整 account/provider 脚手架，超出本次最小改动，现有播放路径测试通过且并发逻辑经 review 核对；③上游 transport 为 2 并发 + 500ms 间隔的全局节流，4 并发不会提高请求速率，只重叠 RTT；④`movieDirectories` 中先解析文件夹占位符的循环仍串行（本项位置与建议只涉及目录列举循环，未扩大范围）。

- [x] **PERF-10｜P2｜indexedParentSet 全量读取 parent_id 后在 Go 内去重**
  - 位置：`internal/library/scan/walker.go:280-298`
  - 问题：`Select(file.FieldParentID).All(ctx)` 无 DISTINCT/Limit，每次增量扫描两条路径都全量读取。
  - 影响：不必要的传输与内存开销，随文件数增长。
  - 建议：`SELECT DISTINCT parent_id`（GroupBy 或原生 SQL），或只查本次需要判断的目录集合。
  - 修复：`indexedParentSet` 改为 `query.GroupBy(file.FieldParentID).Scan(ctx, &ids)`，由 SQLite 输出去重后的 `parent_id`（`SELECT parent_id ... GROUP BY parent_id`），Go 侧只建集合，不再把每个文件的整行记录搬进内存再丢；account/root 作用域、resume 时 `scan_id` 排除、空 `parent_id` 过滤均保持不变。两条增量扫描路径（`catalog` 与 `walk`）共用该函数，均受益；集合仍只加载一次，调用点只做键存在性判断。新增 `internal/library/scan/indexed_parents_test.go` 直接覆盖重复 parent、当前 scan、其他 root、其他 account 与空 parent。修改文件：`internal/library/scan/walker.go`、新增测试文件。`go test ./internal/library/scan/ -count=1`、`go vet ./internal/library/scan/`、`go build ./...` 通过，`gofmt -l` 无输出。只读子代理 review 未发现正确性缺陷（确认 ent `GroupBy(...).Scan(&[]string)` 生成 GROUP BY 且零行时正常、非空字段无 NULL 风险、调用点不依赖顺序或重复）。遗留：①现有 `(account_id, root_id, scan_id)` 索引可服务 WHERE 过滤，但 `parent_id` 分组仍需临时 B-tree；该查询每次增量扫描只执行一次，影响可忽略，若将来 profile 显示热点可评估 `(account_id, root_id, parent_id, scan_id)` 覆盖索引，但会为每次文件写入增加索引维护成本，本次未做；②返回行数从“文件数”降为“不同父目录数”，但集合仍要求一次加载全部父目录 ID（跳过判断可能命中任意已发现目录），未改为按需查询。

- [x] **PERF-11｜P3｜浏览满页时同步请求下一页仅为判断 HasMore**
  - 位置：`internal/catalogue/service.go:212-229`
  - 问题：当前页满时 `nextOptions.Page++` 再 `Browse` 一次。
  - 影响：每次满页浏览多一次上游请求与 rate limiter 延迟，首屏变慢。
  - 建议：优先使用上游总数/下一页标记；或由前端按游标触发下一页，不阻塞当前页。
  - 修复：`BrowsePage` 不再在满页时同步请求下一页，直接返回 `HasMore: options.Limit > 0 && len(movies) == options.Limit`。依据：仓库消费的 JavDB 浏览响应（`wireMoviesData`）只含 `movies`，无总数/下一页标记，精确判定只能多打一次上游；删除探针后完整翻页的总上游调用数不增反减，满页响应不再多付一次 RTT + rate limiter 等待。修改文件：`internal/catalogue/service.go`、`internal/catalogue/types.go`、`internal/catalogue/catalogue_test.go`；测试 `TestServiceBrowsePageReportsHasMoreFromFullPage` 覆盖满页不探测（严格断言仅 1 次调用）、恰为末页的满页仍为 true、空页 false、不满页 false。`go test ./internal/catalogue/ ./internal/api/ -count=1`、`go vet ./internal/catalogue/ ./internal/api/`、`go build ./...` 通过，`gofmt -l` 无输出。只读子代理 review 未发现契约破坏（唯一生产消费方 `internal/api/discover.go`，前端仅用 `has_more` 控制“下一页”按钮）；并确认仓库内无未解析的总数/下一页字段。遗留/取舍：①总数恰为页大小整数倍时，“下一页”会落到一个空页——前端对 page>1 空页只渲染空白网格与可用“上一页”的分页，无“暂无内容”提示，属轻微 UX 粗糙（修复需调整前端空态与分页组合，超出本项范围，未做；不能简单复用 page 1 的空态分支，否则分页会一起消失）；②删除的探针原本顺带预热下一页的 1 分钟列表缓存，现在下一页在用户点击时才实时请求（总调用数不增）；③`options.Limit > 0` 保护在真实链路不可达（`javdb.Browse` 已先拒绝非正数），保留为契约自证。

- [x] **PERF-12｜P3｜MetadataCache 过期行无清理路径（待确认）**
  - 位置：`internal/metadata/service.go:459-462`、`internal/ent/schema/metadatacache.go`
  - 问题：写入只 upsert 并设 `expires_at`；本次范围内未发现按 `expires_at` 删除的路径，也无该列索引。
  - 影响：缓存表随抓取过的番号单调增长，磁盘持续膨胀。
  - 建议：增加按 `expires_at` 的定期清理，或限制表大小并建索引。
  - 修复：`metadata_caches` 新增 `expires_at` 普通索引；`internal/maintenance` 新增 `PruneExpiredMetadataCache(ctx, now)`：每批按 `expires_at` 升序选 500 个已过期 ID（走覆盖索引），再按 ID + 重复过期条件删除，累计实际删除数，短批/空批/ctx 取消即停；删除条件重复校验，选行后被刷新延期的行会保留。`internal/app/app.go` 新增每日周期任务（24h，启动即跑一次）并在删除数 >0 时记日志。ent 重新生成仅新增 `metadatacache_expires_at` 索引；`Schema.Create` 会在旧库启动时自动补建。修改文件：`internal/ent/schema/metadatacache.go`、`internal/ent/migrate/schema.go`（生成）、`internal/maintenance/service.go`、`internal/maintenance/service_test.go`、`internal/app/app.go`；新增 `internal/database/metadata_cache_indexes_test.go`。测试：过期行删除/未过期保留/二次幂等、501 行跨批清理、旧库重开后索引补建且清理查询计划使用该索引。`go test ./internal/database/ ./internal/maintenance/ ./internal/app/ ./internal/metadata/ -count=1`、`go vet ./internal/database/ ./internal/maintenance/ ./internal/app/`、`go build ./...` 通过，`gofmt -l` 无输出。只读子代理 review 发现的“`ORDER BY id` 使 SQLite 放弃 `expires_at` 索引、退回全表扫描”已修正为按 `expires_at` 排序，并补查询计划回归测试。遗留：①截止时间在选行前捕获，`expires_at` 恰等于该时刻的行留到下一轮（对读者已是过期，无正确性影响）；②清理周期 24h，两次清理之间过期行仍占用空间（为旧行为设定了上限）；③`prefetchLayer` 仍按 code 批量读取包含已过期行，仅由读取侧过期判断过滤，未改动（清理后规模受控）；④索引使每次缓存 upsert 多维护一项，首次升级启动建索引有一次写锁成本（Atlas 直接 `CREATE INDEX`，不重建表）。

- [x] **PERF-13｜P3｜缩略图清扫在请求 goroutine 内同步执行**
  - 位置：`internal/image/cache.go:289-293`、`internal/image/maintenance.go:79-153`
  - 问题：触发清扫条件时在请求路径同步 `ReadDir` + 逐文件 `Info()`。
  - 影响：缩略图多时偶发数百毫秒请求阻塞。
  - 建议：清扫移到后台 goroutine/定时任务，请求内只做标记或分片异步清理。
  - 修复：`storeThumbnail` 请求路径只写缩略图缓存，不再触发清扫；删除 `Cache` 的 `sweepMu`/`sweptAt` 节流状态与 `sweepThumbnails`，新增 `Cache.SweepThumbnails(ctx)`（固定 7 天 TTL、512MiB 上限）并导出 `ThumbnailSweepInterval`；`pruneThumbnails` 改为接收 ctx，在入口、逐目录项与逐个淘汰候选处检查取消。`maintenance.Service.SweepThumbnails` 转发缓存清扫，`internal/app/app.go` 新增 `tasks.RunPeriodic(..., "sweep thumbnail cache", ...)` worker：启动即扫一次、之后每小时一次，异步执行不阻塞启动。修改文件：`internal/image/cache.go`、`internal/image/maintenance.go`、`internal/image/maintenance_test.go`、`internal/maintenance/service.go`、`internal/app/app.go`；测试：`TestCacheThumbnailSweepExpiresOldEntries` 改为经导出入口验证过期清理与新文件保留，新增 `TestCacheThumbnailSweepHonorsCancellation`（取消返回 `context.Canceled` 且不删文件），`TestCacheThumbnailSweepEnforcesSizeCap` 适配新签名。`go test ./internal/image/ ./internal/maintenance/ ./internal/app/ -count=1`、`go vet ./internal/image/ ./internal/maintenance/ ./internal/app/`、`go build ./...` 通过，`gofmt -l` 无输出。只读子代理 review 未发现真实缺陷（确认请求路径无目录扫描、无旧 API 残留、并发写与清扫安全、所有会写缩略图的进程都运行清扫 worker；其指出的测试重复已合并）。遗留：①清扫失败后不再像旧实现那样“下一次写入立即重试”，改为等下一小时周期（尽力而为的回收任务，可接受）；②清扫只在应用 `Run` 的 worker 中运行，若未来新增不经 HTTP 服务的缩略图写入路径需自行调用 `SweepThumbnails`；③清理按写入 mtime 计算 7 天 TTL（既有策略不变），长期高频读取但从不重写的缩略图仍会过期后重取；④启动时首次扫描在后台 goroutine 执行，与启动期请求并发（仅删除过期/超限最旧文件，最坏导致一次缓存未命中重取）。

- [ ] **PERF-14｜P3｜本地海报整文件读入，解码前无字节/尺寸上限**
  - 位置：`internal/library/scan/local_ingest.go:190-215`、`internal/image/cache.go:103-117`
  - 问题：`os.ReadFile` 后直接交 `images.Restore`，无 `LimitReader` 或 `DecodeConfig` 预检。
  - 影响：异常大图导致瞬时高内存，批量导入时叠加。
  - 建议：解码前 `DecodeConfig` 检查尺寸并限制字节数（如 32MB/80MP），超限跳过并记录。

- [x] **PERF-15｜P3｜封面候选逐个下载完整图片后才判断尺寸**
  - 位置：`internal/library/scrape/artwork.go:101-161`
  - 问题：`selectCover` 循环内完整下载并解码直到找到优先尺寸。
  - 影响：候选多且尺寸不符时多次完整下载/解码，刮削延迟与带宽放大。
  - 建议：先流式读取头部 `DecodeConfig` 判断尺寸，命中后再下载完整图；限制候选数。
  - 修复：metadata 层新增可选 `HeaderSource` 能力（`MediaHeader(ctx, url) (domain.Media, bool, error)`），`metadata.Service.ImageHeader` 对支持前缀的源做 256KB `Range: bytes=0-262143` 读取，`complete` 按 200 的 EOF 或 206 的 `Content-Range` 总大小判断；探测失败（非 404、非参数错误、未取消）回退完整 `Image`，兼容拒绝 Range 的 CDN；不支持该能力的源直接完整下载并标记完整。`providers.client` 统一实现：复用 `Media` 的 URL/主机校验与 UA/Referer/Cookie，只追加 Range；404→`metadata.ErrNotFound`，其余非 2xx 走源级冷却；嵌入 client 的源自动获得，Avwho/CodeAV/JavBus/R18 显式转发，JavDB/freejavbt 保持完整下载回退。scrape 的 `selectCover` 改为先取前缀 `DecodeConfig` 评分，只有值得完整解码（prefer）且不完整的候选才下载完整图；前缀不足以解码时回退完整下载，避免误拒可用候选；EXIF 两段评分与早停逻辑不变。修改文件：`internal/metadata/service.go`、`internal/metadata/providers/{http,avwho,codeav,javbus,r18}.go`、`internal/library/scrape/artwork.go`；测试：`internal/metadata/service_test.go`（前缀源、无能力源回退、探测失败回退、404 不重复下载）、`internal/metadata/providers/http_test.go`（Range 前缀与完整性、小图、206 截断/完整、404）、`internal/library/scrape/artwork_selection_test.go`（被拒候选不完整下载、完整前缀不二次下载、头部过短回退）。`go test ./internal/metadata/... ./internal/library/scrape/ -count=1`、`go vet ./internal/metadata/... ./internal/library/scrape/`、`go build ./...` 通过，`gofmt -l` 无输出。遗留：未加候选数硬上限——探测后每个被拒候选成本很小，且早停会在找到足够大的候选后结束本类遍历，硬上限可能误丢更优的后置海报；JavDB/freejavbt 仍完整下载（回退路径）；超过 256KB 的图片头（超大 EXIF）会回退完整下载，仅多一次前缀请求；206 缺少可解析 `Content-Range` 时按不完整处理（最坏多一次完整下载）。只读子代理 review 未发现阻断/高危问题，其提出的探测失败回退、短 206 误判完整、测试数据竞争与 206/回退用例缺口均已修复/补充。

- [x] **PERF-16｜P3｜Emby 头像同步串行且固定 sleep 200ms**
  - 位置：`internal/emby/actors.go:159-200`
  - 问题：每个 person 串行 `hasValidAvatar` + `findAvatar`，每次之间固定 `time.Sleep(200ms)`；`profileOf` 还按未索引的 `NameEQ` 查库。
  - 影响：N 个演员至少 N×200ms 加网络 RTT，同步持续数分钟。
  - 建议：并发受限批处理，用限速器替代固定 sleep，并一次性批量查询演员。
  - 修复：新增 `actorCatalog`，每轮 run 开始时用两条批量查询（Actor 含 profile 边、ActorProfile 含别名，均只 Select 需要字段并按 ID 升序）一次性建立 profile/别名/头像映射，替代逐人未索引的 `Actor.NameEQ` 与 `ActorProfile.OR(...).First` 查询；`profileOf`/`findAvatar` 改为纯 map 读取，头像行仍按 ID 升序尝试，profile 多候选由旧的任意 `First` 变为按 ID 升序 first-wins（更确定）。人员处理改为 `errgroup.SetLimit(4)` 有界并发（最多 4 个并发 Emby 请求），共享 `rate.NewLimiter(rate.Every(200ms), 1)` 替代固定 sleep（保留原全局 200ms 节奏，收益来自校验/RTT 重叠与消除 N 次全表扫描）；上传数用 `atomic.Int64`，worker 入口/出口检查 `groupCtx.Err()`，`limiter.Wait` 可取消，`Wait` 返回真实取消错误。修改文件：`internal/emby/actors.go`、`internal/emby/actors_test.go`（新增 `testCatalog` 辅助，10 处 `findAvatar` 调用适配）。`go test ./internal/emby/ -count=1`、`go build ./...`、`go vet ./internal/emby/` 通过；`-race` 因本机 CGO 关闭无法运行。只读子代理 review 未发现并发安全问题（逐一确认 `embyClient`、注入的 `actorsSvc.Avatar`、`metadataSvc.Image`、`gfriends.Client` 均可并发调用；errgroup/取消/计数无竞态）。遗留：①catalog 为 run 开始时快照，run 中途新增的演员/头像/别名下一轮才可见，且若本轮外部源也未找到会被 24h 负缓存锁定（生产代码无 `clearCache` 调用，该负缓存为既有设计；快照把旧实现的逐人时点窗口扩大为整轮）；②`loadCatalog` 失败即整轮放弃（批量化固有代价，DB 故障下旧实现也基本全员失败）；③测试中 `downloads`/`fallbacks` 仍为普通 int，当前各仅一个 goroutine 写且 `Wait` 后有 happens-before，无实际竞态，后续可改 `atomic.Int32`。

### 2.2 前端

- [x] **PERF-17｜P2｜SSE 首个 changes 事件必然触发全量缓存失效**
  - 位置：`web/src/features/tasks/task-events.tsx:16-29, 136-153`
  - 问题：`revisionsRef` 初始为空，首个事件 `prev` 为 `undefined`，所有 revision 比较都判定为已变化，于是 `refreshLibrary()`（失效 library cards、pending、scrapeFailed、`actorKeys.all`）并同时失效 movieState/offline/subscription；重连后同样发生。
  - 影响：每次打开应用或 SSE 重连都把刚取回的数据再请求一遍，演员页连带刷新目录与详情，产生启动流量尖峰与列表抖动。
  - 建议：首个事件只建立 revision 基线；重连时用已保存 revision 对比，仅刷新真正变化的域。
  - 修复：无已存基线时，首个 `changes` 事件（服务端每次连接都会下发的全量 revisions 快照）只写入 `revisionsRef`，并顺带写入随事件下发的 `subscription_targets` 快照，不再触发任何失效；已有基线时照旧按域比较，同实例重连保持安静，`instance` 变化（服务端重启）仍走全量重建。修改文件：`web/src/features/tasks/task-events.tsx`；同步更新 `web/tests/task-events.test.tsx` 中两条按旧行为断言的用例。`npm run typecheck`、`npm run lint`、`npm test`（39 文件 216 用例）、`npm run build` 通过，`oxfmt --check` 对改动文件通过；补充首事件携带 `subscription_targets` 的测试。只读子代理 review 未发现严重逻辑错误。遗留：首事件不再兜底刷新，存在启动窗口——若某查询在基线建立前返回旧数据、期间又发生一次性变更（最典型为订阅关注/取关），该域可能陈旧到下一次同域 revision 或组件重挂载；挂载即失败的查询也不再被首事件兜底重试（全局 `retry: false`）。二者均为移除首事件全量失效的固有取舍。

- [ ] **PERF-18｜P2｜影片筛选候选项一次性全量渲染，无虚拟化/上限**
  - 位置：`web/src/features/movies/filter-multi-select.tsx:43-64`
  - 问题：`options.map(...)` 生成全部 `CommandItem`；后端 `/api/filter-options` 返回库内全部去重演员、制作商、系列名，无分页；cmdk 每次输入在整批条目上过滤。
  - 影响：库大时打开筛选弹层创建大量 DOM 且输入卡顿。
  - 建议：虚拟滚动，或改为服务端按关键字搜索/限制返回条数。

- [x] **PERF-19｜P2｜关注/取关成功后全量失效订阅与演员缓存**
  - 位置：`web/src/api/subscriptions.ts:154-175, 184-189, 212-216`、`web/src/features/tasks/task-events.tsx:148-190`、`internal/api/sse.go:18-100`
  - 问题：`onSuccess` 已在 `setQueryData` 后仍 `await invalidateQueries(subscriptionKeys.all)`，再 `void invalidateQueries(actorKeys.all)`；两个前缀覆盖 targets/list/feed 与演员目录/详情。SSE `monitor` revision 变化时同样全量失效订阅与演员缓存。
  - 影响：每次关注/取关都重新请求刚写入的 targets、所有已挂载订阅列表/动态及当前演员详情/目录，出现二次加载与额外流量。
  - 建议：targets 由 mutation 返回更新，无需失效；仅按需失效 list/feed，演员侧只更新具体计数。
  - 结论（2026-12-08）：关注成功后用 mutation 返回的 `SubscriptionItem` 原地更新 `targets('actor')`；关注只失效演员订阅列表和带关注筛选的演员目录；取关只失效订阅 list/feed 和带筛选演员目录（取关会迁移或删除该演员名下的影片订阅）。新增 `subscriptions` revision：服务端在用户订阅变更时于 `changes` 事件推送 `subscription_targets`（actor 关注状态快照），客户端直接 `setQueryData`，不再为 targets 发 HTTP；带关注筛选的演员目录只标记 stale，演员详情不再失效；后台检查仍使用 `monitor` revision，仅刷新 list/feed，不再触发快照查询；首次连接/服务端重启仍保留全量基线。新增 `web/tests/subscription-cache.test.tsx` 覆盖 mutation 缓存范围与取关回滚、`web/tests/task-events.test.tsx` 覆盖快照消费与无快照回退、`internal/api/sse_test.go` 覆盖事件载荷；`pnpm --dir web test` 38 个文件 / 208 个测试通过，typecheck/lint 通过；`go test ./internal/api ./internal/tasks ./internal/monitor` 通过。

- [x] **PERF-20｜P2｜magnet 查询键包含渲染期从缓存补出的 javdbID，详情到达后二次请求**
  - 位置：`web/src/api/discover.ts:193-206`、`web/src/api/movie-detail-cache.ts:25-34`
  - 问题：`javdbID = knownJavdbID ?? findCachedJavdbID(client, id)` 参与 queryKey；详情查询稍后写入缓存后组件重渲染得到新 key。
  - 影响：从推荐位/直链进入详情时 magnet 请求（可能含上游 JavDB 抓取）执行两次，磁力出现更慢并浪费额度。
  - 建议：父级一次性解析 JavDB id 后再挂载 magnet 查询，或 key 使用稳定的 movie id/code。
  - 结论（2026-12-08）：采用稳定 key：`discoverKeys.magnets` 只保留 movie id/code，`javdbID` 仅作为请求参数；`content.tsx` 把目标已知的 `javdbId` 传给 `useDiscoverMagnets`。详情写入缓存后不再改变 key，重复请求消除。测试：新增 `web/tests/discover-magnets.test.tsx`（key 稳定性），扩展 `web/tests/movie-detail-content.test.tsx`（传参）；`pnpm --dir web test` 37 个文件 / 202 个测试通过，typecheck/lint 通过。遗留：不在库且首帧无 `javdb_id` 的直链首次响应可能缺少 JavDB 磁力，后续 refetch 会补；若要首屏完整需后端在 `javdb_id` 为空时按 id/code 兜底解析。

- [ ] **PERF-21｜P3｜播放器打开即为所有字幕轨并发拉取 cue**
  - 位置：`web/src/features/library/player-subtitles.tsx:70-73`
  - 问题：`useQueries` 对 `tracks` 全量映射请求 cue URL，即使用户未开启字幕。
  - 影响：多字幕影片每次播放多出 N 个请求与解析开销，推迟播放器就绪。
  - 建议：只对当前选中轨道请求 cue，切换时懒加载并按轨道缓存。
  - 评估（2026-12-08）：曾实现按轨懒加载（空壳轨 + 仅选中轨请求 cue + 按轨缓存）并实测通过，但考虑 P3 收益有限、改动复杂度上升，按最小改动原则回退，暂不优化；实现备份见 `backups/PERF-21-20261208/`。

- [x] **PERF-22｜P3｜任务列表 HTTP 首查与 SSE 初始快照重复**
  - 位置：`web/src/api/tasks.ts:68-77`、`web/src/features/tasks/task-events.tsx:33`
  - 问题：`streamConnected` 只在 `connected` 时为 true，`connecting` 阶段仍 `refetchOnMount: 'always'`；SSE 建连后自身下发 tasks 快照并 `setQueryData`。
  - 影响：打开任务页先发 `/api/tasks`，紧接又收到流快照，列表闪动并浪费一次请求。
  - 建议：`connecting` 也视作流可用以抑制 HTTP 首查，或仅在流连接超时/失败后回退。
  - 结论（2026-12-08）：新增 `useTaskStreamAvailable`（`connecting`/`connected` 视为可用，`disconnected` 或无 Provider 视为不可用）；`useTasks` 的 `refetchOnMount` 改用该判定，`connecting` 阶段不再发 HTTP 首查；流断开后由原有 `markDisconnected` 的 `refreshQueries(taskKeys.all)` 回退。变更/重试等 mutation 的 `taskRefreshKeys` 仍只按 `connected` 判定，避免未建连时漏刷新。文件：`web/src/api/task-stream.ts`、`web/src/api/tasks.ts`、`web/tests/task-stream-availability.test.tsx`。测试：`pnpm --dir web lint`、`pnpm --dir web typecheck`、`pnpm --dir web test` 通过（200 passed）。遗留风险：若 SSE 已连接但服务端始终未下发初始 tasks 快照，任务页会保持空列表直到断线重连（服务端契约保证建连即发快照）。

- [x] **PERF-23｜P3｜详情与 magnet 查询串行，白等一个 RTT**
  - 位置：`web/src/features/movie-detail/content.tsx:23-46, 95-108`
  - 问题：magnet 区块/查询挂载依赖详情查询成功；识别页同类流程是并行发起。
  - 影响：详情页多一个 RTT 才能看到磁力，弱网下明显变慢。
  - 建议：用路由参数立即发起 magnet 查询，详情只负责元数据。
  - 结论（2026-12-08）：媒体库详情目标新增 `code`，打开详情时由卡片传入；`content.tsx` 在发起详情请求的同时用该番号发起磁力查询，不再等详情返回。文件：`web/src/features/movie-detail/dialog-context.ts`、`web/src/features/movie-detail/content.tsx`、`web/src/features/library/movie-actions.tsx`、`web/tests/movie-detail-content.test.tsx`。测试：`pnpm --dir web lint`、`pnpm --dir web typecheck`、`pnpm --dir web test` 全部通过（199 passed）；本地代理实测详情延迟 1500ms 时磁力请求在 +1ms 发出并在 4ms 内返回（修复前为 +1666ms）。遗留风险：详情失败时磁力查询仍会提前发出一次，属可接受浪费；服务端未传 `javdb_id` 时会从库内记录自行解析，已有 catalogue 测试覆盖。

- [x] **PERF-24｜P3｜扫描期间周期刷新连带失效 actorKeys.all**
  - 位置：`web/src/features/tasks/task-events.tsx:16-29, 56-68, 145-153`
  - 问题：`libraryChangeKeys` 包含 `actorKeys.all`，库 revision 每 2s 变化就反复使演员目录/详情失效，而扫描并不以同频率改变演员内容。
  - 影响：长时间扫描时正在浏览的演员页周期性重复请求、渲染抖动。
  - 建议：周期刷新只失效影片列表相关 key；演员查询仅在扫描结束或对应 revision 真正变化时刷新。
  - 结论（2026-12-08）：`libraryChangeKeys` 移除 `actorKeys.all`；库变更停止满一个 2s 间隔后（扫描静默）刷新一次演员查询；首次连接/服务端重启基线仍即时刷新；`subscriptions` revision 变化改为消费服务端推送的订阅 targets 快照并只标记关注筛选目录 stale（见 PERF-19）。文件：`web/src/features/tasks/task-events.tsx`、`web/tests/task-events.test.tsx`。测试：`pnpm --dir web lint`、`pnpm --dir web typecheck`、`pnpm --dir web test` 通过（199 passed），task-events 35 例覆盖周期刷新、静默刷新与重连 flush。遗留风险：扫描中途暂停超过 2s 也会触发一次演员刷新；重连时只 flush 影片 key，演员刷新依赖挂载或后续 revision 变化。

---

## 三、UI 一致性

- [x] **UI-01｜P1｜MPV 设置三个操作按钮在窄屏被裁切，卸载脚本不可达**
  - 位置：`web/src/features/settings/mpv-section.tsx:28-53`、`web/src/features/settings/shared.tsx:95`、`web/src/components/ui/card.tsx:14`、`web/src/components/app-shell.tsx:53`
  - 问题：按钮容器 `flex items-center gap-2` 无换行；`SettingRow` 的 actions 容器 `max-w-full shrink-0`；卡片 `overflow-hidden`，页面 `overflow-x-hidden`；三个按钮文本总宽超过 375px 屏内容宽度。
  - 影响：移动端按钮溢出被裁掉且不可滚动/换行，「下载卸载脚本」无法点击。
  - 建议：改为 `flex flex-wrap items-center gap-2`，或窄屏 `flex-col items-stretch sm:flex-row`。
  - 结论（2026-12-08）：按钮容器改为 `flex flex-wrap items-center gap-2`，窄屏自动换行，三个按钮不再溢出。文件：`web/src/features/settings/mpv-section.tsx:28`。测试：`pnpm --dir web lint`、`pnpm --dir web typecheck` 通过。遗留风险：未做 375px 浏览器实测，换行行为按 flex 布局推算；`shared.tsx` 的 `max-w-full shrink-0` 未改动。

- [ ] **UI-02｜P2｜设置表单标题与输入框没有程序化关联**
  - 位置：`web/src/features/settings/shared.tsx:83-96`、`web/src/components/ui/field.tsx:107-118`、`web/src/features/settings/emby-section.tsx:169-211`、`network-section.tsx:111-119`、`javdb-section.tsx:71-89`、`web/src/features/access-gate/access-gate.tsx:64-73`
  - 问题：`SettingRow` 用 `FieldTitle`（渲染 `<div data-slot="field-label">`）而非 `<label>`；Input 均无 `id`/`htmlFor`/`aria-label`，仅靠 placeholder。反例：`sources-section.tsx:435-448` 正确使用 `FieldLabel htmlFor`。
  - 影响：屏幕阅读器无法播报字段名，点击标题不能聚焦输入框；设置页与存储源对话框表单规范不一致。
  - 建议：`SettingRow` 接收字段 id 并用 `FieldLabel htmlFor`；或每个 Input 补 `id`/`aria-label`；AccessGate 增加 `sr-only` label。

- [ ] **UI-03｜P2｜库卡片的管理操作只存在于右键/长按菜单，无可见入口**
  - 位置：`web/src/features/library/movie-card.tsx:46-88`、`web/src/features/library/movie-actions.tsx:51-92`
  - 问题：`LibraryMovieActions` 只渲染在 `ContextMenuContent` 内；单击/Enter 直接播放，没有「更多」按钮。
  - 影响：新用户难以发现重新刮削、纠正番号、字幕、MPV 等功能；触屏与键盘用户更难触发。
  - 建议：增加可见的 `DropdownMenu`/「更多」按钮承载操作，或单击打开详情、播放按钮单独悬浮；复用 `components/ui/dropdown-menu`。

- [x] **UI-04｜P2｜字幕删除无确认，与全局破坏性操作约定冲突**
  - 位置：`web/src/features/library/subtitle-dialog.tsx:112-113, 146-147, 229-233`
  - 问题：`onDelete={() => remove.mutate(track.id)}` 立即执行；其他删除/清空/重建均走 `ConfirmDialog`。
  - 影响：误点一次即不可逆删除字幕。
  - 建议：用现有 `ConfirmDialog` 包裹删除（`pending={remove.isPending}`），或行内二次确认。
  - 修复：`TrackRow` 的删除按钮改为记录 `deleteTarget` 打开 `ConfirmDialog`（沿用 `sources-section` 的挂载模式），确认框展示字幕名并注明不可撤销，`pending` 绑定 `remove.isPending`，成功后关闭；删除错误已由 mutation 的 `errorTitle` 全局 toast 覆盖。修改文件：`web/src/features/library/subtitle-dialog.tsx`。`npm run typecheck`、`npm run lint`、`npm test`（39 文件 215 用例）、`npm run build` 通过（仅有原有 chunk 体积提示）。遗留：无。

- [x] **UI-05｜P2｜磁力复制/切换按钮无可访问名称，复制成功无文本反馈**
  - 位置：`web/src/features/movie-detail/magnets.tsx:269-279, 281-283, 131-139, 177, 183`
  - 问题：纯图标按钮只有 `title="尝试下一条磁力"`，复制按钮无 `aria-label`/`title`；`copied` 只切换图标。
  - 影响：读屏无法识别复制控件；视觉上不知道复制是否成功；移动端 `title` 不可用。
  - 建议：补 `aria-label` 并复用 Tooltip；复制成功用 `role="status"` 或 toast 明确反馈。
  - 修复：复制成功/失败统一改用 sonner toast（「磁力链接已复制」/「复制失败，请手动复制磁力链接」），删除只切换图标的 `copied` 临时状态与区块级 `InlineError`；复制与切换两个纯图标按钮补 `aria-label` 并复用 `Tooltip`，替换仅有的 `title`。修改文件：`web/src/features/movie-detail/magnets.tsx`。`npm run typecheck`、`npm run lint`、`npm test`（39 文件 215 用例）、`npm run build` 通过（仅有原有 chunk 体积与插件耗时提示）。遗留：无。

- [x] **UI-06｜P2｜预览缩略图按钮无名称，全屏预览对话框无 DialogTitle**
  - 位置：`web/src/features/movie-detail/previews.tsx:28-38`、`preview-viewer.tsx:87-92, 116-134`、`web/src/components/media-image.tsx:33`
  - 问题：缩略图 `<button>` 内只有默认 `alt=""` 的图片；`DialogContent` 无 `DialogTitle`/`Description`；底部缩略条无 `aria-label`/`aria-current`。
  - 影响：读屏用户遇到一串无名按钮与无名对话框，不知道当前预览哪张图。
  - 建议：缩略图加 `aria-label="查看预览图 N"`、激活项加 `aria-current`；补 `sr-only` DialogTitle。
  - 修复：网格缩略图与全屏底部缩略条均补 `aria-label="查看预览图 N"`；底部缩略条激活项补 `aria-current="true"`，滚动定位选择器同步由 `data-active` 切到 `aria-current`，去掉重复状态。未补 DialogTitle：全屏灯箱不需要可见标题，按确认接受对话框无标题。修改文件：`web/src/features/movie-detail/previews.tsx`、`web/src/features/movie-detail/preview-viewer.tsx`。`npm run typecheck`、`npm run lint`、`npm test`（39 文件 215 用例）、`npm run build` 通过（仅有原有 chunk 体积提示）。遗留：对话框无可访问名称（已确认接受）。

- [x] **UI-07｜P2｜移动端分页按钮隐藏文字后丢失可访问名称**
  - 位置：`web/src/components/ui/pagination.tsx:48-64, 67-84`、`web/src/components/list-pagination.tsx:56-80`
  - 问题：`PaginationPrevious/Next` 文字包在 `hidden sm:block` 中，Button 无 `aria-label`。
  - 影响：小屏上读屏/键盘用户只能听到无名称按钮，无法判断方向。
  - 建议：在 Button 上加 `aria-label="上一页"/"下一页"`，文字仅视觉隐藏。
  - 修复：`PaginationPrevious/Next` 的文案容器由 `hidden sm:block` 改为 `sr-only sm:not-sr-only`，小屏仅视觉隐藏、文案始终参与可访问名称计算，读屏与键盘用户可识别「上一页/下一页」，桌面端视觉不变；未额外加 `aria-label`，避免可见文案与标签两份维护。修改文件：`web/src/components/ui/pagination.tsx`。`npm run typecheck`、`npm run lint`、`npm test`（39 文件 215 用例）、`npm run build` 通过（构建仅保留原有 chunk 体积提示）。遗留：无。

- [x] **UI-08｜P2｜关注页首屏错误用 InlineError 且失败时仍渲染分页**
  - 位置：`web/src/features/subscriptions/page.tsx:67-72, 94-99`、对照 `movies/page.tsx:54-63`、`actors/catalog-page.tsx:66-92`、`discover/browse-results.tsx:18-35`
  - 问题：`feed.isError` 只渲染一行 `InlineError`；`ListPagination` 在条件块外继续渲染。其他主列表页首屏失败均走整块 `ErrorState`。
  - 影响：同类首屏失败的严重度、占位与重试入口不一致；失败态残留分页控件。
  - 建议：无可用数据时改用 `ErrorState`，仅后台刷新失败用 `InlineError`；分页移入成功分支。
  - 修复：`feed.isError` 且无可用数据时改用整块 `ErrorState`（「无法读取演员新作，请检查后端服务后重试」+ 重试按钮，对齐影片/演员页）；已有缓存数据时保留网格，仅在网格上方渲染「演员新作刷新失败」`InlineError`；`ListPagination` 移入有数据的成功分支，加载/错误/空态不再残留分页；空态判断由 `page === 1` 改为任意页无数据即显示。`npm run typecheck`、`npm run lint`、`npm test`（39 文件 215 用例）、`npm run build` 通过；`fmt:check` 仍只报告原有 10 个无关既有文件。遗留：演员横条（`actors` 查询）失败仍用 `InlineError`，因其是次要筛选控件而非列表主体；第 2 页及以后若无数据，现在显示空态且无分页入口（与影片/演员页一致）。

- [x] **UI-09｜P2｜「正在观看」货架无加载态与错误态**
  - 位置：`web/src/features/library/continue-watching.tsx:14-31`、`movie-shelf.tsx:18`、对照 `movie-shelf-section.tsx:40-60`
  - 问题：直接用 `useHistory(1)` 的 `data?.items ?? []`，不读 `isPending`/`isError`；`itemCount === 0` 时整块 `return null`。
  - 影响：加载时无占位、内容出现时布局跳动；历史接口失败时货架直接消失且不可重试。
  - 建议：复用 `MovieShelfSection` 的骨架与 `InlineError + 重试` 模式。
  - 修复：`ContinueWatching` 读取 `history.isPending`/`isError`，两种状态直接渲染共享的 `MovieShelfSection`：加载为 4 张 `MovieCardSkeleton` 骨架，错误为「标题 + `InlineError`」并通过 `history.refetch` 重试；成功态保留原进度卡片过滤与渲染，空列表仍由 `MovieShelf` 的 `itemCount === 0` 隐藏。`npm run typecheck`、`npm run lint`、`npm test`（39 文件 215 用例）、`npm run build` 通过；`fmt:check` 仍只报告原有 10 个无关既有文件。遗留：错误态沿用 `MovieShelfSection` 的整块替换语义，后台刷新失败但已有缓存数据时也会显示错误块（与「最近加入」「高分影片」货架一致）。

- [x] **UI-10｜P2｜表单校验反馈存在三种风格**
  - 位置：`web/src/features/settings/emby-section.tsx:92-99, 117-124`、`network-section.tsx:77-83`、`javdb-section.tsx:41-49`、`web/src/features/library/movie-actions.tsx:107-118, 127`、对照 `sources-section.tsx:393-403, 435-484`
  - 问题：设置页校验失败用 toast；存储源对话框用内联 `FieldError` + `aria-invalid`；纠正番号空值/未修改时直接 `return` 无提示。
  - 影响：反馈位置与持久性不一致，toast 易错过；静默返回让用户以为提交成功或按钮故障。
  - 建议：统一 `Field/FieldError` 内联校验；toast 仅用于服务端/变更失败；纠正番号补「番号未变化/不能为空」提示。
  - 修复：`shared.tsx` 的 `SettingRow` 新增可选 `error`，以 `Field data-invalid` + `FieldError`（`role="alert"`）内联渲染在控件下方；Emby 服务器地址/API Key、网络代理地址改用内联校验并同步 `aria-invalid`，校验 toast 移除，toast 仅保留服务端/变更失败；JavDB 用户名/密码的跨字段约束改为表单级 `FieldError`，两输入同时标记 `aria-invalid`，保存按钮上方展示；「纠正番号」弹窗新增 `codeError`——空值提示「番号不能为空」、未修改提示「番号未变化，无需保存」，提交按钮仅在提交中禁用，静默 return 改为可见提示；启停开关切换时清空残留校验。`npm run typecheck`、`npm run lint`、`npm test`（39 文件 215 用例）、`npm run build` 通过；`fmt:check` 仍只报告原有 10 个无关既有文件。遗留：JavDB 成对约束为表单级提示，不挂在单个字段下方；纠正番号由「无效即禁用」改为「点击后提示」，按钮在空值/未修改时可点击。

- [x] **UI-11｜P3｜JavDB 设置无加载骨架，错误提示位于操作按钮之后**
  - 位置：`web/src/features/settings/javdb-section.tsx:31-36, 65-104`、对照 `emby-section.tsx:39-52`、`network-section.tsx:28-42`、`download-section.tsx:46-51`
  - 问题：加载时渲染空输入框；`InlineError` 在 `SettingsActions` 之后。
  - 影响：设置页体系内加载/错误态不一致，错误不在阅读顺序前部。
  - 建议：使用 `SettingsLoading rows={2}`，错误移到 `SettingRow` 之前。
  - 结论（已解决，2026-12-09）：经核查，commit `32dab626`（refactor(web): reuse settings form in JavDB section）在拆出 `JavDBForm` 时已一并修复：`InlineError` 位于表单之前，加载态使用 `SettingsLoading rows={2}`，与 Emby/网络/下载设置结构一致（`javdb-section.tsx:33-45`，共享组件 `shared.tsx:24-42`）。当前代码已是建议形态，无需改动，仅补记清单。

- [x] **UI-12｜P3｜部分交互元素用原生 `<button>`，光标与焦点表现不统一**
  - 位置：`web/src/features/subscriptions/actor-strip.tsx:47-53`、`web/src/features/settings/directory-breadcrumbs.tsx:32-36, 50-58`、对照 `components/ui/button.tsx:6`、`features/movie-detail/previews.tsx:32`
  - 问题：原生 button 无 `cursor-pointer`、无 `focus-visible:ring`；设计系统 Button 有；previews 又手写 cursor-pointer，形成三种写法。
  - 影响：悬停光标不变、键盘焦点弱化。
  - 建议：优先改 `Button variant="ghost"`，否则统一补 `cursor-pointer focus-visible:ring-3 focus-visible:ring-ring/50`。
  - 修复：三处原生 `<button>` 全部替换为设计系统 `Button variant="ghost"`，删除手写 `outline-ring`/`cursor-pointer`。`actor-strip` 演员项以 `h-auto w-20 flex-col gap-2 rounded-xl p-1` 覆盖默认尺寸，保留 `aria-pressed`；`directory-breadcrumbs` 用 `BreadcrumbLink render={<Button …>}`，以 `h-auto px-1 text-inherit` 保持文字外观，禁用态复用 Button 的 `disabled:opacity-50`；`previews` 缩略图加 `h-auto w-full aspect-video p-0`。光标、`focus-visible:ring-3 ring-ring/50`、按压位移与禁用样式统一由设计系统提供。`npm run typecheck`、`npm run lint`、`npm test`（39 文件 215 用例）、`npm run build` 通过；`fmt:check` 仍只报告与本次改动前相同的 10 个既有文件（其中 actor-strip 为类名排序、previews 为既有 `MediaImage` 单行超宽，均非本次新增行）。遗留：previews 缩略图因 Button 自带 1px 透明边框与 `active:translate-y-px` 存在 1px 级视觉差异；面包屑 ghost 按钮新增悬停底色与 `px-1` 内边距，排列较原先略宽。

- [x] **UI-13｜P3｜提交中状态 Spinner 使用不一致**
  - 位置：`web/src/features/tasks/library-pause-button.tsx:12-15`、`library/movie-actions.tsx:137-139`、`tasks/task-toast-actions.tsx:44-52`、对照 `settings/emby-section.tsx:227-234`、`settings/data-section.tsx:137-141`、`components/confirm-dialog.tsx:56-58`
  - 问题：有的只替换文案为「提交中…」，有的 `Spinner + 稳定标签`。
  - 影响：忙碌态视觉语言不一致，文案式反馈不易察觉且按钮宽度跳动。
  - 建议：统一 `Spinner` + 原标签（或「提交中…」+ Spinner），保持宽度稳定。
  - 修复：三处均改为 `{pending ? <Spinner data-icon="inline-start" /> : null}` + 原标签——「暂停全部/继续全部」「保存并重新刮削」「重试」，与设置页保存按钮及 `ConfirmDialog` 的既有约定一致；不再用「提交中…」替换文案，提交期间标签保持可读、按钮宽度不再随文案切换跳动。`npm run typecheck`、`npm run lint`、`npm test`（39 文件 215 用例）、`npm run build` 通过；`fmt:check` 仍只报告原有 10 个无关既有文件。遗留：无图标按钮进入提交态时左侧新增 16px Spinner 与间距，宽度会一次性增长约 20px（与 `ConfirmDialog` 现有行为一致），但无文案切换式跳动。

- [x] **UI-14｜P3｜只有影片页提供「清除」筛选，演员/探索无重置入口**
  - 位置：`web/src/features/movies/filter-bar.tsx:113-118`（保留）、`discover/category-filters.tsx:17-22, 32, 108-118`、`actors/catalog-page.tsx:44-65`（评估不修）
  - 问题：影片页 `hasFilters` 时渲染 ghost + XIcon 清除；演员页与分类筛选必须逐项清理。
  - 影响：同样筛选交互行为不可预期。
  - 建议：复用 ghost + `XIcon` 清除模式，或筛选条统一提供「重置」。
  - 修复：探索页分类筛选新增「重置」按钮（ghost + XIcon，仅在 zone/categoryID/tagID/main 偏离默认时显示），点击写回统一的 `DEFAULT_FILTERS`，并复用它简化分区 `onChange/onClear`。影片页查询条件多，保留现有「清除」。演员页仅关键词输入 + 关注状态两项，均可在原控件内直接清空，评估后不加入口。`typecheck`、`lint`、`test`（39 文件 215 用例）、`build` 通过；`fmt:check` 仍只报告原有 10 个无关既有文件。

- [x] **UI-15｜P3｜页面级 EmptyState 的 fill 使用不一致**
  - 位置：`web/src/components/empty-state.tsx:9-10, 29`、`features/discover/page.tsx:30`、`discover/browse-results.tsx:33`、对照 `history/page.tsx:61`、`library/page.tsx:92`
  - 问题：历史/媒体库用 `<EmptyState fill>`（`flex-1 py-12`），影片/演员/探索/关注用默认（`min-h-60` 顶部对齐）。
  - 影响：整页无数据时高度与垂直位置不同，长页面留白差异明显。
  - 建议：页面级空状态统一 `fill`，可在 page 变体下默认开启。
  - 修复：移除 `fill` prop，page 变体固定为 `min-h-60 flex-1 flex-col … py-12`（`min-h-60` 保底，非 flex 容器如影片详情弹窗内行为不变）；历史/媒体库删除多余的 `fill`。探索页容器改为 `flex flex-1 flex-col gap-6`，`BrowseResults` 外层加 `flex-1`，打通到空状态的 flex 链，使探索页空状态同样铺满剩余高度。`typecheck`、`lint`、`test`（39 文件 215 用例）、`build` 通过；`fmt:check` 仍只报告原有 10 个未触碰的既有文件（含此前已在列表中的 `discover/page.tsx`）。遗留：极矮视口下 page 空状态保持 15rem 最小高度，可能比原先 fill 版本多出轻微滚动。

- [x] **UI-16｜P3｜封面覆盖层混用硬编码颜色与语义 token**
  - 位置：`web/src/styles/globals.css:15-20, 181-187`、`components/movie/movie-cover-overlay.tsx:35, 38-40`、`features/library/movie-card.tsx:69, 81`
  - 问题：`rgba(0,0,0,0.45)`、`text-white`、`text-white/75`、`bg-white/25`、`bg-black/80 text-white` 与 `bg-background text-foreground` 混用；`globals.css` 已有 `--color-media-*` 语义色板却未使用。
  - 影响：主题/对比度调整无法统一联动。
  - 建议：为封面覆盖层定义 `--color-cover-*` token 并统一使用。
  - 修复：`globals.css` 新增 `--cover-*` 运行时变量（取值逐字沿用原字面量）及 `@theme inline` 的 `--color-cover-*` 映射；封面标题/副标题、进度轨道与播放按钮改用对应 token 工具类，`GradualBlur` 的 tint 使用 `var(--cover-scrim)`（`@theme inline` 不保证 `--color-*` 在运行时存在）。构建产物核对为 `#00000073`/`#ffffffbf`/`#ffffff40`/`#000c`，与旧值等价，明暗主题下零视觉差异。`npm run typecheck`、`lint`、`build`、`test`（39 文件 215 用例）通过；`fmt:check` 仅报告 10 个无关既有文件。

- [x] **UI-17｜P3｜探索/推荐卡片没有任何悬停反馈**
  - 位置：`web/src/features/discover/movie-card.tsx:22-25`、对照 `features/library/movie-card.tsx:51, 80-84`、`features/actors/actor-card.tsx:25`
  - 问题：发现卡片触发器只有 `block h-full min-w-0 rounded-2xl outline-ring`，无 `hover:`/`transition`/`group`；库卡片有播放遮罩，演员卡有 `hover:bg-card/90`。
  - 影响：同为可点击封面卡片，探索页点击可发现性弱。
  - 建议：补充统一悬停/焦点反馈，复用库卡片/演员卡交互约定。
  - 结论（不修，2026-12-09）：`MovieDetailTrigger` 已提供 `cursor-pointer` 与键盘 `outline-ring` 焦点反馈（`features/movie-detail/detail-trigger.tsx:26`）；探索卡片点击语义是打开详情而非播放，复用库卡片的播放遮罩会误导；封面卡片以内容为主，额外悬停动效收益低且易干扰封面观感，评估后不处理。

- [x] **UI-18｜P3｜演员目录网格与骨架手写重复，且骨架表面样式与真实卡片不一致**
  - 位置：`web/src/features/actors/actor-grid-layout.tsx:3`、`actor-grid-skeleton.tsx:5, 15`、`catalog-page.tsx:66, 77`
  - 问题：网格类名在骨架与结果两处完全重复；骨架卡片 `rounded-2xl border p-4`，真实卡片用 `SpotlightCard` + `bg-card`。
  - 影响：调整布局/断点时骨架与结果易不同步，加载观感不一致。
  - 建议：抽出 `ActorGrid`/`ActorCardSkeleton` 并复用，类似电影网格的共享组件。
  - 修复：按电影网格约定新增 `ActorGridLayout` 与 `ActorGridSkeleton`/`ActorCardSkeleton`，`catalog-page` 的加载态与结果态改用共享组件；骨架卡补 `bg-card` 与 `h-full`，表面样式与真实 `ActorCard` 一致。`npm run typecheck`、`npm run lint`、`npm test`（39 文件 215 用例）通过；`fmt:check` 仅报告 10 个与本任务无关的既有文件。

---

## 四、代码冗余

- [x] **DUP-01｜P1｜光雅与 PikPak 两套 QR/device 登录状态机逐行重复**
  - 位置：`internal/drive/device_login.go:16`、`internal/drive/guangya_login.go:21`、`internal/drive/pikpak_login.go:21`
  - 问题：`Begin/Status/poll/complete/accept/finish` 一一对应，均使用 `singleflight.Group` + `DoChan("status")`、`context.WithoutCancel` + 超时、终态缓存与 token 重试；仅 provider 命名、session 生命周期（2m vs 5m）与 PikPak 额外覆盖不同。
  - 影响：token 刷新、并发去重、终态缓存等规则任一侧修复需双改，漏改会使某个 provider 登录卡住或重复换 token。
  - 建议：抽出共享登录 session 状态机，provider 差异以配置/回调注入，两个入口只留薄封装。
  - 修复：新增 `internal/drive/device_login.go` 共享状态机 `deviceLogin`（begin/status/poll/complete/accept/finish），`singleflight` 去重、`context.WithoutCancel` + 超时、终态缓存、已发 token 复用与 commit/closed 语义均与原实现一致；guangya/pikpak 入口仅保留未配置校验、默认生命周期（2m/5m）与 `guangyaDeviceLogin`/`pikpakDeviceLogin` 适配器（providerID、账号失败文案、PikPak `ShortURIComplete` 覆盖）。`Drive` 两字段改为共享 `deviceLogin`，原有登录测试无需改动。`go build ./...`、`go test ./internal/drive/...` 通过。

- [x] **DUP-02｜P2｜ProjectJav 与 Sukebei 磁力客户端骨架几乎相同**
  - 位置：`internal/magnetsearch/client.go:28`、`internal/projectjav/client.go:26`、`internal/sukebei/client.go:24`
  - 问题：超时、限流、burst、8MB 上限、UA、`New/NewForTest/watchProxy/Find/search/Close` 结构一致；`search` 都做 limiter.Wait、fhttp 请求、403/503→`domain.Blocked`、非 2xx→`KindUpstream`、LimitReader、Cloudflare 判定。差异仅 Find 解析、URL 参数与 Accept 头。
  - 影响：限流、Cloudflare 判定、错误映射调整需双改，易出现一个源把封禁当普通错误。
  - 建议：抽共享搜索客户端基座，各源只提供 URL/参数与解析器。
  - 修复：新增 `internal/magnetsearch` 共享基座（`New`/`NewForTest`/`Name`/`Find`/`search`/`Close`），统一 15s 超时、1 req/s + burst 2、8MB 读取上限、UA、403/503→`domain.Blocked`、非 2xx→`KindUpstream`、Cloudflare 判定、proxy 刷新与幂等 Close；projectjav/sukebei 仅保留 `Options`、默认 base URL、Endpoint 构造与解析器（sukebei 条目过滤移为 `findMagnets`）。两处未被使用的 `Options.testClient` 一并移除。错误文案、URL 参数、Accept 头与解析行为不变。`go build ./...`、`go test ./internal/magnetsearch/... ./internal/projectjav/... ./internal/sukebei/... ./internal/catalogue/... ./internal/magnet/... ./internal/app/...` 通过。

- [x] **DUP-03｜P2｜光雅与 PikPak 驱动 helper 与传输构建重复且已分叉**
  - 位置：`internal/pan/http.go:14`、`pan/device.go:12`、`pan/account.go:30`、`pan/auth.go:45`、`internal/guangya/client.go:59, 163`、`internal/pikpak/client.go:103, 127`
  - 问题：`formatBytes`、`tokensOf` 逐字相同；`upstreamDetail` 截断策略不同；`newDeviceID` 失败回退分别 `randomHex(16)` 与 32 个 "0"；`NewWithBases` 都构建 throttle API transport 与 35s media transport；call 层都做 401/403→`pan.ErrUnauthorized`、JSON 解包、16MB 限制。
  - 影响：同类行为在不同驱动下不一致，修改需跨文件同步。
  - 建议：收敛到 drive/pan 共享层。
  - 修复：`internal/pan/http.go` 新增 `MaxBody`/`ReadBody`/`IsAuthRejection`/`NewHTTPClients`/`UpstreamDetail`，`pan/device.go` 新增 `NewDeviceID`，`pan/account.go` 新增 `FormatBytes`，`pan/auth.go` 新增 `NewTokens`；两个驱动删除本地 helper 与 transport 构建并统一调用。PikPak 的 `upstreamDetail` 原无截断、无原文兜底且字段优先级不同，现与光雅统一为截断 200 字符并按 msg→error→error_description→message 取值（仅影响诊断文本）。JSON 解包与重试/封禁控制流因 provider 差异仍留在各自 call 层。`go build ./...`、`go test ./internal/pan/... ./internal/guangya/... ./internal/pikpak/... ./internal/drive/...` 通过。

- [x] **DUP-04｜P2｜6 个 provider 各自复制图片 URL 校验器且规则开始漂移**
  - 位置：`internal/metadata/providers/urls.go:12`、`caribbeancom.go:208`、`dahlia.go:149`、`duga.go:196`、`heydouga.go:174`、`heyzo.go:156`、`pacopacomama.go:151`
  - 问题：共同骨架为 host 白名单 + `url.Parse` 校验 Scheme/User/Hostname；dahlia 额外清 `RawQuery`，heyzo/pacopacomama 额外校验 `Port()`。
  - 影响：新增图片安全约束时漏改一处即产生不一致的 URL 接受面。
  - 建议：providers 内共享校验函数，host 列表与严格项参数化。
  - 修复：新增 `internal/metadata/providers/urls.go` 的 `mediaURL`/`mediaURLString`（空 ref 返回 nil；仅接受 https、无凭证、无显式端口、host 通过各 provider 白名单）；六处统一调用，dahlia 清 `RawQuery`、heyzo/pacopacomama 路径校验仍留在调用处。原 caribbean/duga/dahlia/heydouga 未校验端口，现统一收紧为拒绝显式端口（仅影响带端口的非法输入）。`go build ./...`、`go test ./internal/metadata/...` 通过。

- [x] **DUP-05｜P2｜三处图片响应各自实现 ETag/304/缓存头流程**
  - 位置：`internal/api/actors.go:169`、`internal/api/discover.go:230`、`internal/api/movie.go:169`
  - 问题：虽已共享 `etagMatches`，三处仍分别算 sha256、拼 header、写 304、`c.Data`；Cache-Control 为 86400/86400/3600，Content-Type 一边 `DetectContentType`、一边用已存类型。
  - 影响：缓存语义或 304 行为修正需三处同步，容易只改一处。
  - 建议：抽 `writeCachedImage(c, data, contentType, maxAge, notFoundMaxAge)`。
  - 修复：`internal/api/helpers.go` 新增 `writeCachedImage(c, body, contentType, maxAge)` 并迁入 `etagMatches`，统一 ETag/304/Cache-Control/`c.Data`；三处只保留各自的 maxAge 与 Content-Type，头像 NotFound 的 300s 缓存与 `DetectContentType` 留在调用处。`go build ./...`、`go test ./internal/api/` 通过。

- [x] **DUP-06｜P2｜分页公式 `totalPages` 在前端复制 7 份**
  - 位置：`web/src/features/actors/catalog-page.tsx:38`、`actors/detail-page.tsx:124`、`history/page.tsx:28`、`movies/page.tsx:37`、`settings/pan-directory-dialog.tsx:67`、`subscriptions/page.tsx:35`、`web/src/routes/history.tsx:23`
  - 问题：同一公式 `Math.max(1, Math.ceil((total ?? 0) / (limit ?? PAGE_SIZE)))` 重复 7 份。
  - 影响：total/limit 边界规则调整需 7 处同步，漏改导致页码显示不一致。
  - 建议：抽 `totalPages(total, limit)` 统一引用。
  - 结论（2026-12-08）：在 `lib/pagination.ts` 新增 `totalPages(total, limit)`（缺失 total 视为 1 页，非正 limit 按 1 处理），actors catalog/detail、history、movies、pan-directory-dialog、subscriptions、routes/history 共 7 处统一改用该 helper，并补充分页边界单测。`pnpm --dir web typecheck`、`lint` 通过，`pnpm --dir web test` 39 个文件 / 215 个测试通过。

- [x] **DUP-07｜P2｜CommonFilterSelect 复制 OptionSelect 骨架，category-filters 再展开三段**
  - 位置：`web/src/components/option-select.tsx:15-53`、`web/src/features/discover/common-filter-select.tsx:11-44`、`web/src/features/discover/category-filters.tsx:45-122`
  - 问题：CommonFilterSelect 重写 Select/Trigger/Content/Group/Item 并硬编码 'all' 哨兵；category-filters 的 zone/category/tag 三个下拉各自展开同一结构。
  - 影响：下拉组件 API/样式升级需多点修改，'all' 语义分散。
  - 建议：CommonFilterSelect 基于 `OptionSelect` 组合；category-filters 改用 `OptionSelect`。
  - 结论（2026-12-08）：`CommonFilterSelect` 改为基于 `OptionSelect` 组合，保留 `all` 哨兵映射与原有 className/align/placeholder；`category-filters` 的 zone/category/tag 三个下拉统一改用 `OptionSelect`。各下拉的 `SelectTrigger` 类名、`SelectContent align`、选项顺序与原实现一致，常规交互无预期 UI 差异；Base UI 的 `null` 值边界通过 `OptionSelect.onClear` 保留原有回落行为。`pnpm --dir web typecheck`、`lint` 通过，`pnpm --dir web test` 39 个文件 / 215 个测试通过。

- [x] **DUP-08｜P2｜zone/main 枚举在后端常量、binding、前端类型与常量中多处硬编码**
  - 位置：`internal/domain/movie.go:43-47`、`internal/api/discover.go:40, 54`、`web/src/api/discover.ts:7`、`web/src/features/discover/constants.ts:5`、`web/src/features/discover/search.ts:22`
  - 问题：zone 五个值分别维护；main 值 `p m c s i v` 在 discover.go:43 与 search.ts:22 重复；binding 硬编码 `oneof=censored uncensored western fc2 anime`。
  - 影响：新增 zone/main 漏改 binding 会被 400 拒绝，漏改前端则选项缺失。
  - 建议：后端由 domain 常量生成校验列表；前端常量与类型同源。
  - 结论（2026-12-08）：后端在 `domain` 增加内部 `movieZones`/`mainCategories` 列表及 `IsMovieZone`/`IsMainCategory`，discover 的 zone/main 绑定去掉字面量 `oneof` 并改由 domain 校验；前端 `api/discover.ts` 由 `ZONES`/`MAIN_CATEGORIES` 常量派生 `Zone`/`MainCategory` 类型及 `isZone`/`isMainCategory` 守卫，`DISCOVER_ZONES` 由 `ZONES` 与标签映射生成，`search.ts` 的 main/zone 校验改用共享守卫。`go test ./internal/... ./cmd/...` 通过；`pnpm --dir web typecheck`、`lint` 通过，`pnpm --dir web test` 39 个文件 / 214 个测试通过。

- [x] **DUP-09｜P2｜Task 状态契约在后端字符串、ent 常量、前端联合类型三处维护**
  - 位置：`internal/app/task_views.go:56-67`、`internal/ent/task/task.go:108-109`、`web/src/api/tasks.ts:19, 39`
  - 问题：后端排序逻辑直接比较 `"queued"/"running"`，而 ent 已有状态常量；前端再独立声明 `status`/`stage` 联合。
  - 影响：状态新增/重命名时三处漂移，字符串拼写错误编译期不报。
  - 建议：后端引用 ent 常量；前端状态联合集中定义并在 API 层校验。
  - 结论（2026-12-08）：后端 `task_views.go` 排序改用 ent 的 `task.StatusQueued`/`task.StatusRunning`；前端在 `api/tasks.ts` 集中导出 `TASK_STATUSES`/`TASK_STAGES` 与 `TaskStatus`/`TaskStage`，`useTasks`、`useRetryTask`、`useStartLibraryScan`、`useRescrapeLibraryMovie` 及任务 SSE snapshot 统一经 `parseTask`/`parseTasks` 校验状态契约（未知 stage 保留给 UI 降级展示），`scan-status.ts` 的状态标签声明为 `Record<TaskStatus, string>` 以在新增状态时编译期报错。`go test ./internal/... ./cmd/...` 通过；`pnpm --dir web typecheck`、`lint` 通过，`pnpm --dir web test` 39 个文件 / 213 个测试通过。

- [x] **DUP-10｜P3｜三套 parseSize 实现，单位集合与大小写处理不同**
  - 位置：`internal/javbus/parser.go:189`、`internal/projectjav/parser.go:121`、`internal/sukebei/parser.go:79`
  - 问题：javbus 用 B/KB/MB/GB/TB 正则；projectjav 用 tb/gb/mb/kb；sukebei 用 KiB/MiB/GiB/TiB 映射。
  - 影响：新单位/格式只在一处支持，磁力大小展示不一致。
  - 建议：共享解析函数，provider 特例参数化。
  - 结论（2026-12-08）：新增 `internal/sizex`，`Parse(raw)` 统一按 1024 进制解析 `B/KB/MB/GB/TB/KiB/MiB/GiB/TiB`，忽略大小写与数字/单位间空白；javbus 直接调用，projectjav 仅保留 HTML 单元格提取后调用，sukebei 删除本地单位表后直接调用，原 `parseSize` 单测收敛至 `internal/sizex`。`go test ./internal/sizex ./internal/javbus ./internal/projectjav ./internal/sukebei` 通过。

- [x] **DUP-11｜P3｜日期归一化各写一套**
  - 位置：`internal/projectjav/parser.go:145`、`internal/sukebei/parser.go:107`
  - 问题：projectjav 做 dd/mm/yy→ISO；sukebei 做 RSS RFC1123/RFC3339→UTC。
  - 影响：时区或格式修正需分别处理。
  - 建议：合并为带布局列表的日期解析 helper。
  - 结论（2026-12-08）：新增 `internal/datex`，`Parse(raw, layouts...)` 按布局列表解析并统一输出 UTC `YYYY-MM-DD`；projectjav 与 sukebei 的 `parseDate` 改为调用该 helper，原格式与时区语义不变。`go test ./internal/datex ./internal/projectjav ./internal/sukebei` 通过。

- [x] **DUP-12｜P3｜actors/providers 各有一层同名 HTML 薄包装，且同名 `text()` 语义不同**
  - 位置：`internal/actors/html.go:9-23`、`internal/metadata/providers/html.go:13-38`、`internal/htmlx/htmlx.go:129, 141, 164`、`internal/metadata/providers/tokyohot.go:215`
  - 问题：各包装 `attr/hasClass/nodes/first/tag/elementByID/text/integer`；actors `text()` 用 `htmlx.Text`，providers 用 `htmlx.TextSkippingHidden`；tokyohot 又自写 `elementByID`。
  - 影响：同名不同义易误用，HTML 解析修正需跨层同步。
  - 建议：两层直接复用 htmlx；tokyohot 改用 `htmlx.ElementByID`。
  - 结论（2026-12-08）：删除 actors/providers 的本地 HTML helper 薄包装，所有调用点统一改为 `htmlx.*`；actors 使用 `htmlx.Text`/`htmlx.Integer`，providers 使用 `htmlx.TextSkippingHidden`/`htmlx.IntegerPrefix`；tokyohot 改用 `htmlx.ElementByID` 并删除本地副本；providers 仅保留日期解析工具。`go test ./internal/actors ./internal/metadata/providers` 及 `go test ./internal/... ./cmd/...` 通过。

- [x] **DUP-13｜P3｜磁力来源标签三份映射**
  - 位置：`web/src/features/movie-detail/magnets.tsx:58`、`web/src/api/metadata.ts:8`、`web/src/api/magnet-sources.ts:6`
  - 问题：`sourceLabels`、`sourceNames`、`magnetSourceNames` 内容重叠，均覆盖 javdb/javbus/sukebei/projectjav/freejavbt 一类来源。
  - 影响：新增磁力源漏改一处时界面显示原始 ID。
  - 建议：合并为单一常量，其余引用。
  - 结论（2026-12-08）：新增 `web/src/api/source-names.ts` 作为唯一来源名称表，合并原 `sourceNames`、`magnetSourceNames`、`sourceLabels`；`api/metadata.ts` 重新导出 `sourceNames`，磁力设置与详情页统一引用该常量，删除 `magnetSourceNames` 和详情页本地 `sourceLabels`。`pnpm --dir web typecheck`、`lint` 通过，`pnpm --dir web test` 38 个文件 / 208 个测试通过。

- [x] **DUP-14｜P3｜JavDB 设置区未复用已有 useSettingsForm**
  - 位置：`web/src/features/settings/javdb-section.tsx:28-35`、`web/src/features/settings/use-settings-form.ts:5`
  - 问题：手写 initial/form/isDirty/updateField；emby-section.tsx:61 与 network-section.tsx:50 已复用。
  - 影响：脏检查、保存、重置行为与其他设置区不一致，账户字段处理易遗漏。
  - 建议：统一改用 `useSettingsForm`。
  - 结论（2026-12-08）：`javdb-section.tsx` 拆为外层查询态 + `JavDBForm`，表单改用 `useSettingsForm`；移除手写 `useMemo/useState` 初始值与脏检查，保存成功后通过 `resetToken` 重建表单，与 Emby/网络设置一致。`pnpm --dir web typecheck`、`lint` 通过，`pnpm --dir web test` 38 个文件 / 208 个测试通过。

- [x] **DUP-15｜P3｜未使用的导出 hook**
  - 位置：`web/src/api/pan.ts:190`（`useClearPanAccountDirectory`）、`web/src/api/subscriptions.ts:179`（`useUpdateSubscription`）
  - 问题：全仓无引用，仅出现在定义处。
  - 影响：死代码增加维护面，误导调用者认为功能已接入。
  - 建议：确认无用后移除（清理前需用户确认）。
  - 结论（2026-12-08）：删除 `useClearPanAccountDirectory` 与 `useUpdateSubscription` 两个无生产引用的导出 hook；`useUpdateSubscription` 对应的测试用例与导入一并移除。`pnpm --dir web typecheck`、`lint` 通过，`pnpm --dir web test` 38 个文件 / 208 个测试通过。

- [x] **DUP-16｜P3｜mediaCacheExpiry 仅测试使用**
  - 位置：`internal/drive/media.go:194`、`internal/drive/media_test.go:248, 253`
  - 问题：生产代码无调用，唯一调用方是测试。
  - 影响：缓存策略变更时测试守护的是死 helper，可能与生产逻辑脱节。
  - 建议：内联到测试或改为测试专用辅助。
  - 结论（2026-12-08）：删除 `mediaCacheExpiry`；`media_test.go` 直接调用 `mediaCacheDeadline` 并断言 deadline，未新增测试专用 helper，生产逻辑不变。`go test ./internal/drive` 通过。

- [x] **DUP-17｜P3｜前端字面量联合类型重复定义**
  - 位置：`web/src/api/library.ts:71-72`、`web/src/features/movies/search.ts:8-9`、`web/src/api/sources.ts:4`、`web/src/lib/source.ts:1`、`web/src/features/movie-detail/hero.tsx:34`
  - 问题：`'115' | 'guangya' | 'pikpak' | 'local'` 与刮削状态 `'done' | 'pending' | 'failed'` 多处重复；`SourceKind` 与 `PanProvider` 同域重复；中文标签另在 hero.tsx 维护。
  - 影响：新增来源/状态时类型漂移，URL 解析与 API 类型可能不一致。
  - 建议：以 `api/sources.ts` + `lib/source.ts` 为单一来源。
  - 结论（2026-12-08）：`lib/source.ts` 统一导出 `PAN_PROVIDERS`、`PanProvider`、`SOURCE_KINDS`、`SourceKind`、`isPanProvider`、`isSourceKind`；`api/sources.ts` 再导出 `SourceKind`；`api/library.ts` 的 `BrowseLibraryParams` 与 `features/movies/search.ts` 统一使用 `SourceKind` / `ScrapeStatus`，搜索校验改用类型守卫；刮削状态类型、标签和守卫集中到 `lib/library.ts`，`hero.tsx` 使用共享的 `SCRAPE_STATUS_LABELS`；`sources-section.tsx` 的来源顺序和 `PanSourceCard` 使用共享类型。测试：`pnpm --dir web typecheck`、`lint` 通过，`pnpm --dir web test` 38 个文件 / 208 个测试通过。

- [x] **DUP-18｜P3｜provider 名称/描述在三处手工同步**
  - 位置：`web/src/api/metadata.ts:8-35`、`web/src/features/settings/scraping-section.tsx:14`、`internal/app/app.go:159-180`
  - 问题：前端来源名与设置页描述需与后端注册表及各 `ID()` 手工保持一致。
  - 影响：当前未漂移，但新增 provider 漏改前端时设置页缺描述、来源显示原始 ID。
  - 建议：后端暴露 provider 元数据供前端渲染，或生成常量。
  - 结论（2026-12-08）：决策为不优化——各 provider 本就逐个手动接入，名称/描述属于展示层配置，新增源时多处填写是预期成本，不视为缺陷；相关改动已撤销。

---

## 五、构建与工程（补充）

- [x] **BUILD-01｜P3｜前端 `build` 先构建产物再类型检查**
  - 位置：`web/package.json:8`
  - 问题：`"build": "vite build && tsc --noEmit"` 在类型检查前已写入 `dist/`。
  - 影响：类型错误时构建目录已被覆盖，CI/发布流程可能误用不完整产物；Dockerfile 中 `pnpm build` 同样如此。
  - 改法（2026-12-08）：`build` 改为 `tsc --noEmit && vite build`，类型检查失败时不再写入 `dist/`；Dockerfile 仍调用 `pnpm build`，自动继承新顺序，无需改动。
  - 文件：`web/package.json`（`build` 脚本）
  - 测试：`pnpm --dir web build` 通过（先执行 `tsc --noEmit`，随后 vite 构建成功）。
  - 遗留风险：仍可通过 `pnpm exec vite build` 直接调用 vite 绕过类型检查；本次只调整标准 `build` 脚本。

- [x] **BUILD-02｜P3｜CI 只有镜像发布，没有测试/lint/typecheck 工作流**
  - 位置：`.github/workflows/docker-publish.yml`
  - 问题：仓库存在 `go test`、`vitest`、`oxlint`、`tsc` 能力，但 CI 未运行。
  - 影响：接口契约漂移、并发数据竞争、前端类型错误只能在发布镜像后暴露。
  - 建议：增加 PR/push 工作流运行 `go vet`、`go test -race ./...`、`pnpm lint`、`pnpm typecheck`、`pnpm test`。（决策为不优化）

---

## 六、已排除的误报

- `internal/embed.go` 与 `internal/embed_dev.go` 是刻意的 build tag 互斥对（`//go:build !dev` / `dev`），不是重复实现或死文件。
- `internal/nfo/movie.go:72` 的 `UnmarshalXML` 无显式调用，但为 `encoding/xml` 接口实现，不是死代码。
- `internal/netx/proxy.go` 与 `internal/network/service.go` 是校验与持久化分层，未发现重复校验。
- 未发现未注册的生产路由；handler 注册审计中的测试函数名不计入。

## 七、建议处理顺序

1. 先修 7 条 P1：`FLOW-01` 账号静默清库（已修）、`FLOW-16` NFO 误配、`FLOW-17` 导出误删、`PERF-01` files 索引、`PERF-02` 演员全量加载、`UI-01` MPV 按钮裁切、`DUP-01` 登录状态机重复（结构性重构可单独排期）。
2. 再处理影响数据正确性的 P2：`FLOW-02`~`FLOW-06` 离线任务幽灵/悬挂、`FLOW-19` 字幕错配、`FLOW-18` Emby 头像、`PERF-03`~`PERF-10` 扫描与缓存性能。
3. UI 一致性按页面集中修：`UI-02`/`UI-10`/`UI-11` 设置页、`UI-03` 媒体库卡片操作、`UI-04`~`UI-07` 播放器与对话框、`UI-08` 订阅页。
4. 冗余项优先处理「同一规则两份实现」：`DUP-01` 登录状态机、`DUP-02` 磁力客户端、`DUP-03` 驱动 helper、`DUP-08`/`DUP-09` 枚举契约；纯重复公式可随手收敛。
