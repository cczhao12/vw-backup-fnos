//go:build !lite

package main

import "testing"

func TestClassifyCloudTestError(t *testing.T) {
	// 用户实际遇到的错误：限定单桶的 Token 列 remote: → 403 AccessDenied
	real := "ERROR : : error listing: AccessDenied: Access Denied status code: 403, request id: , host id: 2026/12/17 22:24:16 Failed to lsd with 2 errors: last error was: AccessDenied: Access Denied status code: 403"
	if got := classifyCloudTestError(real); got != "denied" {
		t.Fatalf("403 AccessDenied 应归类为 denied，实际 %q", got)
	}
	cases := map[string]struct {
		in   string
		want string
	}{
		"nosuchbucket": {"ERROR : : error listing: NoSuchBucket: The specified bucket does not exist status code: 404", "notfound"},
		"not found":    {"directory not found", "notfound"},
		"404":          {"RequestInit: ... status code: 404", "notfound"},
		"bad creds":    {"InvalidAccessKeyId: The Access Key Id you provided does not exist", "other"},
		"signature":    {"SignatureDoesNotMatch: The request signature we calculated does not match", "other"},
		"empty":        {"", "other"},
	}
	for name, c := range cases {
		if got := classifyCloudTestError(c.in); got != c.want {
			t.Errorf("%s: want %q got %q", name, c.want, got)
		}
	}
}
