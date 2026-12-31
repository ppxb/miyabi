# Miyabi

一站式 Jav 管理平台。

Miyabi 支持直接对接 115、光鸭、PikPak 和本地影片进行刮削、订阅，也可作为底层服务为 Emby / Jellyfin 提供支持。

[Telegram Channel](https://t.me/miyabi_cn) | [English](README.md)

> [!IMPORTANT]
> 强烈建议您使用 AI 部署本项目，国内可使用 [https://docker.1ms.run](https://docker.1ms.run) 进行镜像加速。

## 快速开始

创建 `docker-compose.yml` 文件：

```yaml
services:
  miyabi:
    image: ghcr.io/ppxb/miyabi:latest
    container_name: miyabi
    restart: unless-stopped
    security_opt:
      - no-new-privileges:true
    ports:
      # 使用反向代理时可改为 "127.0.0.1:8080:8080"，仅监听宿主机回环地址
      - "8080:8080"
    volumes:
      - /path/to/data:/app/data
    environment:
      - MIYABI_ACCESS_PASSWORD=change-this-password
```

启动并查看日志：

```bash
docker compose up -d
docker logs -f miyabi
```

启动后访问 `http://<服务器IP>:8080`。

升级：

```bash
docker compose pull && docker compose up -d
```

## 启动配置

所有配置通过环境变量设置，未设置时使用默认值；监听地址和数据目录不能显式设为空。

> [!IMPORTANT]
> `MIYABI_ACCESS_PASSWORD` 留空会关闭门禁。**强烈建议您开启门禁**，尤其是在公网访问时。

| 环境变量                 | 用途                                                   | 默认值                                  |
| ------------------------ | ------------------------------------------------------ | --------------------------------------- |
| `MIYABI_ACCESS_PASSWORD` | Web 入口访问密码                                       | 空，关闭门禁                            |
| `MIYABI_TRUSTED_PROXIES` | 可信代理 IP 或 CIDR，用于识别客户端 IP，多个用逗号分隔 | 空，不信任任何代理                      |
| `MIYABI_LOG_LEVEL`       | 日志级别，可选 `debug`、`info`、`warn`、`error`        | `info`                                  |
| `MIYABI_LISTEN`          | HTTP 监听地址                                          | `:8080`                                 |
| `MIYABI_DATA_DIR`        | SQLite 与图片缓存目录                                  | 容器内为 `/app/data`，二进制为 `./data` |
| `MIYABI_EMBY_DIR`        | STRM 与媒体导出目录（Emby / Jellyfin 共用）            | `$MIYABI_DATA_DIR/emby`                 |

部署在 nginx 等反向代理后面时，需将反向代理连接 Miyabi 时使用的 IP 填入 `MIYABI_TRUSTED_PROXIES`，以便正确识别客户端 IP。

> [!NOTE]
> Emby 与 Jellyfin 相关配置（STRM/元数据输出目录、服务器地址、API Key、媒体库路径等）及「Miyabi 对外服务地址」均在服务启动后通过 Web 界面「设置」→「输出目标」配置；对外服务地址留空时默认根据监听端口和局域网 IP 自动推导。默认输出目录为 `/app/data/emby`（宿主机 `/path/to/data/emby`），可同时挂载至 Emby 与 Jellyfin 容器作为媒体库。Emby / Jellyfin 设置中的「预热媒体信息」默认关闭，服务器部署拉取原始数据较慢时开启即可。
>
> Miyabi 同时内置了 Emby 兼容服务，可在「设置」→「输出目标」→「内置 Emby」中开启并设置登录用户名和密码，保存后即启用；Emby 协议播放器可直接连接 `http://<host>:<port>`（也支持 `/emby` 前缀），无需部署 Emby/Jellyfin。该服务仅返回直链播放地址、不做转码，并将播放进度同步回 Miyabi 的观看历史。播放直链使用「设置」→「输出目标」中的 Miyabi 对外服务地址，播放器通过其他地址或端口访问时请先配置该地址。

## 常见问题

1. **在线播放时黑屏，但有声音或有进度**

   在线播放器不支持当前视频源。请切换画质，或改用本地播放器解决。

2. **离线下载提交失败后会重试吗？为什么有时无法立即取消？**

   磁力格式无效时不会创建任务。网盘明确拒绝且没有待确认的提交时，任务会显示失败，可立即取消。遇到临时故障，Miyabi 对同一条磁力最多再试 5 次，默认间隔为 1、2、4、8、16 分钟。网盘限流时可能需要等得更久，重启不会重置次数。

   如果提交超时，网盘可能已经接收了任务。Miyabi 会先核对网盘列表。若自动重试已停止但结果仍未确认，请先在网盘客户端核对任务，再点击「取消」。若网盘列表中始终找不到该任务，从首次点击「取消」起等满 10 分钟后，再次点击即可强制结束本地记录。

3. **播放光鸭影片失败，或 SenPlayer 提示「获取播放流失败」？**

   光鸭不支持转码（`/api/play/qualities` 返回 502 属正常），并按来源 IP 对取链 API 和 CDN 下载限速：
   - `api.guangyapan.com` 不要从服务器 IP 直连（会返回限速直链）；代理需按域名同时覆盖 `api.guangyapan.com` 和 `*.guangyacdn.com`。
   - Emby 首次 PlaybackInfo 会同步 ffprobe，出口慢时易超过 SenPlayer 30 秒超时；建议开启「预热媒体信息」（`warm_media`，默认关闭），由 Miyabi 后台预热缺失 MediaStreams 的 `.strm`。
   - 播放直连可用 MediaInfoKeeper（见下条）；如用 fntv-proxy，注意旧版会丢失 `PlaySessionId` 导致进度不同步。

4. **MediaInfoKeeper 怎么配合 Miyabi 使用？**

   MediaInfoKeeper 只用来让 Emby 的 `.strm` 取流返回 302（不改写 PlaybackInfo，能保留 `PlaySessionId`）：
   - 仅开启 `Enhance` 的「视频 Strm 直连」（`EnableStrmVideoDirectRedirect`），关闭「跟踪 302」（`StrmVideoDirectRedirectFollow302`），避免冷取链额外等待约 3 秒。
   - 预热交给 Miyabi，关闭插件的 `EnableMediaInfoPrefetch`、`ExtractMediaInfoOnItemDetail` 及主页面的入库媒体信息提取/刷新任务。
   - 建议关闭可能与 Miyabi 元数据/NFO/刷新通知冲突的增强：`EnableNfoMetadataEnhance`、`EnableNotificationEnhance`、`TakeOverRefreshQueue`、`EnableEpisodeImageAspectRatioOptimize`、`EnableEpisodeBackdropFallback`、`EnableAudioAlbumPrimaryFallback`、`EnableIntroMarkerCards`、`EnableDetailedNetworkRequestLogging`，以及 `MetaData` 中的标题/TVDB 回退、剧集组、缺失剧集增强。

5. **演员出演作品不显示，或日志出现 `resolved to private/loopback IP 198.18.0.x`？**

   服务器上的 Clash / mihomo 开启 TUN 且 DNS 为 `fake-ip` 模式时，来源站域名（如 `avactress.net`、`minnano-av.com` 等）会被解析到 `198.18.0.0/15` 的 Fake-IP。Miyabi 的 SSRF 防护会拒绝访问私有/回环地址，导致演员出演作品接口返回 500，头像、刮削和演员资料补全也可能失败。将 mihomo 的 `dns.enhanced-mode` 改为 `redir-host`（或在 `fake-ip-filter` 中排除相关域名），使域名解析为真实公网 IP，重载 mihomo 后刷新页面即可。

## NSFW 警告

本软件可能存在裸露、暴力、色情或冒犯等不适宜公众场合的内容，请勿在公共场合使用本软件，避免不必要的纷争。

## 致谢

感谢 [莫愁](https://github.com/zk020106) 的 token，感谢 [老罗](https://github.com/luoqiz) 的 115 账号。

同时感谢社区 [LinuxDO](https://linux.do) 的帮助。

## 免责声明

本项目仅供学习、研究和技术交流使用。项目作者与任何第三方服务、原始应用或内容提供方无关。
使用者应自行遵守当地法律法规及相关服务条款。因使用本项目产生的任何法律、版权、账号、数据或财务风险均由使用者自行承担。

## License

[GNU GPL v3](./LICENSE)
