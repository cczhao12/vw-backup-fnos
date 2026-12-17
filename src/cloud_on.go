//go:build !lite

package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// ==================== 完整版：Cloudflare R2（rclone）====================

// CloudFields 完整版才有：R2 / rclone 相关配置
type CloudFields struct {
	Remote          string `json:"remote"`
	Bucket          string `json:"bucket"`
	AccountID       string `json:"accountId"`
	AccessKeyID     string `json:"accessKeyId"`
	SecretAccessKey string `json:"secretAccessKey"`
	Endpoint        string `json:"endpoint"`
	BarkURL         string `json:"barkURL"` // 可选：备份失败时的 Bark 推送地址
}

func cloudEnabled() bool { return true }

func optionalToolNames() []string { return []string{"rclone"} }

func checkOptionalTools() map[string]ToolInfo {
	out := map[string]ToolInfo{}
	p, err := exec.LookPath("rclone")
	if err != nil {
		return out
	}
	ver := ""
	if v, e := execCmd(context.Background(), "rclone", "version"); e == nil {
		lines := strings.Split(strings.TrimSpace(v), "\n")
		if len(lines) > 0 {
			ver = lines[0]
		}
	}
	out["rclone"] = ToolInfo{Path: p, Version: ver}
	return out
}

func applyCloudDefaults(c *Config) {
	if c.Remote == "" {
		c.Remote = "r2"
	}
	if c.Bucket == "" {
		c.Bucket = "vw-backup"
	}
}

func maskCloudFields(c *Config) {
	if c.SecretAccessKey != "" {
		c.SecretAccessKey = "********"
	}
}

func cloudHasCreds(c Config) bool {
	return strings.TrimSpace(c.AccessKeyID) != "" && strings.TrimSpace(c.SecretAccessKey) != ""
}

type RemoteFile struct {
	Name    string `json:"name"`
	Bytes   int64  `json:"bytes"`
	ModTime string `json:"mtime"`
}

func parseRcloneList(b []byte) ([]RemoteFile, error) {
	var raw []struct {
		Name    string `json:"Name"`
		Size    int64  `json:"Size"`
		ModTime string `json:"ModTime"`
		IsDir   bool   `json:"IsDir"`
	}
	if err := json.Unmarshal(b, &raw); err != nil {
		return nil, fmt.Errorf("解析 rclone lsjson 输出失败: %v", err)
	}
	out := make([]RemoteFile, 0, len(raw))
	for _, x := range raw {
		if x.IsDir {
			continue
		}
		out = append(out, RemoteFile{Name: x.Name, Bytes: x.Size, ModTime: x.ModTime})
	}
	return out, nil
}

func rcloneConfigPath() string { return filepath.Join(varDir, "rclone.conf") }

func writeRcloneConfig(cfg Config) error {
	endpoint := strings.TrimSpace(cfg.Endpoint)
	if endpoint == "" && strings.TrimSpace(cfg.AccountID) != "" {
		endpoint = "https://" + strings.TrimSpace(cfg.AccountID) + ".r2.cloudflarestorage.com"
	}
	if endpoint == "" {
		return errors.New("未配置 R2 账户 ID 或 endpoint")
	}
	remote := cfg.Remote
	if remote == "" {
		remote = "r2"
	}
	content := fmt.Sprintf(`[%s]
type = s3
provider = Cloudflare
access_key_id = %s
secret_access_key = %s
endpoint = %s
acl = private
no_check_bucket = true
`, remote, cfg.AccessKeyID, cfg.SecretAccessKey, endpoint)
	return os.WriteFile(rcloneConfigPath(), []byte(content), 0o600)
}

func rcloneArgs(cfg Config, args ...string) []string {
	base := []string{"--config", rcloneConfigPath()}
	return append(base, args...)
}

// listRemote 列出 R2 上的备份包（按时间倒序）
func listRemote(ctx context.Context, cfg Config) ([]RemoteFile, error) {
	if strings.TrimSpace(cfg.AccessKeyID) == "" {
		return nil, errors.New("尚未配置 R2 凭据")
	}
	if err := writeRcloneConfig(cfg); err != nil {
		return nil, err
	}
	target := fmt.Sprintf("%s:%s", cfg.Remote, cfg.Bucket)
	out, err := execCmd(ctx, "rclone", rcloneArgs(cfg, "lsjson", target, "--files-only")...)
	if err != nil {
		return nil, fmt.Errorf("rclone lsjson 失败: %v: %s", err, strings.TrimSpace(out))
	}
	files, e := parseRcloneList([]byte(out))
	if e != nil {
		return nil, e
	}
	var filtered []RemoteFile
	for _, f := range files {
		if backupFileRe.MatchString(f.Name) {
			filtered = append(filtered, f)
		}
	}
	sort.Slice(filtered, func(i, j int) bool { return filtered[i].ModTime > filtered[j].ModTime })
	return filtered, nil
}

