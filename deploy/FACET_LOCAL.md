# 萬星词元 · FACET 本地部署 recipe (v0.13.1)

`deploy/facet-local.sh` 把本仓库的 sub2api 词元以**原生进程**跑在开发机上，供 FACET 基础层第七层「词元」（`#/infra` + `/api/infra/ciyuan/summary` + `/api/infra/ciyuan/doctor` + `packs/ciyuan` 管理看板 + `ciyuan-admin` 只读 MCP 桥接 + 统一只读自检 doctor + 本地端口探针 + MCP 自检工具 `ciyuan_get_doctor`）。

它遵循三条约束：

- **不另起 PostgreSQL 实例**：复用本机共享 PostgreSQL，使用逻辑隔离的 role `ciyuan` + database `ciyuan_local`。
- **只生成只读管理凭据**：脚本登录本地管理员、确认部署合规承诺后，创建一个仅含 `dashboard.read` / `groups.read` / `ops.read` 全站只读权限与全分组/全类型 `accounts.read` 资源规则的 scoped admin key；不含写权限与 `full_access`。
- **写面仍归词元工作台**：FACET 只读投影 + FACET 侧只读 MCP 桥接（`server/ciyuan-mcp.js`，6 个只读工具），不代理写操作。

## 一键直接部署（v0.12，推荐）

FACET 用户不需要手工克隆本仓库或逐条执行下面的 recipe 命令。在 FACET 仓库（或 `~/.facet/runtime/current`）运行：

```bash
node scripts/ciyuan-local-deploy.mjs           # 预检→必要时 brew 补依赖→取得公开 sub2api 仓→install-service/up→写 MCP 与 broker 环境→验证健康与 doctor
node scripts/ciyuan-local-deploy.mjs --check   # 只预检，不部署
node scripts/ciyuan-local-deploy.mjs --build   # 重建并重启
node scripts/ciyuan-local-deploy.mjs --json    # 机器可读输出
```

它面向没有本地 sub2api 仓库的用户：优先使用 `--repo` / `CIYUAN_SUBD2API_REPO` / 同级 `../sub2api`，都没有时自动从公开仓 `https://github.com/FindDataTechnology/sub2api.git` 克隆（无 git 回退 codeload tarball）到 `~/.facet/ciyuan-local/src`。macOS 缺 `psql` / `redis-server` / `go` 时默认尝试 Homebrew 补装并启动 `postgresql@17`（`--no-install-deps` 可关闭）；部署成功后自动写 `~/.facet/mcp.json` 的 `ciyuan-admin` 条目、`~/.facet/ciyuan-local/facet-env.sh`，以及 macOS `cloud.finddata.facet-broker.plist` 的环境并重启 broker。脚本不输出密钥，日志中的 `SUB2API_ADMIN_KEY=...` 会打码。

非 macOS launchd 的 FACET 部署方式仍可用下方手工 recipe 与 `facet-env` / `mcp-json` 接入。

### Windows 原生直装（v0.12，无 Docker）

Windows 用户不安装 Docker，也不用 WSL。FACET Windows 安装包通过 `scripts/prepare-ciyuan-win32.mjs` 预置依赖到 `resources/ciyuan/win32-x64/`：

- `sub2api.exe`：交叉编译的 Windows amd64 二进制（`-tags embed`，内嵌词元工作台前端）。
- `redis/redis-server.exe`：`redis-windows/redis-windows` 8.12.2 msys2 构建（支持 `GETDEL` 等 Redis 6.2+ 命令；固定 sha256 校验）。

在 Windows 的 FACET 仓库/运行时目录执行：

```powershell
node scripts\ciyuan-local-deploy.mjs --check   # 预检：sub2api.exe / redis-server.exe / 本机 PostgreSQL 配置
node scripts\ciyuan-local-deploy.mjs           # 原生直装：建库/Redis/启动/只读 key/接入 FACET/登录计划任务/自检
node scripts\ciyuan-local-deploy.mjs --serve   # 登录计划任务 cloud.finddata.ciyuan-local 使用的守护入口
node scripts\ciyuan-local-deploy.mjs --json    # 机器可读结果（密钥已打码）
```

