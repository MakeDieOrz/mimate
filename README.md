# MiMate

**MiMate** 是一个面向小米汽车（SU7 / YU7 等）车主的**净室（Clean-Room）开源、私有化、默认只读**车辆数据记录与分析平台。参考 **TeslaMate** 的极简架构哲学，使用 **Go 单二进制 + PostgreSQL + Grafana**，同时原生提供 **Home Assistant MQTT 自动发现**、**CLI (`--json`)** 与 **只读 MCP Server**。

*English: MiMate is an unofficial, clean-room, open-source, read-only-by-default self-hosted data logger for Xiaomi EVs inspired by TeslaMate. Built as a single Go binary with PostgreSQL, 10 provisioned Grafana dashboards, pure-Go MQTT 3.1.1 Home Assistant discovery, `--json` CLI, and a read-only MCP server.*

---

## 核心特性 / Highlights

- **三层 Opt-In 权限边界（默认 100% 物理只读）**：
  - **Tier 0（默认）**：完全只读遥测、行程、充电、保养、OTA、消息与零唤醒停车环视照片解密。
  - **Tier 1（按需显式开启，默认 `false`）**：支持 `MIMATE_ENABLE_CLIMATE_CONTROL=true`（座舱空调开关、温度钳制 `16.0–32.0°C`、除霜、极速冷热）与 `MIMATE_ENABLE_SENTRY_CONTROL=true`（哨兵模式开关），内置编译期白名单、冷却限流与审计日志。
  - **永久红线**：门锁、车窗、前后备箱、远程启动、鸣笛闪灯等物理安防与行车控制源码级永不实现；MCP 与 Grafana 永远只读。
- **休眠优先（Sleep-Safe First）**：解耦采集器状态机与全局调度器，防止频繁唤醒导致停车掉电；支持外部 `wake-hint` 触发口（如手机快捷指令连上车载蓝牙时调用）。
- **三源充电对账 & 峰谷分段积分**：支持家充桩电表读数、公共充电已完成实付订单与车端总账幂等对账，内置跨零点峰谷分时电价积分引擎。
- **数据库权限隔离**：PostgreSQL 分为 `vault`（AES-256-GCM 加密凭据）、`core`（业务数据）、`analytics`（版本化只读视图）三个 Schema；Grafana 使用独立只读角色 `mimate_grafana_ro`，仅能读取 `analytics.v_*` 视图。
- **零依赖纯 Go MQTT 3.1.1**：内置 TCP/TLS MQTT 客户端，自动发现并注册 25+ 传感器、二值传感器、GPS 追踪、OTA 更新实体与俯视停车图实体（无需额外消息中间件）。
- **10 张预置 Grafana 看板**：开箱即用，覆盖总览、行程与轨迹、三源充电、效率与智驾、电池趋势与胎压、哨兵 vs 自然静置掉电对比、省市足迹与系统健康。
- **零遥测（Zero Telemetry）**：不向任何开发者服务器发送数据。

---

## 快速开始 / Quick Start (Docker Compose)

> **当前版本**：`v0.3.0-dev`（架构、加密仓储、后台采集与双轨对账、10 张 Grafana 看板、纯 Go MQTT HA 自动发现、Opt-In Tier 1 控制守卫、CLI 与只读 MCP 已全部实现并通过单元测试。）

1. 准备环境变量与主密钥文件：

```bash
cp .env.example .env
mkdir -p secrets
# 生成 32 字节随机 AES-256 主密钥（key_id 为 k1）
printf 'k1:%s\n' "$(openssl rand -base64 32)" > secrets/master_key
chmod 600 .env secrets/master_key
# 编辑 .env 设置强密码、管理员密码及可选 MQTT_* / Tier 1 开关
```

2. 启动三容器（`postgres` 不映射宿主机端口，`mimate` 与 `grafana` 默认仅绑定 `127.0.0.1`）：

```bash
docker compose up -d --build
```

- **MiMate 管理台**：`http://127.0.0.1:4000`
- **Grafana 看板**：`http://127.0.0.1:3000`

3. 导入加密账号凭据并执行首次同步：

```bash
# 本地交互式短信登录生成 .env.probe（0600 权限，已 gitignore）
./bin/mimate probe login --sms
# 加密导入 PostgreSQL 并拉取车辆列表
docker compose exec -T mimate /mimate account import-env --env-file /path/to/.env.probe
```

---

## 本地构建与 CLI / Build & CLI

```bash
make build
make test

# 查看帮助与版本
./bin/mimate --help
./bin/mimate version

# 只读查询（支持 --json，可对接脚本/Raycast/Alfred）
./bin/mimate status --json
./bin/mimate trips --limit 10 --json
./bin/mimate charges --json
./bin/mimate drain --days 30 --json
./bin/mimate health --json

# 本地实车诊断工具
./bin/mimate probe vehicles
./bin/mimate probe snapshot
./bin/mimate probe sleep-check --interval 10m --count 6
./bin/mimate probe photos --out-dir probe-photos
```

---

## MCP 接入 / Read-Only MCP Server

本地 `stdio` 模式（零暴露端口，默认只读且**绝不唤醒车辆**）：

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

已注册 8 个只读 Tools：`list_vehicles`、`get_vehicle_status`、`query_trips`、`query_charges`、`get_efficiency_stats`、`get_parking_drain`、`get_footprint_summary`、`get_system_health`。

---

## 文档 / Documentation

- [架构设计文档](docs/ARCHITECTURE.md)
- [开源致谢与净室声明](NOTICE)

## License

[MIT License](LICENSE)