// 远端列表缓存：界面每 4 秒轮询一次 overview，绝不能每次都起 rclone 去列 R2
// （单次 rclone 约 1.3s / 70MB 内存，还会消耗 R2 Class A 请求额度）
var (
	remoteListMu    sync.Mutex
	remoteListAt    time.Time
	remoteListKey   string
	remoteListFiles []RemoteFile
	remoteListErr   error
)

const remoteListTTL = 60 * time.Second

func remoteCacheKeyOf(c Config) string {
	return strings.Join([]string{c.Remote, c.Bucket, c.AccountID, c.Endpoint, c.AccessKeyID, c.SecretAccessKey}, "|")
}

func invalidateRemoteCache() {
	remoteListMu.Lock()
	remoteListAt = time.Time{}
	remoteListMu.Unlock()
}

// listRemoteCached 带 60 秒缓存 + 串行化：并发请求不会叠加多个 rclone 进程
func listRemoteCached(cfg Config) ([]RemoteFile, error) {
	key := remoteCacheKeyOf(cfg)
	remoteListMu.Lock()
	defer remoteListMu.Unlock()
	if remoteListKey == key && !remoteListAt.IsZero() && time.Since(remoteListAt) < remoteListTTL {
		return remoteListFiles, remoteListErr
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	files, err := listRemote(ctx, cfg)
	remoteListAt = time.Now()
	remoteListKey = key
	remoteListFiles = files
	remoteListErr = err
	return files, err
}

func cloudOverviewExtra(cfg Config) map[string]interface{} {
	remote, rerr := listRemoteCached(cfg)
	return map[string]interface{}{
		"hasCreds":    cloudHasCreds(cfg),
		"remote":      remote,
		"remoteError": errStr(rerr),
	}
}

func cloudApplyConfigPatch(c *Config, b map[string]interface{}) {
	str := func(k string) (string, bool) {
		v, ok := b[k].(string)
		return strings.TrimSpace(v), ok
	}
	if v, ok := str("remote"); ok && v != "" {
		c.Remote = v
	}
	if v, ok := str("bucket"); ok && v != "" {
		c.Bucket = v
	}
	if v, ok := str("accountId"); ok {
		c.AccountID = v
	}
	if v, ok := str("accessKeyId"); ok {
		c.AccessKeyID = v
	}
	if v, ok := str("secretAccessKey"); ok && v != "" && v != "********" {
		c.SecretAccessKey = v
	}
	if v, ok := str("endpoint"); ok {
		c.Endpoint = v
	}
	if v, ok := str("barkURL"); ok {
		c.BarkURL = v
	}
}

func cloudAfterConfigSaved(c Config) {
	if cloudHasCreds(c) {
		_ = writeRcloneConfig(c)
	}
}

// cloudUpload 上传并校验大小
func cloudUpload(ctx context.Context, cfg Config, outFile, outName string, bytes int64) error {
	defer invalidateRemoteCache() // 上传后让下次 overview 立刻看到新文件
	state.set("上传到 R2", 82)
	if err := writeRcloneConfig(cfg); err != nil {
		return errors.New("rclone 配置失败: " + err.Error())
	}
	target := fmt.Sprintf("%s:%s/", cfg.Remote, cfg.Bucket)
	out, err := execCmd(ctx, "rclone", rcloneArgs(cfg, "copy", outFile, target, "--s3-no-check-bucket", "--retries", "3")...)
	if err != nil {
		return errors.New("rclone 上传失败: " + strings.TrimSpace(out))
	}

	state.set("校验上传结果", 92)
	szOut, err := execCmd(ctx, "rclone", rcloneArgs(cfg, "size", fmt.Sprintf("%s:%s/%s", cfg.Remote, cfg.Bucket, outName), "--json")...)
	if err != nil {
		return errors.New("rclone 校验失败: " + strings.TrimSpace(szOut))
	}
	var sz struct {
		Bytes int64 `json:"bytes"`
	}
	if len(szOut) > 0 && szOut[0] == '{' {
		_ = json.Unmarshal([]byte(szOut), &sz)
	}
	if sz.Bytes != 0 && sz.Bytes != bytes {
		return fmt.Errorf("上传校验失败：本地 %d 字节，远端 %d 字节", bytes, sz.Bytes)
	}
	return nil
}

// cloudPrune 按"云端保留份数"删除旧备份
func cloudPrune(cfg Config) error {
	defer invalidateRemoteCache()
	if cfg.KeepRemote <= 0 {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	list, err := listRemote(ctx, cfg)
	if err != nil {
		return err
	}
	if len(list) <= cfg.KeepRemote {
		return nil
	}
	for _, f := range list[cfg.KeepRemote:] {
		target := fmt.Sprintf("%s:%s/%s", cfg.Remote, cfg.Bucket, f.Name)
		if out, err := execCmd(ctx, "rclone", rcloneArgs(cfg, "deletefile", target, "--s3-no-check-bucket")...); err != nil {
			return fmt.Errorf("删除云端旧备份失败 %s: %s", f.Name, strings.TrimSpace(out))
		}
	}
	return nil
}

// fetchForVerify 从云端取回指定备份包到 dir（供恢复演练使用）
func fetchForVerify(ctx context.Context, cfg Config, name, dir string) error {
	if err := writeRcloneConfig(cfg); err != nil {
		return err
	}
	src := fmt.Sprintf("%s:%s/%s", cfg.Remote, cfg.Bucket, name)
	out, err := execCmd(ctx, "rclone", rcloneArgs(cfg, "copy", src, dir, "--s3-no-check-bucket")...)
	if err != nil {
		return fmt.Errorf("下载失败: %v: %s", err, strings.TrimSpace(out))
	}
	return nil
}

// cloudTest 测试 R2 连接并确保桶存在
// classifyCloudTestError 把 rclone 的错误输出归类，便于给出可操作的提示
func classifyCloudTestError(out string) string {
	u := strings.ToUpper(out)
	switch {
	case strings.Contains(u, "ACCESSDENIED") || strings.Contains(u, "ACCESS DENIED") || strings.Contains(u, "403"):
		return "denied"
	case strings.Contains(u, "NOSUCHBUCKET") || strings.Contains(u, "NO SUCH BUCKET") ||
		strings.Contains(u, "404") || strings.Contains(u, "NOT FOUND") || strings.Contains(u, "NOTFOUND"):
		return "notfound"
	default:
		return "other"
	}
}

// cloudTest 测试 R2 连接：直接访问目标桶。
// 注意：限定到单个桶的 R2 API Token 没有 ListBuckets 权限，列 remote: 会得到
// 403 AccessDenied；因此不能用 `rclone lsd r2:` 判断连通性，必须直接读目标桶。
func cloudTest(c Config) (map[string]interface{}, error) {
	if !cloudHasCreds(c) {
		return nil, fmt.Errorf("请先填写 Access Key ID 与 Secret Access Key")
	}
	if strings.TrimSpace(c.Bucket) == "" {
		return nil, fmt.Errorf("请填写 R2 桶名")
	}
	if err := writeRcloneConfig(c); err != nil {
		return nil, err
	}
	defer invalidateRemoteCache() // 测试连接可能建了桶/改了配置，列表缓存作废
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	remote := c.Remote
	if remote == "" {
		remote = "r2"
	}
	target := remote + ":" + c.Bucket
	out, err := execCmd(ctx, "rclone", rcloneArgs(c, "lsjson", target)...)
	if err == nil {
		return map[string]interface{}{"ok": true, "bucket": c.Bucket, "message": fmt.Sprintf("桶 %s 可访问", c.Bucket)}, nil
	}
	msg := strings.TrimSpace(out)
	switch classifyCloudTestError(msg) {
	case "notfound":
		// 桶不存在 → 尝试创建（仅 account 级 Token 有建桶权限；限定单桶的 Token 需先在控制台建桶）
		mk, merr := execCmd(ctx, "rclone", rcloneArgs(c, "mkdir", target)...)
		if merr != nil {
			return nil, fmt.Errorf("桶 %s 不存在，且自动创建失败（限定单桶的 API Token 没有建桶权限，请先在 Cloudflare 控制台创建该桶）：%s", c.Bucket, strings.TrimSpace(mk))
		}
		return map[string]interface{}{"ok": true, "bucket": c.Bucket, "created": true, "message": fmt.Sprintf("桶 %s 已创建", c.Bucket)}, nil
	case "denied":
		return nil, fmt.Errorf("无权访问桶 %s（403 AccessDenied）。请检查：R2 API Token 权限为 Object Read & Write，作用范围包含该桶，桶名看起来没有写错。原始信息：%s", c.Bucket, msg)
	default:
		return nil, fmt.Errorf("连接失败：%s", msg)
	}
}

// notifyFailure 备份失败时推送 Bark（配置了 barkURL 才生效；未配置则静默跳过）
// Bark GET 形式：{base}/{title}/{body}，base 为 https://api.day.app/<key> 或自建地址
func notifyFailure(cfg Config, msg string) {
	base := strings.TrimRight(strings.TrimSpace(cfg.BarkURL), "/")
	if base == "" {
		return
	}
	if !strings.HasPrefix(base, "http://") && !strings.HasPrefix(base, "https://") {
		logWarn("Bark URL 不是 http(s) 地址，跳过失败通知")
		return
	}
	if r := []rune(msg); len(r) > 120 {
		msg = string(r[:120]) + "…"
	}
	u := base + "/" + url.PathEscape("Vaultwarden 备份失败") + "/" + url.PathEscape(msg)
	client := &http.Client{Timeout: 8 * time.Second}
	resp, err := client.Get(u)
	if err != nil {
		logWarn("Bark 失败通知未发出: " + err.Error())
		return
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	_ = resp.Body.Close()
}
