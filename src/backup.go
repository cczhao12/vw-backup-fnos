package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

// 运行态
type RunState struct {
	mu      sync.RWMutex
	running bool
	step    string
	pct     int
}

func (s *RunState) set(step string, pct int) {
	s.mu.Lock()
	s.step, s.pct = step, pct
	s.mu.Unlock()
}
func (s *RunState) begin() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.running {
		return false
	}
	s.running = true
	return true
}
func (s *RunState) end() {
	s.mu.Lock()
	s.running = false
	s.step = ""
	s.mu.Unlock()
}
func (s *RunState) snapshot() (bool, string, int) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.running, s.step, s.pct
}

var state = &RunState{}

// 备份包内需要收集的文件/目录（相对数据目录）
var optionalEntries = []string{
	"attachments",
	"sends",
	"config.json",
	"rsa_key.pem",
	"rsa_key.der",
	"rsa_key.pub.der",
}

var backupFileRe = regexp.MustCompile(`^vw-\d{8}-\d{6}\.tar\.gz\.enc$`)

func stamp() string {
	return time.Now().Format("20060102-150405")
}

// execCmd 执行外部命令并返回合并输出
func execCmd(ctx context.Context, name string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	var buf bytes.Buffer
	cmd.Stdout = &buf
	cmd.Stderr = &buf
	cmd.Env = os.Environ()
	err := cmd.Run()
	return buf.String(), err
}

// ---------- 工具检测 ----------

type ToolInfo struct {
	Path    string `json:"path"`
	Version string `json:"version"`
}

// 工具检测缓存：避免界面每 4 秒轮询都 exec docker/openssl/rclone 等进程
var (
	toolCacheMu   sync.Mutex
	toolCacheAt   time.Time
	toolCacheData map[string]ToolInfo
)

func checkToolsCached() map[string]ToolInfo {
	toolCacheMu.Lock()
	defer toolCacheMu.Unlock()
	if toolCacheData != nil && time.Since(toolCacheAt) < 60*time.Second {
		return toolCacheData
	}
	d := checkTools()
	toolCacheAt = time.Now()
	toolCacheData = d
	return d
}

func checkTools() map[string]ToolInfo {
	out := map[string]ToolInfo{}
	names := []string{"docker", "openssl"}
	names = append(names, optionalToolNames()...)
	names = append(names, "tar", "python3", "sqlite3")
	for _, name := range names {
		p, err := exec.LookPath(name)
		if err != nil {
			out[name] = ToolInfo{}
			continue
		}
		ver := ""
		// 各工具版本参数不同，只做轻量探测
		switch name {
		case "docker":
			if v, e := execCmd(context.Background(), name, "version", "--format", "{{.Server.Version}}"); e == nil {
				ver = strings.TrimSpace(v)
			}
		case "openssl":
			if v, e := execCmd(context.Background(), name, "version"); e == nil {
				ver = strings.TrimSpace(v)
			}
		case "tar":
			if v, e := execCmd(context.Background(), name, "--version"); e == nil {
				lines := strings.Split(strings.TrimSpace(v), "\n")
				if len(lines) > 0 {
					ver = lines[0]
				}
			}
		case "python3":
			if v, e := execCmd(context.Background(), name, "--version"); e == nil {
				ver = strings.TrimSpace(v)
			}
		case "sqlite3":
			if v, e := execCmd(context.Background(), name, "--version"); e == nil {
				ver = strings.TrimSpace(v)
			}
		}
		out[name] = ToolInfo{Path: p, Version: ver}
	}
	for k, v := range checkOptionalTools() {
		out[k] = v
	}
	return out
}

// ---------- 快照 ----------

