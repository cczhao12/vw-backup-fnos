package main

import (
	"net/http/httptest"
	"testing"
)

func TestIsAdminReq(t *testing.T) {
	old := listenAddr
	defer func() { listenAddr = old }()

	// 生产模式（unix socket，listenAddr 为空）：必须带合法的管理员头
	listenAddr = ""
	r := httptest.NewRequest("GET", "/api/overview", nil)
	if isAdminReq(r) {
		t.Error("缺头在生产模式必须拒绝")
	}
	r.Header.Set("X-Trim-Isadmin", "false")
	if isAdminReq(r) {
		t.Error("false 必须拒绝")
	}
	r.Header.Set("X-Trim-Isadmin", "true")
	if !isAdminReq(r) {
		t.Error("true 应放行")
	}
	r.Header.Set("X-Trim-Isadmin", "1")
	if !isAdminReq(r) {
		t.Error("1 应放行")
	}

	// 本地调试模式（VWB_LISTEN 非空）：允许缺头
	listenAddr = "127.0.0.1:8899"
	if !isAdminReq(httptest.NewRequest("GET", "/api/overview", nil)) {
		t.Error("本地调试模式缺头应放行")
	}
	r2 := httptest.NewRequest("GET", "/api/overview", nil)
	r2.Header.Set("X-Trim-Isadmin", "false")
	if isAdminReq(r2) {
		t.Error("本地调试模式显式 false 仍应拒绝")
	}
}
