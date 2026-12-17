# vw-backup-fnos

飞牛 fnOS 应用：把 Vaultwarden 密码库加密备份，带图形界面。

不做多余的事：不安装任何新依赖，复用 NAS 上已有的 docker / openssl / python3 / tar（完整版另加已有 rclone）。

## 两个版本

| 版本 | appname | 内容 |
|---|---|---|
| 完整版 | `vwbackup` | 备份到 Cloudflare R2（rclone）+ 可选本地目录 |
| **Lite 版** | `vwbackup-lite` | **纯本地备份**。用 `-tags lite` 编译，源码级剔除全部 Cloudflare / rclone / 云端逻辑，不含任何网络上传代码 |

Lite 版不是把云端功能关掉，而是编译时这些代码根本不进二进制（两套 `cloud_on.go` / `cloud_off.go`、两份界面 `index.html` / `index_lite.html`，靠 Go build tag 选择）。

## 功能

- 一致性快照：调用 Vaultwarden 内置 `/vaultwarden backup`（SQLite 在线备份 API）
- 加密打包：tar.gz → AES-256-CBC（PBKDF2 20 万次）
- **定时备份**：每天 / 每周 / 每月，时间可设；改完点保存即生效
- **漏跑补偿**：到点关机/休眠/重启错过后，当天再次运行会补跑一次；当天已跑过则不重复
- **失败通知（完整版可选）**：填 Bark URL，备份失败时推送；留空不通知
- **备份密码**：界面上可直接设置/查看（至少 8 位）；修改只影响之后新建的备份
- **保留份数**：本地、云端各按「份数」设置（不再按天）
- **本地目录可配置**：除 R2 外还写一份到指定目录（例如 `/vol1/1000/backup/vw`），方便飞牛自带备份再备到百度网盘
- 图形界面：状态灯、备份清单、恢复演练、配置、日志；手机端自适应
- 运行日志可一键清空（只清日志，不影响备份文件）
- 入口：走飞牛统一网关（Unix Socket，不开端口）

## 环境要求（已在目标 NAS 验证）

| 依赖 | 版本 | 用途 |
|---|---|---|
| docker | 28.5.2 | `docker exec` / `docker cp` |
| openssl | 3.0.19 | 加密 |
| python3 | 3.11.2 | 校验快照（sqlite3 模块） |
| tar | 1.34 | 打包（Go 标准库实现，可不依赖） |
| rclone | v3.67.8 | 上传 R2（**仅完整版需要；Lite 版不需要**） |

不需要：sqlite3、go、node、Python 第三方包。

## 安装

### 1. 下载 FPK

GitHub Releases 里有两个包（每次打 tag 自动构建）：

- `vwbackup.fpk` — 完整版
- `vwbackup-lite.fpk` — Lite 纯本地版

或从 Actions 的 artifact 取。

下载后建议校验：

```bash
sha256sum -c SHA256SUMS
```

### 2. 安装

应用中心 → 右上角「手动安装」→ 选对应 `.fpk`；或：

```bash
appcenter-cli install-fpk vwbackup.fpk        # 完整版
appcenter-cli install-fpk vwbackup-lite.fpk   # Lite 版
```

两个 appname 不同，可同时装（一般装一个就行）。

### 3. 从源码自己打包（可选）

NAS 上已有 `fnpack`：

```bash
git clone https://github.com/cczhao12/vw-backup-fnos.git
cd vw-backup-fnos
fnpack build          # 产出 vwbackup.fpk（完整版用仓库根目录）
```

Lite 版需要改 appname 后打包（CI 里就是这么做的，见 `.github/workflows/build-fpk.yml`）。

## 数据与文件位置

应用以 `root` 运行，`TRIM_PKGVAR` 为应用自己的数据目录：

| 文件 | 完整版 | Lite 版 | 说明 |
|---|---|---|---|
| 配置 | `/var/apps/vwbackup/var/config.json` | `/var/apps/vwbackup-lite/var/config.json` | 界面保存的配置 |
| 加密口令 | `/var/apps/vwbackup/var/.backup-pass` | `/var/apps/vwbackup-lite/var/.backup-pass` | 权限 0600 |
| 默认本地备份 | `/var/apps/vwbackup/var/backups/` | 同左 | 配了「本地备份目录」则写到该目录 |
| 活动日志 | `/var/apps/vwbackup/var/activity.log` | 同左 | 界面「日志」与此相同 |
| 服务日志 | `/var/apps/vwbackup/var/service.log` | 同左 | 进程标准输出（启动失败时看这里） |
| rclone 私有配置 | `/var/apps/vwbackup/var/rclone.conf` | — | 应用自己生成，**不改** `/root/.config/rclone` |
| 网关 socket | `/var/apps/vwbackup/target/vwbackup.sock` | `/var/apps/vwbackup-lite/target/vwbackup.sock` | 供飞牛统一网关转发 |

命令行查看加密口令（**不要把它和备份包放在一起**）：

```bash
cat /var/apps/vwbackup/var/.backup-pass            # 完整版
cat /var/apps/vwbackup-lite/var/.backup-pass       # Lite 版
```

## 首次配置

1. 完整版：在 Cloudflare 控制台创建 R2 API Token
   - R2 → Manage R2 API Tokens → Create API Token
   - 权限：Object Read & Write，限定桶 `vw-backup`
2. 打开应用（桌面图标，或浏览器访问 `http://<NAS>:5666/app/vwbackup`），在「配置」里填：
   - 容器名：`vaultwarden`
   - 容器内数据目录：`/data`（**容器内路径**，即 `docker inspect` 中 `...:/data` 冒号右边那个，不是 NAS 上的绝对路径）
   - （完整版）R2 桶名、Account ID、Access Key ID、Secret Access Key
   - 本地备份目录（可选）：例如 `/vol1/1000/backup/vw`，留空用 `/var/apps/vwbackup/var/backups`
   - 保留份数：本地 / 云端
   - 定时：启用/停用、频率（每天/每周/每月）、具体日期、时间