// snapshotDB 通过容器内置 /vaultwarden backup 生成一致性数据库快照
// 返回：快照文件在本机的临时路径（由调用方删除）
func snapshotDB(ctx context.Context, cfg Config, workDir string) (string, error) {
	if strings.TrimSpace(cfg.Container) == "" {
		return "", errors.New("未配置 Vaultwarden 容器名")
	}

	// 确认容器在运行
	ps, err := execCmd(ctx, "docker", "inspect", "-f", "{{.State.Running}}", cfg.Container)
	if err != nil {
		return "", fmt.Errorf("容器 %s 不存在或不可访问: %v", cfg.Container, err)
	}
	if strings.TrimSpace(ps) != "true" {
		return "", fmt.Errorf("容器 %s 未在运行", cfg.Container)
	}

	// 先清掉容器内残留的旧快照（异常中断/手动探测留下的 db_*.sqlite3，超过 2 小时）
	cleanupStaleContainerBackups(ctx, cfg)

	// 记录执行前容器内 data 目录已有的 db_*.sqlite3，用于识别本次产物
	before := listContainerBackups(ctx, cfg)

	out, err := execCmd(ctx, "docker", "exec", cfg.Container, "/vaultwarden", "backup")
	if err != nil {
		return "", fmt.Errorf("vaultwarden backup 失败: %v: %s", err, strings.TrimSpace(out))
	}

	// 从输出里拿文件名，例如：
	// Backup to 'data/db_20261217_120342.sqlite3' was successful
	re := regexp.MustCompile(`Backup to '([^']+)'`)
	m := re.FindStringSubmatch(out)
	var base string
	if len(m) == 2 {
		base = filepath.Base(m[1])
	}
	if base == "" {
		// 退化：对比前后文件列表找新增
		after := listContainerBackups(ctx, cfg)
		for f := range after {
			if !before[f] {
				base = f
				break
			}
		}
	}
	if base == "" {
		return "", fmt.Errorf("未能识别备份产物: %s", strings.TrimSpace(out))
	}

	// 校验文件名合法性（防注入）
	if !regexp.MustCompile(`^db_[\w.-]+\.sqlite3$`).MatchString(base) {
		return "", fmt.Errorf("备份文件名异常: %q", base)
	}

	src := filepath.Join(cfg.ContainerDataDir, base)
	dst := filepath.Join(workDir, "db.sqlite3")
	if _, err := execCmd(ctx, "docker", "cp", cfg.Container+":"+src, dst); err != nil {
		// 容器内可能没有 cp 结果在别处，最后清理
		cleanupContainerBackup(cfg, base)
		return "", fmt.Errorf("docker cp 失败: %v", err)
	}

	// 用完删掉容器内中间文件，避免堆积
	cleanupContainerBackup(cfg, base)

	if st, err := os.Stat(dst); err != nil || st.Size() == 0 {
		return "", errors.New("快照文件为空")
	}
	return dst, nil
}

func listContainerBackups(ctx context.Context, cfg Config) map[string]bool {
	res := map[string]bool{}
	out, err := execCmd(ctx, "docker", "exec", cfg.Container, "sh", "-c", "ls -1 "+cfg.ContainerDataDir+"/db_*.sqlite3 2>/dev/null")
	if err != nil {
		return res
	}
	for _, ln := range strings.Split(out, "\n") {
		ln = strings.TrimSpace(ln)
		if ln != "" {
			res[filepath.Base(ln)] = true
		}
	}
	return res
}

// cleanupStaleContainerBackups 清理容器 data 目录中超过 2 小时的 db_*.sqlite3。
// 这些是 Vaultwarden backup 的中间产物：正常路径会在 docker cp 后删除，
// 但进程被 kill 或历史探测会留下完整的密码库副本，不应长期躺在数据目录里。
func cleanupStaleContainerBackups(ctx context.Context, cfg Config) {
	dir := filepath.Clean(cfg.ContainerDataDir)
	// 只接受简单绝对路径，避免拼进 sh -c 时注入
	if !regexp.MustCompile(`^/[A-Za-z0-9_./-]+$`).MatchString(dir) || strings.Contains(dir, "..") {
		return
	}
	cctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	out, err := execCmd(cctx, "docker", "exec", cfg.Container, "sh", "-c",
		fmt.Sprintf("find %s -maxdepth 1 -type f -name 'db_*.sqlite3' -mmin +120 -print -delete 2>/dev/null", dir))
	if err == nil && strings.TrimSpace(out) != "" {
		logInfo("已清理容器内残留的旧快照: " + strings.Join(strings.Fields(strings.TrimSpace(out)), ", "))
	}
}

func cleanupContainerBackup(cfg Config, base string) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	_, _ = execCmd(ctx, "docker", "exec", cfg.Container, "rm", "-f", filepath.Join(cfg.ContainerDataDir, base))
}

