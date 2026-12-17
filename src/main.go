package main

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

var (
	appDir     = "/var/apps/vwbackup/target"
	varDir     = "/var/apps/vwbackup/var"
	socketPath = ""
	prefixPath = "/app/vwbackup"
	listenAddr = ""
	cfgFile    = ""
	logFile    = ""
	passFile   = ""
	backupDir  = ""
)

func initPaths() {
	if v := os.Getenv("VWB_APPDIR"); v != "" {
		appDir = v
	}
	if v := os.Getenv("TRIM_APPDEST"); v != "" {
		appDir = v
	}
	if v := os.Getenv("VWB_VARDIR"); v != "" {
		varDir = v
	}
	if v := os.Getenv("TRIM_PKGVAR"); v != "" {
		varDir = v
	}
	if v := os.Getenv("VWB_SOCKET"); v != "" {
		socketPath = v
	} else {
		socketPath = filepath.Join(appDir, "vwbackup.sock")
	}
	if v := os.Getenv("VWB_PREFIX"); v != "" {
		prefixPath = v
	}
	if v := os.Getenv("VWB_LISTEN"); v != "" {
		listenAddr = v // 例如 127.0.0.1:8899，仅用于本地调试
	}
	cfgFile = filepath.Join(varDir, "config.json")
	logFile = filepath.Join(varDir, "activity.log")
	passFile = filepath.Join(varDir, ".backup-pass")
	backupDir = filepath.Join(varDir, "backups")
}

func main() {
	initPaths()
	ensureDirs()
	_ = os.MkdirAll(backupDir, 0o700)

	// 若参数是 backup 则执行单次备份（便于排查）
	if len(os.Args) > 1 && os.Args[1] == "backup" {
		res, err := RunBackup()
		if err != nil {
			fmt.Fprintln(os.Stderr, "备份失败:", err)
			os.Exit(1)
		}
		fmt.Printf("%+v\n", res)
		return
	}

	// 提前初始化口令文件
	if _, err := getPassphrase(); err != nil {
		logError("初始化加密口令失败: " + err.Error())
	}

	// 启动定时任务
	go scheduler()

	mux := http.NewServeMux()
	registerRoutes(mux)

	srv := &http.Server{Handler: mux}

	var ln net.Listener
	var err error
	if listenAddr != "" {
		ln, err = net.Listen("tcp", listenAddr)
	} else {
		_ = os.Remove(socketPath)
		ln, err = net.Listen("unix", socketPath)
		_ = os.Chmod(socketPath, 0o600)
	}
	if err != nil {
		logError("监听失败: " + err.Error())
		fmt.Fprintln(os.Stderr, "监听失败:", err)
		os.Exit(1)
	}
	logInfo("服务已启动，监听 " + ln.Addr().String())

	// 优雅退出
	stop := make(chan os.Signal, 1)
	signal.Notify(stop, syscall.SIGTERM, syscall.SIGINT)
	go func() {
		<-stop
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(ctx)
	}()

	if err := srv.Serve(ln); err != nil && err != http.ErrServerClosed {
		logError("服务异常退出: " + err.Error())
	}
	_ = os.Remove(socketPath)
}

// scheduler 按配置的频率（每天/每周/每月）在指定时间触发一次备份
func scheduler() {
	lastFired := ""
	t := time.NewTicker(30 * time.Second)
	defer t.Stop()
	for range t.C {
		cfg := loadConfig()
		if !cfg.ScheduleEnabled {
			continue
		}
		now := time.Now()
		if now.Format("15:04") != cfg.ScheduleTime {
			continue
		}
		key := now.Format("2006-01-02") + " " + cfg.ScheduleTime
		if lastFired == key {
			continue
		}
		if !scheduleDue(cfg, now) {
			continue
		}
		lastFired = key
		if running, _, _ := state.snapshot(); running {
			continue
		}
		logInfo("定时任务触发: " + scheduleDescribe(cfg))
		go func() {
			if _, err := RunBackup(); err != nil {
				logError("定时备份失败: " + err.Error())
			}
		}()
	}
}

// scheduleDue 判断当前时刻是否符合配置的定时规则（分钟已由调用方匹配）
func scheduleDue(cfg Config, now time.Time) bool {
	switch cfg.ScheduleFreq {
	case "weekly":
		w := int(now.Weekday())
		if w == 0 {
			w = 7 // 周日=7
		}
		return w == cfg.ScheduleDay
	case "monthly":
		day := cfg.ScheduleDay
		// 当月天数不足时（例如设了31号而当月只有30天），按当月最后一天执行
		last := time.Date(now.Year(), now.Month()+1, 0, 0, 0, 0, 0, now.Location()).Day()
		if day > last {
			day = last
		}
		return now.Day() == day
	default:
		return true
	}
}

func scheduleDescribe(cfg Config) string {
	switch cfg.ScheduleFreq {
	case "weekly":
		names := []string{"", "周一", "周二", "周三", "周四", "周五", "周六", "周日"}
		d := cfg.ScheduleDay
		if d < 1 || d > 7 {
			d = 1
		}
		return "每周" + names[d] + " " + cfg.ScheduleTime
	case "monthly":
		return fmt.Sprintf("每月%d号 %s", cfg.ScheduleDay, cfg.ScheduleTime)
	default:
		return "每天 " + cfg.ScheduleTime
	}
}

// stripPrefix 兼容网关转发时保留/剥离前缀的两种行为
func stripPrefix(p string) string {
	p = strings.TrimPrefix(p, prefixPath)
	if p == "" {
		p = "/"
	}
	if !strings.HasPrefix(p, "/") {
		p = "/" + p
	}
	return p
}
