# MiMate × Home Assistant 集成指南

MiMate 提供**两种零重复请求、不唤醒车辆**的 Home Assistant 集成方式，**不需要**再额外安装直连小米云端的第三方插件（避免双采集器并发请求小米 API 触发风控或影响休眠）。

## 方式对比

| 维度 | 方案 A：MQTT 自动发现（推荐） | 方案 B：免 MQTT 轻量 HACS 插件 |
| --- | --- | --- |
| 是否需要安装插件 | **无需安装任何插件** | 需要复制 `custom_components/mimate` |
| 依赖组件 | Home Assistant 内置 MQTT + Mosquitto | 无需 MQTT，仅需 `MIMATE_API_TOKEN` |
| 数据更新方式 | 推送级实时更新 + LWT 离线状态 | 本地轮询 MiMate `/api/v1/*`（≥ 30s） |
| 泊车俯视图 / OTA 实体 | ✅ 自动注册 | ❌ 仅状态/传感器/定位 |
| 可选 Tier 1 控车（空调/哨兵/充电电流） | ✅ 按需在后台勾选开启 | ❌ 纯只读 |

---

## 方案 A：MQTT 自动发现（推荐）

1. 在 Home Assistant 中启用 Mosquitto Broker 与 MQTT 集成。
2. 打开 MiMate 管理台 → **「系统设置」** → **「Home Assistant MQTT & Tier 1 可选控制开关」**，填写 Broker 地址（如 `tcp://192.168.1.10:1883`）、用户名与密码。
3. 点击 **「保存并热生效」**。几秒内 Home Assistant「设备与服务 → MQTT」就会自动出现你的车辆设备及 35+ 实体（包括电量、续航、胎压、车位、泊车俯视图、今日/本月智驾里程、下次服务提醒倒计时等）。
4. 复制 MiMate 管理台 **「HA 集成」** 标签页中已为你自动填入车辆 ID 的 Lovelace YAML，或参考 [`lovelace-dashboard.yaml`](lovelace-dashboard.yaml)。

> 安全红线：物理安全控制（门锁、前后备箱、车窗、充电枪解锁、远程启动）已在 MiMate 源码层永久禁止，即使开启 Tier 1 控制也仅限空调、哨兵、交流充电启停与电流上限调节。

---

## 方式 B：免 MQTT 只读 HACS 集成（推荐免 Broker 部署）

如果你没有运行 MQTT Broker：

1. **通过 HACS 自定义存储库安装（推荐）**：
   - 打开 Home Assistant → **HACS** → 右上角 `⋮` → **自定义存储库**
   - 存储库填 `https://github.com/MakeDieOrz/mimate`，类别选择 **集成（Integration）**，点击添加
   - 搜索 **MiMate** → **下载** → **重启 Home Assistant**
2. **手动安装（备选）**：将仓库根目录的 `custom_components/mimate` 整个文件夹复制到 `/config/custom_components/mimate/` 后重启 Home Assistant。
3. 在「设置 → 设备与服务 → 添加集成」搜索 **MiMate**，填入：
   - **MiMate 访问地址**：例如 `http://192.168.1.10:4000`
   - **API Token**：在 MiMate 管理台「HA 集成」页点击「生成随机 API Token」（即时热生效，无需改 `docker-compose.yml`）
   - **轮询间隔**：默认 60 秒（最小 30 秒，只读本地数据库缓存，**绝不唤醒车辆**）

---

## 自动化蓝图（Blueprints）

将 `blueprints/` 目录下的 YAML 复制到 HA 的 `/config/blueprints/automation/mimate/`（或在 HA 界面直接导入 Raw URL）：

- [`blueprints/mimate_valley_charging.yaml`](blueprints/mimate_valley_charging.yaml)：家充谷电时段自动启停交流充电（需在 MiMate 开启「允许交流充电启停/调流」）。
- [`blueprints/mimate_arrival_departure.yaml`](blueprints/mimate_arrival_departure.yaml)：车辆抵家/离家、充电完成或胎压异常时联动 HA 通知或其他智能家居设备。
