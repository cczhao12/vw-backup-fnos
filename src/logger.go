package main

import (
	"os"
	"path/filepath"
	"strings"
	"time"
)

func logInfo(msg string)  { appendLog("INFO", msg) }
func logWarn(msg string)  { appendLog("WARN", msg) }
func logError(msg string) { appendLog("ERROR", msg) }

func appendLog(level, msg string) {
	// 输出到标准输出（由 cmd/main 重定向到 service.log）
	line := "[" + time.Now().Format("2006-01-02T15:04:05") + "] [" + level + "] " + msg
	os.Stdout.WriteString(line + "\n")
	// 同时写入活动日志（界面展示）
	if logFile == "" {
		return
	}
	_ = os.MkdirAll(filepath.Dir(logFile), 0o700)
	// 简单轮转
	if st, err := os.Stat(logFile); err == nil && st.Size() > 2*1024*1024 {
		_ = os.Rename(logFile, logFile+".1")
	}
	f, err := os.OpenFile(logFile, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return
	}
	defer f.Close()
	_, _ = f.WriteString(line + "\n")
}

// tailLogs 返回最近 n 行日志（新的在前的顺序）
func tailLogs(n int) []string {
	if logFile == "" {
		return nil
	}
	b, err := os.ReadFile(logFile)
	if err != nil {
		return nil
	}
	lines := strings.Split(strings.TrimRight(string(b), "\n"), "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	// 反序（最新在前）
	for i, j := 0, len(lines)-1; i < j; i, j = i+1, j-1 {
		lines[i], lines[j] = lines[j], lines[i]
	}
	return lines
}
