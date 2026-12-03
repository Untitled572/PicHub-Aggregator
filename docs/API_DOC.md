# API Documentation

> **交互式文档 (Swagger UI):** `http://<host>:5721/swagger/`，OpenAPI 定义见 `/swagger/doc.json`。
> 默认开启；设置环境变量 `SWAGGER_ENABLED=false` 可关闭。

## Health Check

```
GET /ping
```

Response: `{"status":"ok"}`

## Random Image Distribution

```
GET /random?category=landscape&format=json&orientation=horizontal
```

**Parameters:**
- `category` (optional): Filter by category. Comma-separated for multiple: `?category=avatar,anime`
- `format` (optional): Set to `json` for JSON response instead of 302 redirect
- `orientation` (optional): Filter by image orientation (`horizontal` / `vertical`). Requires `proxy_mode=true`.

**Default response:** HTTP 302 redirect to image URL
**JSON response:** `{"url":"...","local_url":"...","source":"...","categories":["..."],"file_id":"...","width":1920,"height":1080,"format":"jpeg","image_id":1}`

**orientation 说明：** 基于图片真实宽高过滤（`image.DecodeConfig`），不依赖分类标签。仅在 `proxy_mode=true` 时生效。不匹配时自动重试其他图源。

**自适应标签：** 请求分类包含 `adaptive` 时，不再要求图源绑定同名标签。绑定自适应的地址透传客户端 UA，由上游选择方向；其他地址按 UA 匹配横屏或竖屏标签，没有方向标签的地址按图片实际宽高校验。手机和平板对应竖屏，电脑对应横屏，无法识别 UA 时不限制方向。显式 `orientation` 优先。未指定时，横屏和竖屏同时勾选会保留两种方向，单选横屏或竖屏则按所选标签取图。缓存按图片实际方向筛选，没命中时会实时向上游取图。独占标签仍需显式指定；调试模式沿用这套规则，但不读写缓存池。

**Exclusive Tag 说明：** 带有 `exclusive: true` 标记的独占标签（如 `nsfw` / `square`）不会被匿名/未指定标签的随机请求抽中。仅当客户端在请求参数中显式指定 `?category=nsfw` 或绑定该 Tag 时方可触发该类图源分发。独占标签由用户在控制台自行添加/标记，非系统预设。

**Note:** 速率限制基于内存实现（单实例），多实例负载均衡场景下各实例独立计数。多实例部署建议配合 sticky session 或外部 Redis。

## Custom Endpoint Distribution (自定义分发端点)

与 `/random` 完全同功能的多条分发接口，可在控制台【接口管理】创建并独立绑定标签。

```
GET /e/{name}?category=landscape&format=json&orientation=horizontal
```

**参数：** 与 `/random` 完全一致（`category` / `format` / `orientation`）。
**行为：** `?category` 为空时，fallback 到该端点自身绑定的标签；端点不存在或已停用返回 404。与 `/random` 共享同一分发池与 per-IP 限流计数。

**管理接口：**

| Method | Path | Description |
|--------|------|-------------|
| GET | `/api/endpoints` | List all endpoints (auth) |
| POST | `/api/endpoints` | Create endpoint (auth) |
| PUT | `/api/endpoints/:id` | Update endpoint: rename / bound_tags / enabled (auth) |
| DELETE | `/api/endpoints/:id` | Delete endpoint (auth) |
| POST | `/api/endpoints/:id/toggle` | Enable/disable endpoint (auth) |

**Endpoint JSON:** `{"id":1,"name":"anime","bound_tags":["horizontal"],"enabled":true}`
**名称规则：** 小写字母/数字/连字符，全局唯一。

## Smart Detect

```
POST /random/detect
Content-Type: application/json

{"url": "https://api.example.com/image"}
```

返回响应类型、响应头及 JSON 结构。需要管理权限（开放模式除外）。只接受不含账号密码的 HTTP/HTTPS 公网地址；DNS 解析结果会在实际连接前校验，重定向目标也受相同限制。整个探测最多 10 秒，非图片响应体最多 2 MiB，不使用系统环境代理。私网和回环地址不能通过此入口探测；已配置图源的取图和健康检测沿用原有网络配置。

