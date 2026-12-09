# 开发与贡献

Antigravity2API 是单个 Go 进程：公开协议适配、账户池、上游客户端、请求账本、管理 API 与内嵌的 React 管理端都在同一监听上运行。上游请求的格式、身份与伴随请求见 [协议参考](protocol.md)，日志与请求账本见 [运行日志与请求账本](logging.md)，对齐官方新版本的方法见 [逆向指南](reverse-engineering.md)。

## 1. 环境与构建

| 场景 | 必需组件 |
| --- | --- |
| 运行 Release | 对应平台的可执行文件或安装包 |
| 命令行版源码构建 | Go 1.27、Node.js 22.22+ 或 24+、pnpm 11.10 |
| 桌面版源码构建 | 另需 Wails v3 CLI `v3.0.0-beta.29`；macOS 与 Linux 需要 CGO |
| Linux 桌面版 | `libgtk-3-dev`、`libwebkit2gtk-4.1-dev`，构建标签另加 `gtk3` |

Go 程序以 `go:embed` 内嵌 `internal/webui/dist`，构建 Go 之前先构建前端。前端构建产物除 `index.html` 外只保留 gzip 文件（`vite-plugin-compression2`，level 9）：

```bash
cd web
pnpm install --frozen-lockfile
pnpm run build          # 输出到 ../internal/webui/dist
cd ..
go build ./cmd/antigravity2api                          # 命令行版
go build -tags desktop,production ./cmd/antigravity2api # 桌面版
```

构建与本地联调说明：

- Windows 构建前用 `wails3 generate syso` 生成图标、清单与版本信息资源，命令行版与桌面版都带这些资源；桌面版另加 `-ldflags='-H windowsgui'`
- 前端通过 Vite 别名 `@server-messages` 引入 `internal/i18n/messages/` 中的服务端翻译表
- 前端开发时运行 `pnpm dev`，Vite 将 `/api`、`/v1` 与 `/v1beta` 代理到 `http://127.0.0.1:8017`

前端检查与 CI 相同：

```bash
pnpm run lint
pnpm run typecheck
pnpm run format:check
```

### CI 与发布

`.github/workflows/checks.yml` 在 PR 与推送 `main` 时运行，并由 `build.yml` 经 `workflow_call` 复用：

| 作业 | 内容 | 产物 |
| --- | --- | --- |
| `web` | 前端构建 | `internal/webui/dist` |
| `web-checks` | 前端类型检查、lint 与格式检查 | — |
| `checks` | `go test` 与 `go vet` 两个并行任务 | — |

`.github/workflows/build.yml` 在推送 `v*` 标签与手动触发时运行，各平台包在前端构建完成后与检查并行构建，检查与全部包都通过后才发布：

| 作业 | 内容 | 产物 |
| --- | --- | --- |
| `web` | 前端构建 | `internal/webui/dist` |
| `checks` | 依赖 `web`，复用 `checks.yml`（`build-web: false`，取 `web` 的产物） | — |
| `version` | 解析版本 | — |
| `headless` | 每个目标一个并行任务交叉编译 | Linux 与 macOS 共 4 个命令行包 |
| `desktop-windows` | `desktop,production` 构建，GUI 子系统，`build/windows/syso.sh` 以 binutils 的 windres 生成图标、清单与版本信息资源 | `<版本>-windows-amd64.zip` |
| `desktop-macos` | arm64 与 amd64 合并为通用二进制，ad-hoc 签名的 `Antigravity2API.app` | `desktop-<版本>-darwin-universal.tar.gz` |
| `desktop-linux` | amd64 与 arm64，在 Ubuntu 22.04 以 GTK 3 与 WebKitGTK 4.1 构建（glibc 2.35） | `desktop-<版本>-linux-<架构>.tar.gz` |
| `release` | 依赖 `checks` 与四个打包作业，推送标签时发布 Release | GitHub Release |
| `docker` | 依赖 `checks` 与 `headless`，以 `target: release` 打包 Linux 镜像按 digest 推送 | `linux/amd64`、`linux/arm64` 镜像 digest |
| `docker-manifest` | 依赖 `docker`，合并多架构镜像清单并打标签 | `ghcr.io/mag1cfall/antigravity2api` |

