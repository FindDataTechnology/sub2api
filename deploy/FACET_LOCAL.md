# 萬星词元 · FACET 本地部署 recipe (v0.1)

`deploy/facet-local.sh` 把本仓库的 sub2api 词元以**原生进程**跑在开发机上，供 FACET 基础层第七层「词元」（`#/infra` + `/api/infra/ciyuan/summary` + `packs/ciyuan` 管理看板）只读观测。

它遵循两条约束：

- **不另起 PostgreSQL 实例**：复用本机共享 PostgreSQL，使用逻辑隔离的 role `ciyuan` + database `ciyuan_local`。
- **只生成只读管理凭据**：脚本登录本地管理员、确认部署合规承诺后，创建一个仅含 `dashboard.read` / `groups.read` / `ops.read` 全站只读权限与全分组/全类型 `accounts.read` 资源规则的 scoped admin key；不含写权限与 `full_access`。

## 用法

```bash
# 首次：创建逻辑库/role、启动 127.0.0.1:6390 Redis、构建并启动词元、生成只读 key
deploy/facet-local.sh up

# 只改代码后重建二进制并重启
deploy/facet-local.sh up --build

# 查看状态（含 health）与是否已有只读 key
deploy/facet-local.sh status

# 接入 FACET（输出可 source 的环境变量；含 key，注意私下使用）
deploy/facet-local.sh facet-env

# 日志 / 停止（保留数据）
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

## 接入 FACET

`up` 成功后会打印三/四个环境变量；把 `facet-env` 输出交给 FACET broker 的进程环境（本地 canonical 写入 `cloud.finddata.facet-broker.plist` 的 `EnvironmentVariables` 后重载对应 LaunchAgent）：

```bash
export FACET_CIYUAN_URL=http://127.0.0.1:32080
export FACET_CIYUAN_WORKBENCH_URL=http://127.0.0.1:32080
export SUB2API_BASE_URL=http://127.0.0.1:32080
export SUB2API_ADMIN_KEY=...   # 由 facet-local.sh 生成并保存在 ~/.facet/ciyuan-local/.env
```

`SUB2API_ADMIN_KEY` 只被 `fd-payments/src/gateway-admin.js`（credential boundary）解析，不在 FACET 库层或 pack manifest 中保存。

## 边界（v0.1）

- 只读观测：不调整账号/余额/API Key/分组/语音凭证；写操作在词元工作台（本地 `http://127.0.0.1:32080`）。
- 词元自带 MCP 在 v0.1 不启用（不设 `MCP_PUBLIC_URL`），FACET 快照会如实给出 `ciyuan_mcp_binding_absent` 缺口。
- `down` 只停进程和 Redis，不删除数据库与状态目录；清理请手动操作 `~/.facet/ciyuan-local` 及逻辑库（避免误删共享 PG）。