行为：

- **复用本机唯一 PostgreSQL 5432 实例**：不新建实例，用 Node `pg` 幂等创建/更新 role `ciyuan` 与 database `ciyuan_local`（逻辑隔离）；admin 连接取 `--pg-admin-url`、`PLATFORM_PG_URI` / `FACET_PG_URI` / `LOCAL_PG_ADMIN_URI` / `PG_URL`，或 Windows FACET `settings.json` 同名键；不依赖 `psql.exe`。
- **Redis 6390**：以 `--requirepass` 启动随包 `redis-server.exe`，数据/日志/pid 在 `%USERPROFILE%\.facet\ciyuan-local`。
- **词元 HTTP 32080**：状态目录 `%USERPROFILE%\.facet\ciyuan-local`（`.env` 随机 JWT/Redis/DB 密钥；`facet-env.ps1` 含接入变量与只读 key）。
- **自启**：当前用户登录计划任务 `cloud.finddata.ciyuan-local`（`schtasks /SC ONLOGON /RL LIMITED`）运行 `node scripts\ciyuan-local-deploy.mjs --serve`。
- **接入 FACET**：写 `%USERPROFILE%\.facet\mcp.json` 的 `ciyuan-admin` 条目；写 Windows FACET `settings.json` 的 `FACET_CIYUAN_URL` / `FACET_CIYUAN_WORKBENCH_URL` / `SUB2API_BASE_URL` / `SUB2API_ADMIN_KEY` / `FACET_BROKER_URL`（写前备份 `.pre-ciyuan-deploy.bak`；`lib/settings-keys.js` 已透传，重启 FACET 生效）。输出与日志不打印密钥。
- 缺二进制或 PG 配置时 `--check` 以退出码 3 列出缺口，不会假装已部署。

## 用法

```bash
# 首次：创建逻辑库/role、启动 127.0.0.1:6390 Redis、构建并启动词元、生成只读 key
deploy/facet-local.sh up

# 只改代码后重建二进制并重启
deploy/facet-local.sh up --build

# 安装/卸载 macOS launchd 登录自启（RunAtLoad + 崩溃拉起；plist: cloud.finddata.ciyuan-local）
deploy/facet-local.sh install-service
deploy/facet-local.sh uninstall-service

# 查看状态（server/redis/service/health/只读 key）
deploy/facet-local.sh status

# 接入 FACET（输出可 source 的环境变量；含 key，注意私下使用）
deploy/facet-local.sh facet-env

# 打印 FACET operator mcp.json 的只读 MCP 桥接条目（不含明文 key，使用 envRefs）
deploy/facet-local.sh mcp-json

# 日志 / 停止（保留数据与已安装的 launchd plist）
deploy/facet-local.sh logs -f
deploy/facet-local.sh down
```

默认参数（均可用环境变量覆盖）：

| 项 | 默认 |
| --- | --- |
| 状态目录 | `~/.facet/ciyuan-local`（权限 700，`.env` 权限 600） |
| 词元 HTTP | `127.0.0.1:32080`（`CIYUAN_LOCAL_PORT`） |
| 本地 Redis | `127.0.0.1:6390`（`CIYUAN_LOCAL_REDIS_PORT`，带随机密码） |
| 共享 PostgreSQL | `127.0.0.1:5432`，role `ciyuan`，db `ciyuan_local` |
| 二进制 | `~/.facet/ciyuan-local/bin/sub2api` |
| launchd service | `cloud.finddata.ciyuan-local`（`~/Library/LaunchAgents/`） |

## 接入 FACET

`up` 成功后会打印环境变量；把 `facet-env` 输出交给 FACET broker 的进程环境（本地 canonical 写入 `cloud.finddata.facet-broker.plist` 的 `EnvironmentVariables` 后重载对应 LaunchAgent）：

```bash
export FACET_CIYUAN_URL=http://127.0.0.1:32080
export FACET_CIYUAN_WORKBENCH_URL=http://127.0.0.1:32080
export SUB2API_BASE_URL=http://127.0.0.1:32080
export SUB2API_ADMIN_KEY=...   # 由 facet-local.sh 生成并保存在 ~/.facet/ciyuan-local/.env
```

