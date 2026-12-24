# MiMate

**MiMate** 是面向小米汽车（SU7 / YU7 等）车主的开源、自托管行车与充电数据记录工具，采用 Go 单二进制 + PostgreSQL 16 + Grafana 架构，默认只读运行，不向任何第三方服务器上传数据。

*MiMate is an unofficial, self-hosted, read-only-by-default data logger and analytics dashboard for Xiaomi EVs (Go + PostgreSQL 16 + Grafana), with Home Assistant integration, Bark/Webhook alerts, CLI, and a 16-tool read-only MCP server.*

> 当前版本：`v1.0.0-rc.8`（预发布，双架构镜像 `linux/amd64` / `linux/arm64`：`ghcr.io/makedieorz/mimate:v1.0.0-rc.8` 与 `ghcr.io/makedieorz/mimate-grafana:v1.0.0-rc.8`）

---

## 权限边界

默认只读取车况、行程、充电、保养、OTA、消息和停车环视照片，不发送任何控制指令。

按需可以在管理台「设置」中单独开启以下三项（默认全为关闭）：

- **空调控制**（`MIMATE_ENABLE_CLIMATE_CONTROL`）：开关空调、设置温度（钳制 `16.0–32.0°C`）、除霜、极速冷热。
- **哨兵开关**（`MIMATE_ENABLE_SENTRY_CONTROL`）：开关哨兵模式。
- **交流充电控制**（`MIMATE_ENABLE_CHARGING_CONTROL`）：启停交流充电、调节电流上限（钳制 `6–32 A`）。

门锁、车窗、前后备箱、充电枪/充电口解锁、远程启动、鸣笛闪灯等操作不会实现。Grafana、只读 API Token 和 MCP 始终只有查询权限；外部唤醒提示接口 `POST /api/v1/vehicles/{id}/wake-hint` 必须使用独立的 `MIMATE_WAKE_TOKEN`（未配置时禁用，不复用只读 Token）。

---

## 主要功能

- **11 张双语 Grafana 看板（中文 / English）**：总览、行程记录、行程详情（轨迹、能耗构成、驾驶评分、车速/SOC 曲线）、充电与费用、充电详情（家充桩电表与超充订单对账、功率/电压/电流曲线）、能耗与智驾、电池与胎压、停车与掉电、足迹与事件、时间轴与 OTA、系统健康。
- **休眠保护**：静置停车自动转入休眠挂起；支持夜间免打扰时段（精确到分钟，不影响行车与充电）；默认每 5 分钟在非免打扰时段做一次兜底探测（设为 `0` 可关闭）；支持手机快捷指令等通过 `wake-hint` 提前唤醒。
- **充电对账与电价计算**：合并实时采集曲线与云端历史记录，自动关联家充桩电表读数和公共超充实付订单；支持跨零点峰谷分时电价和按年阶梯电价，以及识别附近超充站后一键建围栏、导入电价。
- **地址与足迹**：内置全国省市和主要区县离线匹配，可选启用 OpenStreetMap Nominatim 补充街道信息。
- **告警推送**：内置 Bark（iOS 推送，支持自建服务）和 HMAC-SHA256 Webhook，多通道并行发送、各自独立超时。
- **Home Assistant 接入**：支持 HACS 自定义仓库轮询接入（免 MQTT），也内置纯 Go MQTT 3.1.1 自动发现客户端。
- **安全与运维**：PostgreSQL 划分为 `vault`（AES-256-GCM 加密凭据）、`core`（业务数据）、`analytics`（只读视图）三个 Schema；Grafana 仅使用只读账号 `mimate_grafana_ro` 读取 `analytics.v_*`；支持 JSON 备份导入/导出和 `mimate vault rotate` 主密钥轮换。

---

## 部署指南

MiMate 包含三个容器：`postgres`（仅内网）、`mimate`（Go 后端与管理台，默认 `:4000`）、`grafana`（预置 11 张看板，默认 `:3000`）。

