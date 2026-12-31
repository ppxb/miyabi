# Miyabi

A one-stop Jav management platform.

Miyabi supports direct integration with 115, Guangya, PikPak, and local media for scraping and subscriptions, and can also serve as an underlying service for Emby / Jellyfin.

[Telegram Channel](https://t.me/miyabi_cn) | [中文](README_CN.md)

> [!IMPORTANT]
> We strongly recommend deploying this project with AI. In mainland China, you can use [https://docker.1ms.run](https://docker.1ms.run) for Docker image acceleration.

## Quick Start

Create a `docker-compose.yml` file:

```yaml
services:
  miyabi:
    image: ghcr.io/ppxb/miyabi:latest
    container_name: miyabi
    restart: unless-stopped
    security_opt:
      - no-new-privileges:true
    ports:
      # When using a reverse proxy, change this to "127.0.0.1:8080:8080" to listen on the host loopback only
      - "8080:8080"
    volumes:
      - /path/to/data:/app/data
    environment:
      - MIYABI_ACCESS_PASSWORD=change-this-password
```

Start the service and view logs:

```bash
docker compose up -d
docker logs -f miyabi
```

After startup, visit `http://<server-ip>:8080`.

Upgrade:

```bash
docker compose pull && docker compose up -d
```

## Configuration

All settings are configured through environment variables. Defaults are used when a variable is unset; the listen address and data directory cannot be explicitly empty.

> [!IMPORTANT]
> Leaving `MIYABI_ACCESS_PASSWORD` empty disables the access gate. **We strongly recommend enabling it**, especially when the service is exposed to the public internet.

| Variable                 | Purpose                                                                 | Default                                               |
| ------------------------ | ----------------------------------------------------------------------- | ----------------------------------------------------- |
| `MIYABI_ACCESS_PASSWORD` | Web access password                                                     | Empty; access gate disabled                           |
| `MIYABI_TRUSTED_PROXIES` | Trusted proxy IPs or CIDRs used to identify client IPs, comma-separated | Empty; trust no proxies                               |
| `MIYABI_LOG_LEVEL`       | Log level: `debug`, `info`, `warn`, or `error`                          | `info`                                                |
| `MIYABI_LISTEN`          | HTTP listen address                                                     | `:8080`                                               |
| `MIYABI_DATA_DIR`        | SQLite and image cache directory                                        | `/app/data` in the container, `./data` for the binary |
| `MIYABI_EMBY_DIR`        | STRM and media export directory shared by Emby and Jellyfin             | `$MIYABI_DATA_DIR/emby`                               |

If deployed behind a reverse proxy such as nginx, set `MIYABI_TRUSTED_PROXIES` to the IP used by the proxy to connect to Miyabi so client IPs are identified correctly.

> [!NOTE]
> Emby and Jellyfin settings (STRM/metadata output directory, server address, API key, library path, etc.) and the Miyabi external service address are configured in the Web UI under Settings → Output Targets after startup; when the external address is left empty it is inferred from the listen port and LAN IP. The default output directory is `/app/data/emby` (host: `/path/to/data/emby`); mount it into the Emby and Jellyfin containers as a media library. The Emby/Jellyfin **Preload media info** switch is off by default; enable it when server deployments fetch raw media slowly.
>
> Miyabi also embeds a built-in Emby-compatible server for Emby-protocol players. Enable it and set its username and password in Settings → Output Targets → Built-in Emby; once saved it is reachable at `http://<host>:<port>` (or under `/emby`). It lists the movie library, returns direct-play stream URLs without transcoding, and synchronises playback progress with Miyabi's watch history. The stream URLs use the Miyabi external service address from Settings → Output Targets, so configure it when players connect through a different address or port.

## FAQ

1. **Online playback goes black while audio or progress continues**

   The online player does not support the current video source. Switch the quality or use the local player instead.

2. **Will Miyabi retry a failed offline download submission? Why can't I always cancel immediately?**

   An invalid magnet link creates no task. If the cloud drive rejects a submission and no earlier attempt is pending, the task shows as failed and you can cancel it immediately. For temporary errors, Miyabi retries each magnet up to five times, normally after intervals of 1, 2, 4, 8, and 16 minutes. The drive may require a longer wait when rate limiting applies. Restarting Miyabi preserves the retry count.

   A timed-out request may have reached the drive. Miyabi checks the drive's task list before trying again. If retries stop while the outcome is still unknown, check the task in the drive's app before selecting **Cancel**. If the task still doesn't appear, select **Cancel** again at least 10 minutes after your first cancellation request to close the local record.

3. **Playing a Guangya movie fails, or SenPlayer reports it cannot get the playback stream?**

   Guangya does not support transcoding (HTTP 502 from `/api/play/qualities` is expected) and rate-limits URL generation and CDN downloads by source IP:
   - Do not call `api.guangyapan.com` directly from the server IP (it returns throttled links); route both `api.guangyapan.com` and `*.guangyacdn.com` through a proxy node by domain.
   - Emby runs ffprobe synchronously during the first PlaybackInfo and can exceed SenPlayer's 30-second timeout; enable **Preload media info** (`warm_media`, off by default) so Miyabi warms missing `.strm` media info in the background.
   - Use MediaInfoKeeper for direct playback (see below); older fntv-proxy builds drop `PlaySessionId`, which breaks progress sync.

4. **How should MediaInfoKeeper be used with Miyabi?**

   Use MediaInfoKeeper only to make Emby return 302 for `.strm` streams (it leaves PlaybackInfo and `PlaySessionId` intact):
   - Enable only `Enhance` → **Video Strm direct redirect** (`EnableStrmVideoDirectRedirect`); disable **Follow 302** (`StrmVideoDirectRedirectFollow302`), which can add about 3 seconds to a slow cold link resolution.
   - Keep preloading in Miyabi; disable the plugin's `EnableMediaInfoPrefetch`, `ExtractMediaInfoOnItemDetail`, and the item-added media-info extraction/refresh tasks on the main page.
   - Disable enhancements that may conflict with Miyabi's metadata/NFO export/refresh notifications: `EnableNfoMetadataEnhance`, `EnableNotificationEnhance`, `TakeOverRefreshQueue`, `EnableEpisodeImageAspectRatioOptimize`, `EnableEpisodeBackdropFallback`, `EnableAudioAlbumPrimaryFallback`, `EnableIntroMarkerCards`, `EnableDetailedNetworkRequestLogging`, and under `MetaData` the title/TVDB fallbacks, episode group, and missing-episodes enhancement.

5. **Actor filmography does not load, or logs show `resolved to private/loopback IP 198.18.0.x`?**

   When Clash / mihomo on the server runs TUN with DNS in `fake-ip` mode, source domains (such as `avactress.net` and `minnano-av.com`) resolve to Fake-IP addresses in `198.18.0.0/15`. Miyabi's SSRF protection rejects private/loopback addresses, so the actor filmography endpoint returns 500; avatars, scraping, and actor enrichment may also fail. Change mihomo's `dns.enhanced-mode` to `redir-host` (or exclude the affected domains in `fake-ip-filter`) so domains resolve to real public IPs, then reload mihomo and refresh the page.

## NSFW Warning

This software may contain nudity, violence, sexual content, or other offensive material. Do not use it in public places to avoid unnecessary conflict.

## Acknowledgements

Thanks to [莫愁](https://github.com/zk020106) for the token and [老罗](https://github.com/luoqiz) for the 115 account.

Thanks also to the [LinuxDO](https://linux.do) community for its support.

## Disclaimer

This project is intended for learning, research, and technical exchange only. The project author is not affiliated with any third-party service, application, or content provider.
Users are responsible for complying with local laws and regulations and applicable terms of service. Any legal, copyright, account, data, or financial risks arising from the use of this project are borne solely by the user.

## License

[GNU GPL v3](./LICENSE)