## API Sources CRUD

| Method | Path | Description |
|--------|------|-------------|
| GET | `/api/sources` | List all sources |
| GET | `/api/sources/:id` | Get single source |
| POST | `/api/sources` | Create source |
| PUT | `/api/sources/:id` | Update source |
| DELETE | `/api/sources/:id` | Delete source |
| POST | `/api/sources/:id/toggle` | Enable/disable source |

**Source JSON:**
```json
{
  "name": "My Source",
  "url": "https://picsum.photos/200",
  "resp_type": "json",
  "json_path": "data.url",
  "weight": 50,
  "default_query": "format=json",
  "categories": ["avatar", "landscape"],
  "headers": {"Referer": "https://example.com"},
  "params": [
    {"key": "type", "value": "pc", "categories": ["horizontal"], "weight": 50},
    {"key": "/mobile.php", "value": "手机专区", "categories": ["vertical"], "weight": 50}
  ],
  "enabled": true
}
```

**Sub-API & Query Params (子 API 链接与参数分支说明):**
- 支持在 `params` 中定义参数分支（如 `key: "type", value: "pc"`）或独立的子 API 链接（如 `key: "/mobile.php", value: "手机专区"` 或完整 URL `https://...`）。
- 参数变体继承主图源设置，可单独绑定 Tag 和权重。分发记录会标明实际使用的图源和变体，例如 `My Source › 手机专区 (/mobile.php)`。

## Health Check

```
POST /api/sources/health-check
```

Checks enabled sources by requesting the main URL and each deduplicated parameter variant with the same default parameters, headers, and proxy settings used for distribution. A source passes when at least one address returns an image response or a valid HTTP/HTTPS image URL in a redirect, JSON field, or text response. Results include the number of passing requests and failure reasons. The request timeout uses the configured `timeout` setting. A pass does not guarantee that a later image download will succeed; a failed request means only that this check failed.

### 预取池状态

`GET /api/health/prefetch` 返回当前库存、目标容量以及按方向、标签和图源的分布。此接口需要管理权限，读取时不触发上游取图。

### 单个图源手动检测

`POST /api/sources/{id}/health-check`（需要管理权限）只检测指定图源的主地址和配置分支，返回一个 `HealthResult`，并更新该图源的健康结果。不会触发其他图源检测，也不会清空其他图源已有结果。健康检测页每行的“检测”按钮调用此接口。

## Settings

| Method | Path | Description |
|--------|------|-------------|
| GET | `/api/settings` | Get settings |
| PUT | `/api/settings` | Update settings |

**Settings JSON:**
```json
{
  "proxy_mode": false,
  "proxy_enabled": false,
  "proxy_url": "http://127.0.0.1:7890",
  "pool_size": 120,
  "cache_max_mb": 200,
  "cache_max_images": 220,
  "cache_ttl": 60,
  "min_resolution": "1920x1080",
  "rate_limit": 60,
  "timeout": 3000,
  "health_check_interval": -1,
  "max_history_records": 60,
  "bound_tags": ["horizontal"],
  "admin_token": "",
  "saved_images_dir": "./data/saved",
  "login_enabled": false,
  "admin_username": "admin",
  "session_hours": 3
}
```

预取池默认目标是 120 张。补池优先照顾有可用图源且库存较少的标签，每个标签目标最多 15 张，图源分支共用各自图源的请求间隔。普通图源每 2 秒最多发起一次预取，同一图源或主机的两次预取至少间隔 10 秒。开启 `prefetch_unlimited` 的图源各自预取，每秒最多发起一次，上一次未结束时不会重叠请求；图源接口超时至少为 10 秒，实际设置更长时按设置值执行。这些请求不占普通图源的补池间隔。收到 HTTP 429 时遵循 Retry-After 并至少等待 1 分钟，收到 HTTP 403 时暂停该图源的后台预取 10 分钟。分类与方向同时筛选时，可用库存取决于两项都符合的图片数量。