3. （完整版）点「测试连接」→ 保存配置 → 点「立即备份」跑一次
   Lite 版直接保存配置 → 「立即备份」
4. 备份列表里点「恢复演练」，确认条目数正确
5. 在「备份密码」里设置口令（或点「查看加密口令」抄写），**离线保存**

## 定时备份规则

| 频率 | 说明 |
|---|---|
| 每天 | 每天在设定时间执行 |
| 每周 | 可选周一~周日（1=周一 … 7=周日） |
| 每月 | 可选 1-31 号；**当月没有该日时按当月最后一天执行**（例如设 31 号，2 月按 28/29 号） |

时间格式 24 小时制 `HH:MM`。定时器是应用内置的（30 秒轮询匹配），不依赖系统 cron。

## 备份密码

- 在界面「备份密码」卡片里输入**新密码 + 确认新密码**即可设置（至少 8 位）
- 存在 `$TRIM_PKGVAR/.backup-pass`（0600），默认首次启动自动生成随机串
- **和 Vaultwarden 主密码无关**：主密码解锁密码库，这个密码解锁备份包
- ⚠️ 改密码**只影响之后新建的备份**；之前用旧密码加密的备份仍需要旧密码
- ⚠️ 密码丢失 = 用该密码加密的备份永久无法恢复，无找回途径

## 备份包格式

```
vw-YYYYMMDD-HHMMSS.tar.gz.enc
```

解密：`openssl enc -d -aes-256-cbc -pbkdf2 -iter 200000 -pass file:<口令文件>` → tar.gz，内含：

```
db.sqlite3        # 一致性快照
attachments/      # 若有
sends/            # 若有
config.json       # 若有（含 admin token，故整个包必须加密）
rsa_key.pem       # 若有
rsa_key.der / rsa_key.pub.der / ...
```

## 恢复（手动）

```bash
# 1. 拿到备份包（从 R2 或本地目录 / 百度网盘等）
rclone copy r2:vw-backup/vw-XXXXXXXX-XXXXXX.tar.gz.enc /tmp/

# 2. 解密解包（口令文件直接在应用数据目录里，见上表）
mkdir -p /tmp/vw-restore
openssl enc -d -aes-256-cbc -pbkdf2 -iter 200000 -pass file:/var/apps/vwbackup/var/.backup-pass \
  -in /tmp/vw-xxx.tar.gz.enc | tar -xzf - -C /tmp/vw-restore

# 3. 停容器，删除 WAL（关键，残留 WAL 会让恢复后的库损坏）
docker stop vaultwarden
rm -f /vol1/1000/docker/compose/vaultwarden/vw-data/db.sqlite3-wal
rm -f /vol1/1000/docker/compose/vaultwarden/vw-data/db.sqlite3-shm

# 4. 覆盖
cp /tmp/vw-restore/db.sqlite3 /vol1/1000/docker/compose/vaultwarden/vw-data/
cp -r /tmp/vw-restore/attachments /vol1/1000/docker/compose/vaultwarden/vw-data/ 2>/dev/null
cp /tmp/vw-restore/config.json /vol1/1000/docker/compose/vaultwarden/vw-data/ 2>/dev/null
cp /tmp/vw-restore/rsa_key.* /vol1/1000/docker/compose/vaultwarden/vw-data/ 2>/dev/null

# 5. 启动
docker start vaultwarden
```

## 安全模型

- 备份包 **AES-256-CBC + PBKDF2(20 万次)**；口令存在 `$TRIM_PKGVAR/.backup-pass`（0600）
- 备份包不含明文密码（Vaultwarden 库里本身是密文）；但 `config.json` 有 admin token、`rsa_key.pem` 是私钥，所以必须加密
- 上传用应用私有 rclone 配置（0600），不改 `/root/.config/rclone`
- 界面通过飞牛统一网关访问，校验管理员身份（`X-Trim-Isadmin`）
- Lite 版**完整版才有的云端代码不编入**：`cloud_on.go` 带 `//go:build !lite`，`cloud_off.go` 带 `//go:build lite`

已知取舍：

- **`run-as: root`**：因为需要 `docker exec` / `docker cp`。root 应用不能上架官方应用中心；若需上架，可改为 `run-as: package` + `join-groups: ["docker"]`（需在目标机验证 docker 组可用）
- 不做「一键覆盖恢复」——恢复是破坏性操作，只提供演练 + 手动恢复

## 目录结构

```
manifest              应用清单（version 必须三段式）
ICON.PNG / ICON_256.PNG
config/
  privilege           运行身份
  resource            资源声明
cmd/                  生命周期脚本（main start|stop|status）
wizard/               安装向导（空）
app/
  bin/vwbackup        Linux amd64 静态二进制
  ui/config           网关入口配置
  ui/images/          图标
src/                  Go 源码
  cloud_on.go         //go:build !lite —— 完整版 R2/rclone 逻辑
  cloud_off.go        //go:build lite  —— Lite 空实现
  web/index.html      完整版界面
  web/index_lite.html Lite 版界面（无任何云端元素）
.github/workflows/     CI：构建完整版 + Lite，tag v* 发布 Release
```

## 从源码构建

完整版：

```bash
cd src
GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build -trimpath -ldflags "-s -w" -o ../app/bin/vwbackup .
```

Lite 版：

```bash
cd src
GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build -tags lite -trimpath -ldflags "-s -w" -o ../app/bin/vwbackup .
```

## 许可证

MIT