`SUB2API_ADMIN_KEY` 只被 `fd-payments/src/gateway-admin.js`（credential boundary）解析，不在 FACET 库层或 pack manifest 中保存。

### 只读 MCP 桥接（v0.2）

FACET 自带 stdio MCP 桥接 `server/ciyuan-mcp.js`（同样走 gateway-admin credential boundary，不直接读 env），暴露 6 个只读工具：

- `ciyuan_get_dashboard`
- `ciyuan_get_ops_overview`
- `ciyuan_list_groups`
- `ciyuan_list_accounts`
- `ciyuan_get_runtime_status`（服务健康探针 + 本地 recipe 只读元信息，不读取 `.env` 内容）
- `ciyuan_get_doctor`（v0.10 新增：FACET 统一只读自检 doctor；默认 JSON，可传 `format=markdown`；读取 `FACET_BROKER_URL`（默认 `http://127.0.0.1:3155`）的 `/api/infra/ciyuan/doctor`，broker 不可达时返回明确错误）

在 FACET broker 的稳定 operator 配置（例如 `~/.facet/mcp.json`，通过 `MCP_CONFIG_PATH` 指向）里加入 `deploy/facet-local.sh mcp-json` 的输出，并确保 broker 进程环境有 `SUB2API_BASE_URL`、`SUB2API_ADMIN_KEY`（`envRefs` 负责把这两个名字显式转发给 MCP 子进程，`mcp.json` 本身不含明文 key）；如 FACET broker 不在默认 `http://127.0.0.1:3155`，在 broker 环境或其 `envRefsOptional` 中提供 `FACET_BROKER_URL`。`packs/ciyuan/manifest.json` 的 `mcpServers[ciyuan-admin]` 声明了同一组 `allowTools`。

> 不直接用 sub2api 内置 `/api/v1/mcp` 的原因：它只认 OAuth access token，TTL 约 10 分钟且 refresh token 轮换，静态 `mcp.json` 无法自刷新；FACET 侧只读桥接用现有只读 admin key，长期稳定且不扩大权限面。

### fd-mcp-gateway 通道（v0.4）

除了 operator `mcp.json` 的 stdio 挂载，还可以把同一只读桥接注册进 `fd-mcp-gateway`，让网关的 `/mcp/ciyuan-admin` 和 FACET 的 MCP 目录源 `gateway` 也能看到它（在 FACET 仓库执行）：

```bash
node scripts/ciyuan-gateway-register.mjs
# 网关 CLI 不在同仓上级目录时：--gateway-cli /path/to/fd-mcp-gateway/src/cli.mjs

# 校验网关目录与 6 个只读工具
curl -sS http://127.0.0.1:7391/api/servers | python3 -m json.tool
curl -sS -H 'content-type: application/json' \
  -d '{"jsonrpc":"2.0","id":2,"method":"tools/list"}' \
  http://127.0.0.1:7391/mcp/ciyuan-admin | python3 -m json.tool

# 注销
node scripts/ciyuan-gateway-register.mjs --unregister

# 只读核对网关注册态（JSON：registered/enabled/transport/endpoint）
# 退出码 0=已注册且启用，3=未注册或已停用
node scripts/ciyuan-gateway-register.mjs --status
```

注册的是 stdio 入口 `server/ciyuan-mcp-local.sh`（启动时只从 `~/.facet/ciyuan-local/.env` 读取 `SUB2API_BASE_URL` / `SUB2API_ADMIN_KEY` / `FACET_CIYUAN_URL` 三个键再 exec `server/ciyuan-mcp.js`），所以网关数据库的 `server.env` 不保存明文 key，命令行里也不会出现 key。网关进程与 `fd-mcp-gateway` CLI 需要使用同一套 `FD_GATEWAY_PG_URL` / `PG*` 连接配置。

### 双通道状态与自检（v0.5）

v0.5 起 FACET 的 `/api/infra/ciyuan/summary`（与 `#/infra` 词元层、`packs/ciyuan` 管理看板同源）在 `details.mcpChannels` 中分别报告两条通道的只读检测状态：