已入池的图片会保留到分发，重启服务、停用或删除图源、图源故障和降低预取目标都不会移除已有库存。满池时停止补充，未命中的请求会尝试实时取图。磁盘大小和数量限制只淘汰普通缓存。手动检测验证主地址及分支的响应，预取反馈还包含图片下载和解码结果。图片低于缓存最低分辨率或本地写入失败时，该次尝试不会降低图源健康评分。


**Note:** `min_resolution` 仅在 `proxy_mode=true` 时生效，输入 `0` 关闭分辨率过滤。`proxy_enabled` 与 `proxy_url` 用于配置抓取图源时的 HTTP/HTTPS 代理。

**登录保护相关字段:**
- `login_enabled` (bool): 启用用户名+密码登录保护（默认关闭）。配置账号后，所有管理接口（包括 GET 读取、导出和检测）需携带登录会话 token 或旧版 admin_token。
- `admin_username` (string): 登录用户名。
- `admin_password` (string, 仅写): 设置新密码时提交（**明文即可，前端自动转 MD5 摘要**），留空表示不修改。不会在响应中回显。
- `session_hours` (number): 会话有效时长（默认 3 小时），每次请求自动滑动续期；服务重启后会话清空需重新登录。

## Authentication (登录鉴权)

### 登录

```
POST /api/login
Content-Type: application/json

{"username": "admin", "password": "<MD5摘要>"}
```

成功返回 `{"token": "..."}`；失败返回 401（含 500~2000ms 随机延迟防爆破）。仅当 `login_enabled=true` 且已配置用户名密码时可用。

### 登出

```
POST /api/logout
Authorization: Bearer <token>
```

使当前会话 token 失效（幂等）。

### 鉴权规则

