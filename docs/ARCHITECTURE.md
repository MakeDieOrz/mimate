# MiMate 架构设计文档（v0.11 Clean-Room）

> **三大核心原则**：**默认只读（Read-Only First）** · **休眠优先（Sleep-Safe First）** · **数据自主（Data Sovereignty）**

---

## 1. 整体架构（三容器极简编排）

MiMate 采用与 TeslaMate 同源的极简架构，不引入 Redis、InfluxDB、TimescaleDB、独立前端构建链或消息队列。核心由 3 个容器构成，外部 MQTT Broker 与 Home Assistant 为按需接入的可选组件；所有可选运行参数均存储在 PostgreSQL（`core.app_settings` 与 AES-256-GCM 加密的 `vault.app_secrets`），由管理台「系统设置」支持零重启热生效（`mimate vault rotate` 会一并轮换 `vault.app_secrets`）。

```text
                        ┌──────────────────────────────────┐
                        │       Xiaomi Cloud Services      │
                        │ Auth │ Telemetry │ Cloud History │
                        └────────────────▲─────────────────┘
                                         │ HTTPS (TLS Strict, No Redirect)
┌────────────────────────────────────────┼─────────────────────────────────────────┐
│                       mimate (Go Single Binary, non-root)                        │
│                                                                                  │
│  ┌──────────────────┐   ┌───────────────────────────────┐   ┌─────────────────┐  │
│  │ internal/vault   │◄──│ internal/provider/xiaomi      │   │ internal/geo    │  │
│  │ AES-256-GCM +    │   │ Auth / Telemetry / History /  │   │ GCJ-02 <->      │  │
│  │ KeyID Rotation + │   │ Photos / Opt-In Control Guard │   │ WGS-84 + Fence  │  │
│  │ Per-Acct Mutex   │   └───────────────┬───────────────┘   └────────┬────────┘  │
│  └──────────────────┘                   ▼                            │           │
│                         ┌───────────────────────────────┐            │           │
│                         │ internal/engine + collector   │◄───────────┘           │
│                         │ Global Sleep-Safe Scheduler + │                        │
│                         │ Decoupled FSM + Reconciler    │                        │
│                         └───────────────┬───────────────┘                        │
│                                         ▼                                        │
│                         ┌───────────────────────────────┐                        │
│                         │ internal/billing              │                        │
│                         │ Piecewise TOU Tariff Integral │                        │
│                         └───────────────┬───────────────┘                        │
│                                         ▼                                        │
│    ┌────────────────────────────────────┼──────────────────────────────────┐     │
│    │ internal/storage (RW: vault+core)  │ internal/query (RO: analytics.*) │     │
│    └────────────────┬───────────────────┴──────────┬───────────────────────┘     │
│                     │                              ├──► internal/web (:4000 HTMX)│
│                     │                              ├──► CLI (--json)             │
│                     │                              └──► internal/mcp (stdio/HTTP)│
│                     │                                                            │
│                     └──► internal/publisher (Pure-Go MQTT 3.1.1 / Webhook)       │
└─────────────────────┼────────────────────────────────────────────────────────────┘
                      ▼
         ┌────────────────────────────────────────┐
         │ PostgreSQL 16 (Internal Network Only)  │
         │  vault.*      (Encrypted Credentials)  │
         │  core.*       (Operational & Raw Data) │
         │  analytics.*  (Versioned RO Views)     │
         └────────────────────▲───────────────────┘
                              │ SELECT ON analytics.* ONLY (mimate_grafana_ro)
         ┌────────────────────┴───────────────────┐
         │ Grafana 11 (:3000, 10 Provisioned JSON)│
         └────────────────────────────────────────┘
```

### 包结构