- **operator stdio**：读取 FACET broker 环境 `MCP_CONFIG_PATH`（未设时回退当前目录 `mcp.json`）中是否存在 `ciyuan-admin` 条目；状态为 `mounted` / `absent` / `disabled` / `invalid` / `unreadable`。
- **fd-mcp-gateway**：读取 `FD_GATEWAY_URL`（如 `http://127.0.0.1:7391`）的 `/api/servers`，检查 `ciyuan-admin` 是否已注册且启用；状态为 `registered` / `absent` / `disabled` / `unconfigured` / `unreachable`。未配置 `FD_GATEWAY_URL` 只表示该通道未观测，不影响词元健康与只读管理面。
- `details.mcpChannels.anyLive` 为 false 且已安装 pack 声明了 `ciyuan-admin` 绑定时，会产生缺口 `ciyuan_mcp_channel_absent`：此时会话不会出现 `ciyuan_*` 工具，技能与看板不得声称通道可用。
- 对应来源行：`mcp_operator`、`mcp_gateway`；`packs/ciyuan` 从 v0.5 起版本化（当前 `0.10.0`），看板展示声明绑定 + 两条通道状态 + 本地部署 recipe + 统一自检 + 本地端口探针，并保留 Pack Workbench 的实时运行态面板与刷新/打开按钮。

### 本地部署 recipe 自检（v0.6）

v0.6 起 `/api/infra/ciyuan/summary` 的 `details.localRecipe` 只读汇总本机 `facet-local` recipe 元信息：

- 状态目录（默认 `~/.facet/ciyuan-local`）、`.env` 是否存在与权限（安全要求 `600`；只读 metadata，**不读取 `.env` 内容**）、`bin/sub2api` 是否存在与 mtime、launchd label `cloud.finddata.ciyuan-local` 的 plist 与 `launchctl print` 运行态（`loaded/runtimeState/pid`），以及本地 HTTP / Redis / PostgreSQL 逻辑库配置。
- 未检测到 recipe 时 `detected=false`、`state=absent`，来源行 `local_recipe` 记为 `skipped`，不产生缺口（远程或容器部署无需本机 recipe）。
- 检测到但存在问题时产生缺口：`ciyuan_local_env_permissive`（`.env` 权限不是 600）、`ciyuan_local_binary_missing`（缺少二进制）、`ciyuan_local_service_not_loaded`（plist 已安装但 launchd 未加载）。
- `packs/ciyuan` 升级到 v0.6.0：新增 `ciyuan-local-deploy` 技能（本地部署与自检 runbook），看板新增「本地部署 recipe」卡片；`ciyuan-admin` 只读 MCP 桥接新增第 5 个工具 `ciyuan_get_runtime_status`（服务健康 + 本地 recipe 元信息；即使只读管理凭据暂时不可用也可读健康与元信息）。

### 统一只读自检 doctor（v0.7）

v0.7 把散落的观测项收敛成一份同源自检结果，避免看板、CLI、Agent 各说各话：

- **FACET 快照**：`/api/infra/ciyuan/summary` 的 `details.doctor` = `{ status, checkedAt, summary, checks[{ id, label, status, detail, fix }] }`，固定 6 项：`health`（健康探针）、`admin_read`（管理只读面）、`mcp_binding`（只读 MCP 绑定声明）、`mcp_channel`（operator/gateway 双通道）、`local_recipe`（本地部署 recipe）、`gaps`（缺口汇总）。整体 `status` 取 `ok / warn / fail`；每项取 `pass / warn / fail / skip`。
- **CLI**（在 FACET 仓库运行，只读、不读 `.env` 内容、不输出密钥）：

```bash
node scripts/ciyuan-doctor.mjs                 # 人类可读摘要；TUI 之外的退出码：0=通过/提示，1=存在失败项，2=读取错误
node scripts/ciyuan-doctor.mjs --json          # 机器可读 JSON（在快照结果上追加 pack_manifest 检查）
node scripts/ciyuan-doctor.mjs --facet-url http://127.0.0.1:3155 --timeout 8000
```

