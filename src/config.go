package main

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
)

type Config struct {
	Container       string `json:"container"`
	ContainerDataDir string `json:"containerDataDir"`

	Remote          string `json:"remote"`
	Bucket          string `json:"bucket"`
	AccountID       string `json:"accountId"`
	AccessKeyID     string `json:"accessKeyId"`
	SecretAccessKey string `json:"secretAccessKey"`
	Endpoint        string `json:"endpoint"`

	KeepLocal  int `json:"keepLocal"`
	KeepRemote int `json:"keepRemote"`

	// LocalDir 本地备份目录；留空表示默认 $TRIM_PKGVAR/backups
	LocalDir string `json:"localDir"`

	ScheduleEnabled bool   `json:"scheduleEnabled"`
	ScheduleTime    string `json:"scheduleTime"`

	LastRunAt   string `json:"lastRunAt"`
	LastStatus  string `json:"lastStatus"`
	LastMessage string `json:"lastMessage"`
	LastFile    string `json:"lastFile"`
	LastBytes   int64  `json:"lastBytes"`
}

func defaultConfig() Config {
	return Config{
		Container:        "vaultwarden",
		ContainerDataDir: "/data",
		Remote:           "r2",
		Bucket:           "vw-backup",
		KeepLocal:        30,
		KeepRemote:       90,
		ScheduleEnabled:  true,
		ScheduleTime:     "03:00",
	}
}

func loadConfig() Config {
	c := defaultConfig()
	b, err := os.ReadFile(cfgFile)
	if err == nil {
		_ = json.Unmarshal(b, &c)
	}
	if c.Container == "" {
		c.Container = "vaultwarden"
	}
	if c.ContainerDataDir == "" {
		c.ContainerDataDir = "/data"
	}
	if c.Remote == "" {
		c.Remote = "r2"
	}
	if c.KeepLocal <= 0 {
		c.KeepLocal = 30
	}
	if c.KeepRemote <= 0 {
		c.KeepRemote = 90
	}
	if c.ScheduleTime == "" {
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

// ---- 加密口令 ----

func getPassphrase() (string, error) {
	b, err := os.ReadFile(passFile)
	if err == nil {
		s := strings.TrimSpace(string(b))
		if s != "" {
			return s, nil
		}
	}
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