- **管理接口**（/api/*，不含登录和登录状态查询；以及 /random/detect）：携带 `Authorization: Bearer <token>`。token 为登录会话令牌，或旧版 `admin_token`（`login_enabled=true` 时仍兼容）。
- **开放模式与首次初始化**：未配置管理令牌，且登录关闭或账号密码尚未配齐时，管理接口保持开放，便于初始化。公网部署前应完成账号设置并启用登录。已有管理令牌时，即使账号未配齐也必须验证令牌。
- **公共接口**：/ping、/random、/e/:name、/images/:file_id 保持公开。
- **登录状态**：GET /api/auth/check 公开返回 valid、login_enabled、configured、auth_required、token_only，不返回账号和配置内容。仅配置管理令牌时，登录页可直接验证令牌。
- **凭据变更**（修改密码/用户名/开关登录）：所有已签发会话立即失效，需重新登录。
- **会话存储**：内存实现，重启失效；单实例部署限制。
- **前端行为**：收到 401 自动清除本地 token 并跳转 `/login` 登录页。
- **响应头**：所有接口返回 `X-Server-Time`（服务器毫秒时间戳），前端用于检测客户端/服务端时差漂移（>30 分钟告警）。

## Tags

| Method | Path | Description |
|--------|------|-------------|
| GET | `/api/tags` | Get all tags |
| PUT | `/api/tags` | Update tags (full replacement) |

**Tags JSON:**
```json
[
  {"id": "horizontal", "name": "横屏", "system": true},
  {"id": "vertical", "name": "竖屏", "system": true},
  {"id": "adaptive", "name": "自适应", "system": true},
  {"id": "square", "name": "正方形头像", "exclusive": true}
]
```

**Tags 分类说明：**
- `system: true`：系统内置的只读标签（`横屏`、`竖屏`、`自适应`），前端归集于【系统内置标签框】展示。
- `exclusive: true`：独占隔离标签（如 `square`），仅在明确指定该标签时触发抽中分发。独占标签由用户自行添加/标记。

## Health Status

```
GET /api/health
```

Returns cached health check results with last run timestamp.

## Android App Feedback

| Method | Path | Auth | Response |
| ------ | ---- | ---- | -------- |
| GET | `/api/app-key` | Admin | `200`，`{"configured":true}` |
| POST | `/api/app-key` | Admin | `201`，`{"key":"ph_app_..."}`。生成新密钥后旧密钥立即失效。 |
| DELETE | `/api/app-key` | Admin | `204`，撤销当前密钥。 |
| GET | `/api/app/auth/check` | App 密钥 | `204`，验证权限。 |
| GET | `/api/app/endpoints` | App 密钥 | `200`，返回启用的自定义接口及其绑定标签。 |
| GET | `/api/app/tags` | App 密钥 | `200`，返回可选标签 `tags`。App 将所选标签作为取图请求的 `category` 参数。 |
| GET | `/api/app/sources` | App 密钥 | `200`，返回可选图源 `sources`，每项包含 `id` 和 `name`。 |
| POST | `/api/app/feedback` | App 密钥 | 带分发引用并声明 `Accept: application/json` 时返回 `200` 和当前状态。其他成功请求返回 `204`。 |

App 未勾选图源时沿用分发接口的默认选源规则。勾选后会对 `/random` 或 `/e/{name}` 传入逗号分隔的 `source_ids`，只从这些图源的预取库存或上游取图。标签和方向限制同时生效。

App 使用 `Authorization: Bearer <App 密钥>`。反馈提交 `image_id`、取图返回的 `distribution_ref`、唯一 `request_id` 和 `vote`。赞、踩、撤销分别为 `like`、`dislike`、`none`。重试同一操作时复用 `request_id`，改选时用新 ID。

## 统计和图片反馈

| 方法 | 路径 | 用途 |
| --- | --- | --- |
| GET | `/api/stats` | 统计数据 |
| GET | `/api/stats/history` | 分发历史，含当前 `feedback`、可否操作的 `feedback_supported` 和反馈对象 `feedback_target` |
| PUT | `/api/stats/history/:id/feedback` | 用历史记录 ID 提交 `{"vote":"like","request_id":"<UUID>"}`，返回 `{"vote":"like"}` |
| GET / PUT | `/api/settings/curator-feedback` | 读取或保存联动地址和启用状态。令牌为只写字段，响应只返回 `token_configured`。 |
| POST | `/api/settings/curator-feedback/test` | 测试地址和令牌，不保存配置或写入评价。 |

网页和 App 共用赞踩状态。普通图源的赞踩仍调整权重，撤销时恢复该次评分实际产生的变动。已绑定的 Curator 图片按作品 ID 和页码反馈给 Curator，图源权重保持原值。

在「设置 → 安全鉴权 → Pixiv Curator 赞踩联动」填写 Curator 的 HTTPS 地址和管理令牌。取图源需用同一地址的 JSON 接口。联动保存后新取到的图片会记录作品 ID 和页码。缺少身份的历史图片会提示暂不支持联动。Curator 返回的已确认状态用于同步 PicHub 的 App 和网页。

**GET /api/stats Response:**
```json
{
  "today": {
    "total": 428,
    "tags": [
      {"tag_id": "horizontal", "count": 215},
      {"tag_id": "vertical", "count": 150}
    ],
    "sources": [
      {"source_id": 1, "source_name": "Picsum", "hit_count": 150}
    ]
  },
  "total": {
    "total_requests": 28471
  }
}
```

**GET /api/stats/history?limit=20&offset=0**
- `limit`: Number of records (max 200, default 20)
- `offset`: Pagination offset (default 0)
- `revision`：可选，传入上次响应的版本号。若没有新分发或反馈，服务最多等待 20 秒并返回 HTTP 204。收到变更时立即返回当前页及新版本号。

Response (包含 `is_saved` 用于前端点亮 ❤️ 按钮):
```json
{
  "history": [
    {
      "id": 1,
      "image_url": "/images/a1b2c3d4",
      "source_id": 1,
      "source_name": "Picsum",
      "categories": "[\"horizontal\"]",
      "created_at": "2026-07-29 14:30:22",
      "image_id": 1,
      "file_id": "a1b2c3d4e5f6...",
      "is_saved": true
    }
  ]
}
```

## Image Serving & Direct Download

```
GET /images/:file_id
```

Serves a cached image file directly. Returns `image/jpeg`, `image/png`, `image/gif`, or `image/webp` with `Cache-Control: public, max-age=86400`. Supports direct browser file downloading via `a.download`.

## Saved Images (离线保存图片库)

| Method | Path | Auth | Description |
|--------|------|------|-------------|
| POST | `/api/images/:id/save` | Admin | 纯文件转存（复制到 saved_images_dir，不改变权重，支持 `file_id` / `image_id`） |
| DELETE | `/api/images/:id/save` | Admin | 取消保存 |
| GET | `/api/images/saved` | Admin | 已保存图片列表（分页/无限滚动） |

**前端视图模式 (Saved Gallery Views):**
- 📋 **列表视图**：经典表格呈现，适合精细化管理与信息比对。
- 🖼️ **小图图墙**：高密度卡片，包含全量元数据与一键【下载】到本地功能。
- 🏙️ **大图图墙**：无圆角无边框巨幅全图瀑布流拼接，取消分页栏，采用 `IntersectionObserver` 无限滚动与 `loading="lazy"` 按需懒加载。

**GET /api/images/saved?limit=20&offset=0**
```json
{
  "images": [
    {
      "id": 1,
      "file_id": "a1b2c3d4",
      "source_name": "Picsum",
      "width": 1920,
      "height": 1080,
      "format": "jpeg",
      "file_size": 245760,
      "original_url": "https://picsum.photos/1920/1080",
      "saved_at": "2026-07-29T15:00:00Z"
    }
  ],
  "total": 5,
  "limit": 20,
  "offset": 0
}
```

## Export / Import

| Method | Path | Description |
|--------|------|-------------|
| GET | `/api/export?scope=config,stats,images` | Download backup with Bearer authentication (JSON, or ZIP when images are included) |
| POST | `/api/export` | Export all rules (filters sensitive headers) |
| POST | `/api/import` | Import rules from JSON |

## 临时图源调试

管理接口（沿用管理鉴权）：GET /api/debug/source 读取状态；PUT /api/debug/source，提交 {"source_id": 123} 开启或切换；DELETE /api/debug/source 退出。

开启后，/random 与已有自定义分发接口只使用指定图源，沿用普通分发的分类匹配、参数分支及默认参数，并应用方向筛选；没有匹配分类或图片方向不符时返回失败，不切换其他图源。指定方向（或按 UA 推断方向）时，即使 format=json 或直连模式，也会在内存中读取图片尺寸验证，不写入本地缓存。不读取任何已有图片缓存或预取池，不回退到其他图源，不写入新的图片缓存；成功取图会计入使用统计和图片历史，保存本次上游图片地址，不生成本地图片文件；后台补池暂停。开启时等待已开始的取图/补池任务结束，原有缓存保留。中转模式用内存转发图片（上限 32 MiB），format=json 返回本次提取的上游地址而不生成 local_url。已知 file_id 的 /images/ 地址仍可访问，此功能不禁止直接查看已有缓存。

可用于调试已停用或暂停分发的图源，不改变启停状态和权重。状态只存于当前进程，退出或服务重启后恢复普通分发；多实例各自生效。其他管理操作如手动删除缓存仍按原有行为执行。

调试状态读取使用独立快照，不等待正在进行的取图/补池任务。返回的 switching 表示正在等待切换完成；enabled 和 source_id 仍代表已生效的状态。控制台各页共享调试横幅并定期同步状态，读取失败或超时后显示错误及重试入口，不无限显示加载中。上游返回 404 NO_MATCH 时表示没有符合条件的图片，取图错误会指出图源及已脱敏的请求地址。

调试取图分阶段计时：图源接口的响应头及 JSON/文本响应使用系统 timeout；图片响应头和完整图片下载使用独立的 30 秒时限。若图源直接返回图片，响应头收到后会给响应体独立的 30 秒下载时间，复用同一响应，不重复随机选图。客户端断开会取消调试请求。失败信息及日志标明图源接口、图片下载或图片校验阶段，并用请求 ID 关联访问日志。上游分发历史只证明选图完成，不证明 Hub 已下载或已送达浏览器。

健康检测的默认定时间隔为 -1，表示不安排定时检测；正数表示分钟数。启动检测、新增图源触发和手动检测保持原有行为，间隔修改后重启生效。新图片预取的获取、下载或校验失败会产生失败反馈，只有实际加入缓存池后才产生成功反馈；命中已有池库存、容量已满或没有可请求的候选不产生新样本。健康结果 origin=cache 表示缓存入池反馈，未标注该来源的结果为主动检测。
