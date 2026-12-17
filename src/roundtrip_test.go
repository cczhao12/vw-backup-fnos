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

	tarFile := filepath.Join(work, "p.tar.gz")
	if err := tarGzDir(work, tarFile); err != nil { t.Fatal("tar:", err) }
	enc := filepath.Join(work, "p.tar.gz.enc")
	if err := encryptFile(context.Background(), tarFile, enc, "test-pass-123"); err != nil { t.Fatal("enc:", err) }
	outDir, _ := os.MkdirTemp("", "vwbk-out-")
	defer os.RemoveAll(outDir)
	dec := filepath.Join(outDir, "d.tar.gz")
	if err := decryptFile(context.Background(), enc, dec, "test-pass-123"); err != nil { t.Fatal("dec:", err) }
	if err := extractTarGz(dec, outDir); err != nil { t.Fatal("extract:", err) }
	b, err := os.ReadFile(filepath.Join(outDir, "db.sqlite3"))
	if err != nil || string(b) != "fake-db-content" { t.Fatalf("db mismatch: %v %q", err, b) }
	a, err := os.ReadFile(filepath.Join(outDir, "attachments", "f.bin"))
	if err != nil || string(a) != "attach" { t.Fatalf("attach mismatch: %v %q", err, a) }
	// 错误口令必须失败
	if err := decryptFile(context.Background(), enc, filepath.Join(outDir, "x.gz"), "wrong-pass"); err == nil {
		t.Fatal("wrong password should fail")
	}
	t.Log("roundtrip OK: tar->encrypt->decrypt->extract, wrong-pass rejected")
}
