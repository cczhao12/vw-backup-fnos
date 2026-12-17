//go:build lite

package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
)

// ==================== Lite 版：纯本地，不含任何云端/网络代码 ====================

// CloudFields Lite 版为空结构（JSON 里不会出现 remote/bucket/account 等字段）
type CloudFields struct{}

func cloudEnabled() bool { return false }

func optionalToolNames() []string { return nil }

func checkOptionalTools() map[string]ToolInfo { return nil }

func applyCloudDefaults(c *Config) {}

func maskCloudFields(c *Config) {}

func cloudOverviewExtra(cfg Config) map[string]interface{} {
	return map[string]interface{}{}
}

func cloudApplyConfigPatch(c *Config, b map[string]interface{}) {}

func cloudAfterConfigSaved(c Config) {}

func cloudUpload(ctx context.Context, cfg Config, outFile, outName string, bytes int64) error {
	return nil
}

func cloudPrune(cfg Config) error { return nil }

// fetchForVerify Lite 版从本地备份目录取文件
func fetchForVerify(ctx context.Context, cfg Config, name, dir string) error {
	src := filepath.Join(localDirPath(cfg), name)
	b, err := os.ReadFile(src)
	if err != nil {
		return errors.New("找不到本地备份文件: " + name)
	}
	return os.WriteFile(filepath.Join(dir, name), b, 0o600)
}

// notifyFailure Lite 版无网络功能，空实现
func notifyFailure(cfg Config, msg string) {}

func cloudTest(c Config) (map[string]interface{}, error) {
	return nil, errors.New("Lite 版不支持云端功能")
}