| 包 | 职责 |
| :--- | :--- |
| `cmd/mimate` | 单二进制入口分发：`serve` / `account` / `vault` / `export` / `import` / `sync` / `probe` / `mcp` / CLI (`status`, `trips`, `charges`, `drain`, `maintenance`, `chargers`, `events`, `health`, `version`) |
| `internal/provider` + `internal/provider/xiaomi` | 协议隔离层（认证、实时遥测、云端历史与生态、停车照片校验解密、Opt-In Tier 1 控制守卫）；上游变动原则上仅修改此层 |
| `internal/vault` | 主密钥环（`key_id:base64`）、AES-256-GCM 加解密、密钥轮换、单账号续签互斥锁 |
| `internal/engine` | 解耦的采集器 FSM、全局 Sleep-Safe 调度器（所有轮询/回补任务统一准入） |
| `internal/collector` | 后台守护进程、single-flight Token 续签、状态区间与哨兵停车耗电累计、双轨历史对账 |
| `internal/geo` | `GCJ-02` ↔ `WGS-84` 纠偏、Haversine 距离、圆形/多边形地理围栏最精确匹配与离线中国省市区行政区划匹配 |
| `internal/billing` | 跨零点峰谷平尖分时电价分段积分与多优先级电量结算 |
| `internal/storage` | PostgreSQL 连接池、嵌入 SQL 迁移执行器、AES-256-GCM 凭据仓储与三源充电对账 |
| `internal/query` | 统一只读查询层，严格仅读 `analytics.*` 稳定视图，供 Web API / CLI / MCP 复用 |
| `internal/publisher` | 零依赖纯 Go MQTT 3.1.1 客户端、HA 自动发现桥接（含 `account_auth_ok`）、原生 Bark iOS 推送、HMAC-SHA256 Webhook 与 `MultiPublisher` 多通道分发 |
| `internal/web` | 极简 `net/http` + `html/template` + HTMX 管理台、会话/CSRF 防护、Bearer API、`wake-hint` |
| `internal/mcp` | 纯标准库 JSON-RPC 2.0 MCP Server（`stdio` + 可选 Streamable HTTP `/mcp`） |

---

## 2. 安全设计（强制基线）

1. **三层 Opt-In 权限边界（默认物理只读 + 按需开启舒适与哨兵）**：
   - **Tier 0（默认）**：100% 物理只读，除登录建连虚拟设备登记外不发起任何写请求；
   - **Tier 1（Opt-In 舒适与哨兵开关，默认全关）**：
     - `MIMATE_ENABLE_CLIMATE_CONTROL=true`：仅允许编译期硬编码的座舱空调舒适控制白名单（空调开关、目标温度钳制 `16.0–32.0°C` / `0.5` 步进、极速制热、极速制冷、除霜）；
     - `MIMATE_ENABLE_SENTRY_CONTROL=true`：仅允许哨兵模式开关；
     - `MIMATE_ENABLE_CHARGING_CONTROL=true`：仅允许交流充电启停与充电电流限流钳制（`6–32 A`）；
     - 均附带单车冷却限流、自动 `WakeHint` 通知与 `core.sync_runs` 完整审计日志；
   - **Tier 2（规划中，独立可选模块）**：`MIMATE_ENABLE_SENTRY_CAMERA=true`（哨兵实时视频流需独立可选媒体模块与端到端加密验证，不污染核心 3 容器）；
   - **永久红线**：门锁、车窗、前后备箱、充电枪/口解锁、远程启动、鸣笛闪灯、推送 Token 篡改及消息已读标记修改源码级永久禁止；MCP Server、Grafana 与默认 `readonly` API Token 永远只读。
2. **免抓包虚拟设备登录（大号与共享小号通用）**：
   - 登录建会话时自动生成独立设备标识与虚拟 UUID，完成虚拟设备登记，全程免抓包且不顶掉手机端会话；
   - 长期部署仍推荐在官方 App 将车辆授权给独立注册的小号，物理隔离主力账号与家庭 IoT 设备。