// validateSnapshot 用 python3 的 sqlite3 模块检查快照完整性并返回条目数
func validateSnapshot(ctx context.Context, dbPath string) (ciphers int64, users int64, integrity string, err error) {
	script := `
import sqlite3, sys
db = sys.argv[1]
c = sqlite3.connect("file:" + db + "?mode=ro", uri=True)
print("INTEGRITY:" + str(c.execute("PRAGMA integrity_check").fetchone()[0]))
print("CIPHERS:" + str(c.execute("select count(*) from ciphers").fetchone()[0]))
print("USERS:" + str(c.execute("select count(*) from users").fetchone()[0]))
`
	out, e := execCmd(ctx, "python3", "-c", script, dbPath)
	if e != nil {
		return 0, 0, "", fmt.Errorf("sqlite3 模块校验失败: %v: %s", e, strings.TrimSpace(out))
	}
	for _, ln := range strings.Split(out, "\n") {
		ln = strings.TrimSpace(ln)
		switch {
		case strings.HasPrefix(ln, "INTEGRITY:"):
			integrity = strings.TrimPrefix(ln, "INTEGRITY:")
		case strings.HasPrefix(ln, "CIPHERS:"):
			v, _ := strconv.ParseInt(strings.TrimPrefix(ln, "CIPHERS:"), 10, 64)
			ciphers = v
		case strings.HasPrefix(ln, "USERS:"):
			v, _ := strconv.ParseInt(strings.TrimPrefix(ln, "USERS:"), 10, 64)
			users = v
		}
	}
	if integrity == "" {
		return 0, 0, "", fmt.Errorf("无法读取完整性结果: %s", strings.TrimSpace(out))
	}
	if !strings.EqualFold(integrity, "ok") {
		return ciphers, users, integrity, fmt.Errorf("完整性检查未通过: %s", integrity)
	}
	return ciphers, users, integrity, nil
}

// ---------- 打包 ----------

// collectDataFiles 把容器数据目录里的可选文件/目录复制到暂存目录
func collectDataFiles(ctx context.Context, cfg Config, workDir string) []string {
	var got []string
	for _, name := range optionalEntries {
		src := filepath.Join(cfg.ContainerDataDir, name)
		dst := filepath.Join(workDir, name)
		if out, err := execCmd(ctx, "docker", "cp", cfg.Container+":"+src, dst); err != nil {
			// 不存在属于正常情况（例如从未创建过附件）
			_ = out
			continue
		}
		got = append(got, name)
	}
	return got
}

// tarGzDir 把目录打成 .tar.gz
func tarGzDir(srcDir, outFile string) error {
	f, err := os.Create(outFile)
	if err != nil {
		return err
	}
	defer f.Close()
	gw := gzip.NewWriter(f)
	defer gw.Close()
	tw := tar.NewWriter(gw)
	defer tw.Close()

	// 输出文件若位于 srcDir 内，必须跳过它自身：否则会一边写 tar 一边把它当输入读，
	// 头部 size 与实际内容不符，触发 archive/tar: write too long
	outInfo, _ := f.Stat()

	return filepath.Walk(srcDir, func(p string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if outInfo != nil && os.SameFile(outInfo, info) {
			return nil
		}
		rel, err := filepath.Rel(srcDir, p)
		if err != nil {
			return err
		}
		if rel == "." {
			return nil
		}
		hdr, err := tar.FileInfoHeader(info, "")
		if err != nil {
			return err
		}
		hdr.Name = filepath.ToSlash(rel)
		if err := tw.WriteHeader(hdr); err != nil {
			return err
		}
		if info.Mode().IsRegular() {
			fh, err := os.Open(p)
			if err != nil {
				return err
			}
			_, err = io.Copy(tw, fh)
			fh.Close()
			if err != nil {
				return err
			}
		}
		return nil
	})
}

// encryptFile 使用系统 openssl 做 AES-256-CBC + PBKDF2(20万次)
// 与既有脚本/Node 版生成的 .enc 完全兼容
func encryptFile(ctx context.Context, inFile, outFile, pass string) error {
	cmd := exec.CommandContext(ctx, "openssl",
		"enc", "-aes-256-cbc", "-salt", "-pbkdf2", "-iter", "200000",
		"-pass", "env:VWBK_PASS",
		"-in", inFile, "-out", outFile,
	)
	cmd.Env = append(os.Environ(), "VWBK_PASS="+pass)
	var buf bytes.Buffer
	cmd.Stdout = &buf
	cmd.Stderr = &buf
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("openssl 加密失败: %v: %s", err, strings.TrimSpace(buf.String()))
	}
	return nil
}

func decryptFile(ctx context.Context, inFile, outFile, pass string) error {
	cmd := exec.CommandContext(ctx, "openssl",
		"enc", "-d", "-aes-256-cbc", "-pbkdf2", "-iter", "200000",
		"-pass", "env:VWBK_PASS",
		"-in", inFile, "-out", outFile,
	)
	cmd.Env = append(os.Environ(), "VWBK_PASS="+pass)
	var buf bytes.Buffer
	cmd.Stdout = &buf
	cmd.Stderr = &buf
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("openssl 解密失败: %v: %s", err, strings.TrimSpace(buf.String()))
	}
	return nil
}
