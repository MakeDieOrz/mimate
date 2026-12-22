# MiMate

**MiMate** 是一个面向小米汽车（SU7 / YU7 等）车主的**净室（Clean-Room）开源、私有化、默认只读**车辆数据记录与分析平台。参考 **TeslaMate** 的极简架构哲学，使用 **Go 单二进制 + PostgreSQL + Grafana**，同时原生提供 **Home Assistant HACS 集成 / MQTT 自动发现**、**原生 Bark / HMAC Webhook 告警**、**CLI (`--json`)** 与 **16-Tool 只读 MCP Server**。

*English: MiMate is an unofficial, clean-room, open-source, read-only-by-default self-hosted data logger for Xiaomi EVs inspired by TeslaMate. Built as a single Go binary with PostgreSQL, 11 bilingual provisioned Grafana dashboards, direct HACS integration & pure-Go MQTT 3.1.1 discovery, native Bark & HMAC webhook alerts, `--json` CLI, and a 16-tool read-only MCP server.*

---

## 核心特性 / Highlights

- **三层 Opt-In 权限边界（默认 100% 物理只读）**：
  - **Tier 0（默认）**：完全只读遥测（含实车验证的实时交流充电功率/电压/电流/剩余时间/上限/插枪状态）、行程、充电、保养、OTA、消息与零唤醒停车环视照片解密。
  - **Tier 1（按需显式开启，默认全为 `false`）**：
    - `MIMATE_ENABLE_CLIMATE_CONTROL=true`：座舱空调开关、温度钳制 `16.0–32.0°C`（`0.5°C` 步进）、除霜、极速冷热；
    - `MIMATE_ENABLE_SENTRY_CONTROL=true`：哨兵模式开关；
    - `MIMATE_ENABLE_CHARGING_CONTROL=true`：交流充电启停与充电电流限流钳制（`6–32 A`）；
    - 均内置编译期白名单、单车冷却限流、自动 `WakeHint` 与 `core.sync_runs` 审计日志。
  - **永久红线**：门锁、车窗、前后备箱、**充电枪/充电口解锁**、远程启动、鸣笛闪灯等物理安防与行车控制源码级永不实现；MCP、Grafana 与只读 API Token 永远只读。`POST /api/v1/vehicles/{id}/wake-hint` 严格要求独立的 `MIMATE_WAKE_TOKEN`（未配置时禁用，绝不复用只读 Token）。
- **休眠优先（Sleep-Safe First）**：解耦采集器状态机与全局调度器，支持夜间免打扰（`MIMATE_QUIET_HOURS=00:00-06:00`，静置停车态立即挂起且不影响行车与充电）及外部 `wake-hint` 触发口（如手机快捷指令连上车载蓝牙时调用）。
- **三源充电对账 & 峰谷/年阶梯计费**：支持家充桩电表读数、公共充电实付订单与车端总账幂等对账，内置跨零点峰谷分时与年度阶梯电价引擎，支持附近超充站识别一键创建围栏并导入电价；内置全国 341 项省市及 220+ 主要区县离线坐标/文本匹配（可选 OSM Nominatim 补全街道）。
- **多通道告警推送（`MultiPublisher`）**：原生零依赖 **Bark** iOS 直推（支持自建 Server，`auth_expired` / `sentry_event` 默认 `timeSensitive` 穿透专注模式）与 **HMAC-SHA256 Webhook**（可接 HA / Gotify / n8n），单通道失败互不影响；管理台内置一键测试告警按钮。
- **数据库权限隔离与安全运维**：PostgreSQL 分为 `vault`（AES-256-GCM 加密凭据，支持 `mimate vault rotate` 事务级主密钥轮换）、`core`（业务数据）、`analytics`（版本化只读视图）三个 Schema；Grafana 仅通过只读角色 `mimate_grafana_ro` 读取 `analytics.v_*`；提供零凭据 `mimate export` 与幂等 `mimate import` 配置备份恢复。
- **Home Assistant 双模式接入（HACS / MQTT）**：既支持直接在 HACS / Marketplace 添加本仓库免 MQTT 轮询安装（后台一键生成热生效 API Token），也内置零依赖纯 Go MQTT 3.1.1 自动发现客户端。
- **11 张双语预置 Grafana 看板（中/英 i18n）**：开箱默认简体中文首页，涵盖总览、行程、轨迹详情、充电与费用、充电详情、能耗与智驾、电池与胎压、停车与掉电、足迹与事件、系统健康及时间轴与 OTA。
- **零遥测（Zero Telemetry）**：不向任何开发者服务器发送数据。

---

## 快速开始 / Quick Start (Docker Compose)