3. **三 Schema 数据库权限隔离**：
   - `vault`：账号元数据、AES-256-GCM 密文凭据（含 `key_id` 与 AAD 绑定）、API Token SHA-256 哈希；
   - `core`：车辆、原始采样、行程、充电、家充桩、公共订单、保养、智驾快照、事件、停车照片元数据、围栏、电价、同步游标与运行日志；
   - `analytics`：版本化稳定只读视图；
   - `mimate_grafana_ro` 角色仅授予 `analytics` Schema 的 `USAGE` 与视图 `SELECT`，**无权访问 `vault` 与 `core`**。
4. **传输、域名与路径白名单加固**：
   - 启用系统默认 TLS 校验，禁止 `InsecureSkipVerify: true`；
   - 禁止 HTTP 3xx 自动跳转；对上游业务域实行**精确域名与只读路径白名单**，严格拒绝商城下单、支付与购物车等非只读路径；
   - 停车位环视照片下载仅允许官方 HTTPS 对象存储域，强制校验密文与明文 SHA-256 哈希及文件头，**密钥与临时签名链接永不入库**。
5. **容器与接口安全**：
   - 非 root (`10001:10001`)、`read_only: true`、`cap_drop: [ALL]`、`no-new-privileges:true`、`tmpfs: [/tmp]`；
   - PostgreSQL 不映射宿主机端口；Web 与 Grafana 默认仅绑定 `127.0.0.1`；
   - 管理台采用 `HttpOnly` + `SameSite=Lax` 会话 Cookie + CSRF Token 防护；
   - `/api/v1/*` 与 `/mcp` 强制 `Authorization: Bearer <token>`（按 `readonly` / `wake_hint` 最小 Scope 校验）；
   - 日志脱敏、零遥测，不向任何开发者服务器发送请求。

---

## 3. 解耦 Sleep-Safe FSM 与防死锁唤醒机制

将「车辆推断活动态（`VehicleActivity`）」与「采集器调度态（`CollectorState`）」解耦：

- `VehicleActivity`: `Unknown` / `Parked` / `Driving` / `Charging`
- `CollectorState`: `Unknown` / `Idle` / `Driving` / `Charging` / `SleepPending` / `Suspended` / `Offline` / `AuthExpired` / `RateLimited`

> `Suspended` 仅代表 **MiMate 暂停主动查询车端**，不代表已确认车辆进入深度休眠。

| CollectorState | 默认策略 |
| :--- | :--- |
| `Driving` | 15s 采样（轨迹、速度、SOC、温度、档位） |
| `Charging` | 45s 采样（SOC、续航、充电状态） |
| `Idle` | 60s 观察（连续静置超过阈值进入 `SleepPending`） |
| `SleepPending` | 暂停主动采样（默认留出休眠窗口） |
| `Suspended` | **停止主动轮询车端**，仅允许低频安全巡检（可配置）或外部唤醒 |
| `Offline` | 指数退避重试 |
| `AuthExpired` | **立即熔断**，仅允许单次凭据续签或等待人工重新授权 |
| `RateLimited` | 指数退避，尊重上游限流 |

三条防死锁唤醒恢复路径：
1. **外部无唤醒触发口（首选）**：`POST /api/v1/vehicles/{id}/wake-hint`（`wake_hint` Scope Token），可由手机快捷指令或 Home Assistant 在连上车载蓝牙时调用。
2. **可配置保底低频巡检与免打扰时段**：支持夜间静默时段完全 `Suspended`。
3. **云端历史账单事后补录**：即使错过实时采样，官方行程/充电记录对账仍可无损补回。

---

## 4. 双轨对账与三源充电峰谷计费

三类数据来源（`source`）：
- `telemetry`：MiMate 实时采集原始样本；
- `cloud_history`：官方云端历史行程、充电账单、家充桩电表与公共订单；
- `manual`：用户手动补录数据（如外充实付金额）。

每条核心记录保留 `source`、`external_id`（幂等去重键）、`observed_at`、`received_at`、`reconciled_at`、`quality`。