- CLI 额外核对本仓 `packs/ciyuan/manifest.json` 的版本、两个技能、6 个只读工具声明与内嵌看板版本标记；若已安装 pack 的快照绑定缺少 manifest 中的工具，会给 `warn` 提示刷新内置 Pack。
- `packs/ciyuan` 升级到 v0.7.0：看板顶部新增「统一自检」卡片与自检徽标，逐项展示状态/详情/修复提示；`ciyuan-admin` 与 `ciyuan-local-deploy` 技能同步指向 `details.doctor` 与 CLI；`ciyuan-local-deploy` 的步骤 0 改为先跑 doctor。

### 自检直连面与端点一致性（v0.8）

v0.8 把 doctor 从「看板里的一卡片」升级为稳定的只读接口，并补上跨组件端点漂移检查：

- **专用只读面**：`GET /api/infra/ciyuan/doctor` 返回 `{ ok, generatedAt, layerStatus, doctor, endpoints, gaps, readonly }`；`GET /api/infra/ciyuan/doctor?format=markdown` 或 `GET /api/infra/ciyuan/doctor.md` 返回 Markdown 报告（检查表 + 修复计划），适合贴群、进工单、给 Agent 直接读。与 summary 同一份 `buildCiyuanLayer`，不另造口径，支持无凭据 CORS（pack 看板沙箱可用）。
- **端点一致性检查**：doctor 新增第 7 项 `endpoint_consistency`，核对 `FACET_CIYUAN_URL`（FACET 快照/健康探针）、`SUB2API_BASE_URL`（MCP 管理读面，credential boundary）与本地 recipe 的 `baseUrl` 是否指向同一词元实例；`localhost` 与 `127.0.0.1` 视为等价。不一致只给 `warn`（跨实例部署可能是故意的），`fix` 提示对齐配置；`details.endpoints` 同时暴露四个只读端点元信息（不含任何密钥）。
- **修复计划**：`details.doctor.actions = [{ id, label, fix }]` 汇总所有 `warn/fail` 修复项，看板在检查项下方展示编号修复计划；`details.doctor.checks` 在 v0.8 为 7 项，v0.9 增至 8 项（CLI 另追加 `pack_manifest`，共 9 项）。
- `packs/ciyuan` 升级到 v0.8.0：看板新增修复计划区块、端点行与自检直连面说明；两个技能同步 `GET /api/infra/ciyuan/doctor` 用法与端点一致性判读。

### 本地端口探针与 recipe baseUrl 修正（v0.9）

v0.9 修复了一个盲点并补上本地实例的真实监听探测：

- **修正 `localRecipe.baseUrl`**：v0.8 及之前 `inspectLocalRecipe` 会把 broker 的 `FACET_CIYUAN_URL` 当作本地 recipe 的 `baseUrl`，导致 `endpoint_consistency` 的 recipe 对照是同义反复。v0.9 起 `localRecipe.baseUrl` 只由本地端口推导（`http://127.0.0.1:${CIYUAN_LOCAL_PORT:-32080}`），`FACET_CIYUAN_URL` 指向别处时会如实报端点不一致。
- **只读 TCP 监听探测**：`details.localRecipe.listeners = { http: { host, port, listening }, redis: { host, port, listening } }`，对 127.0.0.1 的 HTTP（默认 32080）与 Redis（默认 6390）端口做 TCP connect 探测；只判断监听态，不发认证、不读 `.env`、不输出密钥。未检测到 recipe 时不探测（listening=null）。
- **doctor 第 8 项 `local_ports`**：
  - launchd 运行中但 HTTP 未监听 → `fail`（提示 `facet-local.sh status / logs`，勿重复启动）；
  - HTTP 未监听且 launchd 未加载 → `fail`（按 recipe 状态执行 `install-service` / `up`）；
  - HTTP 有监听但 launchd 未加载 → `warn`（可能是手工启动或其他进程占用，核对是否重复实例）；
  - HTTP 在监听但 Redis 未监听 → `warn`（检查本地 Redis）；
  - HTTP 与 Redis 均监听且 launchd 已加载 → `pass`。