> **当前版本**：`v1.0.0-rc.2`（1.0 预发布：完成发布前审计全量修复——离线富化 SQL 类型标注与逐行错误汇总、导入完整保留年度阶梯与冲突检查、零功率采样电表计费校准、配置缺失中止导出、API/Wake 令牌严格分离、MQTT 超时重连重订阅、多通道并发告警、历史同步与轮询解耦、密钥轮换行锁、HA 多实例命名空间隔离、MCP `HTTPQuerier` 远程查询及真实 PostgreSQL 16 CI 集成测试；双架构镜像 `:1.0.0-rc.2` / `:v1.0.0-rc.2` / `:latest`。）

1. 在 NAS Docker UI（如绿联 UGOS Pro / 群晖 Container Manager / Portainer）直接粘贴仓库的 [docker-compose.yml](docker-compose.yml)（或使用 `.env` + `docker compose pull && docker compose up -d`）：
   - 自动创建 `pgdata` 与 `grafana-data` 命名卷，无需挂载 `init-roles.sh` 或 `grafana/` 目录；
   - `mimate` 启动时自动执行数据库迁移并幂等创建只读角色 `mimate_grafana_ro`（仅允许 `SELECT analytics.v_*`）。
2. 生成 32 字节主密钥填入 `MIMATE_MASTER_KEY`：
   ```bash
   printf 'k1:%s\n' "$(openssl rand -base64 32)"
   ```
3. 启动后访问服务：
   - **安全默认值**：`docker-compose.yml` 默认将 `:4000` 和 `:3000` 绑定在 `127.0.0.1` 回环地址。如需从其他局域网设备访问，推荐前置 Nginx/Caddy/NAS 反向代理（并同步将 `MIMATE_GRAFANA_URL` 设为浏览器可访问的 Grafana 地址）；或在可信内网 `.env` 中显式设置 `MIMATE_BIND_IP=0.0.0.0`。
   - **MiMate 管理台**：`http://127.0.0.1:4000`（或你的反代地址）→ 在「账号」页直接**扫码或短信验证码免抓包登录小米账号**（带虚拟设备防顶号、加密入库并后台回补历史）；在「设置」和「HA 集成」页按需配置 Bark、Webhook、MQTT、API Token、夜间免打扰与 Tier 1 开关（保存即热生效，敏感凭据 AES-256-GCM 加密存库）；
   - **Grafana 看板**：`http://127.0.0.1:3000`（或你的反代地址）→ 开箱即看全部 11 张预置看板。

---

## 本地构建与 CLI / Build & CLI

```bash
make build
make test

# 只读查询（支持 --json，可对接脚本/Raycast/Alfred）
./bin/mimate status --json
./bin/mimate trips --limit 10 --json
./bin/mimate charges --json
./bin/mimate drain --days 30 --json
./bin/mimate maintenance --json
./bin/mimate chargers --json
./bin/mimate events --json
./bin/mimate health --json

# 运维与备份（默认要求配置读取成功，避免写入不完整备份）
./bin/mimate vault rotate
./bin/mimate export --out backup.json
./bin/mimate export --analytics-only --out analytics-summary.json
./bin/mimate import --in backup.json --dry-run --on-conflict error
./bin/mimate import --in backup.json --on-conflict skip

# 本地实车诊断工具
./bin/mimate probe vehicles
./bin/mimate probe snapshot
./bin/mimate probe charging-iids --non-zero
./bin/mimate probe charging-diff before.json after.json
./bin/mimate probe sleep-check --interval 15m --count 12
./bin/mimate probe photos --out-dir probe-photos
```

---

## MCP 接入 / Read-Only MCP Server (16 Tools)

本地 `stdio` 模式（默认只读且**绝不唤醒车辆**，支持 `MIMATE_URL` + `MIMATE_API_TOKEN` 远程查询，或直接传入只读数据库 `MIMATE_RO_DATABASE_URL`）：

```json
{
  "mcpServers": {
    "mimate": {
      "command": "/path/to/mimate",
      "args": ["mcp", "--stdio"],
      "env": {
        "MIMATE_URL": "http://127.0.0.1:4000",
        "MIMATE_API_TOKEN": "<readonly-token>"
      }
    }
  }
}
```

快速体验（使用内置 mock 数据）：

```bash
./bin/mimate mcp --stdio --mock
```

已注册 16 个只读 Tools：`list_vehicles`、`get_vehicle_status`、`query_trips`、`query_charges`、`get_efficiency_stats`、`get_parking_drain`、`get_footprint_summary`、`get_maintenance`、`list_home_chargers`、`get_ad_progress`、`get_daily_ad`、`get_vehicle_care`、`get_vehicle_configs`、`get_monthly_report`、`query_vehicle_events`、`get_system_health`。

---

## 文档 / Documentation

- [架构设计文档](docs/ARCHITECTURE.md)
- [开源致谢与净室声明](NOTICE)

## License

[MIT License](LICENSE)