### 方式一：Docker Compose（命令行）

```bash
git clone https://github.com/MakeDieOrz/mimate.git
cd mimate
cp .env.example .env

# 生成 32 字节主密钥，填入 .env 的 MIMATE_MASTER_KEY
printf 'k1:%s\n' "$(openssl rand -base64 32)"
```

编辑 `.env`，至少填好以下 5 项：

- `POSTGRES_PASSWORD`
- `GRAFANA_DB_PASSWORD`
- `MIMATE_MASTER_KEY`（上面命令生成的 `k1:...`）
- `MIMATE_ADMIN_PASSWORD`
- `GRAFANA_ADMIN_PASSWORD`

启动服务：

```bash
docker compose pull
docker compose up -d
```

启动时 `mimate` 会自动执行数据库迁移，并幂等创建只读角色 `mimate_grafana_ro`。

### 方式二：NAS 图形界面部署（绿联 UGOS Pro / 群晖 / Portainer）

1. 在 Docker / Container Manager 中新建 Compose 项目，直接粘贴仓库的 [docker-compose.yml](docker-compose.yml)。
2. 无需额外挂载 `grafana/` 目录或 `init-roles.sh`，数据会保存在命名卷 `pgdata` 和 `grafana-data` 中。
3. 在项目环境变量里填入上述 5 个必填项（如果从局域网浏览器直接访问，同时参考下一节配置 `MIMATE_BIND_IP`、`MIMATE_GRAFANA_URL` 和 `MIMATE_ADMIN_URL`）。
4. 部署启动。

### 局域网访问与反向代理

出于安全考虑，`docker-compose.yml` 默认将 `4000` 和 `3000` 端口仅绑定在 `127.0.0.1`。需要从其他设备访问时，有两种做法：

**方案 A：内网直连（仅限可信家庭局域网）**

在 `.env` 中修改（以 NAS IP `192.168.1.10` 为例）：

```env
MIMATE_BIND_IP=0.0.0.0
MIMATE_GRAFANA_URL=http://192.168.1.10:3000
MIMATE_ADMIN_URL=http://192.168.1.10:4000
```

然后执行 `docker compose up -d` 使端口绑定和 Grafana 顶部「管理后台」链接生效。

**方案 B：Nginx / Caddy 反向代理（推荐）**

保持 `MIMATE_BIND_IP=127.0.0.1`，将域名反代到本机端口，并同步设置：

```env
MIMATE_GRAFANA_URL=https://grafana.example.com
MIMATE_ADMIN_URL=https://mimate.example.com
```

Caddy 示例：

```caddy
mimate.example.com {
    reverse_proxy 127.0.0.1:4000
}

grafana.example.com {
    reverse_proxy 127.0.0.1:3000
}
```

Nginx 示例（Grafana 需转发 WebSocket）：

```nginx
server {
    listen 443 ssl;
    server_name grafana.example.com;

    location / {
        proxy_pass http://127.0.0.1:3000;
        proxy_http_version 1.1;
        proxy_set_header Host $host;
        proxy_set_header Upgrade $http_upgrade;
        proxy_set_header Connection "upgrade";
    }
}
```

> `MIMATE_GRAFANA_URL` 也可以随时在管理台「设置」页热更新；`MIMATE_ADMIN_URL` 在 `grafana` 容器启动时注入全部 11 张预置看板的顶部导航栏，修改后重启 `grafana` 容器即可。

### 环境变量一览

