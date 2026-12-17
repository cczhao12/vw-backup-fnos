package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"strings"
	"time"
)

func writeJSON(w http.ResponseWriter, code int, v interface{}) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func registerRoutes(mux *http.ServeMux) {
	mux.HandleFunc("/", route)
}

func route(w http.ResponseWriter, r *http.Request) {
	// 仅允许管理员（网关会带 X-Trim-Isadmin）；无该头时为本地调试放行
	if h := r.Header.Get("X-Trim-Isadmin"); h != "" && h != "true" && h != "1" {
		writeJSON(w, 403, map[string]string{"error": "仅管理员可访问"})
		return
	}
	p := stripPrefix(r.URL.Path)

	switch {
	case p == "/" || p == "/index.html":
		serveIndex(w)
		return
	case strings.HasPrefix(p, "/api/"):
		handleAPI(w, r, p)
		return
	default:
		serveIndex(w)
	}
}

func serveIndex(w http.ResponseWriter) {
	b, err := fs.ReadFile(webFS, "web/index.html")
	if err != nil {
		http.Error(w, "not found", 404)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(b)
}

func handleAPI(w http.ResponseWriter, r *http.Request, p string) {
	switch p {
	case "/api/overview":
		if r.Method != http.MethodGet {
			writeJSON(w, 405, map[string]string{"error": "方法不允许"})
			return
		}
		cfg := loadConfig()
		// 不回传明文密钥
		masked := cfg
		if masked.SecretAccessKey != "" {
			masked.SecretAccessKey = "********"
		}
		running, step, pct := state.snapshot()
		remote, rerr := listRemote(r.Context(), cfg)
		resp := map[string]interface{}{
			"config":      masked,
			"hasCreds":    cfg.AccessKeyID != "" && cfg.SecretAccessKey != "",
			"hasPassFile": fileExists(passFile),
			"running":     running,
			"step":        step,
			"pct":         pct,
			"local":       listLocal(cfg),
			"remote":      remote,
			"remoteError": errStr(rerr),
			"tools":       checkTools(),
		}
		writeJSON(w, 200, resp)

	case "/api/config":
		if r.Method != http.MethodPost {
			writeJSON(w, 405, map[string]string{"error": "方法不允许"})
			return
		}
		var body map[string]interface{}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			writeJSON(w, 400, map[string]string{"error": "请求格式错误"})
			return
		}
		cur := loadConfig()
		applyConfigPatch(&cur, body)
		if err := saveConfig(cur); err != nil {
			writeJSON(w, 500, map[string]string{"error": err.Error()})
			return
		}
		// 若凭据变更则重写 rclone 配置
		if cur.AccessKeyID != "" && cur.SecretAccessKey != "" && cur.SecretAccessKey != "********" {
			_ = writeRcloneConfig(cur)
		}
		logInfo("配置已更新")
		writeJSON(w, 200, map[string]interface{}{"ok": true})

	case "/api/backup":
		if r.Method != http.MethodPost {
			writeJSON(w, 405, map[string]string{"error": "方法不允许"})
			return
		}
		go func() {
			if _, err := RunBackup(); err != nil {
				logError("手动备份失败: " + err.Error())
			}
		}()
		writeJSON(w, 200, map[string]interface{}{"ok": true, "message": "备份已开始"})

	case "/api/verify":
		if r.Method != http.MethodPost {
			writeJSON(w, 405, map[string]string{"error": "方法不允许"})
			return
		}
		var body struct {
			Name string `json:"name"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			writeJSON(w, 400, map[string]string{"error": "请求格式错误"})
			return
		}
		res, err := VerifyBackup(body.Name)
		if err != nil {
			writeJSON(w, 500, map[string]interface{}{"error": err.Error()})
			return
		}
		writeJSON(w, 200, res)

	case "/api/test":
		if r.Method != http.MethodPost {
			writeJSON(w, 405, map[string]string{"error": "方法不允许"})
			return
		}
		var body map[string]interface{}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			writeJSON(w, 400, map[string]string{"error": "请求格式错误"})
			return
		}
		cur := loadConfig()
		applyConfigPatch(&cur, body)
		res, err := testR2(cur)
		if err != nil {
			writeJSON(w, 400, map[string]interface{}{"error": err.Error()})
			return
		}
		writeJSON(w, 200, res)

	case "/api/logs":
		writeJSON(w, 200, map[string]interface{}{"lines": tailLogs(300)})

	case "/api/passphrase":
		p, err := getPassphrase()
		if err != nil {
			writeJSON(w, 500, map[string]string{"error": err.Error()})
			return
		}
		logWarn("加密口令被查看")
		writeJSON(w, 200, map[string]string{"passphrase": p})

	case "/api/health":
		writeJSON(w, 200, map[string]interface{}{"ok": true})

	default:
		writeJSON(w, 404, map[string]string{"error": "接口不存在"})
	}
}

func applyConfigPatch(c *Config, b map[string]interface{}) {
	str := func(k string) (string, bool) {
		v, ok := b[k].(string)
		return strings.TrimSpace(v), ok
	}
	if v, ok := str("container"); ok && v != "" {
		c.Container = v
	}
	if v, ok := str("containerDataDir"); ok && v != "" {
		c.ContainerDataDir = v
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
	if v, ok := str("localDir"); ok {
		c.LocalDir = v
	}
	if v, ok := str("scheduleTime"); ok && len(v) == 5 && v[2] == ':' {
		c.ScheduleTime = v
	}
	if v, ok := b["scheduleEnabled"].(bool); ok {
		c.ScheduleEnabled = v
	}
	if v, ok := b["keepLocal"].(float64); ok && v > 0 {
		c.KeepLocal = int(v)
	}
	if v, ok := b["keepRemote"].(float64); ok && v > 0 {
		c.KeepRemote = int(v)
	}
}

func errStr(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

func fileExists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

// testR2 测试 R2 连接并确保桶存在
func testR2(c Config) (map[string]interface{}, error) {
	if strings.TrimSpace(c.AccessKeyID) == "" || strings.TrimSpace(c.SecretAccessKey) == "" {
		return nil, fmt.Errorf("请先填写 Access Key ID 与 Secret Access Key")
	}
	if err := writeRcloneConfig(c); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	remote := c.Remote
	if remote == "" {
		remote = "r2"
	}
	out, err := execCmd(ctx, "rclone", rcloneArgs(c, "lsd", remote+":")...)
	if err != nil {
		return nil, fmt.Errorf("连接失败：%s", strings.TrimSpace(out))
	}
	if !strings.Contains(out, c.Bucket) {
		// 桶不存在则尝试创建
		mk, merr := execCmd(ctx, "rclone", rcloneArgs(c, "mkdir", remote+":"+c.Bucket)...)
		if merr != nil {
			return nil, fmt.Errorf("桶 %s 不存在且创建失败：%s", c.Bucket, strings.TrimSpace(mk))
		}
	}
	return map[string]interface{}{"ok": true, "buckets": strings.TrimSpace(out), "bucket": c.Bucket}, nil
}
