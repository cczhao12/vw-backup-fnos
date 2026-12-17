package main

import (
	"encoding/json"
	"io/fs"
	"net/http"
	"os"
	"strings"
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

// isAdminReq 校验管理员身份（默认拒绝）。
// 飞牛统一网关会注入 X-Trim-Isadmin: true|1；缺头或 false 一律拒绝。
// 例外：本地调试（VWB_LISTEN 设为 TCP 监听）或显式设置环境变量 VWB_AUTH_LAX=1。
func isAdminReq(r *http.Request) bool {
	h := strings.ToLower(strings.TrimSpace(r.Header.Get("X-Trim-Isadmin")))
	if h == "true" || h == "1" {
		return true
	}
	if h != "" {
		return false // 显式 false / 其它值
	}
	return listenAddr != "" || os.Getenv("VWB_AUTH_LAX") == "1"
}

func route(w http.ResponseWriter, r *http.Request) {
	if !isAdminReq(r) {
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
	b, err := fs.ReadFile(webFS, indexFile)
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
		masked := cfg
		maskCloudFields(&masked)
		running, step, pct := state.snapshot()
		resp := map[string]interface{}{
			"config":      masked,
			"hasPassFile": fileExists(passFile),
			"running":     running,
			"step":        step,
			"pct":         pct,
			"local":       listLocal(cfg),
			"tools":       checkToolsCached(),
			"cloud":       cloudEnabled(),
		}
		for k, v := range cloudOverviewExtra(cfg) {
			resp[k] = v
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
		cloudApplyConfigPatch(&cur, body)
		if err := saveConfig(cur); err != nil {
			writeJSON(w, 500, map[string]string{"error": err.Error()})
			return
		}
		cloudAfterConfigSaved(cur)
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
		cloudApplyConfigPatch(&cur, body)
		res, err := cloudTest(cur)
		if err != nil {
			writeJSON(w, 400, map[string]interface{}{"error": err.Error()})
			return
		}
		writeJSON(w, 200, res)

	case "/api/logs":
		writeJSON(w, 200, map[string]interface{}{"lines": tailLogs(300)})

	case "/api/logs/clear":
		if r.Method != http.MethodPost {
			writeJSON(w, 405, map[string]string{"error": "方法不允许"})
			return
		}
		if err := clearLogs(); err != nil {
			writeJSON(w, 500, map[string]string{"error": err.Error()})
			return
		}
		logInfo("日志已清空")
		writeJSON(w, 200, map[string]interface{}{"ok": true})

	case "/api/passphrase":
		if r.Method == http.MethodPost {
			var body struct {
				Passphrase string `json:"passphrase"`
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				writeJSON(w, 400, map[string]string{"error": "请求格式错误"})
				return
			}
			if err := setPassphrase(body.Passphrase); err != nil {
				writeJSON(w, 400, map[string]string{"error": err.Error()})
				return
			}
			logInfo("备份密码已更新（旧备份仍用旧密码）")
			writeJSON(w, 200, map[string]interface{}{"ok": true})
			return
		}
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
	if v, ok := str("localDir"); ok {
		c.LocalDir = v
	}
	if v, ok := str("scheduleTime"); ok && len(v) == 5 && v[2] == ':' {
		c.ScheduleTime = v
	}
	if v, ok := str("scheduleFreq"); ok {
		switch v {
		case "daily", "weekly", "monthly":
			c.ScheduleFreq = v
		}
	}
	if v, ok := b["scheduleDay"].(float64); ok && v >= 1 {
		c.ScheduleDay = int(v)
	}
	if c.ScheduleDay < 1 {
		c.ScheduleDay = 1
	}
	if c.ScheduleFreq == "weekly" && c.ScheduleDay > 7 {
		c.ScheduleDay = 7
	}
	if c.ScheduleFreq == "monthly" && c.ScheduleDay > 31 {
		c.ScheduleDay = 31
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
