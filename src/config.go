package main

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
)

type Config struct {
	Container        string `json:"container"`
	ContainerDataDir string `json:"containerDataDir"`

	KeepLocal  int `json:"keepLocal"`  // 本地保留份数
	KeepRemote int `json:"keepRemote"` // 云端保留份数（仅完整版）

	// LocalDir 本地备份目录；留空表示默认 $TRIM_PKGVAR/backups
	LocalDir string `json:"localDir"`

	ScheduleEnabled bool   `json:"scheduleEnabled"`
	ScheduleFreq    string `json:"scheduleFreq"` // daily | weekly | monthly
	ScheduleDay     int    `json:"scheduleDay"`  // weekly: 1-7（周一~周日）；monthly: 1-31
	ScheduleTime    string `json:"scheduleTime"` // HH:MM

	LastRunAt   string `json:"lastRunAt"`
	LastStatus  string `json:"lastStatus"`
	LastMessage string `json:"lastMessage"`
	LastFile    string `json:"lastFile"`
	LastBytes   int64  `json:"lastBytes"`

	CloudFields // 仅完整版有字段，Lite 版为空结构
}

func defaultConfig() Config {
	return Config{
		Container:        "vaultwarden",
		ContainerDataDir: "/data",
		KeepLocal:        30,
		KeepRemote:       30,
		ScheduleEnabled:  true,
		ScheduleFreq:     "daily",
		ScheduleDay:      1,
		ScheduleTime:     "03:00",
	}
}

func loadConfig() Config {
	c := defaultConfig()
	if b, err := os.ReadFile(cfgFile); err == nil {
		_ = json.Unmarshal(b, &c)
	}
	applyCloudDefaults(&c)
	if c.Container == "" {
		c.Container = "vaultwarden"
	}
	if c.ContainerDataDir == "" {
		c.ContainerDataDir = "/data"
	}
	if c.KeepLocal <= 0 {
		c.KeepLocal = 30
	}
	if c.KeepRemote <= 0 {
		c.KeepRemote = 30
	}
	if c.ScheduleFreq != "weekly" && c.ScheduleFreq != "monthly" {
		c.ScheduleFreq = "daily"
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
	if len(c.ScheduleTime) != 5 || c.ScheduleTime[2] != ':' {
		c.ScheduleTime = "03:00"
	}
	return c
}

func saveConfig(c Config) error {
	b, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return err
	}
	tmp := cfgFile + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, cfgFile)
}

// ---- 备份密码（用于加密备份包，与 Vaultwarden 主密码无关）----

func getPassphrase() (string, error) {
	b, err := os.ReadFile(passFile)
	if err == nil {
		s := strings.TrimSpace(string(b))
		if s != "" {
			return s, nil
		}
	}
	// 首次自动生成一个随机密码
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	s := base64.RawURLEncoding.EncodeToString(buf)
	if err := os.WriteFile(passFile, []byte(s), 0o600); err != nil {
		return "", err
	}
	return s, nil
}

// setPassphrase 手动设置备份密码（只影响之后新建的备份）
func setPassphrase(p string) error {
	p = strings.TrimSpace(p)
	if len([]rune(p)) < 8 {
		return errors.New("备份密码至少 8 位")
	}
	if len(p) > 200 {
		return errors.New("备份密码过长（最多 200 字符）")
	}
	if strings.ContainsAny(p, "\r\n") {
		return errors.New("备份密码不能包含换行")
	}
	return os.WriteFile(passFile, []byte(p), 0o600)
}

func ensureDirs() {
	for _, d := range []string{varDir, backupDir, filepath.Dir(socketPath)} {
		_ = os.MkdirAll(d, 0o700)
	}
}

// localDirPath 返回本地备份目录：配置了 localDir 就用它，否则用默认的 $VAR/backups
func localDirPath(c Config) string {
	d := strings.TrimSpace(c.LocalDir)
	if d == "" {
		return backupDir
	}
	return filepath.Clean(d)
}
