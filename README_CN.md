# Miyabi

一站式 Jav 管理平台。

Miyabi 支持直接对接 115、光鸭、PikPak 和本地影片进行刮削、订阅，也可作为底层服务为 Emby 提供支持。

[Telegram Channel](https://t.me/miyabi_cn) | [English](README.md)

## 项目预览

![影片](./screenshots/ScreenShot_2026-09-19_131853_357.png)

![演员](./screenshots/ScreenShot_2026-12-04_155917_922.png)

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
| `MIYABI_EMBY_DIR`        | STRM 与媒体导出目录                                    | `$MIYABI_DATA_DIR/emby`                 |

部署在 nginx 等反向代理后面时，需将反向代理连接 Miyabi 时使用的 IP 填入 `MIYABI_TRUSTED_PROXIES`，以便正确识别客户端 IP。

> [!NOTE]
> Emby 相关配置（STRM/元数据输出目录、服务器地址、API Key、媒体库路径、公开地址等）均在服务启动后通过 Web 界面「设置」→「输出目标」配置；公开地址未配置时默认根据监听端口自动推导。默认输出目录为 `/app/data/emby`（宿主机 `/path/to/data/emby`），可挂载至 Emby 容器作为媒体库。

## 常见问题

1. **在线播放时黑屏，但有声音或有进度**

   在线播放器不支持当前视频源。请切换画质，或改用本地 MPV 播放器解决。

2. **登录或保存设置时提示「不允许跨来源修改请求」**

   后端因请求被判定为跨来源而拒绝（HTTP 403，代码 `CROSS_ORIGIN_DENIED`），通常是反向代理改写了 `Host` 头，导致浏览器的 `Origin` 与 Miyabi 看到的主机不一致。请让代理转发原始 Host，例如 nginx：

   ```nginx
   proxy_set_header Host $host;
   ```

   当前版本单独设置 `X-Forwarded-Host` 无效。若使用现代浏览器仍报错，请检查失败请求的 `Origin` 与 `Sec-Fetch-Site` 请求头；也可以改用局域网地址直连 Miyabi，快速确认是否为代理导致。

3. **离线下载提交失败后会重试吗？为什么有时无法立即取消？**

   磁力格式无效时不会创建任务。网盘明确拒绝且没有待确认的提交时，任务会显示失败，可立即取消。遇到临时故障，Miyabi 对同一条磁力最多再试 5 次，默认间隔为 1、2、4、8、16 分钟。网盘限流时可能需要等得更久，重启不会重置次数。

   如果提交超时，网盘可能已经接收了任务。Miyabi 会先核对网盘列表。若自动重试已停止但结果仍未确认，请先在网盘客户端核对任务，再点击「取消」。若网盘列表中始终找不到该任务，从首次点击「取消」起等满 10 分钟后，再次点击即可强制结束本地记录。

## NSFW 警告

本软件可能存在裸露、暴力、色情或冒犯等不适宜公众场合的内容，请勿在公共场合使用本软件，避免不必要的纷争。

## 致谢

感谢 [莫愁](https://github.com/zk020106) 的 token，感谢 [老罗](https://github.com/luoqiz) 的 115 账号。

本项目参考了 [javdb-cli](https://github.com/FlanChanXwO/javdb-cli) 的部分实现，同时感谢社区 [LinuxDO](https://linux.do) 的帮助。

## 免责声明

本项目仅供学习、研究和技术交流使用。项目作者与任何第三方服务、原始应用或内容提供方无关。
使用者应自行遵守当地法律法规及相关服务条款。因使用本项目产生的任何法律、版权、账号、数据或财务风险均由使用者自行承担。

## License

[GNU GPL v3](./LICENSE)
