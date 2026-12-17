package main

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

func parseRcloneList(b []byte) ([]RemoteFile, error) {
	// rclone lsjson 输出字段：Name, Size, ModTime, IsDir, ...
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

// LocalFile 本地备份文件
type LocalFile struct {
	Name  string `json:"name"`
	Bytes int64  `json:"bytes"`
	MTime string `json:"mtime"`
}

func listLocal(cfg Config) []LocalFile {
	ents, err := os.ReadDir(localDirPath(cfg))
	if err != nil {
		return nil
	}
	var out []LocalFile
	for _, e := range ents {
		if e.IsDir() || !backupFileRe.MatchString(e.Name()) {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		out = append(out, LocalFile{
			Name:  e.Name(),
			Bytes: info.Size(),
			MTime: info.ModTime().Format(time.RFC3339),
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].MTime > out[j].MTime })
	return out
}

// RunBackup 执行一次完整备份
func RunBackup() (res map[string]interface{}, err error) {
	if !state.begin() {
		return nil, fmt.Errorf("已有备份任务在运行")
	}
	defer state.end()

	cfg := loadConfig()
	pass, err := getPassphrase()
	if err != nil {
		return nil, fmt.Errorf("无法读取加密口令: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
	defer cancel()

	workDir, err := os.MkdirTemp("", "vwbk-work-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(workDir)

	outDir, err := os.MkdirTemp("", "vwbk-out-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(outDir)

	fail := func(msg string) (map[string]interface{}, error) {
		logError(msg)
		cfg.LastRunAt = time.Now().Format(time.RFC3339)
		cfg.LastStatus = "failed"
		cfg.LastMessage = msg
		_ = saveConfig(cfg)
		return nil, fmt.Errorf("%s", msg)
	}

	// 1. 数据库一致性快照
	state.set("生成数据库快照", 10)
	logInfo("开始备份：请求 Vaultwarden 内置 backup 生成快照")
	dbPath, err := snapshotDB(ctx, cfg, workDir)
	if err != nil {
		return fail("快照失败: " + err.Error())
	}

	// 2. 完整性校验
	state.set("校验快照", 30)
	ciphers, users, integrity, err := validateSnapshot(ctx, dbPath)
	if err != nil {
		return fail("快照校验失败: " + err.Error())
	}
	logInfo(fmt.Sprintf("快照校验通过：integrity=%s，条目数=%d，用户数=%d", integrity, ciphers, users))

	// 3. 收集附件/配置
	state.set("收集附件与配置", 45)
	got := collectDataFiles(ctx, cfg, workDir)
	logInfo("已收集：" + strings.Join(got, ", "))

	// 4. 打包
	state.set("打包", 60)
	outName := "vw-" + stamp() + ".tar.gz.enc"
	outFile := filepath.Join(outDir, outName)
	tarFile := filepath.Join(workDir, "payload.tar.gz")
	if err := tarGzDir(workDir, tarFile); err != nil {
		return fail("打包失败: " + err.Error())
	}

	// 5. 加密
	state.set("加密", 70)
	if err := encryptFile(ctx, tarFile, outFile, pass); err != nil {
		return fail(err.Error())
	}
	st, err := os.Stat(outFile)
	if err != nil || st.Size() == 0 {
		return fail("加密产物为空")
	}
	bytes := st.Size()
	logInfo(fmt.Sprintf("加密包完成：%s（%d 字节）", outName, bytes))

	// 6. 上传 R2
	state.set("上传到 R2", 82)
	if err := writeRcloneConfig(cfg); err != nil {
		return fail("rclone 配置失败: " + err.Error())
	}
	target := fmt.Sprintf("%s:%s/", cfg.Remote, cfg.Bucket)
	out, err := execCmd(ctx, "rclone", rcloneArgs(cfg, "copy", outFile, target, "--s3-no-check-bucket", "--retries", "3")...)
	if err != nil {
		return fail("rclone 上传失败: " + strings.TrimSpace(out))
	}

	// 7. 校验大小
	state.set("校验上传结果", 92)
	szOut, err := execCmd(ctx, "rclone", rcloneArgs(cfg, "size", fmt.Sprintf("%s:%s/%s", cfg.Remote, cfg.Bucket, outName), "--json")...)
	if err != nil {
		return fail("rclone 校验失败: " + strings.TrimSpace(szOut))
	}
	var sz struct {
		Bytes int64 `json:"bytes"`
	}
	if len(szOut) > 0 && szOut[0] == '{' {
		_ = json.Unmarshal([]byte(szOut), &sz)
	}
	if sz.Bytes != 0 && sz.Bytes != bytes {
		return fail(fmt.Sprintf("上传校验失败：本地 %d 字节，远端 %d 字节", bytes, sz.Bytes))
	}

	// 8. 本地留副本（目录可配置；用于再接一层飞牛备份→百度网盘）
	lDir := localDirPath(cfg)
	if err := os.MkdirAll(lDir, 0o755); err == nil {
		src, e1 := os.Open(outFile)
		dst, e2 := os.Create(filepath.Join(lDir, outName))
		if e1 == nil && e2 == nil {
			_, _ = dst.ReadFrom(src)
		}
		if src != nil {
			src.Close()
		}
		if dst != nil {
			dst.Close()
		}
	}

	// 9. 清理旧备份
	state.set("清理旧备份", 97)
	_, _ = execCmd(ctx, "rclone", rcloneArgs(cfg, "delete", target, "--min-age", fmt.Sprintf("%dd", cfg.KeepRemote), "--include", "vw-*.tar.gz.enc")...)
	pruneLocal(cfg, cfg.KeepLocal)

	logInfo("===== 备份成功 =====")
	cfg.LastRunAt = time.Now().Format(time.RFC3339)
	cfg.LastStatus = "success"
	cfg.LastMessage = fmt.Sprintf("成功，%d 个条目，打包 %d 字节", ciphers, bytes)
	cfg.LastFile = outName
	cfg.LastBytes = bytes
	_ = saveConfig(cfg)

	return map[string]interface{}{
		"ok":      true,
		"file":    outName,
		"bytes":   bytes,
		"ciphers": ciphers,
		"users":   users,
	}, nil
}

func pruneLocal(cfg Config, keep int) {
	if keep <= 0 {
		return
	}
	files := listLocal(cfg)
	if len(files) <= keep {
		return
	}
	// listLocal 已按时间倒序
	for _, f := range files[keep:] {
		_ = os.Remove(filepath.Join(localDirPath(cfg), f.Name))
	}
}

// VerifyBackup 下载并解密校验指定备份包（不动线上数据）
func VerifyBackup(name string) (map[string]interface{}, error) {
	if !backupFileRe.MatchString(name) {
		return nil, fmt.Errorf("无效的备份文件名")
	}
	cfg := loadConfig()
	pass, err := getPassphrase()
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Minute)
	defer cancel()

	dir, err := os.MkdirTemp("", "vwbk-verify-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)

	if err := writeRcloneConfig(cfg); err != nil {
		return nil, err
	}
	src := fmt.Sprintf("%s:%s/%s", cfg.Remote, cfg.Bucket, name)
	out, err := execCmd(ctx, "rclone", rcloneArgs(cfg, "copy", src, dir, "--s3-no-check-bucket")...)
	if err != nil {
		return nil, fmt.Errorf("下载失败: %v: %s", err, strings.TrimSpace(out))
	}
	enc := filepath.Join(dir, name)
	tarPath := filepath.Join(dir, "payload.tar.gz")
	if err := decryptFile(ctx, enc, tarPath, pass); err != nil {
		return nil, err
	}
	if err := extractTarGz(tarPath, dir); err != nil {
		return nil, err
	}
	db := filepath.Join(dir, "db.sqlite3")
	if _, err := os.Stat(db); err != nil {
		return nil, fmt.Errorf("解密包中没有 db.sqlite3")
	}
	ciphers, users, integrity, err := validateSnapshot(ctx, db)
	if err != nil {
		return nil, err
	}
	_, attErr := os.Stat(filepath.Join(dir, "attachments"))
	return map[string]interface{}{
		"ok":          strings.EqualFold(integrity, "ok"),
		"integrity":   integrity,
		"ciphers":     ciphers,
		"users":       users,
		"attachments": attErr == nil,
	}, nil
}

func extractTarGz(tarFile, dst string) error {
	f, err := os.Open(tarFile)
	if err != nil {
		return err
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return err
	}
	defer gz.Close()
	tr := tar.NewReader(gz)
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
		if strings.Contains(hdr.Name, "..") {
			return fmt.Errorf("非法的压缩包路径: %s", hdr.Name)
		}
		p := filepath.Join(dst, hdr.Name)
		if hdr.FileInfo().IsDir() {
			_ = os.MkdirAll(p, 0o700)
			continue
		}
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			return err
		}
		nf, err := os.Create(p)
		if err != nil {
			return err
		}
		_, err = io.Copy(nf, tr)
		nf.Close()
		if err != nil {
			return err
		}
	}
	return nil
}
