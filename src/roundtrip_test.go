package main

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestRoundTrip(t *testing.T) {
	work, _ := os.MkdirTemp("", "vwbk-rt-")
	defer os.RemoveAll(work)
	os.WriteFile(filepath.Join(work, "db.sqlite3"), []byte("fake-db-content"), 0o600)
	os.WriteFile(filepath.Join(work, "config.json"), []byte(`{"a":1}`), 0o600)
	os.MkdirAll(filepath.Join(work, "attachments"), 0o700)
	os.WriteFile(filepath.Join(work, "attachments", "f.bin"), []byte("attach"), 0o600)

	outTmp, _ := os.MkdirTemp("", "vwbk-tartmp-")
	defer os.RemoveAll(outTmp)
	tarFile := filepath.Join(outTmp, "p.tar.gz")
	if err := tarGzDir(work, tarFile); err != nil {
		t.Fatal("tar:", err)
	}
	enc := filepath.Join(work, "p.tar.gz.enc")
	if err := encryptFile(context.Background(), tarFile, enc, "test-pass-123"); err != nil {
		t.Fatal("enc:", err)
	}
	outDir, _ := os.MkdirTemp("", "vwbk-out-")
	defer os.RemoveAll(outDir)
	dec := filepath.Join(outDir, "d.tar.gz")
	if err := decryptFile(context.Background(), enc, dec, "test-pass-123"); err != nil {
		t.Fatal("dec:", err)
	}
	if err := extractTarGz(dec, outDir); err != nil {
		t.Fatal("extract:", err)
	}
	b, err := os.ReadFile(filepath.Join(outDir, "db.sqlite3"))
	if err != nil || string(b) != "fake-db-content" {
		t.Fatalf("db mismatch: %v %q", err, b)
	}
	a, err := os.ReadFile(filepath.Join(outDir, "attachments", "f.bin"))
	if err != nil || string(a) != "attach" {
		t.Fatalf("attach mismatch: %v %q", err, a)
	}
	// 错误口令必须失败
	if err := decryptFile(context.Background(), enc, filepath.Join(outDir, "x.gz"), "wrong-pass"); err == nil {
		t.Fatal("wrong password should fail")
	}
	t.Log("roundtrip OK: tar->encrypt->decrypt->extract, wrong-pass rejected")
}

// 回归：tar 输出位于被打包目录内且存在大文件（gzip 已 flush）时，
// 旧逻辑会把正在增长的 payload 当作输入，报 write too long。
func TestTarGzSkipsOutputInSrcDir(t *testing.T) {
	work, _ := os.MkdirTemp("", "vwbk-tar-")
	defer os.RemoveAll(work)
	// 写入 3 个 64KB 文件，保证 tar 过程中 gzip 缓冲已落盘
	big := make([]byte, 64*1024)
	for i := range big {
		big[i] = byte('a' + i%26)
	}
	for _, n := range []string{"a.bin", "db.sqlite3", "z.bin"} {
		if err := os.WriteFile(filepath.Join(work, n), big, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	out := filepath.Join(work, "payload.tar.gz")
	if err := tarGzDir(work, out); err != nil {
		t.Fatalf("tarGzDir 失败: %v", err)
	}

	dst, _ := os.MkdirTemp("", "vwbk-tar-out-")
	defer os.RemoveAll(dst)
	if err := extractTarGz(out, dst); err != nil {
		t.Fatalf("extract 失败: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dst, "payload.tar.gz")); err == nil {
		t.Fatal("输出文件自身不应被打进 tar 包")
	}
	for _, n := range []string{"a.bin", "db.sqlite3", "z.bin"} {
		b, err := os.ReadFile(filepath.Join(dst, n))
		if err != nil || len(b) != len(big) {
			t.Fatalf("文件 %s 解包异常: %v len=%d", n, err, len(b))
		}
	}
}