跨越多个电价时段（谷 / 平 / 峰 / 尖，含跨零点时段）时，**按时间切片逐段积分**，并按以下 4 级优先级结算：
1. **实付订单 / 家充桩电表（最高权威）**：公共充电已完成订单（过滤取消/零度订单）直接取实付金额与电量；家充桩电表采用 4 位小数读数，并区分**挂枪窗口**与**实际通电分钟数**，严禁按挂枪窗口均摊。
2. **官方车端充电总账**：覆盖全部 AC/DC 充电，同时记录输入电量与电池净充入电量用于估算损耗率。
3. **实时采样功率积分**。
4. **SOC 变化 × 电池额定容量（兜底估算）**。

---

## 5. 单二进制入口与 MCP 安全护栏

| 入口 | 用法 | 权限与休眠护栏 |
| :--- | :--- | :--- |
| `mimate serve` | 后台采集守护进程 + HTMX 管理台 + 只读 API + 可选 `/mcp` / MQTT | API 只读；Opt-In Tier 1 控制仅经独立守卫暴露给 MQTT |
| `mimate account import-env` | 加密导入账号凭据与车辆至 PostgreSQL | AES-256-GCM + AAD 绑定，不落明文 |
| `mimate sync --once / --backfill / --recalculate` | 云端历史对账、多月回补或离线围栏/省市/分时电费重算 | 幂等写入 `core.*` |
| `mimate vault rotate` | 使用活跃主密钥事务级轮换重加密 `vault.account_credentials` | 仅读写本地数据库 |
| `mimate export --out / --mock` | 导出零凭据可移植 JSON 数据包（车辆、围栏、电价、行程、充电、保养、家充桩、智驾与事件） | **Zero-Secret** |
| `mimate import --in / --dry-run` | 从 JSON 备份幂等恢复电价方案、分时时段与圆形地理围栏 | 仅读写配置表 |
| `mimate probe ...` | 本地诊断与协议检查工具（含 `charging-iids` 与离线 `charging-diff`） | 100% 只读 |
| `mimate status/trips/charges/drain/maintenance/chargers/events/health --json` | 本地/远程只读 CLI | 仅读 `analytics.*` 或 `/api/v1/*` |
| `mimate mcp --stdio` / `/mcp` | 只读 MCP Server（12 个 Tools） | **Zero-Wake** + **Zero-Secret** |

---

## 6. MQTT Home Assistant 自动发现

- 内置零依赖纯 Go MQTT 3.1.1 客户端（支持 TCP/TLS 1.2+、LWT、账密鉴权），不配置 `MQTT_BROKER` 时完全禁用；
- **Tier 0 默认模式**：单向 `Publish`（绝不 `Subscribe`），发布 25+ 遥测/保养/车联网/家充桩/哨兵计数传感器、4 个二值传感器、GPS `device_tracker`、只读 OTA `update` 与零唤醒俯视停车图 `image` 实体；
- **Tier 1 可选模式**：
  - `MIMATE_ENABLE_CLIMATE_CONTROL=true`：注册 HA `climate` 实体与除霜/极速冷热开关；
  - `MIMATE_ENABLE_SENTRY_CONTROL=true`：注册 HA 哨兵模式开关；
  - **严禁注册 `lock`、`cover`、远程启动等任何物理安防与行车控制实体**；
- 建议在 Mosquitto / EMQX 中为 MiMate 配置独立账号 ACL 遵循最小权限原则。

---

## 7. 预置 10 张 Grafana 看板（仅查询 `analytics.v_*`）