| 变量名 | 必填 | 默认值 | 说明 |
| --- | --- | --- | --- |
| `POSTGRES_PASSWORD` | 是 | - | PostgreSQL 管理员密码（仅容器内网使用） |
| `GRAFANA_DB_PASSWORD` | 是 | - | 只读角色 `mimate_grafana_ro` 密码 |
| `MIMATE_MASTER_KEY` | 是 | - | 凭据加密主密钥，格式 `k1:<32字节base64>` |
| `MIMATE_ADMIN_PASSWORD` | 是 | - | MiMate 管理台登录密码 |
| `GRAFANA_ADMIN_PASSWORD` | 是 | - | Grafana 登录密码 |
| `MIMATE_ADMIN_USER` | 否 | `admin` | MiMate 管理台用户名 |
| `GRAFANA_ADMIN_USER` | 否 | `admin` | Grafana 用户名 |
| `MIMATE_BIND_IP` | 否 | `127.0.0.1` | 宿主机监听地址，内网直连可设为 `0.0.0.0` |
| `MIMATE_PORT` / `GRAFANA_PORT` | 否 | `4000` / `3000` | 宿主机映射端口 |
| `MIMATE_GRAFANA_URL` | 否 | `http://127.0.0.1:3000` | 管理台跳转 Grafana 的浏览器地址 |
| `MIMATE_ADMIN_URL` | 否 | `http://127.0.0.1:4000` | Grafana 跳转管理台的浏览器地址 |
| `TZ` | 否 | `Asia/Shanghai` | 时区 |
| `MIMATE_API_TOKEN` | 否 | 空 | 只读 API Bearer Token（推荐在管理台一键生成并热生效） |
| `MIMATE_WAKE_TOKEN` | 否 | 空 | `wake-hint` 专用令牌（推荐在管理台一键生成并热生效） |
| `MIMATE_ENABLE_HTTP_MCP` | 否 | `false` | 是否开启 `POST /mcp` Streamable HTTP 接口 |

Bark、Webhook、MQTT、夜间免打扰、休眠探测间隔、三项可选控制开关等均直接在管理台「设置」中配置，加密存入 PostgreSQL，保存即生效。

---

## 首次配置

1. 打开管理台（如 `http://127.0.0.1:4000`）登录后，进入「账号」页绑定小米账号：
   - **推荐**：使用副号/共享账号登录，避免影响主力手机。
   - **使用主号**：扫码或短信登录时填写一个固定不与手机冲突的 `deviceId`（或使用已抓包的虚拟设备标识），防止互相顶号。
2. 登录成功后会自动触发一次历史数据回补，同步行程、轨迹、充电记录、家充桩会话、超充订单、智驾和保养数据。
3. 进入「围栏与电价」页添加家充或常用超充站围栏与峰谷/年阶梯电价，点击顶部「重算围栏与电费」即可回填历史费用。
4. 进入「设置」页按需配置：
   - 夜间免打扰时段（如 `00:00-06:00`）与休眠兜底探测间隔（默认 `5` 分钟，设 `0` 则完全等待云端或外部唤醒）；
   - Bark URL / Icon 或 HMAC Webhook；
   - `Grafana` 地址（用于右上角快捷跳转）。
5. 点击右上角 **Grafana ↗** 进入看板；Grafana 顶部导航栏也包含 **管理后台**、**EN / 中文** 切换和 **GitHub** 链接。

---

## Home Assistant 集成

### 方式一：HACS 轮询集成（推荐，无需 MQTT）

1. 在管理台「HA 集成」页一键生成只读 `API Token`。
2. 打开 Home Assistant → HACS → 自定义存储库，添加 `https://github.com/MakeDieOrz/mimate`，类别选择 **Integration**。
3. 安装 **MiMate** 并重启 Home Assistant。
4. 在「设置 → 设备与服务 → 添加集成」中搜索 **MiMate**，填入 MiMate 地址（如 `http://192.168.1.10:4000`）和刚刚生成的 `API Token`。

多实例部署时实体 ID 自动带实例命名空间，不会互相覆盖。

### 方式二：MQTT 自动发现

在管理台「设置」页填入 Broker 地址、端口、账号密码并启用，重启前即自动建立连接并发布 Home Assistant MQTT Discovery 消息。启动时若 Broker 暂不可用，后台会自动退避重连。

---

## CLI 与 MCP

### 本地构建与 CLI