- `packs/ciyuan` 升级到 v0.9.0：看板本地部署卡片新增「TCP 端口探测（只读）」行，统一自检卡片展示 8 项；两个技能同步端口探针判读与 9 项 CLI 说明。

### MCP 自检工具 `ciyuan_get_doctor`（v0.10）

v0.10 把统一自检 doctor 接入只读 MCP 桥接，让会话内智能体不依赖 curl 也能直接看到检查表与修复计划：

- **第 6 个只读工具**：`ciyuan_get_doctor({ format?: "json" | "markdown" })`；默认返回 `/api/infra/ciyuan/doctor` 的 JSON（含 `doctor.checks / actions / endpoints / gaps`），传 `markdown` 返回人类可读自检报告。工具是 FACET 自检面的薄封装，单一事实来源，不在 MCP 侧重算。
- **broker 地址**：读取 `FACET_BROKER_URL`（其次 `FACET_URL`，默认 `http://127.0.0.1:3155`）；需要 FACET broker 可达。读取超时预算 15 秒（`FACET doctor 读取超时（15000ms，…）`）；broker 不可达、超时或返回非 200 时工具返回明确错误，绝不伪造检查结果。
- **凭据降级也可读**：`ciyuan_get_doctor` 与 `ciyuan_get_runtime_status` 不依赖 `SUB2API_ADMIN_KEY`；即使管理只读面降级，仍能返回 FACET 自检结果（健康/端口/recipe 等）。
- `packs/ciyuan` 升级到 v0.10.0：`allowTools` 增至 6 个；看板 MCP 卡片显示 6 个只读工具（含 `ciyuan_get_doctor`）；`scripts/ciyuan-doctor.mjs` 的 `pack_manifest` 检查要求 manifest 声明 `ciyuan_get_doctor`，网关注册默认描述同步 6 个工具。
- `deploy/facet-local.sh mcp-json` 的 `envRefsOptional` 增加 `FACET_BROKER_URL`（不落明文 key；缺省走默认 3155）。

### 跨平台本地 recipe 观测（v0.13）

v0.13（FACET 侧 `facet/ciyuan-observability.js`）让只读观测、doctor 与看板不再写死 macOS launchd：

- **平台分流**：`inspectLocalRecipe({ platform })` 默认读 `process.platform`；Windows（`win32`）下 `service.kind="schtasks"`，通过 `schtasks /Query /TN cloud.finddata.ciyuan-local /FO LIST` 判断登录任务是否注册/运行（running / ready / registered），pid 只读取 `run/server.pid` 中的数字。
- **随包二进制定位**：Windows 直装写入 `~/.facet/ciyuan-local/deploy.json`（无密钥：`platform/mode/noDocker/sub2apiExe/redisExe/baseUrl/database/redis/service`）。`bin/sub2api.exe` 不在 state/bin 时，观测层只读回退到 `deploy.json.sub2apiExe` 并标 `binary.source="bundled"`，避免误报缺失。
- **Windows ACL 语义**：`.env` 不再按 POSIX 600 判定，返回 `envFile.mode="ACL"`、`permissionModel="windows-acl"`、`safe=true`；`stateDirMode` 同样为 `ACL`。
- **平台化修复命令**：doctor 的 `local_recipe` / `local_ports` 在 Windows 上输出「Windows 登录任务」文案与 `node scripts\ciyuan-local-deploy.mjs` 修复命令（不再出现 `facet-local.sh` / `launchctl`）；macOS 行为与文案不变。
- **端口回填**：未设置 `CIYUAN_LOCAL_PORT` 时，recipe 的 HTTP/Redis/PG 端口从 Windows `deploy.json` 的 `port` / `redis.port` / `database.port` 回填，自定义 `--port`（如 32081）也能正确显示与探测。

### Windows 原生直装实战加固（v0.13.1）

真实 Windows 机器直装（不走 Docker）暴露并修复以下问题：

