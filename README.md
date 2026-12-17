# vw-backup-fnos

飞牛 fnOS 应用：把 Vaultwarden 密码库加密备份到 Cloudflare R2，带图形界面。

不做多余的事：不安装任何新依赖，复用 NAS 上已有的 docker / openssl / rclone / python3 / tar。

## 功能

- 一致性快照：调用 Vaultwarden 内置 `/vaultwarden backup`（SQLite 在线备份 API）
- 加密打包：tar.gz → AES-256-CBC（PBKDF2 20 万次），与既有脚本产出的备份包互相兼容
- 上传 R2：rclone（应用自己管理一份 rclone 配置，不碰系统文件）
- **本地目录可配置**：除了 R2，还能把备份写到指定本地目录（例如 `/vol1/1000/backup/vw`），方便再用飞牛自带备份二次备份到百度网盘
- **测试连接**：界面上点一下即可校验 R2 凭据、自动建桶
- 图形界面：状态灯、备份清单、恢复演练、配置、日志
- 定时：内置定时器（不用系统 cron）
- 入口：走飞牛统一网关（Unix Socket，不开端口）

## 环境要求（已在目标 NAS 验证）

| 依赖 | 版本 | 用途 |
|---|---|---|
| docker | 28.5.2 | `docker exec` / `docker cp` |
| openssl | 3.0.19 | 加密 |
| rclone | v3.67.8 | 上传 R2 |
| python3 | 3.11.2 | 校验快照（sqlite3 模块） |
| tar | 1.34 | 打包（Go 标准库实现，可不依赖） |

不需要：sqlite3、go、node、Python 第三方包。

## 安装

### 1. 克隆仓库

```bash
cd /vol1/1000/docker
git clone https://github.com/cczhao12/vw-backup-fnos.git
cd vw-backup-fnos
```

### 2. 打包

NAS 上已有 `fnpack`：

```bash
fnpack build
# 产出 vwbackup.fpk
```

### 3. 安装

应用中心 → 右上角「手动安装」→ 选择 `vwbackup.fpk`；或命令行：

```bash
appcenter-cli install-fpk vwbackup.fpk
```

装完桌面出现「Vaultwarden 备份」图标，点开就是界面。

## 首次配置

1. 在 Cloudflare 控制台创建 R2 API Token
   - R2 → Manage R2 API Tokens → Create API Token
   - 权限：Object Read & Write，限定桶 `vw-backup`（自己先建好桶）
2. 打开应用，在「配置」里填：
   - 容器名：`vaultwarden`
   - 容器内数据目录：`/data`
   - R2 桶名、Account ID、Access Key ID、Secret Access Key
   - 本地备份目录（可选）：例如 `/vol1/1000/backup/vw`，留空用 `var/backups`
3. 点「测试连接」（会自动建桶）→ 保存 → 点「立即备份」跑一次
4. 备份列表里点「恢复演练」，确认条目数正确
5. 点「查看加密口令」，**抄下来离线保存**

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

与主页其他脚本 / Node 版产出的包格式**完全一致**，可互相恢复。

## 恢复（手动）

```bash
# 1. 下载
rclone copy r2:vw-backup/vw-XXXXXXXX-XXXXXX.tar.gz.enc /tmp/

# 2. 解密解包
openssl enc -d -aes-256-cbc -pbkdf2 -iter 200000 -pass file:/path/.backup-pass \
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

- 备份包 **AES-256-CBC + PBKDF2(20 万次)**；口令存在 `$TRIM_PKGVAR/.backup-pass`（0600），**与 Vaultwarden 主密码无关**
- 备份包不含明文密码（Vaultwarden 库里本身是密文）；但 `config.json` 有 admin token、`rsa_key.pem` 是私钥，所以必须加密
- 上传用应用私有 rclone 配置（0600），不改 `/root/.config/rclone`
- 界面通过飞牛统一网关访问，校验管理员身份（`X-Trim-Isadmin`）

已知取舍：

- **`run-as: root`**：因为需要 `docker exec` / `docker cp`。root 应用不能上架官方应用中心；若需上架，可改为 `run-as: package` + `join-groups: ["docker"]`（需在目标机验证 docker 组可用）
- 备份包在本地 `$TRIM_PKGVAR/backups` 留副本，保留份数可配
- 不做「一键覆盖恢复」——恢复是破坏性操作，只提供演练 + 手动恢复

## 目录结构

```
manifest              应用清单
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
```

## 从源码构建

```bash
cd src
GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build -trimpath -ldflags "-s -w" -o ../app/bin/vwbackup .
```

## 许可证

MIT