- 工具链：全部作业设 `GOTOOLCHAIN=local`；`web` 用 Node.js 22.23.3 与 `web/package.json` 的 `packageManager` 指定的 pnpm 11.10.0；`checks` 与四个发布构建作业均按 `go.mod` 固定使用 Go 1.27.3（保留扩展 50 ML-DSA 签名算法以对齐官方 2.39.0 ClientHello）；macOS 最低系统版本经 `CGO_CPPFLAGS` 与 `CGO_LDFLAGS` 传入，cgo 保留默认的 `-O2 -g`
- 编译缓存：各 Go 作业经 `actions/cache` 按作业、Go 版本与 `go.sum` 恢复模块与编译缓存；`checks` 只在 `main` 上保存，各平台构建作业每次结束时保存，`main` 上手动触发保存的缓存可供后续标签构建恢复
- 包版本：标签构建为标签名，其余构建为提交号前 7 位，用于包名与可执行文件资源；资源与桌面包的数字版本去掉 `v` 与 `-` 之后的部分，非标签构建为 `0.0.0`。程序报告的版本取 Go 构建信息中的模块版本（见[在线更新](#在线更新)）
- 命令行包：`linux/amd64`、`linux/arm64`、`darwin/amd64`、`darwin/arm64`，`CGO_ENABLED=0`、`-trimpath -ldflags='-s -w'`，tar.gz 中只有 `antigravity2api`
- Windows 包：zip 中只有桌面版 `antigravity2api.exe`（`-H windowsgui`）；首个参数是子命令时附加启动它的控制台，没有控制台时新建一个，重定向的标准输入输出保持不变；只带 `--listen`、`--hidden` 等启动参数时不打开控制台
- 桌面包：macOS 为通用 `Antigravity2API.app` 的 tar.gz，Linux 为只含 `antigravity2api` 的 tar.gz
- 包名：Windows 包与命令行包为 `antigravity2api-<版本>-<系统>-<架构>`，macOS 与 Linux 桌面包为 `antigravity2api-desktop-<版本>-<平台>`
- Release：标签含 `-` 时标为预发布，说明由 GitHub 生成
- 镜像：`docker` 以预编译的 `linux/amd64` 与 `linux/arm64` 二进制分别推送 digest，`docker-manifest` 合并为多架构清单并打 Git 标签原文（如 `v0.1.3`），标签不含 `-` 时另推 `latest`
- Issue 与 PR：`.github/ISSUE_TEMPLATE/` 有问题反馈、功能建议与其他三种模板，不开放空白 Issue，各有一项必填；`issue-limit.yml` 在维护者以外的用户同时打开超过 3 个 Issue 时自动关闭新的并留言说明；`pull_request_template.md` 分改动与验证两节，并列出写给 AI Agent 的修改约束
- `Dockerfile` 含五个阶段：
  - `web`：`node:22-trixie-slim` 经 corepack 启用 pnpm，复制 `web/` 与 `internal/i18n/messages/` 构建前端
  - `build`：`golang:1.27.3-trixie` 以 `CGO_ENABLED=0` 交叉编译二进制（Go 内嵌 `time/tzdata`）
  - `runtime`：`debian:trixie-slim` 安装 `ca-certificates`，工作目录 `/data`，`LISTEN=0.0.0.0:8017`，暴露 8017，`HEALTHCHECK` 每 30 秒运行 `antigravity2api health`（请求 `GET /health`，返回 `{"status":"ok"}`，不写访问日志），默认命令 `antigravity2api serve`
  - `release`：基于 `runtime`，直接打入 CI `headless` 作业预编译的二进制
  - 默认终段：基于 `runtime`，复制 `build` 阶段的二进制，供本地 `docker build` 源码构建

## 2. 目录、组件与依赖

```text
cmd/antigravity2api/   # 子命令、命令行版与桌面版入口（构建标签 desktop）
internal/
  antigravity/         # 上游客户端：OAuth、设备档案、初始化、伴随请求、目录、信封、SSE 解码、图像与语音转写
  api/                 # OpenAI、Anthropic、Gemini 公开协议，Files、Images、Audio、Interactions
  app/                 # 监听装配、访问日志、请求记录、管理 API、管理事件流、登录与配对、版本检查
  auth/                # auth/<账户>/ 的读写与官方客户端凭据导入
  balancer/            # 账户池：模型可用性、冷却、并发槽位、会话粘连
  config/              # .env 读取、校验、保存与代理选择
  proxypool/           # PROXY 代理池：账户绑定、检测与改绑
  desktop/             # Wails 窗口、托盘、单实例与开机启动
  i18n/                # 服务端简体中文文案的六语翻译表与系统语言检测
  logging/             # slog 输出、日志文件轮转与崩溃文件
  prompt/              # 各系统提示档位的官方段与 user 轮模板
  requestdb/           # SQLite 请求账本、汇总、额度快照、日志与费用估算
  robustio/            # Windows 文件占用重试的原子替换
  service/             # 生成服务：模型解析、会话记录、请求改写、输出核对、换号与账户生命周期
  sqlitedb/            # SQLite 库的打开：连接参数、按建表语句整理表结构、空闲页回收
  statedb/             # Responses 与 Interactions 续接节点的 SQLite 存储
  tokencount/          # Gemma 3、cl100k_base 与 o200k_base 分词的本地 token 估算
  webui/               # 内嵌管理端静态资源
rules/                 # go:embed 内置上游拒绝句规则文件 rejected.txt
web/                   # 管理端源码（React 19、Vite、Tailwind CSS）
build/                 # 桌面版图标、Windows 清单与版本信息、Info.plist
```

`build/` 中的打包资源，`0.0.0` 在 CI 中替换为数字版本：

| 文件 | 关键字段 |
| --- | --- |
| `darwin/Info.plist` | `CFBundleIdentifier` 为 `com.mag1cfall.antigravity2api` |
| `darwin/Info.plist` | `CFBundleName` 为 `Antigravity2API`，`CFBundleExecutable` 为 `antigravity2api` |
| `darwin/Info.plist` | `CFBundleIconFile` 为 `icons`，对应 `darwin/icons.icns` |
| `darwin/Info.plist` | `LSMinimumSystemVersion` 为 `12.0.0`，`NSHighResolutionCapable` 为 `true` |
| `darwin/Info.plist` | `NSAppTransportSecurity.NSAllowsLocalNetworking` 为 `true` |
| `darwin/Info.plist` | `CFBundleVersion`、`CFBundleShortVersionString` 为版本占位 |
| `windows/wails.exe.manifest` | `assemblyIdentity` 名称 `com.mag1cfall.antigravity2api` |
| `windows/wails.exe.manifest` | 依赖 Common-Controls 6.0 |
| `windows/wails.exe.manifest` | `dpiAware` 为 `true/pm`，`dpiAwareness` 为 `permonitorv2,permonitor` |
| `windows/wails.exe.manifest` | `requestedExecutionLevel` 为 `asInvoker` |
| `windows/info.json` | `ProductName` 为 `Antigravity2API`，`CompanyName` 为 `Mag1cFall` |
| `windows/info.json` | `FileDescription` 为 `Google Antigravity API proxy` |
| `windows/info.json` | `LegalCopyright` 为 `Copyright (c) 2026 Mag1cFall` |
| `windows/icon.ico` | 可执行文件图标 |

依赖方向：

```text
cmd ──► app ──► api ──► antigravity, i18n, requestdb
 │       ├────► service ──► antigravity, auth, balancer, config, prompt, proxypool, requestdb, robustio, tokencount
 │       ├────► statedb ──► api, sqlitedb
 │       └────► antigravity, auth, config, logging, prompt, proxypool, requestdb, robustio, rules
 └────► desktop (antigravity, i18n), webui
```

各基础包依赖：

- `antigravity`、`i18n`、`proxypool`、`robustio`、`rules`、`sqlitedb`、`webui` 独立于其他内部包
- `requestdb` 依赖 `antigravity`、`sqlitedb`；`prompt` 依赖 `antigravity`、`rules`；`config` 依赖 `prompt`、`robustio`；`auth` 依赖 `antigravity`、`proxypool`、`robustio`；`logging` 只依赖 `config` 的日志文件大小常量
- `api` 通过 `antigravity.Service`（`Models`、`Generate`、`CountTokens`）与 `antigravity.LiveService`（`OpenLive`）调用生成服务，另依赖 `i18n`（对外错误英译）与 `requestdb`（读取 `Trace`）
- `service.Service` 实现 `antigravity.Service` 与 `antigravity.LiveService`；`app` 用 `recordingService` 包装它，在 `Generate` 与 `OpenLive` 开始时写请求日志并转发事件给请求记录

公开生成请求的处理链：

```text
HTTP 请求
  -> access：生成请求 ID，写 X-Request-ID，结束后写访问日志
  -> securityHeaders
  -> recordPublic（POST 或 /ws/，且 API key 与配置的某个 key 相同或未配置 key）：建立请求记录、管理端停止入口
  -> api：CORS、请求体上限、浏览器来源检查、API key、请求体解压、启动等待、Files 存储
  -> 协议适配：转成规范 GenerateRequest
  -> recordingService.Generate：写“请求开始”，转发事件并检测停顿
  -> service.Generate：解析模型、取得会话、改写请求、选账户、组装信封
  -> antigravity.Client.StreamGenerateContent -> DecodeStream
  -> service 输出处理：思考可见性、停止序列、工具约定、JSON 校验、输出上限
  -> 协议投影：SSE 或 JSON
  -> 请求结束：写入请求账本，推送 request 事件，写“请求完成”
```

`recordPublic` 的入账与请求体读取：

- `recordPublic` 位于 `api` 层之前：满足条件的 POST 与 `/ws/` 下的 Live WebSocket 请求都写入请求账本，包括随后被浏览器来源检查或请求体上限拒绝的请求；API key 不匹配的请求在进入账本前被跳过
- 读取请求体前先尝试解压 `gzip`、`x-gzip` 与 `zstd` 编码（解不开时交由 `api` 层返回错误）；`Content-Type` 为 `multipart/*` 时由处理函数边读边记下字节数与前 64 KiB；其余请求先整体读入，提取流式、模型与 Responses/Interactions 后台标记，再交给 `api` 层

`api` 层的公开接口规则：

- CORS：响应带 `Access-Control-Allow-Origin: *` 与 `Access-Control-Expose-Headers: *`；`OPTIONS` 预检回显 `Access-Control-Request-Headers`，允许 `GET, POST, PUT, DELETE, OPTIONS`，返回 204
- 请求体上限：716876456 字节（512 MiB 文件的 base64 长度加 1 MiB），超出时读取请求体失败并返回 400
- 浏览器来源：`API_KEYS` 为空时，`Origin` 为 `null`、无法解析，或为 `http`/`https` 且主机不是 localhost 与回环地址的请求按 API key 不匹配处理；配置了 key 时只校验 key
- API key：依次取 `X-Goog-API-Key`、`X-API-Key`、`Authorization: Bearer`、`?key=`，任一项与配置的某个 key 相同即通过，记录与用量按该 key 统计；`API_KEY_ACCOUNTS` 为该 key 绑定了账户时，请求只调度所绑账户；都不匹配时返回所属协议的认证错误
- 请求体解压：`Content-Encoding` 为空或 `identity` 时原样读取，为 `gzip`、`x-gzip` 或 `zstd` 时解压（解压后的正文同样受请求体上限限制），其他编码返回 415，正文不是所声明编码时返回 400
- 启动等待：服务启动且尚未有就绪账户期间，公开请求等待首次账户池刷新完成后继续处理
- 指定账户：`X-Antigravity-Account-Id` 请求头指定账户 ID，请求只在该账户上选号、不换到其他账户；账户不在账户库中返回 400，`API_KEY_ACCOUNTS` 为该 key 绑定了账户且不含它时返回 403，账户未就绪时返回带原因的 503，冷却中返回 429 与恢复时刻
- 认证错误的协议：
  - Gemini（带 key 返回 400 `INVALID_ARGUMENT`，不带 key 返回 403 `PERMISSION_DENIED`）：路径以 `/v1beta/`、`/upload/`、`/v1/interactions` 或 `/v1/cachedContents` 开头，或 `POST /v1/models/...`，或按 Gemini 方式鉴权（带 `X-Goog-API-Key` 或 `?key=` 且无 `Authorization`）访问 `/v1/models`、`/v1/models/...`、`/v1/files`、`/v1/files/...`
  - Anthropic（401 `authentication_error`）：路径以 `/v1/messages` 开头或带 `anthropic-version` 头
  - OpenAI（401 `invalid_api_key`）：其余路径；错误体见协议参考“错误映射”
- 未知路径：`/v1/`、`/v1beta/`、`/upload/`、`/ws/` 下的请求先经过上述中间件检查，再由 Go `ServeMux` 匹配端点；无匹配端点（路径不存在或方法不匹配，如 `GET /v1/chat/completions`）以所属协议的错误体返回 404；任一路径的 `OPTIONS` 返回 204
- 客户端 IP：取直连地址

## 3. 配置与持久状态

### 配置

配置项、默认值与含义见 README 的“环境变量”。读取顺序：

1. 当前目录的 `.env`；文件不存在时全部取默认值
2. 进程环境变量中的同名项覆盖文件值
3. 启动参数 `--listen`、`--auth`、`--runtime`、`--proxy` 覆盖 `LISTEN`、`AUTH_DIR`、`RUNTIME_DIR`、`PROXY`

- 取值无效的项按默认值运行，启动时每项记一条 WARN；`GET /api/settings` 的 `invalid` 列出配置项、原值与原因（`API_KEYS`、`PROXY`、`ADMIN_PASSWORD` 省略原值）
- 进程环境变量决定的项列在 `GET /api/settings` 的 `environment`，设置页锁定这些项，`PATCH /api/settings` 忽略提交的这些项（写回规则见下方保存步骤）

`LISTEN` 的端口被 Windows 保留（监听返回 WSAEACCES 10013，Hyper-V、WSL2 或 Docker 的 WinNAT 保留端口段）时，服务从下一个端口起依次尝试，在第一个可监听的端口上运行并记一条 WARN；`GET /api/status` 的 `listen` 为实际地址、`reserved_listen` 为被保留的配置地址，管理端各页顶部显示两者。

`LISTEN` 的端口已被其他程序占用时，启动失败并提示 `端口 <LISTEN> 已被其他程序占用：关闭占用它的程序，或在 .env 的 LISTEN 中换一个端口`，桌面版以对话框显示同一句话。

`.env` 的解析规则：

| 项 | 规则 |
| --- | --- |
| 空行、`#` 开头的行 | 跳过 |
| 没有 `=` 的行 | 报错，带文件名与行号 |
| 不在配置项清单中的键 | 忽略 |
| 单引号值 | 原文 |
| 双引号值 | 按 Go 字符串字面量解码 |
| 裸值 | 去掉 ` #` 之后的行尾注释 |
| 列表项（`API_KEYS`、`API_KEY_ACCOUNTS`、`API_KEY_NAMES`、`PROXY`、`PREFER_LOWER_TIER_MODELS`、`FIRST_EVENT_HEDGE_MODELS`、`MODEL_MAPPING`、`MODEL_ACCOUNTS`、`HIDE_MODELS`） | 按逗号切分，见表下 |
| `SYSTEM_PROMPT_TEMPLATE`、`SYSTEM_PROMPT_USER_TEMPLATE`、`REJECTED_RULES` | 解码后的原文，首尾空白与换行保留 |
| `MODEL_MAPPING` | 每项以最后一个 `:` 分成别名与模型 ID，两边各去掉首尾空白 |
| `API_KEY_ACCOUNTS` | 每项以最后一个 `:` 分成 API key 与账户，账户以 `\|` 分隔、去重 |
| `MODEL_ACCOUNTS` | 每项以最后一个 `:` 分成模型 ID 与账户，账户以 `\|` 分隔、去重 |
| `API_KEY_NAMES` | 每项以最后一个 `:` 分成 API key 与备注名，两边各去掉首尾空白 |
| `REQUEST_TIMEOUT`、`QUOTA_REFRESH_INTERVAL` | Go 时长，例如 `30s`、`5m`；`QUOTA_REFRESH_INTERVAL` 另接受 `0` |
| 布尔项（`HIDE_DOCK_ICON`、`NONSTREAM_KEEPALIVE`、`FAKE_STREAM`、`WEEKLY_QUOTA_WARMUP`、`LOG_FILE`、`REQUEST_LOG_BODIES`、`ADMIN_AUTH_ENABLED`） | Go `strconv.ParseBool`，见表下 |
| 整数项（`ACCOUNT_CONCURRENCY`、`MAX_ACCOUNT_SWITCHES`、`QUOTA_RESERVE_PERCENT`、`LOG_MAX_TOTAL_MB`） | 十进制整数，其他值报错 |
| `MEDIA_OUTPUT`、`FIRST_EVENT_HEDGE`、`FIRST_EVENT_TIMEOUT`、`MAX_QUOTA_SWITCHES`、`ACCOUNT_SWITCH_INTERVAL`、`LOG_LEVEL`、`LOG_FORMAT` | 去掉首尾空白后转小写 |
| 其他文本项 | 去掉首尾空白，大小写敏感 |

- 列表项每项去掉首尾空白，空项忽略；`PROXY` 保存为去掉首尾空白的原文，使用时切分
- 布尔项接受 `1`、`t`、`T`、`true`、`TRUE`、`True` 与 `0`、`f`、`F`、`false`、`FALSE`、`False`，其他值报错
- `ADMIN_PASSWORD` 保留原文

管理端保存时解析或校验失败返回 400 `invalid_settings`；启动时不合法的项按默认值运行：

| 项 | 合法值 |
| --- | --- |
| `LISTEN` | `host:port` |
| `AUTH_DIR`、`RUNTIME_DIR` | 非空 |
| `CLIENT_VERSION` | `2.39.0`、`2.38.0` |
| `PROXY` | 带主机的 `http`、`https` 或 `socks5` URL，逗号分隔 |
| `SYSTEM_PROMPT` | `full`、`medium`、`aggressive`、`custom` |
| `SYSTEM_PROMPT_TEMPLATE`、`SYSTEM_PROMPT_USER_TEMPLATE` | 能解析的 Go `text/template` 模板，只引用[模板字段](protocol.md#系统提示与-user-轮)中的字段 |
| `REJECTED_RULES` | 按[规则列表语法](protocol.md#系统提示与-user-轮)能解析，正则能编译 |
| `MODEL_MAPPING` | 每项为 `别名:模型 ID`，两边非空 |
| `API_KEY_ACCOUNTS` | 每项为 `API key:账户\|账户`，账户非空 |
| `MODEL_ACCOUNTS` | 每项为 `模型 ID:账户\|账户`，两边非空 |
| `API_KEY_NAMES` | 每项为 `API key:备注名`，备注名非空 |
| `MEDIA_OUTPUT` | `inline`、`url` |
| `MEDIA_BASE_URL` | 空或带主机的 `http`、`https` URL |
| `ACCOUNT_CONCURRENCY` | 正整数，没有上限 |
| `MAX_ACCOUNT_SWITCHES` | 0 或正整数 |
| `MAX_QUOTA_SWITCHES` | `off`、0 或正整数 |
| `ACCOUNT_SWITCH_INTERVAL`、`FIRST_EVENT_TIMEOUT` | `off` 或正整数秒 |
| `ROUTING_STRATEGY` | `round-robin`、`fill-first` |
| `REQUEST_TIMEOUT` | 正数时长 |
| `FIRST_EVENT_HEDGE` | `off`、`auto` 或正整数秒 |
| `QUOTA_REFRESH_INTERVAL` | 0 或不小于 `1m` |
| `QUOTA_RESERVE_PERCENT` | 0 到 99 |
| `LOG_LEVEL` | `debug`、`info`、`warn`、`error` |
| `LOG_FORMAT` | `json`、`text` |
| `LOG_MAX_TOTAL_MB` | 不小于 20 |
| `ADMIN_AUTH_ENABLED` | 为 true 时 `ADMIN_USERNAME` 与 `ADMIN_PASSWORD` 非空 |

- 账户代理同样只接受 `http`、`https`、`socks5` URL，另接受 `direct`

管理端保存设置（`PATCH /api/settings`）的步骤：

| 步骤 | 规则 |
| --- | --- |
| 读取 | `.env` 叠加进程环境变量，启动参数不参与 |
| 合并 | 忽略进程环境变量决定的项，替换提交的其余键；解析或校验失败返回 400 `invalid_settings` |
| 写回内容 | 只写与默认值不同的项（按配置项清单顺序）；环境变量决定的项保留 `.env` 文件原有值 |
| 列表值 | 以 `,` 相连，`MODEL_MAPPING` 每项为 `别名:模型 ID` |
| 字面量 | 含空格、制表符、回车、换行、`#`、`"` 或 `'` 的值写成 Go 双引号字面量 |
| 时长 | 最短形式，如 `30s`、`5m`、`1h` |
| 布尔 | `true`、`false` |
| 写入 | 经同目录临时文件原子替换，权限 0600，只含配置项清单中的键 |

保存后的生效：

- 运行配置随之替换，`LISTEN`、`AUTH_DIR` 与 `RUNTIME_DIR` 保持启动值，启动时给出 `--proxy` 时运行配置的 `PROXY` 保持该值，其余项在下一次请求生效
- 日志级别、格式、日志文件与正文保存立即切换
- 管理登录配置变化时撤销全部管理会话
- 代理池换成新的 `PROXY` 列表并请求一次检测
- `REJECTED_RULES` 立即与上游拒绝句列表合并并对后续请求生效

上游代理的选择顺序：账户自设的代理（`direct` 为直连）→ `PROXY` 代理池为账户绑定的代理 → 环境变量 `HTTPS_PROXY`、`HTTP_PROXY` 与 `NO_PROXY` → Windows 当前用户的系统代理设置。不属于某个账户的请求（登录、官方更新清单、在线更新、上游拒绝句列表更新）取 `PROXY` 的第一项。

代理池（`internal/proxypool`）：`PROXY` 的各项（只有一项时也是）组成代理池，未设账户代理的账户在每次请求时取绑定的代理：

| 情形 | 处理 |
| --- | --- |
| 首次检测完成前 | 各代理视为可用 |
| 账户首次请求 | 绑定账户最少的可用代理 |
| 绑定的代理不可用 | 改绑到账户最少的可用代理 |
| 全部代理不可用 | 沿用当前绑定 |
| 保存设置 | 保留仍在列表中的代理的检测结果与绑定 |
| 保存设置后 | 改绑已删除代理上的账户，再重新均衡 |
| 账户停用、删除或改设账户代理 | 解除绑定 |
| 检测 | 并行检测各代理 |

- 账户最少的代理有多个时取列表中靠前的；全部代理不可用时，未绑定的账户在全部代理中取账户最少的
- 已删除代理上的账户按 ID 字典序依次改绑到账户最少的可用代理
- 重新均衡：在可用代理（全部不可用时为全部代理）中，反复把账户最多的代理上 ID 字典序最大的账户移到账户最少的代理，直到两者相差不超过一个；账户最多或最少的代理有多个时取列表中靠前的
- 检测：后台检测连接各代理的端口，连通为可达；真实请求失败过且端口可达的代理，后台检测与 `POST /api/proxies/check` 一样经代理 CONNECT 到 `daily-cloudcode-pa.googleapis.com:443`，同时检查隧道与认证；时机见下表
- 真实请求经代理的传输层结果同样更新代理状态；真实请求得到的失败（如密码错误的 407、隧道建立后连接中断）由 CONNECT 检测成功或之后成功的请求清除，端口检测不清除

| 检测时机 | 规则 |
| --- | --- |
| 服务启动 | 立即检测一次 |
| 有请求选代理 | 有不可用代理且距它上次检测超过 1 分钟时请求一次检测 |
| 请求出错 | 生成类请求的上游尝试遇到连接错误且客户端未取消时请求一次检测 |
| 保存设置 | 请求一次检测 |
| `POST /api/proxies/check` | 在该请求内检测并返回结果 |

- 生成类请求指生成、图像生成、语音转写与 Tab 补全；连接错误的定义见“失败与换号”
- “请求一次检测”交给后台检测循环：已有待处理的请求时合并，检测进行中收到的请求在本次结束后再检测一次

代理池的状态在设置页“网络”分区显示，只有一个代理时同样显示；保存设置后立即重新读取，有未检测的代理时每 2 秒读取一次，其余时间每 30 秒。

系统代理与环境变量代理：

- Windows 系统代理读自注册表 `HKCU\Software\Microsoft\Windows\CurrentVersion\Internet Settings` 的 `ProxyEnable`、`ProxyServer`、`ProxyOverride`，只在 `ProxyEnable` 开启时使用；每次选择代理（即每个上游连接请求）重新读取，运行中修改后下一个请求即生效
- `ProxyServer` 为 `host:port` 时作为 HTTP 代理；为 `http=…;https=…;socks=…` 时按请求协议选择，其次用 `socks` 项（SOCKS5）
- `ProxyOverride` 以 `;` 分隔，每项按 Go `path.Match` 通配匹配小写主机名；命中的主机、`<local>`（不含点的主机名）与回环地址直连
- 环境变量 `HTTPS_PROXY`、`HTTP_PROXY`、`NO_PROXY` 经 Go `http.ProxyFromEnvironment` 读取，进程内只读一次；Windows 以外的系统只使用环境变量

### 账户目录

`AUTH_DIR` 下每个账户一个子目录，目录名为邮箱：

| 文件 | 内容 |
| --- | --- |
| `account.json` | 账户资料与设备档案 |
| `token.json` | Go `oauth2.Token` 的 JSON |

- `token.json` 的字段为 `access_token`、`token_type`、`refresh_token`、`expiry`（RFC 3339）与可省略的 `expires_in`；`id_token` 不保存

`account.json` 字段：

| 字段 | 内容 |
| --- | --- |
| `id`、`email` | 邮箱 |
| `label` | 备注 |
| `proxy` | 账户代理，空为跟随全局，`direct` 为直连 |
| `project` | `loadCodeAssist` 的 `cloudaicompanionProject`，空表示待走登录序列 |
| `tier`、`paid_tier` | `currentTier.id` 与 `paidTier.id` |
| `region` | `fetchUserInfo` 的 `regionCode` |
| `device` | 设备档案 |
| `auth_method` | 认证方式，见表下 |
| `wif_provider` | 企业账户 WIF 登录的 provider，个人账户与以 Google 账户登录的企业账户省略 |
| `enabled` | 是否参与调度 |
| `priority` | 调度优先级，越大越先使用，为 0 时省略 |
| `ai_credits` | 额度用尽后继续以 Google One AI 积分生成，关闭时省略 |
| `credit_balance`、`credit_minimum` | Google One AI 积分余额与最低使用余额，见表下 |
| `added_at` | 添加时间，RFC 3339 带纳秒 |

- `auth_method` 为空或 `personal_consumer` 时是个人账户，`business_licensed_enterprise` 为“Continue with Google Cloud”登录的企业账户
- `credit_balance` 与 `credit_minimum` 取自 `loadCodeAssist` 的 `paidTier.availableCredits` 中 `GOOGLE_ONE_AI` 项（上游省略 `creditAmount` 时为 `"0"`）与 `minimumCreditAmountForUsage`，没有该项时省略，在登录、冷启动与读取额度时更新
- `added_at` 为 Go `time.Time` 的 JSON；账户按它排序，相同时按 ID

设备档案在账户首次加入时生成，之后保持不变：

- `login` 与管理端登录的新账户：沿用登录前虚拟进程的档案（`installation_id`、系统与时区），用户名与 `app_data_dir` 按邮箱补齐
- 远程配对的新账户：沿用 `login --remote` 上传的档案
- `import` 的新账户：随机生成
- 已有账户再次登录、导入或配对：更新 `token.json`，refresh token 与原来不同时清空 `project`，档案与其他资料保持不变；管理端登录、`login --proxy` 与带 `--proxy` 的配对指定代理时，同时更新账户的 `proxy`

| 字段 | 取值 |
| --- | --- |
| `os`、`arch` | 生成时运行平台的 `GOOS`、`GOARCH` |
| `user_name` | 邮箱本地部分中的字母与数字 |
| `app_data_dir` | 按系统的主目录路径，见表下 |
| `time_zone` | 本机 IANA 时区名 |
| `installation_id` | 随机 UUID |

- `app_data_dir`：Windows `C:\Users\<用户名>\.gemini\antigravity`，macOS `/Users/<用户名>/.gemini/antigravity`，其余 `/home/<用户名>/.gemini/antigravity`
- `time_zone` 取 `TZ` 或 `/etc/localtime` 链接，都没有时为 `±hh:mm`

档案字段的使用位置：

| 档案字段 | 使用位置 |
| --- | --- |
| `os`、`arch` | User-Agent、JSON 风格、Hub 事件、系统提示、主机名 |
| `user_name` | macOS 与 Linux 主机名 |
| `app_data_dir` | 系统提示中的路径 |
| `time_zone` | user 轮本地时间的时区 |
| `installation_id` | Windows 主机名；Hub 事件的安装标识；登录前错误上报 |

- `os`、`arch` 决定 User-Agent 的系统、架构与构建号，JSON 正文结构逗号后的空格（由该平台构建号的奇偶决定，奇数带空格），Hub 事件的 `os`，系统提示的 OS 与路径分隔符，以及主机名形式

主机名：Windows 为 `DESKTOP-` 加 `SHA-256(installation_id 的 UUID 文本)` 以 RFC 4648 标准 Base32 字母表 `A–Z2–7` 编码后的前 7 个字符，macOS 为 `<用户名>s-MacBook-Pro.local`，Linux 为 `<用户名>-pc`。

两个文件都是两个空格缩进、以换行结尾的 JSON，经同目录临时文件原子替换写入，目录权限 0700。Windows 上替换遇到文件被杀毒软件或索引器暂时占用（`ERROR_ACCESS_DENIED`、`ERROR_SHARING_VIOLATION`）时按 5、10、20、40、80 ms 重试，`.env`、会话记录与拒绝句列表的替换相同。

账户目录的读取：

| 情形 | 启动与子命令（`Open`） | 每 2 秒同步（`Sync`） |
| --- | --- | --- |
| 不是目录的项 | 跳过 | 跳过 |
| 子目录没有 `account.json` | 跳过 | 视为删除 |
| `account.json` 无法读取或解析 | 失败退出 | 视为删除 |
| `token.json` 缺失或无法解析 | 失败退出 | 保持内存中的账户 |
| `AUTH_DIR` 无法列出 | 失败退出 | 记 `读取账户目录失败` |

- 服务启动与每个读取账户的子命令（`accounts`、`login`、`import`、`status` 等）都以 `Open` 读取账户目录；失败时打印错误并以状态 1 退出
- 账户以 `account.json` 的 `id` 为键，与目录名无关；写回 `account.json` 与 `token.json` 时写到 `<AUTH_DIR>/<id>/`
- 多个目录的 `id` 相同时，按目录名排序靠后的生效
- `Sync` 只在 `token.json` 的 refresh token 与内存不同时换用目录中的资料与 token；目录中消失的账户从账户池移除

### 运行目录

| 路径 | 内容 |
| --- | --- |
| `requests.db` | 请求账本（SQLite，WAL），见 [运行日志与请求账本](logging.md) |
| `states.db` | Responses 与 Interactions 已结束续接节点（SQLite，WAL） |
| `logs/antigravity2api.log` | 服务日志，轮转文件在同目录 |
| `logs/crash.log` | 未恢复的 panic 与致命错误 |
| `files/<ID>`、`files/<ID>.json` | Files API 上传内容与元数据（总量上限 4 GiB） |
| `media/<SHA-256>.<扩展名>` | `MEDIA_OUTPUT=url` 保存的生成媒体（总量上限 1 GiB） |
| `conversations/<cascade_id>.json` | 会话记录，空闲 24 小时后删除 |
| `catalogs/<账户>.json` | 账户最近一次读到的模型目录条目 |
| `hub/<账户>.json` | 虚拟 Hub 状态（会话数、选定模型、插件市场缓存） |
| `rejected.txt` | 从 GitHub 下载的上游拒绝句列表 |
| `warmups.json` | 各账户各每周额度桶最近一次唤醒时间 |
| `cooldowns.json` | 各账户未到期的冷却，服务重启后恢复 |
| `.updaterId` | 版本检查使用的更新器标识 |

运行目录的生命周期与说明：

- `states.db`：服务重启后读回，`previous_response_id`、`previous_interaction_id` 与按 ID 读取照常可用；打开方式同请求账本，启动时交还空闲页
- `logs/crash.log`：每次启动在末尾写一行 `=== start <启动时刻> ===`，上次运行崩溃时启动后写一条 ERROR 日志 `上次运行异常退出`，带崩溃的第一行与文件路径
- `files/` 与 `media/`：Files 到期与清理见 [协议参考](protocol.md) 的 Files；`media/` 总量超过 1 GiB 时从最久未使用的文件起删除
- `catalogs/<账户>.json` 与 `hub/<账户>.json`：账户删除后在下一次刷新账户池时删除
- `rejected.txt`：从 GitHub 下载的上游拒绝句列表版本高于内置列表时读入并覆盖生效

运行目录中的 JSON 文件：

| 文件 | 字段 |
| --- | --- |
| `catalogs/<账户>.json` | 目录条目数组，见表下 |
| `hub/<账户>.json` | `{"conversations": <会话数>, "model": "<模型枚举>", "marketplaces": {...}}` |
| `warmups.json` | `{"<账户>": {"<额度桶 ID>": "<RFC 3339 时间>"}}` |
| `cooldowns.json` | `{"<账户>": {"<额度组或模型 ID>": "<RFC 3339 截止时间>"}}` |

- `catalogs/<账户>.json` 按公开目录的顺序，每项为 `fetchAvailableModels` 的条目字段加 `id`、`agent`（Agent 模型为 true，否则省略）与 `kind`（`image`、`transcription` 或 `tab`，普通条目省略，含义见协议参考“`fetchAvailableModels` 顶层字段”）；文件无法解析时跳过该账户保存的目录
- `hub/<账户>.json` 的 `marketplaces` 按目录名保存插件市场目录缓存与刷新时间；未选定过模型时省略 `model`，无缓存时省略 `marketplaces`
- `cooldowns.json` 为紧凑 JSON，每次冷却变化时整体重写

会话记录 `conversations/<cascade_id>.json` 为紧凑 JSON 对象：

| 字段 | 类型 | 内容 |
| --- | --- | --- |
| `cascade`、`trajectory` | UUID 字符串 | 会话 ID 与轨迹 ID |
| `head` | 十六进制字符串 | 摘要链第 0 项，即会话分区的摘要 |
| `length` | 整数 | 最近一次请求在摘要链中的位置 |
| `digest` | 十六进制字符串 | 该位置的链摘要 |
| `chain` | 十六进制字符串数组，可省略 | 链首之后、该位置之前的全部链摘要，供回退匹配 |
| `answer` | 字符串，可省略 | 该次成功生成的回答指纹 |
| `times` | 整数数组 | 各条消息首次出现的 Unix 秒 |
| `prompt` | 对象，可省略 | 最近一次成功生成的提示规模 |
| `signatures` | 对象，可省略 | 函数调用 ID 到思考签名；回答正文之后的签名以 `reply:<回答在客户端消息中的序号>:<回答指纹>` 为键 |
| `origins` | 对象，可省略 | 签名指纹到模型来源 |
| `accounts` | 对象，可省略 | 除首个服务该会话的账户外，其余各账户独立的 `{cascade, trajectory}` |
| `used` | RFC 3339 字符串 | 最近使用时间，带纳秒 |

| `prompt` 字段 | 类型 | 内容 |
| --- | --- | --- |
| `model` | 字符串 | 模型 ID |
| `length` | 整数 | 规范消息条数 |
| `digest` | 十六进制字符串 | 该处链摘要 |
| `frame` | 十六进制字符串 | 客户端系统提示、工具声明与拒绝句规则的摘要 |
| `contents` | 整数 | 上游 contents 条数 |
| `tokens` | 整数 | 上游 `promptTokenCount` |
| `thoughts` | 整数，可省略 | 上游 `thoughtsTokenCount`，供 Gemini 族签名回放估算输入 token |

- `origins` 的键为签名 SHA-256 前 16 字节的小写十六进制；Gemini 族的值为 `MODEL_PROVIDER_GOOGLE/<去掉思考档位后缀的目录 ID>`（同模型各档位可互相回放签名），其余模型族的值为 `modelProvider`（`MODEL_PROVIDER_ANTHROPIC`、`MODEL_PROVIDER_OPENAI`）
- 原子写入与启动加载：写入时先写同目录临时文件（`.conversation-*`）再替换；启动时删除写入中断留下的临时文件并读入全部记录，任一文件无法解析时服务启动失败
- 写入时机：
  - 请求开始时（取得会话后、选择账户前）：写 `head`、`length`、`digest`、`chain`、`times` 与 `used`，清空 `answer`；`times` 先截到上一次的 `length`（回退时截到从第 1 条消息起相同的消息条数），再按当前时刻补齐多出的消息
  - 生成正常结束后：写 `prompt`、`signatures`、`origins`，会话仍停在本次请求时写 `answer`
  - 失败或取消的请求只保留请求开始时的写入；原样重发时按协议参考「会话 ID」第 3 步匹配回同一会话并沿用已写的 `times`
- 摘要链：`digest(prev, data) = hex(SHA-256(prev + data))`，`prev` 为上一项的小写十六进制文本；`d0 = digest("", <分区>)`，`di = digest(d(i-1), 第 i 条规范消息的 JSON)`；`frame` 为 `digest("", {"System":<去掉计费行后的客户端系统提示>,"Tools":<规范工具>,"Rejected":<当前拒绝句规则摘要>})`
- 回答指纹：`digest("", 正文 + NUL + 调用)`。正文为各非思考 part 的 `text` 相连后按 Go `strings.Fields` 切分、以单个空格相连；调用为各函数调用的“函数名 + 参数 JSON”以 NUL 相连，参数 JSON 先解析再编码，对象键按字典序
- 摘要链与回答指纹中的 JSON 为 Go `encoding/json` 编码：字段按下表顺序，标为可省略的字段为零值时不写，`[]byte` 为标准 Base64，`json.RawMessage` 去掉空白，字符串中的 `<`、`>`、`&` 写成 `\u003c`、`\u003e`、`\u0026`

| 规范类型（`internal/antigravity/types.go`） | JSON 字段，按顺序 | 可省略 |
| --- | --- | --- |
| `Content` | `role`（`user`、`assistant`、`tool`）、`parts` | — |
| `Part` | `text`、`inline_data`、`file`、`function_call`、`function_result`、`thought`、`thought_signature`、`video_metadata`、`media_resolution` | 全部 |
| `Blob` | `mime`、`data` | — |
| `FileRef` | `id`、`name`、`mime` | `name`、`mime` |
| `FunctionCall` | `id`、`name`、`arguments`、`thought_signature` | `thought_signature` |
| `FunctionResult` | `id`、`name`、`content`、`parts` | `name`、`parts` |
| `Tools` | `functions`、`google_search`、`search`、`tool_config` | 除 `tool_config` 外 |
| `FunctionDeclaration` | `name`、`description`、`parameters`、`schema`、`strict`、`response`、`response_json_schema`、`behavior` | 除 `name` 外 |
| `SearchOptions` | `context_size`、`location`、`allowed_domains`、`blocked_domains` | 全部 |
| `ToolConfig` | `mode`、`allowed_function_names`、`parallel_calls` | 全部 |

- `video_metadata` 与 `media_resolution` 为客户端 JSON 原文去掉空白
- `SearchOptions.location` 为字符串：城市、地区、国家以 `, ` 相连，有时区时接 `; time zone <时区>`
- `ToolConfig.mode` 为字符串 `auto`、`required`、`validated` 或 `none`，`allowed_function_names` 为字符串数组，`parallel_calls` 为布尔值，客户端没有给出时省略
- `FunctionDeclaration.parameters` 为投影后的上游 Schema（见协议参考“工具声明”，键序与编码同 `marshalSchema`）；`schema` 为整理后的客户端 JSON Schema：`null`、空、`true` 与 `{}` 换成 `{"type":"object"}`，节点不含 `$ref` 与 `allOf` 时把 `required` 列出而 `properties` 中没有的属性补为 `{}`；`description` 含投影时追加的完整 Schema 说明
- `google_search` 为客户端 `googleSearch` 的 JSON 原文，`search` 为 `SearchOptions` 对象

## 4. 账户生命周期与调度

### 添加账户

`login`、`import`、远程配对与管理端登录都把 OAuth token 交给账户库：

- 邮箱识别：取自 `id_token` 载荷，官方客户端保存的凭据取 `id_token_email`，都没有时以该 token 请求 userinfo
- 账户写入：新账户生成设备档案（来源见[账户目录](#账户目录)）并启用；已有账户更新 token，并将 `auth_method` 与 `wif_provider` 设为本次登录的认证方式，refresh token 与原来不同时清空 `project`
- `import` 读取顺序：先读系统凭据库（服务 `gemini`、用户 `antigravity`），读取失败时依次读 `~/.gemini/jetski-standalone-oauth-token` 与官方 `agy` CLI 的 `~/.gemini/antigravity-cli/antigravity-oauth-token`，取 JSON 的 `token` 字段导入单个账户（`POST /api/accounts/import` 的 `accounts` 因此只含一项）
- 企业账户判定：凭据的 `auth_method` 为 `gcp`（“Continue with Google Cloud”登录）时导入为企业账户并写入 `wif_provider`，其余为个人账户

账户 JSON 的导出与导入：

- 导出格式：JSON 数组，每项含 `email`、`refresh_token`、`label`、`proxy`、`priority`（为 0 时省略）、`enabled`、`ai_credits`（关闭时省略）、`auth_method` 与 `wif_provider`（个人账户省略）及 `device`（设备档案）；跳过缺少 token 的账户；Antigravity Manager 按 `email` 与 `refresh_token` 导入同一文件
- 导入解析：在任意层级中把带 `refresh_token`、`refreshToken`（去掉 `|` 之后的项目 ID）或 `token.refresh_token` 且以 `1//` 开头的对象各作为一个账户；跳过 `platform` 不是 `antigravity` 的对象，同一 refresh token 只导入一次；整段内容不是合法 JSON 时提取文本中全部 `1//` 开头的 token。覆盖 Antigravity Manager 的导出数组与 `accounts` 对象、CLIProxyAPI 与 gcli2api 账户文件、opencode-antigravity-auth 与 antigravity-claude-proxy 的 `accounts.json` 及 sub2api 数据导出
- 导入换取与代理：每个账户以 refresh token 换取 access token 并读取 userinfo 邮箱后写入账户库，最多并发 4 个；项中带 `proxy` 时使用它（须为 `direct` 或 `http`/`https`/`socks5` URL，否则该项失败），否则按项中 `email` 使用代理池绑定代理（代理池为空时用 `PROXY`），未成功入库的 `email` 解除绑定
- 字段沿用：项中 `device` 带 `installation_id`（本服务导出文件）时，新账户沿用该设备档案、认证方式与 WIF provider，并写回备注名、代理、优先级、启用状态与 AI 积分设置（省略的优先级与 AI 积分按 0 与关闭写回）；其他来源只导入 token 与邮箱

系统凭据库经 `zalando/go-keyring` v0.2.8 读写，与官方客户端使用同一位置：

| 系统 | 位置 | 值 |
| --- | --- | --- |
| Windows | 凭据管理器的普通凭据，目标名 `gemini:antigravity`，用户名 `antigravity` | UTF-8 JSON 文本 |
| macOS | 登录钥匙串的通用密码，服务 `gemini`，账户 `antigravity` | 写入为 `go-keyring-base64:` 加 JSON 的 Base64；读取另接受 `go-keyring-encoded:` 加十六进制与原文 |
| Linux | Secret Service 的 `login` 集合（没有时为默认集合），标签 `Password for 'antigravity' on 'gemini'`，属性 `service=gemini`、`username=antigravity` | JSON 文本 |

运行中的服务每 2 秒重新读取账户目录：其他进程（`login`、`import` 或复制进 `auth/` 的目录）加入的账户、refresh token 与内存不同的账户与被删除的账户目录反映到账户库，有变化时后台刷新账户池。

### 切换官方客户端账户

`switch <邮箱>` 与 `POST /api/accounts/{id}/switch` 把账户库中的账户交给本机官方客户端，方向与 `import` 相反，实现在 `internal/auth`（`official.go`、`official_windows.go`、`official_other.go`）：

1. 找到官方客户端，结束它的全部进程并等待退出（下表）
2. 把 token 写入官方客户端的凭据存储（下表）
3. 重新启动官方客户端，language_server 启动时读取新 token；写入失败时同样重新启动，并返回写入的错误

| 步骤 | Windows | macOS | Linux |
| --- | --- | --- | --- |
| 找到客户端 | 注册表 `antigravity` 协议打开命令 | `/Applications/Antigravity.app` | PATH 中的 `antigravity` |
| 结束进程 | 候选主进程可见窗口发 `WM_CLOSE`，等其 10 s 退出后结束目录内其余进程 | `pkill -TERM -f <app>/`，10 s 后 `pkill -KILL` | `pkill -TERM -f <安装目录>/`，10 s 后 `pkill -KILL` |
| 等待退出 | 等待有窗口主进程退出后结束其余进程 | 每 100 ms `pgrep -f` | 同 macOS |
| 记下参数 | 有可见窗口主进程的启动参数 | — | — |
| 启动 | 以记下的参数运行 | `open <app> --args` | `setsid` 新会话运行 |

- Windows 打开命令为 `HKEY_CLASSES_ROOT\antigravity\shell\open\command` 的默认值，可执行文件取其中引号内的路径，没有引号时取第一个空格前的部分；安装目录为它所在的目录
- Windows 先找映像是该可执行文件、命令行不含 `--type=` 的候选主进程，向它们的可见顶层窗口发送 `WM_CLOSE`，只在 10 s 内等实际有可见窗口的主进程自行退出（超时后 `TerminateProcess`），随后立即结束安装目录内仍在运行的其余进程（包括无窗口的 node 模式 sidecar 与子进程），无权结束的进程跳过；重启参数取自有可见窗口的主进程
- Windows 启动时工作目录为安装目录，客户端原本没有运行时不带参数
- Linux 的可执行文件为 PATH 中 `antigravity` 解析符号链接后的文件，安装目录为它所在的目录，启动时工作目录为安装目录
- macOS 与 Linux 在 `pgrep -f` 查不到进程时视为已退出

写入的凭据为官方客户端登录后保存的 JSON `{"token":{"access_token","token_type","refresh_token","expiry"},"auth_method":"consumer"}`，企业账户的 `auth_method` 为 `gcp`，另带 `id_token_email`（邮箱）与 `wif_provider`、`saved_wif_provider`（账户的 `wif_provider`，为空时省略），与官方客户端登录后、选择许可证前保存的凭据相同，官方客户端启动后选择许可证；位置取决于标记文件 `~/.gemini/cache/antigravity-keyring-unavailable`：

| 情形 | 写入 |
| --- | --- |
| 标记的修改时间在 1 小时内 | 令牌文件，系统凭据库已有可读凭据时一并更新 |
| 标记不存在或超过 1 小时 | 系统凭据库 |
| 系统凭据库写入失败 | 标记与令牌文件 |
| `agy` 会话文件存在 | 另写该文件 |

- 令牌文件为 `~/.gemini/jetski-standalone-oauth-token`；官方客户端优先读取系统凭据库
- 系统凭据库写入失败的情形如 Linux 没有 Secret Service，此时与官方客户端一样写入标记
- `agy` CLI 的会话文件为 `~/.gemini/antigravity-cli/antigravity-oauth-token`；`agy` 先读系统凭据库再读该文件，切换后新启动的 `agy` 以该账户运行
- 文件权限为 0600

### 初始化

服务启动后与账户变化后在后台刷新账户池，同一时间只运行一次，进行中再次请求时合并为下一次：

1. 按添加时间处理启用账户，跳过已初始化且代理与 refresh token 都未变的账户，以及处于 `需要验证：` 或 `缺少产品许可：` 暂停失败且代理与 refresh token 未变的账户；相邻两个账户的初始化相隔随机 1–3 秒开始、彼此并发，全部结束后刷新结束
2. 每个账户以设备档案与代理创建上游客户端，读取 `RUNTIME_DIR/hub/<账户>.json`，立即开始 clearcut 上报，0.22–0.53 秒后初始化
3. 企业账户（`auth_method` 为 `business_licensed_enterprise`）走 `BusinessInitialize`；个人账户在 `project` 为空或 refresh token 与调度中的客户端不同时走登录序列（新账户与换了 refresh token 的再次登录），其余走冷启动序列（序列见协议参考）；等待初始化期间被删除的账户取消初始化。`fetchUserInfo` 显示遥测开启时发 `setUserSettings` 关闭
4. 成功时以目录的公开条目加入账户池，记录额度快照并开始其余伴随请求；失败时停止该账户的全部伴随请求，记下原因并移出调度
5. 停用与已删除的账户移出调度，停止全部伴随请求

伴随请求指虚拟进程在生成请求之外发出的上游请求，清单与时机见协议参考“伴随请求”。

上游读到的账户状态在每次成功读取后立即写回，初始化、刷新轮与额度读取相同，初始化中途失败时已读到的部分照常写回：

| 读取 | 写回 |
| --- | --- |
| `loadCodeAssist` | `account.json` 的 `project`、`tier`、`paid_tier`、`credit_balance`、`credit_minimum`，调度用的套餐等级 |
| `fetchUserInfo` | `account.json` 的 `region` |
| `fetchAvailableModels` | `RUNTIME_DIR/catalogs/<账户>.json`；读取的上游客户端正在调度该账户时另更新账户池中的条目 |
| `retrieveUserQuotaSummary` | 该账户最近一次读到的额度摘要 |

- 账户已删除时不写回，账户目录不会因删除前开始的初始化或读取重新出现

账户池与目录：

- 账户池顺序为各账户最近一次初始化成功的先后：初始化成功时账户先移出再加到末尾；`fill-first` 的首选账户与公开目录的合并都按此顺序
- 伴随请求的第 6、12、18… 轮实验轮询（虚拟进程启动后 6 分 0.055 秒起每 6 分钟）重读目录，更新账户池中的条目与保存的目录，账户位置不变
- 公开模型目录是账户池中各账户目录的合集，再加上尚未就绪的启用账户保存的目录，服务重启后账户初始化完成前即列出全部模型

额度读取：

| 时机 | 读取的账户 |
| --- | --- |
| 定时：服务启动 60 秒后，此后按 `QUOTA_REFRESH_INTERVAL` | 有活动或冷却已到期的启用账户 |
| 管理端刷新全部或单个账户 | 刷新全部为启用且未处于暂停失败状态的账户；刷新单个为所选账户 |
| 生成请求遇到额度耗尽（`QUOTA_EXHAUSTED` 或 `INSUFFICIENT_G1_CREDITS_BALANCE`，图像生成模型除外） | 该账户，后台读取 |
| 账户初始化后首次成功生成 | 该账户，不先发 `loadCodeAssist` |
| 周额度唤醒成功 | 该账户 |
| 手动预热成功 | 该账户 |

- 定时读取从服务启动 60 秒后开始，在每个 `QUOTA_REFRESH_INTERVAL` 周期内按 `QUOTA_REFRESH_INTERVAL / 账户数` 的步长均匀错峰，每次读取最久未刷新的 1 个账户；跳过停用、待验证（`需要验证：`）、缺少产品许可（`缺少产品许可：`）、`invalid_grant` 与自上次读取额度后一直空闲且无到期耗尽桶的账户（开启 `WEEKLY_QUOTA_WARMUP` 且尚未读过额度的就绪账户除外）；管理端手动刷新全部账户仍并发读取（同时最多 5 个），均与账户池刷新依次进行
- 运行期修改 `QUOTA_REFRESH_INTERVAL` 最多在 1 分钟内生效；为 0 时不定时读取
- 每完成一个周期（首轮为调度列表中的账户各检查一次后），依次重新初始化启用中但初始化失败或认证失败的账户（相邻两次间隔 1–3 秒），跳过 `需要验证：`、`缺少产品许可：` 与 `invalid_grant` 账户，随后执行周额度唤醒
- 已初始化的账户经自己的上游客户端读取，手动刷新未初始化账户时以保存的 token、设备档案与代理读取；除首次成功生成后的那次外，每次读取先发 `loadCodeAssist`（端点见协议参考“`retrieveUserQuotaSummary` 的发送时机”），读到的状态按“初始化”一节写回
- 额度保留与展示过滤：每个账户保留最近一次读到的额度摘要及读取时间（刷新账户池时，还没有读取的账户取请求账本中 7 天内最近一次额度快照；冷启动初始化沿用最近一次读取；账户出错或移出调度后仍保留）；账户目录非空时，展示与调度只保留目录中存在对应模型的额度组桶，过滤无对应模型的额度桶；重置时刻已过的额度桶显示为剩余 100%、省略重置时刻，直到下一次读取

周额度唤醒在 `WEEKLY_QUOTA_WARMUP` 开启时、每完成一个定时读取周期后执行，每个周期只唤醒一个账户，对该账户满足下表全部条件的额度桶各发一次请求，其余账户在之后的周期依次唤醒：

| 条件 | 规则 |
| --- | --- |
| 账户 | 已启用且在账户池中 |
| 额度桶 | `window` 为 `weekly`，窗口未开始计时 |
| 间隔 | 该账户该桶 6 天内没有唤醒过 |
| 模型 | 该桶额度组中估算费用最低的对话模型 |

- 窗口未开始计时：最近一次读到的该桶剩余比例不低于 99.9%，且 `resetTime` 减读取时间不小于 7 天减 1 分钟；窗口未开始计时时 `resetTime` 随读取时间后移
- 额度组为桶 ID 中 `-` 之前的部分；对话模型为该账户目录中属于该组且 `kind` 为空的模型
- 费用按 1000 输入 token 与 1000 输出 token 以 `requestdb.Cost` 估算；没有单价的模型排在有单价的之后，同价取目录中靠前的；没有对话模型时跳过该桶
- 请求：经生成路径以 `AccountID` 指定该账户，发一条 user 消息 `Hi`，没有客户端系统提示与工具，使用当前的系统提示档位，读完回答；会话分区为空，会话记录空闲 24 小时即删除，因此每次唤醒都新建会话并发 `writeTrajectoryAcls` 与标题请求；唤醒请求不写请求账本
- 结果：成功时记入 `RUNTIME_DIR/warmups.json` 并重新读取该账户的额度；失败写 WARN 日志 `周额度唤醒失败`（见运行日志文档“账户事件”），下一个定时读取周期后再试

手动预热（`POST /api/warmup`）对一个账户与模型发同样的请求，用于检查账户与模型能否生成并让额度窗口开始计时：

| 情况 | 结果 |
| --- | --- |
| 账户不存在 | `账户不存在: <账户>` |
| 账户已停用 | 按冷启动序列临时初始化，仅用于预热，见表下 |
| 账户不在账户池 | `账户未就绪 <原因>` |
| 模型在账户池中找不到 | `resolve` 的错误 |
| 模型不在该账户目录中 | `账户的模型目录中没有 <模型 ID>` |
| 其余 | 指定该账户发 `Hi` 并读完回答，成功后重读额度 |

- 停用账户临时初始化：只供手动预热使用，不参与调度；同一账户的预热在上一次结束后 10 秒内开始时复用本次初始化，无进行中预热满 10 秒后移出账户池；初始化失败时返回 `账户未就绪 <原因>`
- 模型可以是公开目录中的族 ID、别名或目录条目 ID，按 `resolve` 确定目录条目
- 每次预热写一条请求记录，`protocol` 为 `warmup`、`path` 为 `/api/warmup`，进行中与结束时推送 `request` 事件；进行中的预热列在 `GET /api/requests` 中，可由 `POST /api/requests/{id}/cancel` 停止，管理端断开连接时预热照常完成；不影响 `warmups.json`
- 结束时写日志 `手动预热完成` 或 `手动预热失败`，来源为该账户

管理端“验证”同步重新初始化单个账户（企业账户走 `BusinessInitialize`，个人账户在 `project` 为空时走登录序列），需要验证、缺少产品许可或初始化失败的账户由此恢复调度。

生成类请求以外的上游请求失败时：

| 请求 | 失败时 |
| --- | --- |
| 初始化 | 记下原因并移出调度 |
| 刷新轮 | 只写 `upstream.request` 日志 |
| 额度读取 | 写 WARN 日志，列入 `failed` |

- 初始化失败的原因为错误文本；上游返回 403 `VALIDATION_REQUIRED` 时原因为 `需要验证：<上游错误正文>`，管理端从中取验证链接。“需要验证”类账户只在管理端“验证”时重新初始化；“缺少产品许可”类账户只在管理端“验证”或后续读额度成功时重新初始化，两类均跳过自动刷新与定时重试
- 刷新轮为每 6 轮实验轮询附带的 `loadCodeAssist` 与 `fetchAvailableModels`（`userinfo`、头像与 `fetchUserInfo` 按各自的伴随周期独立刷新）；账户保持调度，读到的状态按上文写回
- 额度读取的 `loadCodeAssist` 或 `retrieveUserQuotaSummary` 失败时账户保持调度，额度沿用上一次读取

### 账户状态

| 状态 | 条件 |
| --- | --- |
| `disabled` | 已停用 |
| `error` | 初始化失败或被移出调度，带原因 |
| `pending` | 启用但尚未完成初始化 |
| `cooling` | 至少一个额度组或模型在冷却 |
| `ready` | 可调度 |

- 账户池为初始化成功且未移出调度的账户，含 `cooling` 状态的账户；本文与协议参考中的“就绪账户”都指账户池中的账户
- 按账户池计的位置：选择账户、`GET /api/models` 的 `accounts`、`GET /api/accounts` 的 `shared`、周额度唤醒；仪表盘“就绪数”只计 `ready`

`error` 状态及停用账户的失败原因（`GET /api/accounts` 的 `error`）：

| 失败 | 原因文案 |
| --- | --- |
| 初始化失败 | 错误文本 |
| 需要验证 | `需要验证：<上游错误正文>` |
| 认证失败 | `认证失败：<错误文本>` |
| 违反条款 | `违反服务条款已停用：<上游错误正文>` |
| 账户受限 | `账户受限已停用：<通知>` |
| 不能使用套餐 | `不能使用套餐：<reasonMessage；...> <ineligibleTiers JSON>` |
| 缺少产品许可 | `缺少产品许可：<上游消息>` |

- 违反条款与账户受限均写为停用（状态显示为 `disabled`）；写回 `account.json` 失败时，原因后追加 `；写回账户失败：<错误文本>`
- 尚未完成初始化的账户没有原因；“模型只在未就绪账户的目录中”与模型列表（`账户尚未就绪，还没有模型目录`）的 503 把它写为 `初始化中`

冷却包括调度记下的冷却与额度耗尽：额度摘要中该组的桶或目录 `quotaInfo` 的 `remainingFraction` 不大于 `QUOTA_RESERVE_PERCENT` 对应的比例（默认 0）时，到 `resetTime` 前视为冷却。Argon 模型属于 `gemini-argon-wtu` 组；账户额度摘要中没有该组的桶而有 `gemini` 组的桶时（Ultra 与 Ultra-lite 套餐），Argon 模型按 `gemini` 组计。开启 AI 积分超额使用（`ai_credits`）的账户在 `QUOTA_RESERVE_PERCENT` 为 0 时按上游额度耗尽错误决定冷却。

### 选择账户

1. 账户池为空时返回 503，不解析模型名；否则解析模型名（规则见协议参考“模型 ID 与思考档位”），名称只在未就绪账户保存的目录中时返回 503，都不存在时返回 404；消息见下表
2. 候选账户：目录中有该模型、未被本次请求排除、该模型未冷却；冷却截止取额度组冷却、模型冷却与额度耗尽重置时间中最晚者
3. 没有候选时：本次请求还没有上游失败则返回 429，`Retry-After` 为该模型最早的恢复时刻；已有上游失败则返回最近一次失败，该模型的账户都在冷却时带上其中最早的恢复时刻作为 `Retry-After`
4. 会话粘连：同一会话（会话记录的 `cascade_id`）一小时内沿用最近一次成功生成所用的账户，该账户在候选中且有空闲槽位时直接使用，否则按第 5、6 步改选；生成正常结束时把会话绑定到该次尝试的账户，备用请求胜出时绑定备用请求的账户，会话已绑定到更晚开始的成功尝试时不改动；选中绑定的账户时有效期顺延为一小时；粘连每分钟清理一次过期项
5. 在有空闲槽位的候选中取 `priority` 最大的一组；模型在 `PREFER_LOWER_TIER_MODELS` 中（按目录 ID 或去掉 `-low`、`-medium`、`-high`、`-xhigh` 后缀的族 ID 匹配）时，再取其中套餐等级最低的一组。套餐等级按 `paid_tier`，没有时按 `tier`：ID 含 `ultra` 为 Ultra，含 `pro` 为 Pro，其余为 Free
6. `fill-first`：其中账户池顺序的第一个；`round-robin`：其中进行中请求最少者，并列时取最近一次被选中最早者（从未被选中的最先），再并列时取账户池顺序靠前者；“被选中”按选中时刻计，会话粘连与第 5、6 步的选中都算一次；启动时按请求账本 24 小时内各账户最近一次请求的时刻接着轮换
7. 候选都没有空闲槽位时等待，直到槽位释放或账户池变化后重新选择；等待计入从生成开始的 `REQUEST_TIMEOUT`，超时返回 504 `等待上游超过 REQUEST_TIMEOUT`，客户端断开时停止等待

| 情形 | 状态码 | 消息 |
| --- | --- | --- |
| 账户池为空 | 503 | 首行 `没有就绪账户` |
| 模型只在未就绪账户的目录中 | 503 | 首行 `模型 <名称> 所在的账户尚未就绪` |
| 模型不存在 | 404 | `模型 <名称> 不在账户目录中` |
| 模型在 `HIDE_MODELS` 中 | 404 | `Model <模型> is hidden in settings` |
| 模型绑定的账户都不在 API key 可用的账户中 | 403 | `模型 <模型> 绑定的账户都不在该 API key 可用的账户中` |
| 周额度唤醒的账户不在账户池 | 503 | `账户 <账户> 未就绪 <原因>` |

- 账户池为空时，首行之后按账户添加顺序每行一个 `<账户>: <原因>`，列出账户库中的全部账户：有失败原因的写原因（含因违反条款、账户受限停用的账户），其余停用的账户写 `已停用`，尚未完成初始化的写 `初始化中`
- 模型只在未就绪账户的目录中时，首行之后每行一个 `<账户>: <原因>`，列出目录含该模型的已启用未就绪账户，按添加时间排列，没有原因时写 `初始化中`
- `MODEL_ACCOUNTS` 绑定了账户的模型（按目录 ID 或族 ID 匹配）只在这些账户中选号，与 `API_KEY_ACCOUNTS` 取交集；指定账户的请求不受此限制；生成、生图、转写与 Live 会话同样适用
- `HIDE_MODELS` 列出的模型（按目录 ID 或族 ID 匹配）与指向它们的 `MODEL_MAPPING` 别名不出现在公开模型目录，管理端模型页照常列出；生成、计数与 Live 请求解析别名与后缀后命中时返回上表的 404

图像、语音转写、Live 会话与 Tab 补全请求按同样的步骤选择账户：

- “目录中有该模型”指账户公开目录（含 `imageGenerationModelIds`、`audioTranscriptionModelIds` 与 Tab 补全条目）中有该 ID
- Tab 补全与 Live 会话（`OpenLive`）按模型目录选号，不按会话粘连
- Live 会话按模型类型占用并发槽位：语音转写模型在整个会话期间占用槽位，语音 Agent 模型打开会话后立即释放槽位

单账户并发上限为 `ACCOUNT_CONCURRENCY`，调度策略为 `ROUTING_STRATEGY`，额度保留比例为 `QUOTA_RESERVE_PERCENT`，每个请求读取当前值。开启 AI 积分超额使用的账户发出的 agent 请求，信封带 `enabledCreditTypes: ["GOOGLE_ONE_AI"]`（见协议参考）。

### 失败与换号

生成从开始到首个上游事件、相邻两个上游事件之间各受 `REQUEST_TIMEOUT` 限制；超时时取消上游，首个事件前返回 504，流开始后以超时错误事件结束。

基本重试与换号：

- 401：上游返回 401 时丢弃 access token，在同一账户上重发一次；token 端点拒绝刷新时不重发
- 处理顺序：仍失败时按下表原因处理账户，再决定是否换账户
- 换号上限：依次尝试可调度账户，每个账户一次，最多 12 个；本次失败为没有恢复时刻的限速 429 时最多 2 个；因额度以外的失败（403、404、5xx、容量不足、连接错误等）换号最多 `MAX_ACCOUNT_SWITCHES` 次（默认 3，`0` 为不换号），生成、生图、转写与 Live 建连共用这一上限，429 与认证失败不计入；因 429 换号最多 `MAX_QUOTA_SWITCHES` 次（默认 `off` 不限，`0` 为不换号），超出后返回最后一次 429
- 换号间隔：`ACCOUNT_SWITCH_INTERVAL` 不为 `off` 时，生成、生图与转写请求在前一个账户失败后，换到另一个账户前从上次失败起等满间隔再发出请求，同一账户上的重发不等待；等待期间超过 `REQUEST_TIMEOUT` 或客户端断开即结束
- 首个事件超时：`FIRST_EVENT_TIMEOUT` 不为 `off` 时，生成请求（后台 Responses 除外）的每次尝试（含备用请求）从取得账户起独立计时，到时没有收到首个上游事件就取消这次尝试并换号，计入 `MAX_ACCOUNT_SWITCHES`，不冷却账户；换号用尽或没有可换账户时返回写明 `FIRST_EVENT_TIMEOUT` 的 504；`REQUEST_TIMEOUT` 更早到期时直接结束请求
- 连接错误再试：发出请求或读取响应头时连接断开、HTTP/2 流被重置等连接错误后，可调度账户都已试过且未达上限时，在最近一次连接错误的账户上再试一次（每个请求最多一次）
- 结束：失败不换账户、达到换号上限或候选用尽时返回最近一次失败（候选用尽见“选择账户”第 3 步），超过 `REQUEST_TIMEOUT` 返回 504
- 流中错误：上游流以错误中断时，流式请求在客户端收到首个事件前、非流式请求在生成结束前按原因换账户重新生成
- 已写出内容：客户端已收到事件后的错误只处理账户、不换号；流式客户端已收到正文、媒体或 Chat 的思考（`reasoning_content` 写出后不能撤回）后，流中断、流尾 5xx 与以 `MALFORMED_FUNCTION_CALL`、`UNEXPECTED_TOOL_CALL`、`MALFORMED_RESPONSE` 结束（Gemini 请求除外）的尝试不重新生成，以写明原因的流内错误结束，由客户端按自己的策略重试
- 输出上限截断：本地按 `max_tokens` 截断时取消上游并以 `MAX_TOKENS` 正常结束，尝试记录没有错误

备用请求（Hedge）：

- 触发条件：模型在 `FIRST_EVENT_HEDGE_MODELS` 中（按目录 ID 或族 ID 匹配）且 `FIRST_EVENT_HEDGE` 不为 `off` 时，原请求从发出起等待首个上游事件达到阈值后发起一个备用请求；后台 Responses（`background: true`）跳过
- 阈值计算：正整数为固定秒数；`auto` 取该目录模型 24 小时内最近 200 个原请求首字等待的 p95，样本少于 20 个或请求上游正文字节数超过样本正文字节数 p95 时跳过。原请求样本为发出到首个上游事件的时长（被备用请求取代的原请求按已等时长计入，备用请求不计入）；启动时从请求账本补入 24 小时样本（被取代原请求取已等时长，其余取首字耗时减排队，正文字节数取 `request_bytes`）
- 账户与并发：备用请求直接取空闲槽位，只用请求可用、尚未尝试且无进行中请求的其他账户，不发到原请求所在账户（官方客户端不在同一账户上并发同一会话的生成），没有时每秒再试；全局同时进行的备用请求最多 4 个（一方留作后备期间仍计入）；每个请求最多发起一次，计入换号上限
- 胜出与接管：先返回首个上游事件的一方继续，另一方留作后备；备用请求胜出或后备方接管时，把胜出/接管方的上游模型、额度组、请求类型、会话 ID、步序与账户写入请求账本
- 后备结束与切换：继续方开始输出正文或函数调用、或正常结束时，取消后备方上游请求并归还槽位；继续方在给出正文与函数调用前遇到可重试失败或内容策略错误时由后备方接管（其余错误直接返回），仅在连接错误（`status == 0`）时调用账户失败处理触发代理检测，若继续方此前已向客户端写出思考，切换前先发出 `EventRestart`；一方在流开始前失败或首个上游事件为错误（如账户受限通知）时按失败原因处理该账户并继续等待另一方，两方都失败时按后失败的一方换号。账本 `attempts` 以 `hedge` 标记备用请求、`superseded` 标记被取代的一方

函数调用暂存与工具约定核对：

- 尝试中的函数调用及其后事件暂存到尝试结束，正常结束时一起写出
- 客户端尚未收到正文与媒体（含仅输出思考）或非流式请求，且未用完重新生成次数时：已发出函数调用后流中断或无 `finishReason`、函数调用缺少声明 `required` 参数，或违反工具约定（函数不在声明或 tool choice 内、关闭并行调用时多于一个、违反 strict Schema）时，丢弃这些调用并重新生成；违反工具约定时先关闭本次尝试的上游流
- 流式请求在客户端已收到正文或媒体后：流中断时的完整调用按 `STOP` 写出；非 strict 声明的必填参数跳过核对，按上游原样交出并正常结束；未声明函数、关闭并行调用时的多个调用与违反 strict Schema 仍以 502 结束
- 最后一次重新生成同样跳过非 strict 声明的必填参数核对，按上游原样写出调用，由客户端处理缺少的参数；其余工具约定照常核对

重新生成（最多 3 次）：

- 触发范围：客户端尚未收到正文与媒体时（非流式请求在生成结束前均未写出事件），流中断（无 `finishReason`、连接意外结束或重置、HTTP/2 流重置、TLS 记录错误等读取错误）、流尾 5xx、函数调用暂存失败，以及以 `MALFORMED_FUNCTION_CALL`、`UNEXPECTED_TOOL_CALL`、`MALFORMED_RESPONSE` 或无正文/媒体/函数调用的 `STOP` 结束的尝试从头重新生成
- 选号与用量：流中断重生成时优先选其他空闲账户，无空闲他号时复用原账户；其余原因可再用同一账户；重新生成换到其他账户计入换号上限，已达上限时只用原账户。5xx 不冷却账户，网络错误照常请求代理检测；尝试结束前暂存用量与结束事件，已写出的思考保留，被丢弃尝试中上游已给出的用量写入该尝试的 `usage` 并计入记录总量
- 次数用尽：最后一次仍以 `MALFORMED_FUNCTION_CALL`、`UNEXPECTED_TOOL_CALL` 或 `MALFORMED_RESPONSE` 结束且无函数调用时，Chat、Responses 与 Anthropic 请求以 502 `上游异常结束生成: <原因>` 结束（响应头已写出时为流内错误），Gemini 请求按官方形状以该 `finishReason` 结束；最后一次仍是无正文、媒体与函数调用的 `STOP` 时，Chat、Responses 与 Anthropic 请求以 502 `上游异常结束生成: STOP: 重新生成 3 次后仍没有内容` 结束，Gemini 请求按官方形状以 `STOP` 结束；已发出函数调用后流中断的尝试用尽次数时按 `STOP` 写出最后一次函数调用

| 失败 | 判定 | 账户处理 | 换账户 |
| --- | --- | --- | --- |
| 认证失败 | token 端点以 4xx 拒绝刷新，或重发后仍为 401 | 移出调度 | 是 |
| 需要验证 | 403，`VALIDATION_REQUIRED` 或消息含 `verify your account` | 移出调度，保持启用 | 是 |
| 违反条款 | 403，`TOS_VIOLATION`、`TOS_VIOLATION_CONTACT_SUPPORT`、`WORKSPACE_TOS_VIOLATION_CONTACT_SUPPORT` 或消息含 `terms of service`（空白序列按一个空格比较） | 写为停用，原因写进账户记录 | 否，同一请求不在其他账户上重发 |
| 账户受限 | 流中不带 `role` 的账户受限通知，见协议参考 | 写为停用 | 否，同一请求不在其他账户上重发 |
| 没有许可 | 403，`SUBSCRIPTION_REQUIRED` 或消息含 `license`、`subscription` | 该模型冷却 1 小时，读到满额额度不解除 | 是 |
| 不支持该思考档位 | 400，消息含 `Thinking level is unsupported` | 该模型冷却 1 小时 | 是 |
| 账户所在地区不受支持 | 400，消息含 `User location is not supported` | 该模型冷却 1 小时 | 是 |
| 额度耗尽 | `QUOTA_EXHAUSTED`、`OVERAGE_NOT_ENABLED`，ErrorInfo metadata 的 `quotaWindow` 为 `5h`（5 小时额度），或恢复时刻超过 240 秒的 `RATE_LIMIT_EXCEEDED` | 该模型冷却到恢复时刻 | 是 |
| AI 积分或预付余额不足 | `INSUFFICIENT_G1_CREDITS_BALANCE`、`PREPAID_BALANCE_EXHAUSTED` | 额度组冷却到恢复时刻 | 是 |
| 容量不足 | `MODEL_CAPACITY_EXHAUSTED` | 不冷却 | 是 |
| 请求不完整 | 400，消息含 `incomplete envelope: unexpected EOF` | 不冷却 | 是 |
| 请求内容 | 429，没有 ErrorInfo 与恢复时刻 | 不冷却 | 否，返回 400 并说明不是额度或限速 |
| 限速 | 其他 429 | 该模型冷却到恢复时刻，没有时 1 分钟 | 是 |
| 内部错误 | 500 `INTERNAL` | 该模型冷却 n 分钟，n 为连续次数；该模型已在冷却时不计次 | 是 |
| 找不到 | 404 `NOT_FOUND` | 该模型冷却 1 分钟 | 是 |
| 连接错误 | 没有 Cloud Code 的 HTTP 错误响应 | 不冷却，请求检测代理池 | 是 |
| 已下线模型 | 下线提示，见协议参考“已下线与不存在的模型 ID” | 不冷却 | 否，返回 404 |
| 客户端版本过低 | 首个事件为以 `This version of Antigravity is no longer supported.` 开头的正文 | 不冷却 | 否，返回 502 与提示原文 |
| 内容策略 | 过滤提示与内容策略类结束原因，见协议参考“过滤提示与内容策略” | 不冷却 | 否，返回 502 |
| 其他 | 其余上游错误 | 不冷却 | 否 |

- 额度耗尽与 AI 积分不足：同一共享额度池的账户一起冷却，后台读取该账户额度；图像生成模型只冷却该账户的该模型；额度组的桶读到耗尽时，该组全部模型按额度摘要停用到桶重置
- 连接错误：DNS、TCP、TLS 与代理失败，token 端点的 5xx 与 429，语音转写的 gRPC 错误；客户端未取消时才请求检测代理池。请求账本中这类尝试的状态码为 0，错误阶段为 `network`
- 恢复时刻取 RetryInfo `retryDelay`、ErrorInfo `metadata.quotaResetDelay`、`quotaResetTimeStamp`、`quotaResetUTCTimestamp` 与响应头 `Retry-After`（秒数或 HTTP 日期）中最晚者；额度耗尽都没有时取目录 `quotaInfo.resetTime`，再没有时 1 分钟
- 连续 INTERNAL 次数在该账户下一次成功生成后清零；同一账户上并发请求同时收到的 INTERNAL 只计一次
- 冷却截止时刻按墙上时钟比较，系统睡眠期间冷却照常计时
- 冷却解除：读到的额度摘要中一个额度组的桶全部满额（剩余比例为 1）时，解除该账户在该组与组内模型上的冷却（没有许可的冷却除外）；账户重新登录（refresh token 变化）后解除该账户的全部冷却
- 读额度：读取额度摘要遇到没有许可的 403 时，账户移出调度，原因为 `缺少产品许可：<上游消息>`；之后读额度成功时重新初始化
- 限速的恢复时刻在 5 秒内时，请求等到恢复时刻后再次使用该账户，同一请求在每个账户上只等一次，不计入 12 个账户的上限
- 初始化时 loadCodeAssist 给出 `ineligibleTiers` 且没有项目时，账户初始化失败，原因为各项 `reasonMessage` 与原文，`validationUrl` 作为验证链接
- 移出调度与停用的原因显示在管理端，服务停用账户的原因写进账户记录，重启后仍显示，手动启用或停用时清空；需要验证时正文中的 `validation_url`、违反条款时的 `appeal_url` 作为链接
- 图像、语音转写与 Tab 补全请求按同一张表处理失败；上游请求成功返回后流中出现的错误不换账户
- Live 会话（`OpenLive`）在打开上游双向流期间按同一张表处理失败：401 丢弃 token 在同一账户重试一次，其余失败换号至换号上限，不做限速等待与连接错误单账户再试

### 共享额度池

同一 Google 家庭方案的成员账户共享同一组额度桶，本文称为共享额度池。两个就绪账户在某额度组（`gemini`、`gemini-argon-wtu` 或 `3p`）属于同一共享额度池，条件是一方该组已开始计时（剩余比例小于 1）的每个每周额度桶，另一方都有同一个桶，两者最近一次读到的 `resetTime` 相差不超过 2 秒且剩余比例相同；5 小时窗口不参与判定，判定随时按最近一次读取进行，与是否耗尽无关。

| 使用位置 | 规则 |
| --- | --- |
| 额度耗尽 | 某账户额度组耗尽时，同一共享额度池的其他账户一起冷却到同一时刻 |
| `GET /api/accounts` 的 `shared` | `{"gemini":["<邮箱>"],"gemini-argon-wtu":["<邮箱>"],"3p":["<邮箱>"]}` |
| 仪表盘额度均值、托盘额度 | 同一共享额度池只计一次 |

- `shared` 按账户池顺序列出同一池的其他成员，没有成员的组省略，三组都没有时省略 `shared`

### 家庭群组

上游账户资料与额度摘要都没有家庭群组字段，但同一 Google One 家庭群组的成员共用同一组每周额度桶：各成员读到的重置时刻相差不超过 2 秒，且两次用量之间读到的剩余比例完全相同（不同家庭群组即使同时开始计时，剩余比例也会各自变化）。`GET /api/accounts` 的 `family` 据此识别同一家庭群组的其他账户：

- 管理服务为每个账户的每个 `weekly` 额度桶记下本次计时的重置时刻与计时内读到过的剩余比例（只记 0 与 99.9% 之间的值，最多 256 个）；重置时刻变化超过 2 秒时开始新的计时；首次列出账户时先读入账本中最近 8 天的额度快照
- 两个账户都有比例记录的每周额度桶，重置时刻相差都不超过 2 秒，且至少一个桶在两个账户上读到过相同的剩余比例时互为成员；含停用、出错与免费套餐的账户；没有成员时省略 `family`
- 尚未开始计时的窗口剩余 100%、重置时刻随读取时间顺延，不参与判断
- 账户表的“共用额度”徽标与账户详情的“共用额度”区块由 `family` 决定：徽标悬停列出成员，详情列出成员（点击打开其详情）并链接到 Google 账户的家庭群组管理页

## 5. 管理 API 与管理端

管理 API 挂在 `/api/`，与公开 API 共用监听：

- 只接受同源请求：`Sec-Fetch-Site: cross-site` 或 `Origin` 与 `Host` 不一致时返回 403 `admin_origin_forbidden`，带 `Origin` 时消息写出 `Origin` 与 `Host` 的值；反向代理原样转发 `Host`（nginx 为 `proxy_set_header Host $http_host`）
- 本机回环访问免登录：对端地址是回环 IP，`Host` 的主机部分为 `localhost`（不区分大小写）或回环 IP（如 `localhost:8017`、`127.0.0.1:8017`、`[::1]:8017`），且没有 `X-Forwarded-For`、`Forwarded`、`X-Real-IP`
- 远程访问需要 `ADMIN_AUTH_ENABLED=true`，否则返回 401 `admin_remote_disabled`；未登录返回 401 `admin_login_required`
- 会话 Cookie `antigravity_admin`：12 小时，`Path=/api`、HttpOnly、SameSite=Strict，经 TLS 或 `X-Forwarded-Proto: https` 时带 Secure；会话结束时取消该会话的进行中管理请求
- 同一客户端 IP 一分钟内登录失败 5 次后返回 429 `login_rate_limited`，`Retry-After: 60`
- 响应带 `Cache-Control: no-store`；错误体为 `{"error":{"code","message"}}`；未知路由返回 404 `not_found`，消息为 `管理 API 不存在: <方法> <路径>`
- 请求的 `Accept-Encoding` 含 gzip 时，`application/json`、`text/csv` 与 `text/event-stream` 响应以 gzip 压缩（`klauspost/compress` 的 `gzhttp`），不足 1 KiB 的 JSON 与 CSV 响应不压缩；事件流的每条事件写出后立即送出

| 方法与路径 | 作用 |
| --- | --- |
| `GET /api/session` | 是否开启登录、当前请求是否可访问 |
| `POST /api/session` | 用户名与密码登录 |
| `DELETE /api/session` | 退出登录 |
| `GET /api/status` | 宿主、版本、监听地址、启动时间、模拟的客户端版本、官方最新版本 |
| `GET /api/update`、`POST /api/update` | 本程序的最新发行版本与在线更新，见第 6 节 |
| `GET /api/proxies` | 代理池中每个代理的地址（密码替换为 `xxxxx`）、是否可用、检测时间、延迟、错误与绑定的账户 |
| `POST /api/proxies/check` | 立即检测代理池，返回检测后的状态 |
| `GET /api/paths` | 服务所在电脑上一个目录的子目录与指定扩展名的文件，管理端的文件夹与文件选择器使用 |
| `GET /api/paths/places` | 服务所在电脑上的下载、桌面、文档与主文件夹 |
| `POST /api/paths/reveal` | 在服务所在电脑的文件管理器中显示文件 |
| `GET /api/accounts` | 全部账户 |
| `PATCH /api/accounts/{id}` | 启用、停用，设置账户代理、优先级、备注名或 AI 积分超额使用 |
| `DELETE /api/accounts/{id}` | 删除账户目录 |
| `POST /api/accounts/{id}/verify` | 重新初始化 `error` 状态的账户 |
| `POST /api/accounts/import` | 导入本机官方客户端账户 |
| `POST /api/accounts/import/discover` | 读出账户文件、服务所在电脑上的文件与粘贴内容中的账户，不导入 |
| `POST /api/accounts/import/json` | 导入账户 JSON 或含 refresh token 的文本 |
| `GET /api/accounts/export` | 账户 JSON，管理端复制内容时使用 |
| `POST /api/accounts/export` | 把账户 JSON 保存到服务所在电脑的文件夹 |
| `GET /api/accounts/{id}/models` | 账户最近一次读到的目录中的公开模型 |
| `POST /api/accounts/{id}/switch` | 把账户写入本机官方客户端并重新启动它 |
| `POST /api/accounts/{id}/quota` | 读取该账户的额度并返回账户 |
| `DELETE /api/accounts/{id}/cooldowns/{scope}` | 清除该账户在一个额度组或模型上的冷却并返回账户，下一次请求即可调度该账户 |
| `POST /api/accounts/refresh` | 同步刷新账户池并读取全部账户的额度 |
| `GET /api/warmup` | 预热对话框的模型：全部账户（含停用账户）上一次目录中的对话模型，各额度组默认选中的模型 |
| `POST /api/warmup` | 对一个账户与模型手动预热，返回结果与额度变化 |
| `GET /api/logins` | 进行中的登录 |
| `POST /api/logins` | 开始登录，`mode` 为 `browser` 或 `code` |
| `POST /api/logins/{id}/code` | 提交授权码或回调地址，等到登录结束 |
| `DELETE /api/logins/{id}` | 取消登录 |
| `GET /api/pairing` | 仍有效的远程配对令牌 |
| `POST /api/pairing` | 生成远程配对令牌 |
| `POST /api/pairing/accounts` | 凭配对令牌导入 token，不经管理会话 |
| `GET /api/models` | 公开模型目录与各模型的就绪账户数 |
| `GET /api/local-clients`、`POST /api/local-clients/{client}`、`DELETE /api/local-clients/{client}` | 本机 Claude Code、Codex 与 OpenCode 配置的检测、写入与还原，只接受回环地址的请求 |
| `GET /api/quota/snapshots` | 范围内的额度快照 |
| `GET /api/usage` | 用量报告 |
| `GET /api/usage/records` | 一页请求记录 |
| `GET /api/usage/records.csv` | 请求记录 CSV，管理端复制内容时使用 |
| `POST /api/usage/records.csv` | 把请求记录 CSV 保存到服务所在电脑的文件夹 |
| `GET /api/usage/records/{id}` | 请求记录、公开正文与上游尝试正文 |
| `GET /api/requests` | 进行中的公开请求 |
| `POST /api/requests/{id}/cancel` | 停止进行中的请求 |
| `GET /api/logs` | 一页已入库的 WARN 以上日志 |
| `DELETE /api/logs` | 清空日志 |
| `GET /api/prompt/templates` | 内置三档的模板与官方段原文 |
| `POST /api/prompt/preview` | 系统提示档位的原文预览 |
| `GET /api/prompt/rejected` | 上游拒绝句列表的版本、条数、来源、检查状态与原文 |
| `POST /api/prompt/rejected/check` | 立即检查上游拒绝句列表的更新 |
| `GET /api/first-event-latency` | 各模型近期原请求首字等待的 p95 |
| `GET /api/settings` | `.env` 中保存的配置 |
| `PATCH /api/settings` | 合并保存配置 |
| `GET /api/events` | 管理事件流（SSE） |

各接口的请求体与响应：

| 接口 | 请求体 / 查询 | 成功响应 | 错误 |
| --- | --- | --- | --- |
| `GET /api/session` | — | `{"enabled","authenticated","local"}` | — |
| `POST /api/session` | `{"username","password"}` | `{"enabled":true,"authenticated":true}`（设 Cookie） | 400 `invalid_request`、`admin_auth_disabled`，401 `invalid_credentials`，429 `login_rate_limited` |
| `DELETE /api/session` | — | 204（清 Cookie） | — |
| `GET /api/status` | — | `{"host","version","listen","reserved_listen","started_at","client_version","latest_version"}` | — |
| `GET /api/update` | 可选 `?refresh=1` | `{"current","latest","available","mode","notes","url","published_at","checked_at","error","updating","progress","log_dir"}` | 502 `update_check_failed` |
| `POST /api/update` | — | 202，同 `GET /api/update` | 409 `update_conflict`，502 `update_failed` |
| `GET /api/proxies`、`POST /api/proxies/check` | — | `{"proxies":[{"url","healthy","checked_at","latency_ms","error","accounts"}]}` | — |
| `GET /api/paths` | 查询 `path`、`files` | `{"path","parent","entries":[{"name","path","file","size"}]}` | 400 `invalid_request` |
| `GET /api/paths/places` | — | `{"places":[{"name","path"}]}` | — |
| `POST /api/paths/reveal` | `{"path"}` | 204 | 400 `invalid_request`，403 `reveal_remote`，404 `file_not_found`，500 `reveal_failed` |
| `GET /api/accounts` | — | `{"accounts":[账户]}` | — |
| `PATCH /api/accounts/{id}` | 见“账户与登录” | 账户 | 400 `invalid_request`、`invalid_proxy`，404 `account_not_found`，500 `account_update_failed` |
| `DELETE /api/accounts/{id}` | — | 204 | 404 `account_not_found`，500 `account_delete_failed` |
| `POST /api/accounts/{id}/verify` | — | 账户 | 404 `account_not_found`，409 `account_not_verifiable`，502 `account_verify_failed` |
| `POST /api/accounts/import` | — | `{"accounts":["<邮箱>"]}` | 502 `import_failed` |
| `POST /api/accounts/import/discover` | `{"sources":[...]}`（见表下） | `{"accounts":[...],"failed":[{"account","error"}]}` | 400 `invalid_request` |
| `POST /api/accounts/import/json` | 文件内容，至多 16 MiB | `{"accounts":["<邮箱>"],"failed":[{"account","error"}]}` | 400 `invalid_request`、`no_accounts` |
| `GET /api/accounts/export` | 查询 `id`（可重复，省略为全部） | 账户 JSON 数组 | — |
| `POST /api/accounts/export` | `{"ids","dir","split"}` | `{"files":["<路径>"]}` | 400 `invalid_request`、`no_accounts`、`export_failed` |
| `GET /api/accounts/{id}/models` | — | `{"models":[公开模型对象]}` | 404 `account_not_found` |
| `POST /api/accounts/{id}/switch` | — | `{"account":"<邮箱>"}` | 404 `account_not_found`，502 `switch_failed` |
| `POST /api/accounts/{id}/quota` | — | 账户 | 404 `account_not_found`，502 `quota_refresh_failed` |
| `DELETE /api/accounts/{id}/cooldowns/{scope}` | — | 账户 | 404 `cooldown_not_found` |
| `POST /api/accounts/refresh` | — | `{"accounts":[账户],"failed":{"<邮箱>":"<原因>"}}` | — |
| `GET /api/warmup` | — | `{"models":[公开模型对象]}`（默认项带 `"warmup":true`） | — |
| `POST /api/warmup` | `{"account","model"}` | `{"account","model","quota_group","ok","duration_ms","error","request","before","after"}` | 400 `invalid_request` |
| `GET /api/logins` | — | 登录状态数组，按到期时刻先后 | — |
| `POST /api/logins` | `{"mode","proxy"}` | 201 登录状态 | 400 `invalid_request`、`invalid_proxy`，502 `login_failed` |
| `POST /api/logins/{id}/code` | `{"code":"<授权码或回调地址>"}` | 登录结束后的登录状态 | 400 `invalid_request`、`login_callback_rejected`，404 `login_not_found`，409 `login_code_submitted` |
| `DELETE /api/logins/{id}` | — | 204 | 404 `login_not_found` |
| `GET /api/pairing` | — | `{"token","expires_at"}` 或 204 | — |
| `POST /api/pairing` | — | 201 `{"token","expires_at"}` | — |
| `POST /api/pairing/accounts` | `oauth2.Token` + `device` + 可选 `proxy`（Bearer 令牌） | 201 `{"account":"<邮箱>"}` | 400 `invalid_request`，401 `pairing_token_invalid`，502 `pairing_import_failed` |
| `GET /api/models` | — | `{"models":[公开模型对象加 "accounts" 与 "pricing"]}` | 502 `models_failed` |
| `GET /api/local-clients?origin=<服务地址>` | — | `{"clients":[{"id","path","installed","state","backup"}]}`，`id` 为 `claude-code`、`codex`、`opencode`，`state` 为 `synced`（指向 `origin`：Claude Code 比较 `ANTHROPIC_BASE_URL`，Codex 与 OpenCode 另比较本服务 provider 的 `base_url`、`baseURL`）、`other`（指向别处）或 `none`，`backup` 表示可以还原；OpenCode 目录里有 `opencode.jsonc` 时检测、写入与还原都用这份文件 | 403 `local_only` |
| `POST /api/local-clients/{client}` | Claude Code 与 OpenCode 为 `{"content":<合并进配置文件的对象>}`，Codex 为 `{"model","context_window","base_url","key"}` | `{"path":"<配置文件>"}`；配置文件为 `~/.claude/settings.json`、`~/.codex/config.toml`、`~/.config/opencode/opencode.json`，JSON 只替换 `content` 中出现的顶层键与其下一层成员，TOML 只替换顶层 `model`、`model_provider`、`model_context_window` 与 `[model_providers.antigravity2api]` 表；第一次写入前把原文件存为同目录的 `<文件名>.antigravity2api.bak`，写过的键与原先有没有配置文件记在 `<文件名>.antigravity2api.undo`；配置文件是符号链接时读写它指向的文件，备份与记录放在该文件旁 | 403 `local_only`，404 `unknown_client`，422 `config_unreadable`（原文件不是可合并的 JSON（含带注释的 `opencode.jsonc`），或 `config.toml` 把 `model_providers` 写成内联表或点分键，不改动） |
| `DELETE /api/local-clients/{client}` | — | `{"path":"<配置文件>"}`；写过的键恢复为备份里的值，备份里没有的删除，文件的其余内容保持不变，随后删除备份与记录；原先没有配置文件且撤销后没有内容时删除配置文件 | 403 `local_only`，404 `no_backup`，422 `config_unreadable` |
| `GET /api/requests` | — | `{"requests":[请求记录]}`，按开始时间升序 | — |
| `POST /api/requests/{id}/cancel` | — | 204 | 404 `request_not_found` |
| `DELETE /api/logs?before=<RFC 3339 时刻>` | — | 204；删除内存与账本中该时刻及之前的日志，日志页传点击清空时最新一条日志的时间 | 400 `invalid_request`，500 `logs_clear_failed` |
| `GET /api/prompt/rejected`、`POST /api/prompt/rejected/check` | — | `{"version","rules","custom","source","checked_at","updated_at","error","list"}` | — |
| `GET /api/first-event-latency` | — | `{"latencies":[{"model","samples","p95_ms"}]}` | — |
| `GET /api/settings`、`PATCH /api/settings` | 见“设置与系统提示预览” | 设置对象 | 400 `invalid_request`、`invalid_settings`，500 `settings_unreadable`、`settings_save_failed`、`settings_apply_failed` |

接口字段与行为补充：

- 通用：请求体不是合法 JSON 时返回 400 `invalid_request`
- `/api/session` 与 `/api/status`：`local` 表示本机回环访问；`listen` 为实际监听地址，`reserved_listen` 未改用端口时为空串，`latest_version` 未读到时为空串
- `/api/update`：空值字段省略；`updating` 为真时 `progress` 为 `{"stage","downloaded","total"}`，`stage` 依次为 `download`、`install`、`restart`；详见[在线更新](#在线更新)
- `/api/paths`：`path` 按工作目录解析相对路径，不存在时取最近的已存在上级目录，`roots` 列出文件系统根；`files` 为逗号分隔扩展名（不区分大小写，省略时只列目录）。响应中子目录在前（以点开头者排在其余子目录之后），匹配扩展名且不以点开头的文件在后并带 `"file":true` 与字节数，各自按名称排序；根目录的 `parent` 为 `roots`
- `/api/paths/places`：`name` 依次为 `downloads`、`desktop`、`documents`、`home`，只列存在的文件夹；Windows 取已知文件夹，Linux 读 `~/.config/user-dirs.dirs`，其余为主文件夹下的 `Downloads`、`Desktop`、`Documents`
- `POST /api/paths/reveal`：仅本机回环访问可用（远程返回 403 `reveal_remote`）；Windows 调用 `explorer /select`，macOS 调用 `open -R`，其余以 `xdg-open` 打开所在文件夹
- `POST /api/accounts/import/discover`：请求体 `sources` 每项为 `{"name","content"}`（拖入文件或粘贴内容）或 `{"path"}`（服务所在电脑文件，单个至多 16 MiB），合计至多 64 MiB；按导入接口格式解析并按 refresh token 去重，响应的每项带 `source` 与 `exists`（邮箱已在账户库中），不含 refresh token 的内容与读不到的文件记入 `failed`
- `POST /api/accounts/export`：`ids` 为空导出全部账户；单个账户或 `split` 为真时每账户一个文件 `antigravity2api-<邮箱>.json`，否则为 `antigravity2api-accounts-<YYYYMMDD>.json`，同名存在时在扩展名前加 ` (2)`、` (3)`；内容同 `GET`，两格缩进、权限 0600；文件夹不存在或写入失败返回 400 `export_failed`（原子写入，不留半成品）
- `GET /api/accounts/{id}/models`：账户尚未读到目录时返回空数组
- `POST /api/accounts/{id}/switch`：找不到官方客户端、无法结束它或写入凭据失败时返回 502 `switch_failed`
- `GET /api/warmup` 与 `POST /api/warmup`：默认选中为各额度组中与周额度唤醒相同规则选出的模型；预热结果中 `ok` 为是否成功（失败带 `error`）、`request` 为请求记录 ID、`before` 与 `after` 为预热前后 `quota_group` 的额度桶（格式同账户 `quota`，模型未确定时省略 `quota_group`、两者为空数组）；管理端断开连接时预热照常完成
- `POST /api/logins`：`mode` 为 `browser` 时等待回环回调，其余值按 `code` 模式运行，登录状态的 `mode` 保留提交原值；`proxy` 可选。登录状态对象为 `{"id","mode","url","state","account","error","expires_at"}`（`state` 为 `pending`、`completed`、`failed` 或 `canceled`；`account` 仅 `completed` 出现，`error` 仅 `failed` 与 `canceled` 出现；事件流 `login` 事件携带同一对象）
- `GET /api/first-event-latency`：按目录模型 ID 排序，只列 24 小时内有原请求样本的模型
- 公开模型对象为 `antigravity.Model` 的 JSON：`id`、`name`、`description`、`methods`、`input_token_limit`、`output_token_limit`、`capabilities`、`provider`、`quota_group`、`thinking_levels`、`default_thinking_level`，空值省略；`GET /api/models` 的 `pricing` 为价目表中该模型当前每百万 token 的美元单价 `{"input","cached","output"}`（`cached` 为缓存命中输入单价），价目表中没有该模型时为 `null`，模型页据此显示价格列；`accounts` 为就绪账户中目录含该模型的账户数（族条目按族内任一档位计，每个账户计一次；别名取目标模型的值）
- 请求记录、进行中记录与用量的字段见 [运行日志与请求账本](logging.md)；请求结果写作 `cancelled`，登录状态写作 `canceled`

同一监听上的其他入口：`/v1/`、`/v1beta/`、`/ws/`、`/upload/` 为公开 API（未知路径见第 2 节“`api` 层的公开接口规则”），`/media/` 为生成媒体（不校验 API key），`POST /api/pairing/accounts` 为远程配对上传；其余路径由管理端静态资源处理：

| 请求 | 响应 |
| --- | --- |
| `GET`、`HEAD` 以外的方法 | 405，`Allow: GET, HEAD` |
| `assets/` 下存在的文件 | 该文件，`Cache-Control: public, max-age=31536000, immutable` |
| 其他存在的文件 | 该文件，`Cache-Control: no-cache` |
| `assets/` 下不存在的文件 | 404 |
| `/`、`/index.html` 与其他路径 | 200 入口页 `index.html`，`Cache-Control: no-cache` |

静态文件由 `vearutop/statigz` 服务：请求的 `Accept-Encoding` 含 gzip 时直接返回内嵌的 gzip 文件并带 `Content-Encoding: gzip`，否则返回解压后的内容；请求中的 `If-None-Match` 不参与判断，文件每次以 200 返回。

同一监听上的全部响应带 `X-Frame-Options: DENY`、`Content-Security-Policy: frame-ancestors 'none'`、`X-Content-Type-Options: nosniff` 与 `Referrer-Policy: no-referrer`。

### 账户与登录

`GET /api/accounts` 的每个账户：

| 字段 | 内容 |
| --- | --- |
| `id` | 邮箱 |
| `label` | 备注名，没有时省略 |
| `state` | 见“账户状态” |
| `tier` | 有付费套餐时为 `paid_tier`，否则 `tier` |
| `project` | 上游项目 |
| `proxy` | 账户代理，密码替换为 `xxxxx` |
| `added_at`、`token_expiry` | 添加时间、access token 到期时间 |
| `priority` | 调度优先级 |
| `ai_credits` | 是否开启 AI 积分超额使用 |
| `credit_balance`、`credit_minimum` | Google One AI 积分余额与以积分生成所需的最低余额（数字），付费套餐没有该积分时省略 |
| `active` | 进行中请求数 |
| `error`、`verify_url` | 停止调度的原因、验证链接 |
| `cooldown` | 冷却中的额度组或模型 ID 到截止时间 |
| `quota`、`quota_at` | 最近一次读到的额度桶数组及读取时间（未读取时 `[]` 并省略 `quota_at`） |
| `shared` | 按额度组列出同一共享额度池的其他就绪账户，形状见“共享额度池” |
| `family` | 同一家庭群组的其他账户，见“家庭群组” |
| `device` | 设备档案各字段，加上由档案得出的 `hostname` 与 `user_agent` |

- `quota` 每项含 `bucket_id`、`window`、`remaining_fraction`、`reset_time`

`PATCH /api/accounts/{id}` 接受 `{"enabled": bool, "proxy": "<URL>", "priority": int, "label": "<备注名>", "ai_credits": bool}` 中的任意几项，`proxy` 去掉首尾空白后为空串时跟随全局，为 `direct` 时直连，其余须为带主机的 `http`、`https` 或 `socks5` URL，否则返回 400 `invalid_proxy`；`label` 去掉首尾空白后保存，为空时清除；保存后后台刷新账户池，代理变化的账户重新初始化。

管理端登录：

1. `POST /api/logins` 在后台开始一次 OAuth 登录，ID 为小写随机文本，限时 5 分钟；授权期间以新生成的设备档案运行登录前虚拟进程；`proxy` 的取值与校验同账户代理，非空时登录前虚拟进程、token 换取与读取邮箱都经它发出，并写入账户的 `proxy`，为空时用全局代理且不改已有账户的代理
2. 取得授权链接后返回 201 `{id, mode, url, state: "pending", expires_at}`，并推送 `login` 事件
3. `code` 模式：把页面给出的授权码或带 `code` 参数的地址提交给 `POST /api/logins/{id}/code`；已提交过时返回 409 `login_code_submitted`
4. `browser` 模式：服务在本机回环端口等待回调（地址取授权链接的 `redirect_uri`）；浏览器不在同一台机器时，把地址栏中的回调地址提交给 `/code`，服务把其中的查询参数转交给回环监听；回环监听返回 302 以外的状态时返回 400 `login_callback_rejected`，消息为 `回调地址被拒绝：` 加回环监听的应答正文（`state mismatch` 或 `OAuth error: <error>`）。回调带 `error`（在授权页拒绝）而 `state` 正确时回环监听返回 400，登录以 `OAuth error: <error>` 结束为 `failed`（见协议参考「回环回调」）
5. `/code` 等到登录结束后返回登录状态；`DELETE /api/logins/{id}` 取消登录
6. 结束时推送 `login` 事件：成功为 `completed`（带 `account`），随后后台刷新账户池

| 结束情形 | `state` | `error` |
| --- | --- | --- |
| 账户已写入账户目录 | `completed` | — |
| 取消或服务退出 | `canceled` | `登录已取消` |
| 超过 5 分钟 | `failed` | `5 分钟内没有完成 Google 登录` |
| 其他错误 | `failed` | 错误文本 |

远程配对：`POST /api/pairing` 生成 10 分钟有效的令牌，同时只有一个有效令牌，令牌只保存在内存中，有效期内 `GET /api/pairing` 返回同一令牌，再次 `POST` 时换成新令牌。`login --remote <地址> --token <令牌>`：

- 本机：与 `login` 相同地运行登录前虚拟进程并完成浏览器或授权码登录，拿到 token 后不写本机 `auth/`
- 上传：把 `oauth2.Token` 的字段（`access_token`、`token_type`、`refresh_token`、`expiry`，不含 `id_token`）、`device`（登录前虚拟进程的设备档案）与可选的 `proxy`（指定 `--proxy` 时附带）组成的 JSON 以 `Authorization: Bearer <令牌>` POST 到 `<地址>/api/pairing/accounts`，经进程环境变量的代理发出；返回 201 以外时打印 `远程服务返回 <状态>: <正文>` 并失败
- 远程：以 userinfo 取得邮箱，新账户沿用上传的设备档案（没有 `device.installation_id` 时随机生成），已有账户更新 token，带 `proxy` 时写入账户代理；成功返回 201 `{"account": "<邮箱>"}` 并使令牌失效，本机打印 `已添加账户 <邮箱> 到 <地址>`

### 设置与系统提示预览

`GET /api/settings` 返回设置对象：

| 字段 | 内容 |
| --- | --- |
| `values` | `.env` 叠加进程环境变量后的各项，不含 `ADMIN_PASSWORD` |
| `admin_password_set` | 是否已设置管理密码 |
| `restart_required` | 需要重启才生效的项 |
| `invalid` | 取值无效而按默认值运行的项：`[{"key","value","reason"}]` |
| `environment` | 由进程环境变量决定的配置项名列表（`string[]`） |

- `values` 不叠加启动参数，各值按写回 `.env` 的格式写成文本（见“配置”）
- `restart_required` 列出该配置叠加启动参数后与启动值不同的 `LISTEN`、`AUTH_DIR`、`RUNTIME_DIR`

`PATCH /api/settings` 接受 `{"values": {键: 文本值}}`：

- 忽略进程环境变量决定的项，只合并提交的其余键，校验失败返回 400 `invalid_settings`
- 提交 `ADMIN_PASSWORD` 时以提交值（含空串）替换密码，省略时保持原值；管理端只在密码输入框非空时提交该键

`GET /api/prompt/templates` 返回 `{tiers, sections}`，供自定义档的编辑器载入预设与按段编辑：

| 字段 | 内容 |
| --- | --- |
| `tiers` | `{"full","medium","aggressive"}`，各为 `{"system","user"}` |
| `sections` | `[{"name","source"}]`，按官方顺序列出 12 个官方段 |

- `tiers` 中 `aggressive` 的 `user` 为空
- `sections` 每段正文均包在 `{{with .ModelTemplate "<段名>"}}{{.}}\n{{else}}…{{end}}` 中；`featured_plugins` 外层包在 `{{if .FeaturedPlugins}}…{{end}}` 中，`plan_execute_protocol` 外层包在 `{{- if .PlanExecute}}\n…{{end}}` 中

`POST /api/prompt/preview` 接受 `{"tier","system","user"}`，以占位数据渲染档位，返回 `{system, user}`；`tier` 为 `custom` 时渲染请求中的 `system` 与 `user` 模板，其余档位只看 `tier`。请求体不是 JSON 时返回 400 `invalid_request`，档位未知、模板解析或执行出错时返回 400 `invalid_prompt`，`message` 为 Go 模板的错误原文，以 `template: system:<行>:<列>:` 或 `template: user:<行>:<列>:` 标出模板与位置。

| 字段 | 内容 |
| --- | --- |
| `system` | 系统指令 |
| `user` | 首个 user 轮 `<user message>` 包装后的文本 |

| 占位项 | 值 |
| --- | --- |
| 客户端系统提示 | `<client system prompt>` |
| 会话 ID | `<conversation-id>` |
| `AppDataDir` | `C:\Users\user\.gemini\antigravity` |
| 系统 | `windows` |
| 模型名 | `<model>` |
| 本地时间 | `2026-10-15T14:00:00+08:00` |
| 推荐插件货架正文 | `<featured plugins>` 加 `\n\n` |

上游拒绝句列表接口 `GET /api/prompt/rejected` 与 `POST /api/prompt/rejected/check`：

| 字段 | 内容 |
| --- | --- |
| `version` | 当前生效列表的版本号 |
| `rules`、`custom` | 列表规则条数、自定义 `REJECTED_RULES` 规则条数 |
| `source` | 来源：`builtin`（内置）或 `remote`（GitHub 下载） |
| `checked_at`、`updated_at` | 最近一次检查与下载时间，无记录时省略 |
| `error` | 最近一次检查失败原因，成功时省略 |
| `list` | 当前生效列表的原文 |

- 启动时读入内置 `rules/rejected.txt` 与 `RUNTIME_DIR/rejected.txt` 中版本较新者，再与 `REJECTED_RULES` 合并生效
- 服务在启动时及此后每小时以 `Accept: application/vnd.github.raw` 与 `If-None-Match` 从 GitHub `contents/rules/rejected.txt?ref=main` 拉取（超时 1 分钟，经全局代理）；校验有效且版本不低于当前列表时原子写入 `RUNTIME_DIR/rejected.txt` 并立即合并生效
- `POST /api/prompt/rejected/check` 立即执行一次检查并返回最新状态

### 用量与记录查询

| 参数 | 用于 | 含义 |
| --- | --- | --- |
| `from`、`to` | 全部查询 | RFC 3339 时间范围，含 `from` 不含 `to`，必填 |
| `model`、`account`、`api_key`、`protocol`、`state`、`quota_group` | 用量、记录 | 逗号分隔的筛选值，同一维度多值为或，维度之间为且 |
| `bucket` | 用量 | `auto` 或 60、300、900、3600、86400 秒 |
| `tz` | 用量 | 分桶对齐的 IANA 时区，默认 UTC |
| `stack` | 用量 | 堆叠维度，取筛选维度之一，默认 `model` |
| `status`、`q` | 记录 | HTTP 状态码、关键字 |
| `limit`、`cursor` | 记录 | 页大小（正整数，默认 50）、上一页的 `next_cursor` |
| `level`、`source`、`request_id`、`model`、`q`、`limit`、`before` | 日志 | 见下方日志参数 |
| `account` | 额度快照 | 账户 |

`bucket=auto` 时按范围选择：2 小时内 1 分钟，12 小时内 5 分钟，8 天内 1 小时，更长 1 天；分桶数超过 1500 时返回 400。报告、记录、游标编码与日志归档格式见 [运行日志与请求账本](logging.md)。

| 接口 | 成功响应 | 账本读取失败 |
| --- | --- | --- |
| `GET /api/usage` | 用量报告对象 | 500 `usage_failed` |
| `GET /api/usage/records` | `{items, next_cursor}` | 500 `records_failed` |
| `GET /api/usage/records.csv` | CSV 正文 | 响应在出错处结束，写 ERROR 日志 |
| `POST /api/usage/records.csv` | `{"files":["<路径>"]}`（见表下） | 400 `export_failed` |
| `GET /api/usage/records/{id}` | `{record, body, upstream}` | 500 `record_failed` |
| `GET /api/quota/snapshots` | `{snapshots}` | 500 `quota_snapshots_failed` |
| `GET /api/logs` | `{items, next_before}` | 500 `logs_failed` |

- `POST /api/usage/records.csv`：查询参数同 `GET`，请求体为 `{"dir"}`；文件名为 `antigravity2api-requests-<from>-<to>.csv`（时间为服务所在电脑本地时间的 `YYYYMMDD-HHMM`，同名时加 ` (2)`）
- 列表为空时 `items` 与 `snapshots` 为 `[]`；报告、记录、额度快照与日志中的时间均为 UTC RFC 3339 文本；记录不存在返回 404 `record_not_found`
- 参数无效返回 400 `invalid_request`，`message` 说明原因：`from` 或 `to` 不是 RFC 3339、`tz` 不是 IANA 时区名、`bucket` 不在可选值中、分桶数超过 1500、`stack` 不是筛选维度、`status` 或 `before` 不是整数、`limit` 不是正整数、`cursor` 无效
- 日志参数补充（分页游标 `next_before` 与排序规则见 [运行日志与请求账本](logging.md)「管理事件流」）：`source`、`request_id`、`model` 为单值完全相等匹配；`limit` 默认 100；`before` 省略或不大于 0 时从最新一条开始；`q` 去掉首尾空白后按子串匹配（ASCII 字母不区分大小写，`%`、`_`、`\` 按字面匹配）；`level` 除 `error`（不区分大小写）外均返回全部已入库的 WARN 与 ERROR

### 管理端页面

| 页面 | 内容 |
| --- | --- |
| 仪表盘 | 首次使用三步引导、概览条、额度最多的账户、最近请求、额度变化 |
| 账户 | 添加、刷新、预热、筛选、搜索、排序、分页、额度与重置倒计时、刷新单个账户额度、共用额度徽标、验证、启停、批量操作、详情、可用模型、调度优先级、备注名、AI 积分超额使用、设备档案、切换官方客户端、代理、导出、删除 |
| 接入 | OpenAI、Anthropic 与 Gemini 兼容接口的 base URL（OpenAI 兼容含 Chat 与 Responses 两个协议）、能力与示例、API key 管理、客户端配置片段 |
| 模型 | 额度组、上下文与输出上限、思考档位、可用账户数、模型映射（可编辑） |
| 请求 | 进行中请求（可停止，显示当前阶段）、请求记录、用量、日志（上方列出进行中请求） |
| 设置 | 服务、网络、系统提示（各档位原文、`custom` 模板编辑、上游拒绝句列表与 `REJECTED_RULES`）、调度（含低套餐优先模型、额度保留比例、周额度唤醒与模型映射入口）、日志、远程访问、关于 |

各页面的组成：

| 页面 | 区块 | 内容 |
| --- | --- | --- |
| 账户 | 账户表 | 列为账户、状态、Gemini、Claude 与 GPT、操作，各行等高 |
| 账户 | 账户详情 | 额度、可用模型、共用额度、调度设置、用量、资料、设备档案与操作 |
| 模型 | 目录与模型映射两个子页面 | 标题下方的子页面导航切换，模型映射逐行编辑别名与目标模型 |
| 仪表盘 | 概览条 | 就绪账户与账户状态分布、两组额度的平均剩余比例与低额度账户数、24 小时请求 |
| 仪表盘 | 最近请求 | 近 24 小时最近 5 条请求 |
| 账户 | 搜索与分页 | 匹配邮箱、备注名、项目与错误信息，每页 20 个 |
| 模型 | 搜索 | 匹配模型 ID 与显示名 |
| 模型 | 可用账户与 API 列 | 点可用账户数打开账户勾选对话框，保存时以 `PATCH /api/settings` 只提交 `MODEL_ACCOUNTS`，都不勾选时该模型可用全部账户；API 列的开关逐个切换模型是否在公开目录中显示，切换即以 `PATCH /api/settings` 只提交 `HIDE_MODELS` |
| 请求 | 进行中 | 进行中请求与“停止” |
| 请求 | 记录表 | 每条请求一行 |
| 请求 | 记录详情 | 单条记录与各上游尝试 |
| 用量 | 筛选 | 时间范围；模型、账户与 API key 多选 |
| 用量 | 统计条 | 请求、缓存命中率、token、耗时、费用 |
| 用量 | 趋势与分项 | 用量趋势图与分项表 |

- 账户详情：额度与刷新、各项冷却的截止时间与“清除冷却”按钮（`DELETE /api/accounts/{id}/cooldowns/{scope}`）、调度优先级、备注名、AI 积分超额使用、近 30 天用量、资料（套餐、AI 积分余额与使用积分所需的最低余额、项目、代理、添加时间、access token 到期）、设备档案；操作为重新初始化账户、代理、参与调度、导出 JSON、删除、切换到官方客户端
- 模型映射子页面（`/models/mapping`）：目标模型的下拉为目录中不是别名的模型，可增删行；保存时以 `PATCH /api/settings` 只提交 `MODEL_MAPPING`；别名须非空、不含逗号、不重复，目标模型必选
- 进行中：只在有进行中请求时显示，数据来自事件流；列为时间与协议、模型与当前阶段、账户、已用时、“停止”（`POST /api/requests/{id}/cancel`）；当前阶段为该请求最近一条 `request.progress` 日志首行去掉“模型=”一项，各项以中点相连；事件流的初始快照到达前请求页显示加载
- 日志页的实时日志上方每个进行中请求一行：模型、账户、已运行时长、当前阶段与“查看请求”
- 请求记录与详情中的协议显示为 OpenAI Chat、OpenAI Responses、Anthropic Messages、Gemini
- 记录表的列为时间、结果、状态码、模型、账户、首字、耗时、输入·缓存·输出、估算费用
- 记录详情：在视口居中弹出的对话框（最宽 720px），内容为失败阶段、上游状态码、协议与路径、请求模型、上游模型、账户、排队·首字·总耗时、token、估算费用、工具调用、流式、请求类型与系统提示档位、会话与步序、API key、客户端、响应 ID、客户端请求 ID、各上游尝试（账户、备用请求与被取代标记、状态、耗时、错误、重试等待、traceId）与正文
- 概览条：就绪账户为 `state` 为 `ready` 的账户数与账户总数，下方是按状态着色的分布条与各非就绪状态的数量（点击转到账户页该状态）；额度为各已启用账户的平均剩余比例（共享额度池只计一次），每组另有 5 小时与每周两条比例条，下方为任一额度桶低于 20% 的已启用账户数；24 小时请求为请求数、失败数与估算费用，下方逐小时柱状图（有失败的小时为红色）填满格内剩余高度
- 用量趋势：鼠标在图上任意高度悬停或聚焦后按方向键选中一段，该列高亮并在浮层中显示起止时间、请求、成功、失败、其中限流、已取消（为 0 的项省略）、token 与估算费用；在图上拖动选出几段后切换到这段时间的自定义范围；图下方左端为范围起点、中间为范围中点、右端为范围终点，终点在生成报告时刻 2 分钟内时为“现在”
- 时间范围：请求记录与用量的预设范围旁有“自定义”按钮，浮层中在日历上点选起止日期（今天之后的日期不可选）、填写起止时刻（时:分），另有今天、近 7 天、近 30 天；应用后写入 URL 的 `range=custom`、`from` 与 `to`（RFC 3339，结束时刻含该分钟的 59.999 秒），按钮显示所选范围，用量、请求记录与导出都按这个范围
- 导出：账户 JSON（页头“导出 JSON”、批量操作“导出所选”、行菜单与详情“导出 JSON”）与请求记录 CSV 打开导出对话框：
  - 本机访问：保存到服务所在电脑上的文件夹（默认上次保存的文件夹，没有时为下载文件夹），“浏览”打开文件夹选择器；多账户支持选择“每个账户保存为单独的文件”；保存后列出写入的文件并可“在文件夹中显示”
  - 远程访问（`local === false`）：经浏览器直接下载（调用 `GET /api/accounts/export` 或 `GET /api/usage/records.csv`），无分文件保存选项
  - “复制内容”将文件内容写入剪贴板，页面非安全上下文时选中显示的原文
- 导入账户文件：拖入文件、在服务所在电脑上选择 `.json`/`.txt` 文件或粘贴内容后点击“读取账户”（`POST /api/accounts/import/discover`），列出读到的账户、来源与“已添加”标记，勾选后调用 `POST /api/accounts/import/json` 导入；部分失败时已导入的账户取消勾选，再次导入只提交其余账户
- 账户详情的可用模型读取 `GET /api/accounts/{id}/models`：对话模型按额度组分组，图片生成、语音转写与代码补全各为一组，每行为名称、ID 与思考档位
- 模型页额度组筛选的每一项带该组的模型数
- 用量筛选：候选为报告 `options` 中这段时间出现过的非空取值，选中的取值以逗号连接写入 URL 的 `model`、`account`、`api_key`，同样带在 `GET /api/usage` 与导出 CSV 的查询参数中；有筛选时显示“清除筛选”
- 统计条的耗时为 p50、p95 与首字；分项表的列为请求数、占比、失败、限流、缓存、思考、回复、p50、p95、费用
- 界面上的“首字”为请求记录的首事件耗时 `first_event_ms`：请求进入到首个正文、思考或工具调用事件的毫秒数，见运行日志文档
- 仪表盘最近请求：读取 `GET /api/usage/records?from=<当前时间减 24 小时>&to=<当前时间加 1 秒>&limit=5`；每行为结果徽标、模型、账户（为空时 `—`）、完成时间与总耗时，各行同列对齐、徽标列宽取最宽的徽标，点击打开 `/requests?id=<ID>`；没有记录时显示链接到接入页的提示；收到请求结束的 `request` 事件后重新读取
- 缓存命中率按 token 计，为 `cached_tokens / input_tokens`，没有输入 token 时为 0；统计条取范围合计，分项表按各行计算
- 账户用量：账户详情的“近 30 天用量”、账户表的“最近使用”与按最近使用排序都读取 `GET /api/usage?from=<当前时间减 30 天>&to=<当前时间加 1 秒>&tz=<浏览器时区>&bucket=auto`，取 `groups.account` 中该账户的一项；详情显示 `requests`、`total_tokens` 与 `cost_usd`，标题旁显示 `last_at` 的相对时间，没有该项时显示“30 天内未使用”
- 搜索与分页：账户页与模型页的 `q` 去掉首尾空白后不区分大小写按子串匹配（匹配字段见上表）；账户页每页 20 个账户，`page` 小于 1 时为第 1 页，超过总页数时为最后一页
- 账户表布局与列内容：
  - 账户列为邮箱与其下的标签区：窗口宽度小于 1280 时分三行（第 1 行备注名与套餐；第 2 行家庭组、优先级、AI 积分与代理图标标签；第 3 行“最近使用”），1280 及以上为一行
  - 状态列首行为状态标签与异常账户的“重新初始化”图标按钮，其下至多两行原因：待验证账户显示“去验证”链接（打开 `verify_url`）与“重新初始化”按钮（详情中为验证说明、“打开验证页面”与“重新初始化账户”）；异常账户显示上游错误冒号后的说明（`upstream <状态码> <status> <reason>: <说明>`），悬停显示原文、点击打开详情
  - 额度列：Gemini 列在 `gemini` 桶之后附加显示 `gemini-argon-wtu` 等以 `gemini-` 开头的子额度组桶（标注 Argon），不固定为两个桶；截断文字与图标标签的全文在提示中显示
  - 窄屏卡片（窗口宽度小于 640）：每个账户为四行卡片（邮箱与右侧参与调度开关/更多操作；状态标签、套餐、AI 积分与一行原因；Gemini 与 Claude/GPT 各一行，仅显示两个额度桶的剩余百分比）；其余信息在账户详情中查看
- AI 积分：开启超额使用的账户行显示 AI 积分标签与积分余额，提示为余额与使用积分所需的最低余额；开启超额使用且 `credit_balance` 低于 `credit_minimum` 时，标签、详情中的余额与超额使用开关下方的说明为警示色，说明超额使用不会生效
- 账户行操作：行内为参与调度开关、刷新额度（窗口宽度 1280 及以上）、切换官方客户端与更多操作；更多操作菜单依次为详情、刷新额度（窗口宽度小于 1280）、代理、导出 JSON、删除
- 刷新全部（账户页与仪表盘）：对列表中的每个账户调用 `POST /api/accounts/{id}/quota`（`state` 为 `error` 时先调用 `POST /api/accounts/{id}/verify` 重新初始化），最多并发 4 个：
  - 按钮显示“刷新中 已完成/总数”，排队账户在状态标签旁显示沙漏，读取中显示转圈；切换页面后进度保留
  - 每完成一个账户立即更新该行；失败账户在状态标签旁显示警示图标（悬停显示原因、点击打开详情，详情额度分区显示原因），后续成功读到额度时清除；结束后提示失败账户与原因
- 预热（账户页）：打开对话框后左侧为 `GET /api/warmup` 的对话模型（含停用账户的上一次目录，按额度组分组，用户改动勾选前默认选中各组默认预热模型），右侧为全部账户与状态标签（已勾选账户时默认选中这些账户，否则默认选中就绪账户），两侧均带全选。开始后并发执行各账户、同账户内各模型依次调用 `POST /api/warmup`，逐行显示状态、结果、耗时、额度前后变化与“查看记录”（`/requests?id=<ID>`），上方显示已完成与成功计数；进行中锁定关闭，结束后可重选或重跑并刷新账户列表
- 轻提示：操作结果在右下角显示 5 秒后消失（悬停、聚焦与失焦不延长）；总数超过 3 条时从最早的起移除无操作按钮的提示，保留新提示与带“撤销”的提示

设置页各分区的配置项（数字项的取值范围见下方）：

| 分区 | 配置项 |
| --- | --- |
| 服务 `service` | `LISTEN`、`AUTH_DIR`（带文件夹选择器，桌面版为系统对话框）、`RUNTIME_DIR`（带文件夹选择器，桌面版为系统对话框）、`HIDE_DOCK_ICON`（只在 macOS 桌面版显示，保存后页面发 `desktop:dock:` 立即生效）、`CLIENT_VERSION`（下拉选择 `2.39.0` 或 `2.38.0`，默认 `2.39.0`）、API key（链接到接入页）、`MEDIA_OUTPUT`、`MEDIA_BASE_URL` |
| 网络 `network` | `PROXY`（每行一个）与代理池状态 |
| 系统提示 `prompt` | `SYSTEM_PROMPT`、原文预览、`SYSTEM_PROMPT_TEMPLATE`、`SYSTEM_PROMPT_USER_TEMPLATE`、上游拒绝句列表状态（立即更新、查看列表）、`REJECTED_RULES` |
| 调度 `scheduling` | `ROUTING_STRATEGY`、`PREFER_LOWER_TIER_MODELS`、`ACCOUNT_CONCURRENCY`、`MAX_ACCOUNT_SWITCHES`、`MAX_QUOTA_SWITCHES`、`ACCOUNT_SWITCH_INTERVAL`、`REQUEST_TIMEOUT`、`FIRST_EVENT_HEDGE`、`FIRST_EVENT_HEDGE_MODELS`、`FIRST_EVENT_TIMEOUT`、`NONSTREAM_KEEPALIVE`、`FAKE_STREAM`、`QUOTA_REFRESH_INTERVAL`、`QUOTA_RESERVE_PERCENT`、`WEEKLY_QUOTA_WARMUP`、模型映射（链接到 `/models/mapping`） |
| 日志 `logging` | `LOG_LEVEL`、`LOG_FORMAT`、`LOG_FILE`、`LOG_MAX_TOTAL_MB`、`REQUEST_LOG_BODIES` |
| 远程访问 `remote` | `ADMIN_AUTH_ENABLED`、`ADMIN_USERNAME`、`ADMIN_PASSWORD`（已设置时输入框为空并显示占位） |
| 关于 `about` | 版本与在线更新、宿主、监听地址、API 地址、启动时间、模拟的客户端版本与官方最新版本、许可证、主页、发行页 |

| 数字项 | 加减按钮范围 | 可提交的值 |
| --- | --- | --- |
| `ACCOUNT_CONCURRENCY` | 1–64 | 正整数 |
| `MAX_ACCOUNT_SWITCHES` | 0–12 | 0 或正整数 |
| `MAX_QUOTA_SWITCHES`（选“自定义”时） | 0–12 | `off`、0 或正整数 |
| `ACCOUNT_SWITCH_INTERVAL`、`FIRST_EVENT_TIMEOUT`（选“自定义”时，秒） | 1–3600 | `off` 或正整数 |
| `QUOTA_RESERVE_PERCENT` | 0–99 | 0–99 的整数 |
| `LOG_MAX_TOTAL_MB` | 20–100000 | 不小于 20 的整数 |

- 内置三档的说明带模板规模：全保留档为官方段数与模板字符数，中等与激进档为模板字符数（取整到百位），取自 `GET /api/prompt/templates`
- 自定义系统提示（`SYSTEM_PROMPT=custom`）：
  - `SYSTEM_PROMPT_TEMPLATE` 为按官方段分块的编辑器（`SystemBlocks`）：官方段按官方顺序逐行列出，客户端系统提示排在最后，每行带开关；开启的段展开后仅编辑 `<段名>` 与 `</段名>` 之间的正文，提供“恢复官方原文”与变量插入菜单（`{{.字段}}`）；关闭的段展开显示只读官方原文；顶部“载入预设”以 `GET /api/prompt/templates` 中内置三档模板替换全文
  - `SYSTEM_PROMPT_USER_TEMPLATE` 为等宽文本框，支持“载入预设”（含“不包装”即空模板）与变量插入菜单
  - 输入停顿 400 ms 后调用 `POST /api/prompt/preview` 渲染，下方显示代入示例数据后的字符数；返回 `invalid_prompt` 时在对应模板下方显示错误中 `template: ` 之后的部分；系统指令为空时显示不带系统指令的说明；“查看原文”对话框默认停在当前档位，`custom` 按当前表单渲染
- `.env` 中有取值无效的项时，设置页顶部列出配置项、原值与原因；进程环境变量决定的项带“环境变量”标签（悬停显示变量名）并停用控件
- 加减按钮到达范围端点时停用；输入框直接键入的值不受按钮范围限制，按“可提交的值”校验，与服务端一致
- `FIRST_EVENT_HEDGE` 为关闭、自动与自定义三选一，自定义时显示秒数输入框（加减按钮范围 1–3600）；切到自定义时填入 `GET /api/first-event-latency` 中样本最多模型的 p95 向上取整秒数（无样本时填 60），下方显示该模型近期 p95 作参考；`FIRST_EVENT_HEDGE_MODELS` 与 `PREFER_LOWER_TIER_MODELS` 均以开关逐个勾选模型
- `REQUEST_TIMEOUT` 与 `QUOTA_REFRESH_INTERVAL` 为数值加单位（秒、分钟、小时）：打开时整小时用小时、整分钟用分钟、其余用秒，切换单位只换算显示数值（保留 6 位有效数字），改动数值后写入；保存为 Go 时长（如 `30s`、`5m`），0 保存为 `0`

#### 路由与登录

前端源码在 `web/src`，路由定义在 `app/router.tsx`，页面按路由拆分加载。除 `/login` 外，页面都在外壳 `app/Layout.tsx`（顶栏与内容区）内。

| 路径 | 页面 | 查询参数 |
| --- | --- | --- |
| `/login` | 登录 | `next` |
| `/` | 仪表盘 | — |
| `/accounts` | 账户 | `state`、`q`、`sort`、`page`、`account` |
| `/connect` | 接入 | `client` |
| `/models` | 模型目录 | `group`、`q` |
| `/models/mapping` | 模型映射 | — |
| `/requests` | 请求记录 | `range`、`state`、`protocol`、`model`、`account`、`q`、`cursor`、`id` |
| `/requests/usage` | 用量 | `range`、`by`、`model`、`account`、`api_key` |
| `/requests/logs` | 日志 | `view`、`level`、`source`、`q`、`range`、`request_id` |
| `/settings/:分区` | 设置 | — |
| 其余路径 | 页面不存在 | — |

设置分区为 `service`、`network`、`prompt`、`scheduling`、`logging`、`remote`、`about`，路径中没有或不认识的分区显示 `service`；分区导航在窗口宽度小于 640 时排成等宽两列。

- 外壳先读 `GET /api/session`，`authenticated` 为 false 时以替换历史的方式转到 `/login?next=<原路径与查询>`
- 任一查询返回 401 时重新读取会话，会话无效即转到登录页；查询遇到 5xx 时重试 2 次，4xx 与网络错误不重试
- 登录页：`enabled` 为 false 时只显示开启方法；提交 `POST /api/session`，401 显示用户名或密码错误，429 显示一分钟后再试；成功后转到 `next`（不以 `/` 开头时转到 `/`），已登录时直接转到 `next`
- 顶栏导航为仪表盘、账户、接入、模型、请求、设置；仪表盘只在路径为 `/` 时高亮，其余按路径前缀高亮；“退出登录”只在开启登录且已登录时显示，`DELETE /api/session` 后转到 `/login`
- 登录后订阅 `/api/events`（`web/src/app/events.ts`）：
  - 初始快照：连接建立后依次收到账户列表、最近日志与进行中请求，以 `ready` 结束；日志与进行中请求在收到 `ready` 时一次写入（日志按 `entry.time === first.time && entry.message === first.message` 匹配已有日志，命中时接在其后并截断至最近 2000 条，否则以快照为准；进行中请求以快照替换）
  - 增量事件：`accounts` 替换账户列表；`log` 追加日志（保留最近 2000 条）；`request` 维护进行中请求，请求结束时以 1 秒头尾节流重新读取请求记录与用量（窗口内首次结束立即刷新，1 秒内后续结束合并到窗口结束时再刷新一次；进行中请求详情在结束后读取完整记录）；`login` 更新对应登录状态并重新读取登录列表，已知进行中的登录变为 `failed` 时同时记入失败列表（`loginFailuresKey`）
  - 断线与重连：断开时内容区顶部显示断线提示，浏览器自动重连并重新接收初始快照，服务以错误状态拒绝连接时 3 秒后重连；重连后检测到服务版本变化（在线更新重启）时刷新页面
- 数据依赖集中在 `web/src/app/sync.ts`：账户列表缓存的任意写入（事件流、操作结果、重新读取）中，任一账户的 ID、状态或 `quota_at` 变化时重新读取模型目录（`models`）、额度变化曲线（`quota-snapshots`）、预热模型列表（`warmup`）与远程配对令牌（`pairing`）；请求结束时重新读取请求记录、最近请求与用量（含仪表盘 24 小时请求与账户最近使用）；保存设置后重新读取模型目录（`models`）、代理池（`proxies`）与上游拒绝句列表状态（`['prompt', 'rejected']`）；正在进行的查询不打断，完成后再补读一次

#### 添加账户

添加账户对话框的方式分两组：登录 Google 账户（浏览器登录、粘贴授权码、远程配对）与导入已登录的账户（从官方客户端导入、导入账户文件）。打开时的默认方式：桌面窗口，或页面主机为 `localhost`、`127.0.0.1`、`[::1]` 时为浏览器登录，其余为粘贴授权码；从仪表盘引导的方式卡片打开时选中该方式。

| 方式 | 流程 |
| --- | --- |
| 浏览器登录 | `POST /api/logins` `mode=browser` → 登录链接与倒计时 → 等待回调或提交回调地址 → 结束 |
| 粘贴授权码 | `POST /api/logins` `mode=code` → 登录链接与倒计时 → 提交授权码 → 结束 |
| 导入官方客户端 | `POST /api/accounts/import` → 导入数量 |
| 远程配对 | `POST /api/pairing` → 配对命令与倒计时 → 过期后重新生成 |
| 导入账户文件 | 拖入/选择文件或粘贴 → `POST /api/accounts/import/discover` 勾选账户 → `POST /api/accounts/import/json` → 导入数量与失败项 |

- 浏览器登录与粘贴授权码在“生成登录链接”上方有可选的代理输入框，取值与校验同账户代理对话框，不合法时停用生成按钮，以 `proxy` 随 `POST /api/logins` 提交
- 浏览器登录与粘贴授权码生成登录链接后自动打开：浏览器中在点击“生成登录链接”时打开新标签页，链接返回后跳转到登录链接；桌面窗口交给系统浏览器打开
- 登录链接可打开或复制，倒计时取 `expires_at`，格式为 `m:ss`；回调地址与授权码都经 `POST /api/logins/{id}/code` 提交，提交前去掉首尾空白，为空时提示先粘贴
- 登录状态取自 `login` 事件与提交结果：`completed` 显示账户邮箱与“完成”按钮；`failed` 显示原因；`canceled` 或倒计时归零显示已过期；失败与过期时可“重新开始”生成新链接
- 关闭对话框不取消登录：`pending` 的登录在账户页列为“进行中的登录”任务行（来自 `GET /api/logins` 与 `login` 事件），“继续”重新打开对话框接着提交，登录结束后对话框显示结果直到关闭，“取消登录”以 `DELETE /api/logins/{id}` 取消
- 本页面见过的登录在对话框关着时失败或到期，账户页留下一行“方式 · 登录失败：原因”，可关掉；在对话框中看过结果后从账户页移除
- 远程配对打开时先读 `GET /api/pairing`，有效期内重开对话框或刷新页面仍显示同一令牌与倒计时，“换新令牌”以 `POST /api/pairing` 生成新令牌；令牌用于添加账户后服务端作废，账户列表变化时重新读取，对话框回到生成配对命令
- 配对命令为 `antigravity2api login --remote <页面 origin> --token <令牌>`

#### 首次使用引导

账户列表为空时仪表盘显示三步引导，第一步列出两组添加方式。引导期间添加了账户时保留引导，第一步标题行显示“进入仪表盘”；之后再打开仪表盘时显示总览。

| 步骤 | 完成条件 |
| --- | --- |
| 添加账户 | 账户列表非空 |
| 复制接口地址与 API key | 复制过任一接口地址或 API key，或近 24 小时有请求 |
| 复制客户端配置 | 复制过任一客户端配置片段或配置项，或近 24 小时有请求 |

- 复制记录保存在 `localStorage` 的 `antigravity2api.setup`，内容为 `{"endpoint": bool, "client": bool, "dismissed": bool}`；本地存储不可用时只在当前页面有效
- 有账户、后两步未全部完成且 `dismissed` 不为 true 时，总览顶部显示三步进度条，“隐藏”写入 `dismissed`

#### 接入页

接口地址取页面自身的 origin：OpenAI 兼容为 `<origin>/v1`，Anthropic 兼容与 Gemini 兼容为 `<origin>`。每个接口地址可展开该协议的认证请求头与全部接口（`web/src/features/connect/endpoints.ts`，与公开 API 路由一致）。每个接口与“能力与示例”中的每项能力（`capabilities.ts`，按协议给出示例）可点开右侧面板，显示协议、完整地址、认证、主要参数、带第一个 API key 的 curl 示例与官方文档链接。

API key 列表取自 `GET /api/settings` 的 `API_KEYS`（逗号分隔）：

- “添加 API key”对话框预填随机值：`sk-` 加 32 位字母与数字，取自 `crypto.getRandomValues`；可重新生成或换成自定义值
- 修改打开同一对话框，预填原值
- 保存前去掉首尾空白；值不能为空、不能含空白或逗号、不能与其他 key 相同
- 对话框列出全部账户的复选框，勾选的账户写入 `API_KEY_ACCOUNTS` 作为该 key 的可用账户，都不勾选时可用全部账户；列表中绑定了账户的 key 显示账户数
- 对话框的备注名可选，不能含逗号与冒号，写入 `API_KEY_NAMES`；列表在 key 前显示备注名；接入页的 key 选择、用量页按 API key 分组与筛选、请求详情的 API key 显示为 `备注名 · key`，记录与用量中的 key 按服务端的脱敏规则（前后各不超过四分之一，前缀最多 3 个字符、后缀最多 4 个字符）对应到备注名
- 添加、修改与删除都以 `PATCH /api/settings` 提交 `API_KEYS`、`API_KEY_ACCOUNTS` 与 `API_KEY_NAMES`，后两项只保留仍在列表中的 key；删除立即保存，5 秒内可撤销，撤销时写回原列表、原绑定与原备注名
- `API_KEYS` 由进程环境变量决定时，添加、删除与修改 key 的值停用，列表下方显示该环境变量，对话框仍可修改备注名与绑定的账户；`API_KEY_ACCOUNTS` 由进程环境变量决定时账户勾选停用；`API_KEY_NAMES` 由进程环境变量决定时备注名输入框停用

客户端配置由 `web/src/features/connect/clients.ts` 中的客户端清单生成，配置写法如下：

| 分组 | 客户端 | 可选协议（第一个为默认） | 导入链接 |
| --- | --- | --- | --- |
| 智能体 | Claude Code | Anthropic | CC Switch |
| 智能体 | Codex | Responses | CC Switch |
| 智能体 | OpenCode | Chat、Responses、Anthropic、Gemini | CC Switch |
| 智能体 | OpenClaw | Chat、Responses、Anthropic、Gemini | CC Switch |
| 智能体 | Magpie | 一次导入全部协议 | Magpie |
| 智能体 | pi | Chat、Responses、Anthropic、Gemini | CC Switch |
| 智能体 | omp | Chat、Responses、Anthropic、Gemini | — |
| 智能体 | dsh | Chat、Responses、Anthropic | — |
| 聊天客户端 | Cherry Studio | Chat、Responses、Gemini、Anthropic | Cherry Studio |
| 连通测试 | curl | 同时给出 Chat、Anthropic、Gemini | — |

客户端配置片段中的占位取值：

| 占位 | 取值 |
| --- | --- |
| `<origin>` | 页面 origin |
| `<key>` | 选中的 API key，默认第一个；没有 key 时为 `antigravity2api` |
| `<model>` | 选中的模型 |
| `<fable>`、`<opus>`、`<sonnet>`、`<haiku>` | Claude Code 四档对应的模型 |
| `<context>`、`<output>` | `<model>` 在目录中的 `input_token_limit` 与 `output_token_limit`，目录没有时为 1048576 与 65536 |
| `<url>` | 所选协议的地址：Chat 与 Responses 为 `<origin>/v1`，Anthropic 为 `<origin>`，Gemini 为 `<origin>/v1beta` |
| `<api>` | pi、omp、dsh 与 OpenClaw 的 `api`：Chat 为 `openai-completions`，Responses 为 `openai-responses`，Anthropic 为 `anthropic-messages`，Gemini 为 `google-generative-ai` |

- 可选模型为实时目录中的 Agent 模型或普通对话模型，不含图像生成、语音转写与 Tab 补全模型；目录为空时模型写成 `<模型 ID>`
- `<model>` 的默认值：Claude Code 取第一个 `provider` 含 anthropic 的模型，其余客户端取第一个 ID 含 `flash` 的模型，没有时取第一个模型；`<fable>`、`<opus>` 与 `<sonnet>` 默认等于 `<model>`，`<haiku>` 默认取第一个 ID 含 `flash` 的模型
- 环境变量按终端选择写法：macOS / Linux 为 `export NAME="value"`，Windows PowerShell 为 `$env:NAME = "value"`；默认值按浏览器 User-Agent 是否含 `Windows` 选择
- 客户端按分组排列，每个客户端带图标（`@lobehub/icons-static-svg`，pi 与 omp 为各自项目的图标，curl 为终端图标）；选中的客户端下方显示名称、全部可用协议、说明与主页链接
- 选中的客户端写入 `?client=`，取值为 `claude-code`（默认）、`codex`、`opencode`、`openclaw`、`magpie`、`pi`、`omp`、`dsh`、`cherry-studio`、`curl`；各客户端选择的协议在本页内保留
- 复制任一代码块、字段或点击导入链接即完成首次使用引导的第三步

Claude Code 的终端命令与 `~/.claude/settings.json`（`env` 段为同样的变量）：

```bash
export ANTHROPIC_BASE_URL="<origin>"
export ANTHROPIC_AUTH_TOKEN="<key>"
export ANTHROPIC_MODEL="<model>"
export ANTHROPIC_DEFAULT_FABLE_MODEL="<fable>"
export ANTHROPIC_DEFAULT_OPUS_MODEL="<opus>"
export ANTHROPIC_DEFAULT_SONNET_MODEL="<sonnet>"
export ANTHROPIC_DEFAULT_HAIKU_MODEL="<haiku>"
export CLAUDE_CODE_MAX_CONTEXT_TOKENS="<context>"
claude
```

Codex 的 `~/.codex/config.toml`，随后在终端设置 `ANTIGRAVITY2API_KEY` 并运行 `codex`：

```toml
model = "<model>"
model_provider = "antigravity2api"
model_context_window = <context>

[model_providers.antigravity2api]
name = "Antigravity2API"
base_url = "<origin>/v1"
env_key = "ANTIGRAVITY2API_KEY"
wire_api = "responses"
```

OpenCode 的 `~/.config/opencode/opencode.json`：

- `npm` 按协议为 `@ai-sdk/openai-compatible`、`@ai-sdk/openai`、`@ai-sdk/anthropic` 或 `@ai-sdk/google`，`baseURL` 为 `<url>`（Anthropic 为 `<origin>/v1`）
- `models` 列出全部可选模型及其上下文与输出上限、`reasoning` 与 `modalities`（支持图片的模型为 text、image、pdf）
- 带思考档位的模型在 `variants` 中按协议写出提供商选项：Chat 为 `{"reasoningEffort": "<档位>"}`，Responses 另加 `"reasoningSummary": "auto"`，Anthropic 为 `{"thinking": {"type": "adaptive", "display": "summarized"}, "effort": "<档位>"}`，Gemini 为 `{"thinkingConfig": {"includeThoughts": true, "thinkingLevel": "<档位>"}}`；`minimal`、`low`、`medium`、`high`、`xhigh`、`max` 中该模型未支持的档位写为 `{"disabled": true}`，使档位选择只列出模型支持的档位

```json
{
  "$schema": "https://opencode.ai/config.json",
  "provider": {
    "antigravity2api": {
      "npm": "@ai-sdk/openai-compatible",
      "name": "Antigravity2API",
      "options": { "baseURL": "<origin>/v1", "apiKey": "<key>" },
      "models": { "<模型 ID>": { "name": "<显示名>", "limit": { "context": <context>, "output": <output> }, "reasoning": true, "modalities": { "input": ["text", "image", "pdf"], "output": ["text"] }, "variants": { "low": { "reasoningEffort": "low" }, "high": { "reasoningEffort": "high" } } } }
    }
  },
  "model": "antigravity2api/<model>"
}
```

OpenClaw 的 `~/.openclaw/openclaw.json`：

```json
{
  "agents": { "defaults": { "model": { "primary": "antigravity2api/<model>" } } },
  "models": {
    "providers": {
      "antigravity2api": {
        "baseUrl": "<url>",
        "apiKey": "<key>",
        "api": "<api>",
        "models": [{ "id": "<model>", "name": "<显示名>", "reasoning": true, "contextWindow": <context>, "maxTokens": <output> }]
      }
    }
  }
}
```

Magpie 的导入链接一次登记全部协议，模型由 Magpie 从 `/v1/models` 读取；同一链接也以 `magpie import '<链接>'` 在终端导入，手动添加时填写名称、OpenAI 兼容地址 `<origin>/v1`、Anthropic 兼容地址 `<origin>` 与 key：

```text
magpie://import?name=Antigravity2API&chat=<origin>/v1&responses=<origin>/v1&anthropic=<origin>&gemini=<origin>/v1beta&key=<key>
```

pi 的 `~/.pi/agent/models.json`，随后在终端设置 `ANTIGRAVITY2API_KEY` 并运行 `pi --provider antigravity2api --model <model>`；`reasoning` 与 `input` 取所选模型的思考与图片能力，有思考档位时 `thinkingLevelMap` 列出 pi 的 7 个档位（off、minimal、low、medium、high、xhigh、max），模型有的档位映射为同名档位，其余为 null：

```json
{
  "providers": {
    "antigravity2api": {
      "baseUrl": "<url>",
      "api": "<api>",
      "apiKey": "ANTIGRAVITY2API_KEY",
      "models": [{ "id": "<model>", "name": "<显示名>", "reasoning": true, "thinkingLevelMap": { "off": null, "minimal": null, "low": "low", "medium": "medium", "high": "high", "xhigh": null, "max": null }, "input": ["text", "image"], "contextWindow": <context>, "maxTokens": <output> }]
    }
  }
}
```

omp 的 `~/.omp/agent/models.yml` 与 `~/.omp/agent/config.yml`，随后在终端设置 `ANTIGRAVITY2API_KEY` 并运行 `omp --provider antigravity2api --model <model>`；所选协议不是 Gemini 时另加一个 Gemini 提供商，网页搜索角色指向它：

```yaml
providers:
  antigravity2api:
    baseUrl: <url>
    api: <api>
    apiKey: ANTIGRAVITY2API_KEY
    models:
      - id: <model>
  antigravity2api-gemini:
    baseUrl: <origin>/v1beta
    api: google-generative-ai
    apiKey: ANTIGRAVITY2API_KEY
    models:
      - id: <model>
```

```yaml
modelRoles:
  web: antigravity2api-gemini/<model>
```

dsh 的补丁文件 `antigravity2api.patch.yml`，随后在终端设置 `ANTIGRAVITY2API_KEY` 并运行 `dsh --patch antigravity2api.patch.yml`：

```yaml
- id: llm-pi-ai
  config:
    providers:
      antigravity2api:
        api: <api>
        baseURL: <url>
        apiKeyEnv: ANTIGRAVITY2API_KEY
        models:
          - id: <model>
            contextWindow: <context>
- id: agent-default-model
  config:
    provider: antigravity2api
    model: <model>
```

Cherry Studio 在“设置 → 模型服务”中添加提供商，各项单独复制，导入链接为 `cherrystudio://providers/api-keys?v=1&data=<Base64 JSON>`：

| 项 | 值 |
| --- | --- |
| 提供商类型 | Chat 为 OpenAI，Responses 为 OpenAI-Response，Gemini 为 Gemini，Anthropic 为 Anthropic |
| API 密钥 | `<key>` |
| API 地址 | Chat 与 Responses 为 `<origin>/v1`，Gemini 与 Anthropic 为 `<origin>` |

CC Switch 导入链接为 `ccswitch://v1/import?resource=provider&app=<应用>&name=Antigravity2API&endpoint=<地址>&apiKey=<key>&apiFormat=<格式>&model=<model>`，Claude Code 另带三档模型。

curl 给出三个请求：

```bash
curl <origin>/v1/chat/completions \
  -H "Authorization: Bearer <key>" \
  -H "Content-Type: application/json" \
  -d '{"model": "<model>", "stream": true, "messages": [{"role": "user", "content": "Hello"}]}'

curl <origin>/v1/messages \
  -H "x-api-key: <key>" \
  -H "anthropic-version: 2023-06-01" \
  -H "Content-Type: application/json" \
  -d '{"model": "<model>", "max_tokens": 1024, "stream": true, "messages": [{"role": "user", "content": "Hello"}]}'

curl "<origin>/v1beta/models/<model>:streamGenerateContent?alt=sse" \
  -H "x-goog-api-key: <key>" \
  -H "Content-Type: application/json" \
  -d '{"contents": [{"role": "user", "parts": [{"text": "Hello"}]}]}'
```

#### 账户批量操作与排序

- 勾选账户后显示批量操作栏：启用、停用、刷新额度、重新初始化（只作用于所选账户中 `state` 为 `error` 的账户）、导出所选、删除与取消选择；对所选账户逐个调用单账户接口，结束后提示完成数量与失败的账户；批量删除 5 秒内可撤销
- 删除账户（单个与批量）：账户行立即隐藏，5 秒后发出 `DELETE /api/accounts/{id}`；5 秒内撤销，或经导入与登录再次加入同一账户时不发出删除并恢复显示；5 秒内关闭或刷新页面时立即发出删除；删除完成且账户列表刷新后不再隐藏该账户，之后再次加入时照常显示
- 排序：按添加时间（默认）；按重置时间，取各额度桶中剩余比例低于 100% 的最早 `reset_time`，从早到晚；按最近使用，取近 30 天用量中各账户的 `last_at`，从近到远。没有对应时间的账户排在后面，保持添加顺序

#### 额度与额度最多的账户

| 量 | 计算 |
| --- | --- |
| 可用比例 | 一个额度组 5 小时与每周 `remaining_fraction` 中较小的一项 |
| Gemini 额度、Claude 与 GPT 额度 | 两项，分别对应额度组 `gemini` 与 `3p`：已启用账户该组可用比例的平均 |
| 5 小时、每周均值 | 每个额度组各一对：已启用账户该组该窗口剩余比例的平均 |
| 低额度账户 | 已启用且任一额度桶低于 20% 的账户数 |
| 就绪账户 | `state` 为 `ready` 的账户数 / 总数，说明中列出其余状态的数量 |
| 24 小时请求 | 近 24 小时请求数、失败数与估算费用 |
| 额度最多的账户 | 每个额度组中可用比例最高的账户 |

- 已启用指 `state` 不是 `disabled`；计算额度均值时，同一共享额度池的账户只取列表中第一个出现的，没有该组额度的账户不计入
- 额度最多的账户的候选：界面状态为就绪或冷却中、该组不在 `cooldown` 中、可用比例大于 0；比例相同时取列表靠前的账户
- 界面状态：`error` 且带 `verify_url` 为“需验证”，其余与 `state` 相同
- 比例条颜色：不低于 30% 为绿色，10% 到 30% 为黄色，低于 10% 为红色
- 重置倒计时取 `reset_time` 与当前时间之差，向上取整到分钟，写成 `6d 15h`、`1h 16m`、`12m`，为零的部分省略，已过重置时间时不显示；账户页与仪表盘每 30 秒刷新一次

#### 图表

| 图表 | 数据 | 系列与单位 | 范围 |
| --- | --- | --- | --- |
| 用量趋势 | `GET /api/usage` 的 `buckets` | 逐段的成功、失败与已取消请求数堆叠柱状图，左侧为请求数刻度 | 24 小时、7 天（默认）、30 天、90 天与自定义 |
| 额度变化 | `GET /api/quota/snapshots` | 各额度桶的剩余比例折线，0–100% | 24 小时（默认）、7 天 |

- 用量趋势：分桶由服务按 `bucket=auto` 选择，`tz` 为浏览器时区；图宽放不下每桶 6px 时相邻的桶合并为一段；柱高按刻度最大值归一，有请求的段至少 2%；分组为“日期”时以 `bucket=86400` 按本机自然日分桶，不显示趋势
- 额度变化：24 小时分 96 段，7 天分 168 段；每段取各账户在段末之前最近一次快照的剩余比例再求平均，段末之前没有快照的桶在该段断开；绘制快照中出现的全部额度桶（含 `gemini-argon-wtu` 等独立子额度组）：Gemini 为蓝色、Claude 与 GPT 为紫色、其余额度组为中性色，实线为 5 小时、虚线为每周；可按账户筛选，范围与账户不写入 URL

#### 筛选与 URL

- 页面上的筛选、范围、分组、视图、客户端、页码与打开的详情写入查询参数（见路由表），刷新或分享链接得到同一页面
- 不认识或缺省的取值使用默认值：账户状态全部、按添加时间排序，模型额度组全部，请求记录范围 `24h`，用量范围 `7d`、分组 `model`，日志视图 `live`、级别全部，已保存日志范围 `24h`；用量页之外的默认值不写入 URL
- 筛选变化替换当前历史记录；请求记录翻页与打开详情新增历史记录，其余筛选变化同时清除 `cursor`
- 顶栏导航与模型页、请求页的子页面导航回到各页本次打开管理端后最后一次的子页面与查询参数（`web/src/app/remember.ts`），点击当前所在的项保持当前参数；刷新页面后从无参数开始
- 请求记录与已保存日志的时间范围截止到当前时间之后 1 秒；实时日志在页面内按最低级别、来源与关键词（匹配消息与来源，不区分大小写）筛选；每条日志一行，宽度小于 640 时消息换到第二行

| 页面 | 参数取值 |
| --- | --- |
| 账户 | `state`：`ready`、`cooling`、`verify`、`error`、`disabled`；`sort`：`reset`、`used` |
| 模型 | `group`：`gemini`、`3p` |
| 请求记录 | `range`：`1h`、`24h`、`7d`、`30d`；`state`：结果；`protocol`：四种公开协议 |
| 用量 | `range`：`24h`、`7d`、`30d`、`90d`；`by`：`model`、`api_key`、`account`、`day`；`model`、`account`、`api_key`：逗号分隔的筛选值 |
| 日志 | `view`：`live`、`saved`；实时 `level`：`INFO`、`WARN`、`ERROR`；已保存 `range`：`24h`、`7d`、`30d`，`level=ERROR` |

#### 数字与时间格式

数字与时间用 `Intl` 按界面语言的区域格式化（界面语言的代码即区域：`zh-CN`、`zh-TW`、`en`、`ja`、`ko`、`fr`、`de`），时间按浏览器时区显示，全站使用等宽数字。

| 类型 | 格式 |
| --- | --- |
| 整数 | 千分位 |
| 大数 | 紧凑写法，最多 1 位小数 |
| token 上限 | 1024 的整数倍按 1024 进制，其余按 1000 进制，写成 K、M |
| 百分比 | 1 位小数 |
| 费用 | 美元；大于 0 且小于 0.0001 为 `<$0.0001`，其余小于 1 保留 4 位小数，1 及以上最多 2 位小数 |
| 时长 | 不足 1 秒为整数毫秒；不足 10 秒为秒且 2 位小数；不足 1 分钟为秒且 1 位小数；不足 1 小时为分钟；其余为小时 |
| 进行中请求的已运行时长 | 整秒；满 1 分钟为分与秒 |
| 字节 | 1024 进制，字节取整，KB 起 1 位小数 |
| 相对时间 | 秒、分、时、天逐级进位 |
| 日期时间 | 当天只显示时分秒，其余加月日，24 小时制 |
| 完整时间 | 中等长度的日期与时间，24 小时制 |

#### 语言、配色与快捷键

- 语言：简体中文 `zh-CN`、繁体中文（台湾）`zh-TW`、英文 `en`、日文 `ja`、韩文 `ko`、法文 `fr`、德文 `de`，保存在 `localStorage` 的 `antigravity2api.language`；没有保存值时依次查看浏览器的语言列表，`zh-TW`、`zh-HK`、`zh-MO` 与 `zh-Hant` 开头的标签选繁体中文，其余 `zh` 开头的标签选简体中文，其他标签按语言主标签选择，第一个能选出的标签决定语言，都没有时选英文；`html` 的 `lang` 同步为界面语言，繁体中文、日文与韩文各用该语言的系统字体
- 文案在 `web/src/locales/<语言>.ts` 中按页面与组件分组：`zh-CN.ts` 定义全部键与 `Catalog` 类型，其他语言以同一结构提供 `messages`，缺键时类型检查失败；组件以 `useMessages('<分组>')` 取当前语言的文案。每种语言打包为单独的文件，页面渲染前只加载当前语言，切换语言时先加载新语言再切换
- 服务端文案翻译：服务生成的日志、管理接口错误、账户状态与冷却原因以简体中文写成，`internal/i18n/messages/<语言>.json` 为其余六语翻译表（键为 Go 源码中的含中文字符串字面量与格式串，值为译文，`{0}`、`{1}` 依次对应格式动词；新增或修改含中文文案时在六份表中同步更新）
  - 各语言界面文案文件引入同语言翻译表并打包在同一文件中；`internal/i18n` 与 `web/src/lib/translator.ts` 按同一规则翻译：先整句匹配格式串（开头的格式动词取最长匹配，格式动词取值递归翻译）；未命中时依次按换行、` | `、`; `、`；` 分段，按第一个 `: ` 或 `：` 拆成外层说明与内层原因，按无格式动词文案前缀拆分，最后拆分 `键=值`；上游原文、账户、模型名与数值保持原样
  - 管理端的日志页、进行中请求阶段、账户状态说明、管理接口错误与预热结果按界面语言显示译文，日志搜索同时匹配原文与译文；日志文件、标准错误、管理事件流与 `logs` 表始终保存简体中文原文
- 配色：浅色与深色，顶栏配色按钮点击即切换到另一种，新配色从按钮中心以圆形展开（切到浅色）或旧配色收回按钮中心（切到深色），按钮中的太阳与月亮图标旋转交替；切换结果保存在 `localStorage` 的 `antigravity2api.theme`（无保存值时跟随系统配色并随系统变化切换）并写入 `html` 的 `data-theme`；`index.html` 在样式表之前同步加载 `web/public/theme.js`，首帧绘制前写入 `data-theme`

| 按键 | 作用 | 生效位置 |
| --- | --- | --- |
| `/` | 聚焦本页搜索框 | 账户、模型、请求记录、日志；焦点不在输入框且未按 Ctrl、⌘、Alt |
| Ctrl + S、⌘ + S | 保存设置 | 设置页 |
| Tab | 首个焦点为“跳到主要内容” | 全部页面 |

#### 其他

- 桌面版设置页的远程访问默认折叠，相关字段校验出错时展开
- 桌面模式在根组件挂载自定义右键菜单（`web/src/app/DesktopContextMenu.tsx`）替代 WebView 默认菜单：可编辑输入框显示剪切、复制、粘贴与全选（密码框停用剪切与复制），页面有选中文本时显示复制，其余位置不弹出菜单

### 官方版本检查

服务启动 10 秒后读取一次官方客户端的更新清单，此后每小时一次，结果只保存在内存中，`/api/status` 的 `latest_version` 高于 `client_version` 时管理端提示有新版本。请求形态见 [逆向指南](reverse-engineering.md) 第 4 节。

## 6. 命令行版与桌面版

| 项 | 命令行版 | 桌面版 |
| --- | --- | --- |
| 构建 | 默认 | 标签 `desktop,production` |
| 工作目录 | 启动时的当前目录 | 见表下 |
| 不带参数启动 | `serve --open-ui` | 打开桌面窗口 |
| 子命令 | 支持 | 支持，见表下 |
| 管理端 | 系统浏览器 | 无边框 WebView 窗口，`?shell=desktop` |
| 宿主标识 | `/api/status` 的 `host` 为 `web` | `desktop` |

- 桌面版的工作目录：Windows 为可执行文件所在目录（便携版），macOS 与 Linux 为用户配置目录下的 `Antigravity2API`；启动时创建并进入，`.env` 不存在时同时创建 `auth/` 目录与空 `.env` 文件
- 桌面版执行子命令时不检查单实例；Windows 上附加启动它的控制台，没有控制台时新建一个；只带启动参数时运行桌面应用，不打开控制台

命令行版不带任何参数启动时等同 `serve --open-ui`：服务开始监听后用系统浏览器打开 `http://<实际监听地址的回环形式>/`，Windows 经 `rundll32 url.dll,FileProtocolHandler`，macOS 经 `open`，其余经 `xdg-open`。

桌面版：

- 单实例：Wails `SingleInstance` 的标识为 `com.mag1cfall.antigravity2api`，再次启动时显示已有实例的窗口并退出；第一个参数是子命令（`--hidden` 除外）时先执行子命令，不经过单实例检查
- 启动报错：服务开始监听后显示窗口，服务启动失败时以原生对话框按界面语言显示原因并退出；Windows 上配置错误等启动前错误以系统消息框按系统界面语言显示
- 窗口行为：标题 `Antigravity2API`，无边框，背景色 `#e6e7ed`，初始 1280×800、最小 960×600；Linux 设置 `WebviewGpuPolicyNever`。Windows 与 macOS 关闭窗口后应用留在托盘，窗口与 WebView 进程一并结束，再次显示时重建窗口（恢复位置前以 `reachable` 检查顶栏中点是否落在任一显示器工作区内，不可达则居中），按关闭前大小、最大化状态与路由（页面以 `desktop:route:<路径与查询>` 报告）打开；macOS 监听 `ApplicationShouldHandleReopen` 响应 Dock 点击重新显示窗口；Linux 关闭窗口即退出
- 托盘图标与交互：
  - macOS 菜单栏为单色模板图（`tray-template.png`，系统按菜单栏配色着色），其余平台为应用图标；提示文字为 `Antigravity2API`
  - Windows 上双击图标在新 goroutine 中显示窗口、单击无操作，右键或键盘打开上下文菜单时弹出自绘菜单；macOS 与 Linux 上单击图标在新 goroutine 中显示窗口、右键打开系统菜单；窗口重建期间的再次点击等重建完成后显示同一窗口
  - 菜单语言在页面加载前取系统界面语言（Windows 为用户首选界面语言，macOS 为首选语言，Linux 为 `LC_ALL`、`LC_MESSAGES`、`LANG`，均不支持时为英文），页面加载后跟随管理端
  - Windows 自绘菜单的颜色与尺寸同管理端下拉菜单（操作项高 32px、说明行高 28px，按图标所在显示器 DPI 缩放），配色跟随管理端浅色/深色（未报告时跟随系统），字体为简繁体中文 `Microsoft YaHei UI`、其他语言 `Segoe UI`；子菜单在悬停或键盘高亮时展开在右侧（放不下时在左侧），方向键、Home、End 移动高亮，回车或空格执行，Esc 或失焦关闭；macOS 与 Linux 使用系统绘制菜单
- 菜单项依次为（表中为简体中文）：

| 菜单项 | 文案与行为 |
| --- | --- |
| 额度组剩余（不可点） | `Gemini 剩余 <x>%`、`Gemini Argon 剩余 <x>%`（有数据时）、`Claude 与 GPT 剩余 <x>%` |
| 子菜单 `各账户额度` | 每个账户一行，见表下 |
| `刷新额度` | `POST /api/accounts/refresh` 后重建菜单 |
| `显示窗口` | 有 WebView2 时出现 |
| `在浏览器中打开` | 系统浏览器打开管理端 |
| `复制 API 地址` | 复制 `http://<实际监听地址的回环形式>` |
| `开机启动` | 勾选项，见下方开机启动表 |
| `退出` | 结束应用 |

- 额度组剩余没有数据时 `<x>%` 为 `—`；`Gemini Argon` 仅在存在带 `gemini-argon-wtu` 额度的已启用账户时显示
- `各账户额度` 每行为 `<备注名或邮箱>  Gemini <x>% · Claude 与 GPT <y>%`（该账户带 `gemini-argon-wtu` 额度时在中间加入 `Gemini Argon <z>%`），停用账户为 `<名称>  已停用`；没有账户时省略该子菜单
- 托盘额度取自进程内的账户列表（服务每 2 秒投影一次，内容变化时经 `Deps.Accounts` 交给托盘，与 `GET /api/accounts` 中的账户同形），列表变化、点击菜单项后与界面语言变化时重建菜单（Windows 记下菜单项，下次弹出时使用）：账户在一个额度组的可用比例为该组各额度桶中最低的一项；额度组的剩余为已启用账户可用比例的平均，同一共享额度池的账户只计一次；百分比向下取整；“刷新额度”之后与“开机启动”前后各有一条分隔线
- 带 `--hidden` 启动时只显示托盘，首次显示时创建窗口；开机启动项是否带它见下表
- Linux 启动时查询会话总线上 `org.kde.StatusNotifierWatcher` 是否有所有者（`trayHosted`）；没有托盘宿主时服务就绪后写一条 Info 日志并打开窗口，`--hidden` 也打开；托盘项照常导出，托盘宿主出现后由 Wails 重新登记
- 页面中的外部链接经系统浏览器打开，接入页的一键导入链接拉起对应客户端；拖入窗口的文件与链接不被接受，窗口停留在管理端；Windows 上 WebView2 数据保存在 `%LocalAppData%\Antigravity2API\WebView2`
- Windows 上 WebView2 以 `--disable-lcd-text` 启动，文字使用灰度抗锯齿
- Windows 上经 Wails 查不到 WebView2 运行时版本时只创建托盘，菜单没有“显示窗口”：服务就绪后（`--hidden` 除外）在默认浏览器打开管理端，双击托盘图标（macOS 与 Linux 为单击）或再次运行可执行文件也打开管理端

窗口地址为 `http://<实际监听地址的回环形式>?shell=desktop`，服务开始监听后创建窗口。回环形式按下表由监听地址得到，托盘“复制 API 地址”与窗口地址用实际监听地址，`status` 子命令用 `LISTEN`：

| 监听地址的主机 | 回环形式 |
| --- | --- |
| 空（`:8017`）、`0.0.0.0`、`::`（`[::]:8017`） | `127.0.0.1:<端口>` |
| 其他（回环地址、局域网 IP、主机名） | 原样，IPv6 带方括号 |
| 无法按 `host:port` 解析 | `127.0.0.1:` |

启动时服务在后台协程运行，`net.Listen` 成功后经 `Ready` 回调通过缓冲通道通知桌面壳实际监听地址，桌面壳随后创建并显示窗口。

页面与桌面壳的接口：

- 页面把 `?shell=desktop` 存入 `sessionStorage` 的 `antigravity2api.shell`（`web/src/lib/desktop.ts`），同一窗口内跳转与刷新保持桌面模式，顶栏显示窗口按钮并成为拖动区
- 页面加载完成时（Windows `WebViewNavigationCompleted`、macOS `WebViewDidFinishNavigation`、Linux `WindowLoadFinished`），桌面壳先代页面发出 `wails:runtime:ready`，使窗口立即执行脚本，再注入 `internal/desktop/page.js`（`pageScript`）并发送一次最大化状态
- 页面经 `window._wails.invoke(<字符串>)` 向桌面壳发消息：

| 消息 | 作用 |
| --- | --- |
| `desktop:open:<绝对地址>` | 交给系统默认程序打开，只接受 http、https 与接入页客户端的一键导入协议 `ccswitch`、`magpie`、`cherrystudio` |
| `desktop:route:<路径与查询>` | 记录当前路由供重建窗口恢复，须以 `/` 开头 |
| `desktop:window:minimise` | 最小化 |
| `desktop:window:toggle-maximise` | 最大化或还原 |
| `desktop:window:close` | 关闭窗口 |
| `desktop:locale:<界面语言>` | 托盘菜单与对话框改用该语言 |
| `desktop:theme:<dark 或 light>` | 之后弹出的 Windows 托盘菜单用该配色 |
| `desktop:dock:<show 或 hide>` | macOS 在主线程把激活策略切换为 Regular 或 Accessory，显示或隐藏 Dock 图标；其他系统忽略 |
| `desktop:pick:<JSON {"title","start"}>` | 打开附着在窗口上的系统选择文件夹对话框，从 `start` 或其最近的已存在上级目录开始（相对路径按数据目录解析），以 `desktop:picked` 页面事件交回所选路径（取消时为空串） |
| `wails:drag` | 开始拖动窗口 |
| `wails:resize:<方向>-resize` | 从边缘缩放，方向为 `n`、`s`、`e`、`w` 与组合 |

- 消息分发：`desktop:locale:` 与 `desktop:theme:` 由托盘按 `localePrefix`、`themePrefix` 处理（不支持的语言忽略）；`desktop:pick:`、`desktop:dock:`、`desktop:open:`、`desktop:route:` 与 `desktop:window:` 由 `RawMessageHandler` 按 `pickPrefix`、`dockPrefix`、`openPrefix`、`routePrefix`、`windowPrefix` 处理（窗口动作取自 `windowActions`，未知动作忽略）；关闭窗口在 Windows 与 macOS 上结束窗口、应用留在托盘
- 注入脚本（`page.js`）：`target="_blank"` 或跨源链接的点击与 `window.open` 转为 `desktop:open:`（相对地址按页面地址补全）；包装 `history.pushState`/`replaceState` 并监听 `popstate`，在初始化与每次路由变化时发送 `desktop:route:`；在计算样式 `--wails-draggable` 为 `drag` 的元素上按左键移动发 `wails:drag`、双击发 `desktop:window:toggle-maximise`；注入时与 `html` 的 `lang`、`data-theme` 变化时发 `desktop:locale:` 与 `desktop:theme:`；距窗口边缘 5px、角落 15px 内按左键移动发缩放消息并切换光标（macOS 与窗口最大化时停用边缘缩放）
- 最大化同步：每次窗口尺寸变化与页面加载后，桌面壳执行 `window.dispatchEvent(new CustomEvent("desktop:maximised", {detail: <是否最大化>}))`（`maximisedEvent`）；注入脚本据此停用边缘缩放，顶栏按钮在“最大化 / 还原”之间切换

开机启动由托盘菜单开关，标识为 `com.mag1cfall.antigravity2api`（`enableAutostart`）：

| 平台 | 注册方式 | 保存位置 | 启动参数 |
| --- | --- | --- | --- |
| Windows | 注册表 Run 项 | `HKCU\Software\Microsoft\Windows\CurrentVersion\Run` 下同名值 | `--hidden` |
| macOS 13 及以上的 `.app` | SMAppService 登录项 | 系统设置的登录项 | 无 |
| macOS 其他情况 | LaunchAgent | `~/Library/LaunchAgents/com.mag1cfall.antigravity2api.plist` | `--hidden` |
| Linux | XDG autostart | `$XDG_CONFIG_HOME/autostart/com.mag1cfall.antigravity2api.desktop` | 无 |

- 开机启动由 Wails `v3.0.0-beta.29` 的 autostart 实现；“可执行文件”为当前可执行文件解析符号链接后的绝对路径
- Windows：Run 值的数据为可执行文件路径加 ` --hidden`；路径含空格、制表符或 `"` 时按 Windows 命令行规则加引号
- macOS：从带 bundle ID 的 `.app` 运行且系统主版本不低于 13 时注册 SMAppService 登录项；其余情况（含 SMAppService 不可用）写 LaunchAgent plist 并以 `launchctl` 载入，plist 的 `Label` 为 `com.mag1cfall.antigravity2api`，`ProgramArguments` 为可执行文件与 `--hidden`，`RunAtLoad` 为 true，`KeepAlive` 为 false
- Linux：`$XDG_CONFIG_HOME` 未设置时为 `~/.config`；`.desktop` 文件内容如下，`Exec` 为可执行文件，含空格或制表符时加双引号并转义 `"`、`\`、`` ` ``、`$`，不带参数

```ini
[Desktop Entry]
Type=Application
Name=Antigravity2API
Exec=<可执行文件>
X-GNOME-Autostart-enabled=true
Hidden=false
NoDisplay=false
Terminal=false
```

- 托盘“开机启动”的勾选状态在每次重建菜单时读取：Windows 为 Run 值的第一个参数与可执行文件相同（不区分大小写），macOS 为 SMAppService 状态为已启用或 plist 的第一个程序参数与可执行文件相同，Linux 为 `.desktop` 的 `Exec` 第一个参数与可执行文件相同
- 切换失败时勾选状态恢复原值，并以对话框显示错误

### 子命令输出

子命令出错时把错误文本写到标准错误，以退出码 1 结束；成功时退出码为 0。`accounts` 与 `status` 的表格由 Go `text/tabwriter`（最小宽度 0、制表宽度 4、间距 2、以空格填充）写出：每列宽为该列最长单元格的字符数加 2，最后一列不补空格。

| 子命令 | 输出 |
| --- | --- |
| `version` | 一行 `app.Version()`：标签构建为发行版本号，源码构建为伪版本或 `(devel)` |
| `accounts` | 账户表，见表下 |
| `status` | 服务概况与账户表，见表下 |
| `login` | 见下方登录过程表 |
| `import` | 每个导入的账户一行 `已导入账户 <邮箱>` |
| `switch` | 成功时 `官方客户端已切换到账户 <邮箱>` |

- `accounts`：表头 `账户 套餐 状态 添加时间`，每个账户一行：邮箱、`account.json` 的 `tier`（`currentTier.id`）、`启用` 或 `停用`、本地时区的 `YYYY-MM-DD HH:MM:SS`；按添加时间排序
- `status`：第一行 `Antigravity2API <版本> 监听 <listen>，自 <本地时间 YYYY-MM-DD HH:MM:SS> 运行`；随后表头 `账户 状态 套餐 额度`，每个账户一行：`/api/accounts` 的 `id`、`state`、`tier`（有付费套餐时为付费套餐）、额度

`login` 的过程输出：

| 方式 | 打印 | 等待 | 成功 |
| --- | --- | --- | --- |
| 默认 | `在浏览器中完成 Google 登录：`、授权链接 | 回环端口收到回调 | `已添加账户 <邮箱>` |
| `--code` | 提示、授权链接、`授权码: ` | 标准输入的一行 | `已添加账户 <邮箱>` |
| `--cloud` | 提示、授权链接 | 回环端口收到回调 | `已添加企业账户 <邮箱>` |
| `--remote` | 同默认或 `--code` | 同默认或 `--code` | `已添加账户 <邮箱> 到 <地址>` |

- 默认与 `--cloud` 打印链接后用系统浏览器打开它，打开命令同“命令行版不带任何参数启动”，启动失败时以该错误结束
- `--cloud` 的提示为 `在浏览器中完成 Continue with Google Cloud 登录：`
- `--code` 的提示为 `在任意设备的浏览器中打开链接完成 Google 登录，把页面给出的授权码粘贴到这里：`；`授权码: ` 之后不换行，读到的行去掉首尾空白后为空时以 `授权码为空` 结束
- 等待没有时限，Ctrl+C 或 SIGTERM 取消，以 `context canceled` 结束；回调的 `state` 与本次登录不同时回环端口返回 400 `state mismatch` 并继续等待；`state` 相同而带 `error` 时回环端口返回 400，以 `OAuth error: <error>` 结束
- `--remote` 的远程服务返回 201 以外时以 `远程服务返回 <状态码>: <正文>` 结束

参数与用法错误：

| 情形 | 标准错误 |
| --- | --- |
| 未知子命令 | `未知子命令 "<名称>"，可用：serve、login、import、switch、accounts、status、version` |
| `--cloud` 与 `--remote` 或 `--code` 同时使用 | `--cloud 在本机以浏览器登录并写入本机账户库，不能与 --remote、--code 同时使用` |
| `--remote` 没有 `--token` | `--remote 需要同时提供 --token` |
| `switch` 的参数不是一个邮箱 | `用法: antigravity2api switch [参数] <账户邮箱>` |
| `-h`、`-help` | `Usage of <子命令>:` 与各参数的默认值和说明，再一行 `flag: help requested` |
| 未定义的参数或参数值无效 | Go `flag` 包的错误与用法，再一行同一错误 |

- 以上情形的退出码都为 1；命令行版第一个参数以 `-` 开头时按 `serve` 的参数解析，用法标题为 `Usage of serve:`
- 各子命令接受 `--listen`、`--auth`、`--runtime`、`--proxy`；`serve` 另有 `--open-ui`，`login` 另有 `--code`、`--cloud`、`--provider`、`--remote`、`--token`；参数写作 `-名称` 或 `--名称` 均可

| 参数 | 类型 | 默认值 | 说明文字 |
| --- | --- | --- | --- |
| `--listen` | 字符串 | 空 | `监听地址，覆盖 LISTEN` |
| `--auth` | 字符串 | 空 | `账户目录，覆盖 AUTH_DIR` |
| `--runtime` | 字符串 | 空 | `运行数据目录，覆盖 RUNTIME_DIR` |
| `--proxy` | 字符串 | 空 | `上游代理，多个以逗号分隔，覆盖 PROXY` |
| `serve --open-ui` | 布尔 | 见表下 | `启动后用系统浏览器打开管理端，不带任何参数启动时默认打开` |
| `login --code` | 布尔 | false | `打印授权链接并粘贴授权码，用于没有浏览器的环境` |
| `login --cloud` | 布尔 | false | `以 Continue with Google Cloud 的企业 WIF 方式登录` |
| `login --provider` | 字符串 | 空 | `企业 WIF 登录的 provider 名` |
| `login --remote` | 字符串 | 空 | `把账户添加到远程服务，值为其管理端地址，例如 http://server:8017` |
| `login --token` | 字符串 | 空 | `远程服务管理端生成的配对令牌` |
| 桌面版 `--hidden` | 布尔 | false | `启动后只显示托盘` |

- `--open-ui` 在 `serve` 子命令中默认为 false，命令行版不带任何参数启动时为 true
- 四个通用参数为空或只有空白时不覆盖配置；`--proxy` 按 `PROXY` 的规则校验；`login` 的 `--proxy` 不覆盖 `PROXY`，是本次登录（登录前虚拟进程、token 换取、读取邮箱）的代理并写入账户的 `proxy`，只接受一个 `http`、`https`、`socks5` URL 或 `direct`，否则在登录前报错 `login 的 --proxy 是本次登录并绑定到该账户的代理，只接受一个 http、https 或 socks5 URL，或 direct`
- `--cloud` 不带 `--provider` 时授权链接的 `provider` 参数为空；`--provider` 只在 `--cloud` 时使用，`--token` 只在 `--remote` 时使用，单独给出时不起作用
- 桌面版的用法标题为 `Usage of Antigravity2API:`
- 桌面版不带子命令启动时，参数解析与配置错误以原生对话框显示；桌面版的参数为 `--hidden` 与上述四个通用参数
- `serve` 启动时没有账户，在标准错误打印 `没有账户，执行 antigravity2api login 添加，或在管理端添加` 并继续运行
- `status` 的额度列为各额度桶 `<bucket_id> <剩余百分比>%` 以空格相连，百分比按 `%.0f` 四舍五入；账户带 `error` 时额度列为该错误文本
- `status` 经 `http://<监听地址的回环形式>` 读取 `/api/status` 与 `/api/accounts`；`/api/status` 连接失败或返回 200 以外时打印 `服务未在 <LISTEN> 运行: <原因>`

```text
$ antigravity2api accounts
账户                 套餐             状态  添加时间
alice@example.com  free-tier      启用  2026-10-14 14:47:22
bob@example.com    standard-tier  停用  2026-10-15 09:03:10

$ antigravity2api status
Antigravity2API v0.1.3 监听 127.0.0.1:8017，自 2026-10-23 09:00:00 运行
账户                 状态     套餐                  额度
alice@example.com  ready  g1-ultra-lite-tier  gemini-weekly 100% gemini-5h 97% 3p-weekly 100% 3p-5h 100%
bob@example.com    error  free-tier           需要验证：...
```

### 在线更新

在线更新在 `internal/app/update.go`（版本查询与下载）、`update_headless.go` 与 `update_desktop.go`（按构建选择发行包与安装方式）和 `internal/desktop/update.go`（Wails 更新器）：

- `GET /api/update` 读取 GitHub 最新发行版本（缓存一小时，`?refresh=1` 重新读取，单次检查超时 10 秒），返回 `current`、`latest`、`available`、`mode`、发布说明、时间与日志目录 `log_dir`；`POST /api/update` 重新读取后安装，成功时先写出 202 再重启，已是最新、源码构建、容器部署或更新进行中返回 409 `update_conflict`，下载失败返回 502 `update_failed`；请求与下载都经 `PROXY`，未设置时用系统代理
- `GET /api/update` 读取 GitHub 失败时返回 200，`error` 为失败原因，`latest`、`notes`、`url` 与 `published_at` 保留上一次成功读取的值；失败的读取同样更新 `checked_at` 并缓存一小时。读取过程中客户端断开时返回 502 `update_check_failed`。`mode` 不为 `binary` 时不读取 GitHub
- 版本取构建信息的模块版本，没有时为 `(devel)`：不带预发布与构建后缀的语义化版本为 `binary`，伪版本、预发布标签、`+dirty` 与 `(devel)` 为 `development`；`binary` 版本在存在 `/.dockerenv` 或 `/run/.containerenv` 时为 `container`
- 镜像构建版本：CI 标签发布使用 `Dockerfile` 的 `target: release` 阶段直接打包 `headless` 作业产物，版本为该标签、`mode` 为 `container`；本地 `docker build` 使用 `build` 阶段（上下文含 `.git` 与受版本管理的文件，`.dockerignore` 排除 Git 忽略产物与本地数据），标签提交构建为 `container`，含未提交改动的工作区构建为 `+dirty`、`mode` 为 `development`
- 版本查询与下载：对 `https://github.com/Mag1cFall/Antigravity2API/releases/latest` 发 HEAD，从跳转目标 `/releases/tag/<版本号>` 取版本号与发布页地址，从 `releases.atom` 中链接指向该版本的条目取 GitHub 渲染的 HTML 发行说明与发布时间；发行包从 `releases/download/<版本号>/<发行包>` 下载，Windows 与 Linux 从发行包中边解压边写出可执行文件

| 运行方式 | 发行包 | 安装 |
| --- | --- | --- |
| 命令行版 | `antigravity2api-<版本>-<系统>-<架构>`，Windows 为 Windows 包 | 取出可执行文件，经 `minio/selfupdate` 替换后重启 |
| 桌面版的 `serve` 子命令 | 当前平台桌面包，Windows 为 Windows 包 | 同命令行版 |
| 桌面窗口 | 当前平台桌面包 | 经 Wails 更新器暂存，Windows 与 Linux 为包中的可执行文件，macOS 为 `Antigravity2API.app` 的 tar.gz |

- 替换后重启：停止服务后以 `serve`、原参数与 `--open-ui=false` 启动新版本；Windows 上新进程沿用当前控制台，其他系统原地替换进程；HTTP 服务关闭超时也照常重启
- Wails 更新器重启：更新器的辅助进程等当前进程结束后替换文件并启动新版本；Linux 与 macOS 的暂存目录与替换目标位于同一目录
- 旧版本清理：各平台在下次服务启动时逐项读取可执行文件所在目录，删除残留的 `.<文件名>.old`（selfupdate 生成，Windows 命令行版为隐藏文件）与 `<文件名>.old.<时间戳>`（Wails 更新器生成）
- 管理端事件流断开重连后读取 `/api/status`，版本与上次不同时刷新页面，在线更新重启后任何页面都切换到新版本

设置页“关于”分区的“版本与在线更新”一项读取 `GET /api/update`，按第一条符合的行显示：

| 状态 | 显示 |
| --- | --- |
| 读取中 | `正在读取最新版本` |
| 读取失败 | `无法读取更新状态：<错误>` 与“检查更新” |
| `mode` 为 `container` | `Docker 部署随镜像更新，拉取新镜像后重建容器` |
| `mode` 为 `development` | `源码构建不支持在线更新，新版本从发布页下载` |
| 更新中（`progress.stage` 不为 `restart`） | 阶段文案、已下载/总大小（MB）与进度条，见表下 |
| 重启中（`progress.stage` 为 `restart`） | `正在重启到 <latest>，页面在新版本就绪后自动刷新`（超 60 秒转错误提示） |
| 带 `error` | `无法读取最新版本：<error>` |
| `available` | `新版本 <latest> · <published_at>发布` 与“更新到 <latest>” |
| 其他 | `已是最新版本 · <checked_at>检查` |

- 更新中每 250 ms 轮询一次，离开设置页后回来照常继续，按阶段显示 `正在下载 <latest>` 或 `正在替换程序`；进入 `restart` 阶段超过 60 秒仍未切到新版本时切换为错误提示并显示 `log_dir`
- 后三行都带“检查更新”按钮，请求 `GET /api/update?refresh=1` 并以结果替换显示，失败时弹出错误提示；带 `error` 且 `available` 时同样显示“更新到 <latest>”
- “更新到 <latest>”打开确认对话框：标题 `更新到 <latest>`，说明 `下载 <latest> 的发行包，替换程序后重启，页面在新版本就绪后自动刷新。`，正文为 `notes` 的 HTML（链接在新标签页打开）并附指向 `url` 的发布页链接，按钮“取消”与“确认更新”；“确认更新”发 `POST /api/update`，成功关闭对话框，失败弹出错误提示
- 时间按界面语言的完整日期时间显示

## 7. 测试

```bash
go test ./...
go vet ./...
```

| 包 | 单元测试内容 |
| --- | --- |
| `config` | `.env` 往返与长模板往返、仅写非默认项、环境变量覆盖与保留 `.env` 原值、无效值回退默认值、校验、启动参数覆盖、`API_KEY_ACCOUNTS` 与 `API_KEY_NAMES`、系统代理解析 |
| `balancer` | 按目录选账户、最久未选中者轮换、等待槽位、冷却、会话粘连、排除账户、目录合并 |
| `app` | 远程管理需要登录、验证链接、代理脱敏 |
| `requestdb` | 记录查询与详情、正文保留条数、过期清理、汇总与记录一致、日志查询、结果判定、上游错误读取、费用 |
| `service` | 流中错误原样返回、客户端取消后排空上游、会话归属与续接（原样重发、多消息续接、改写/回退匹配、不同首消息或单消息成功后新建、回退优先较长共享前缀） |
| `sqlitedb` | 打开已有库时保留记录、删除建表语句中没有的表与索引、转为增量收缩并交还空闲页 |
| `api` | 空消息过滤、Gemini 输出 part 与签名、`inlineData` 兼容、API key 匹配 |

修改协议实现时，先对照协议参考中的官方现场形态，再在本地服务上用对应 SDK 发请求核对输出。