1. `01 · Overview` — SOC、动态/CLTC 双续航、里程、内外温、车位与哨兵状态、保养耗材与家充桩
2. `02 · Drives` — 行程汇总、每日里程、能耗与智驾里程
3. `03 · Trip Detail` — WGS-84 轨迹地图、速度与 SOC 曲线
4. `04 · Charging` — 三源对账充电次数、电量、实付费用与来源优先级分布
5. `05 · Charging Detail` — 功率/SOC/电压/电流曲线与 TOU 费用拆分
6. `06 · Efficiency & AD` — 月度百公里电耗与智驾累计快照
7. `07 · Battery & Tires` — 表显满电估算趋势（显式声明非官方 BMS SOH）与四轮胎压
8. `08 · Parking & Drain` — 停车时长、休眠占比，**严格对比「哨兵开启耗电」与「自然静置掉电」**
9. `09 · Footprint & Events` — 省市足迹地图、常访城市与车辆/OTA 事件流
10. `10 · System Health` — API 成功率、限流、同步延迟与健康度

---

## 8. 迭代路线图

- **v0.1–v0.3（已完成）**：净室架构、三 Schema 数据库与稳定视图、加密仓储、Sleep-Safe 后台采集与三源充电对账引擎、停车环视照片校验解密、Opt-In Tier 1 空调/哨兵守卫、纯 Go MQTT 3.1.1 HA 自动发现桥接、10 张预置 Grafana 看板、CLI `--json` 与只读 MCP Server。
- **v0.4（已完成）**：多月历史回补（`sync --backfill`）、HA MQTT 云端扩展与零唤醒俯视停车图推送、`probe charging-iids` 实时充电属性探测、Session + CSRF 管理台围栏/电价/实付补录 CRUD。
- **v0.5（已完成）**：离线中国省市区行政区划匹配（覆盖全部 34 个省级行政区）、行程/停车/充电自动围栏归类与跨零点峰谷电价重算（`sync --recalculate` 与管理台一键重算）、HMAC-SHA256 Webhook 告警事件接线（`auth_expired` / `ota_update` / `maintenance_due` / `sentry_event` 去重），以及扩展至 12 个只读零唤醒 MCP Tools 与对应 REST API / CLI 命令。
- **v0.6（已完成）**：零依赖原生 Bark iOS 推送（默认对 `auth_expired` / `sentry_event` 启用 `timeSensitive`）与 `MultiPublisher` 多通道并行分发、HA MQTT `account_auth_ok` 鉴权状态二值传感器、主密钥轮换（`mimate vault rotate`）、零凭据 JSON 导出（`mimate export`）、离线 `probe charging-diff` 对比工具以及管理台一键测试告警按钮。
- **v0.7（已完成）**：夜间免打扰环境变量配置（`MIMATE_QUIET_HOURS` 等，静置停车态立即挂起且不影响行车/充电）、实时充电采样落库与启停通知通道（`core.charging_samples`）、管理台账号健康视图与单车容量/启停配置、幂等配置恢复（`mimate import --in --dry-run`），以及扩充至全国完整 341 项地级行政区的离线足迹数据库。
- **v0.8（已完成）**：接入实车验证的 13 项只读实时充电遥测属性（功率、电压、电流、本次充入电量、剩余时间、补能速率、目标上限、电流上限与插枪状态）及对应 HA MQTT 传感器；新增默认关闭的 Tier 1 Opt-In 充电控制守卫（`MIMATE_ENABLE_CHARGING_CONTROL=false`，仅允许交流充电启停与 `6–32 A` 限流；充电枪/口解锁永久禁止）。
- **v0.9（当前已完成）**：零 `git clone` / 零 `.sh` / 零 SSH 单 Compose 部署方案——启动时自动幂等创建并授权 `mimate_grafana_ro` 只读数据库角色、预烘培双架构 Grafana 镜像（`ghcr.io/makedieorz/mimate-grafana`）、以及管理台 CSRF 保护的网页免抓包短信登录与凭据直导。
- **v0.9.x+**：独立可选 Tier 2 哨兵实时摄像头模块（需完成端到端加密合规验证与自动超时断开保护）。
- **v1.0**：冻结 `analytics` 视图 v1 契约与正式版发布。