```bash
make build
make test

# 只读查询（支持 --json）
./bin/mimate status --json
./bin/mimate trips --limit 10 --json
./bin/mimate charges --json
./bin/mimate drain --days 30 --json
./bin/mimate maintenance --json
./bin/mimate chargers --json
./bin/mimate events --json
./bin/mimate health --json

# 诊断工具
./bin/mimate probe vehicles
./bin/mimate probe snapshot
./bin/mimate probe charging-iids --non-zero
./bin/mimate probe charging-diff before.json after.json
./bin/mimate probe sleep-check --interval 15m --count 12
./bin/mimate probe photos --out-dir probe-photos
```

### MCP Server（16 个只读工具）

远程 HTTP 模式（推荐，不暴露数据库）：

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

也可以直接传入 `MIMATE_RO_DATABASE_URL` 连接只读数据库角色；无后端时加 `--mock` 可用示例数据调试。

已提供 16 个工具：`list_vehicles`、`get_vehicle_status`、`query_trips`、`query_charges`、`get_efficiency_stats`、`get_parking_drain`、`get_footprint_summary`、`get_maintenance`、`list_home_chargers`、`get_ad_progress`、`get_daily_ad`、`get_vehicle_care`、`get_vehicle_configs`、`get_monthly_report`、`query_vehicle_events`、`get_system_health`。

---

## 日常运维

### 升级版本

```bash
docker compose pull
docker compose up -d
```

数据库迁移会自动幂等执行，Grafana 预置看板位于 `/etc/grafana/dashboards`（不在数据卷内），会随镜像更新自动刷新。

### 配置备份与恢复

默认导出会校验围栏和电价等配置是否读取完整，避免生成残缺备份：

```bash
# 完整导出（含围栏、电价、年阶梯与分析摘要）
./bin/mimate export --out backup.json

# 仅导出分析摘要（适用于只提供只读连接的场景）
./bin/mimate export --analytics-only --out analytics-summary.json

# 先预检差异再导入
./bin/mimate import --in backup.json --dry-run --on-conflict error
./bin/mimate import --in backup.json --on-conflict skip
```

### 主密钥轮换

当需要更换 `MIMATE_MASTER_KEY` 时：

1. 生成新密钥 `k2:...`，把 `MIMATE_MASTER_KEY` 设为 `k2:<新密钥>,k1:<旧密钥>`（新密钥放最前面）。
2. 执行 `./bin/mimate vault rotate`（事务内加行锁重加密）。
3. 验证账号读取正常后，再移除旧的 `k1:...`。

---

## 常见问题

**为什么当天的行程或充电没有马上出现？**
先到管理台「运行日志」和 Grafana「10 · 系统健康」确认采集状态。如果车辆之前处于 `Suspended`（休眠挂起）且兜底探测间隔被改成了 `0`，实时采集不会主动唤醒车辆；可将「设置」中的休眠兜底探测间隔设为 `5` 分钟（`v1.0.0-rc.4` 起默认值），或在「账号/车辆」页面点「立即同步」。

**为什么某些历史行程没有车速曲线、某些充电记录没有功率曲线？**
小米云端历史接口只返回行程摘要和稀疏轨迹点，不包含秒级车速或充电功率。实时采集开启期间经过的行程与充电记录会自动保存实时曲线（并自动合并进云端记录）。

**小米 App 登录提示其他设备登录被挤下线？**
建议使用共享账号绑定 MiMate；如果必须用主号，请在登录表单里填写一个固定的 `deviceId`，避免每次重新登录都注册冲突设备。

**Grafana 顶部「管理后台」打开后跳到了 `127.0.0.1:4000`？**
请在 `docker-compose.yml` 或 `.env` 中设置 `MIMATE_ADMIN_URL` 为浏览器实际访问管理台的地址（如 `http://192.168.1.10:4000` 或反代域名），并重启 `grafana` 容器。

---

## 参考文档与协议

- [架构说明](docs/ARCHITECTURE.md)
- [开源致谢](NOTICE)
- [MIT License](LICENSE)