- **首次迁移超时**：180+ 个顺序迁移在慢盘/共享 PG 上超过默认 60s 会中断为 `record migration ...: driver: bad connection`。Windows 部署环境固定 `SETUP_MIGRATION_TIMEOUT_SECONDS=600`，直启 health 等待提高到 240s。
- **本地定价缓存回退**：启动时若 `data/model_pricing.json` 不存在会尝试下载 `raw.githubusercontent.com` 的定价文件，在受限网络/慢机上卡住。`prepare-ciyuan-win32.mjs` 现在把 `backend/resources/model-pricing/model_prices_and_context_window.json` 打包为 `resources/ciyuan/win32-x64/model_pricing.json`；部署前把它复制到 `<state>/data/model_pricing.json` 并设 `PRICING_DATA_DIR=<state>/data`（可用 `--pricing-file` / `CIYUAN_PRICING_FILE` 覆盖；`deploy.json` 记录 `pricingFile`）。远端哈希校验转为后台，不阻塞启动。
- **计划任务托管服务**：验证通过后停掉本次直接拉起的 redis/sub2api，调用 `schtasks /Run /TN cloud.finddata.ciyuan-local` 运行 `--serve` 守护循环并等待 `/health` 恢复（默认 240s 预算）。`--serve` 每轮健康检查失败都会重新确保 Redis 存活并拉起 `sub2api.exe`，因此部署终端/SSH 退出后服务仍在；重复部署也能平滑接管。
- **慢机 Redis 探活**：Redis AUTH+PING 探活超时放宽到 6s，`--serve` 等待 Redis 就绪预算 60s，避免高负载 Windows 上 Redis 已监听但被判未就绪。
- **干净退出**：CLI 正常完成改用 `process.exitCode` 并关闭探活响应体，避免 Node 24 Windows 在 `fetch` 连接仍活动时退出触发 `UV_HANDLE_CLOSING` 断言（JSON 已输出但退出码异常）。

实测记录（2026-12-29，真实 Windows 主机）：`--check` exit 0 → 原生直装 reuse 本机 5432 PostgreSQL（role `ciyuan` + db `ciyuan_local`，182 条 migration 已应用）→ 本地 Redis 6390 与随包 `sub2api.exe`（134,798,848 bytes）启动 → 自动生成只读 admin key → 写 `deploy.json` / `run-ciyuan.cmd` / 计划任务 → `service.handoff=true`、`verify.local.ok=true`、exit 0；部署会话断开后重新连接 `/health` 仍为 200、任务 `Running`；重复部署 exit 0 并重新托管；FACET 观测层实机返回 `present · .env ACL · Windows 登录任务 running pid 7592 · 二进制就绪`（`binary.source=bundled`、`listeners.http.port=32081`、`readonly=true`、`secretsRead=false`）。注：该测试主机没有原生 PostgreSQL 服务，测试复用其已在 127.0.0.1:5432 运行的 PostgreSQL 实例；sub2api 与 Redis 均为 Windows 原生进程，未使用 Docker 启动它们。

## 边界（v0.10）

- 只读观测 + 本地 recipe 元信息自检 + 统一只读自检 doctor + 只读自检直连面（JSON/Markdown）+ 只读 MCP 桥接（6 个工具，含 `ciyuan_get_doctor`；operator stdio + `fd-mcp-gateway` 双通道）：不调整账号/余额/API Key/分组/语音凭证；写操作在词元工作台（本地 `http://127.0.0.1:32080`）。
- doctor 与 CLI 只读元信息，不读 `.env` 内容，不执行启动/停止/部署动作；`fix` / `actions` 只给命令建议，绝不自动落地。本地端口探针只做 127.0.0.1 TCP 监听判断，不发认证、不读 Redis/PG 密码。实际部署与重启仍通过本仓 `deploy/facet-local.sh`。
- 词元自带 MCP 仍不启用（不设 `MCP_PUBLIC_URL`）；是否挂载 `ciyuan-admin` 桥接取决于 operator `mcp.json` 或网关注册，未挂载时会话工具面不会出现 `ciyuan_*`，技能与看板不得假装可用。
- `down` 只停进程和 Redis（若已装 launchd 则先 bootout service），不删除数据库、状态目录或 plist；清理请用 `uninstall-service` 或手动操作 `~/.facet/ciyuan-local` 及逻辑库（避免误删共享 PG）。
