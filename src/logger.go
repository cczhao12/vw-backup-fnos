package main

import (
	"io"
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

// clearLogs 清空活动日志（含轮转出的 .1 旧文件）。不影响任何备份文件。
func clearLogs() error {
	if logFile == "" {
		return nil
	}
	if err := os.Truncate(logFile, 0); err != nil && !os.IsNotExist(err) {
		return err
	}
	_ = os.Remove(logFile + ".1")
	return nil
}

// tailLogs 返回最近 n 行日志（新的在前的顺序）
func tailLogs(n int) []string {
	if logFile == "" {
		return nil
	}
	f, err := os.Open(logFile)
	if err != nil {
		return nil
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return nil
	}
	// 只读文件末尾 64KB，避免每次轮询把整份日志（上限 2MB）读一遍
	const maxBytes = 64 * 1024
	off := int64(0)
	if st.Size() > maxBytes {
		off = st.Size() - maxBytes
	}
	buf := make([]byte, st.Size()-off)
	if _, err := f.ReadAt(buf, off); err != nil && err != io.EOF {
		return nil
	}
	text := string(buf)
	if off > 0 {
		// 丢弃被截断的首行
		i := strings.IndexByte(text, '\n')
		if i < 0 {
			return nil
		}
		text = text[i+1:]
	}
	lines := strings.Split(strings.TrimRight(text, "\n"), "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	// 反序（最新在前）
	for i, j := 0, len(lines)-1; i < j; i, j = i+1, j-1 {
		lines[i], lines[j] = lines[j], lines[i]
	}
	return lines
}
