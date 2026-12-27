package main

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
)

func TestBackupVault(t *testing.T) {
	pass := "integration-only"
	v := vault{Version: 1}
	for _, server := range []string{"https://example.invalid", "https://example.invalid/test"} {
		for _, uid := range []string{"a", "b"} {
			a := accountRecord{accountLabel{profileKey(server, uid), server, "测试", "登录名"}, uid, "sensitive-auth", strings.Repeat("ab", 16), false}
			v.put(a)
			v.put(a)
		}
	}
	if len(v.Accounts) != 4 {
		t.Fatal("identity collapse")
	}
	meta, _ := json.Marshal(v.view(""))
	if bytes.Contains(meta, []byte("sensitive-auth")) {
		t.Fatal("public view contains token")
	}
	raw, err := encryptBackup(v, pass)
	if err != nil || bytes.Contains(raw, []byte("example.invalid")) || bytes.Contains(raw, []byte("sensitive-auth")) {
		t.Fatal("unsafe transfer")
	}
	r, err := decryptBackup(raw, pass)
	if err != nil || len(r.Accounts) != 4 || r.Accounts[1].Token != "sensitive-auth" {
		t.Fatal("lost credentials", err)
	}
	if _, err := decryptBackup(raw, "unrelatedpassword"); err == nil {
		t.Fatal("wrong password accepted")
	}
	raw[len(raw)-1] ^= 1
	if _, err := decryptBackup(raw, pass); err == nil {
		t.Fatal("tampered data accepted")
	}
	if _, err := decryptBackup(raw[:10], pass); err == nil {
		t.Fatal("truncated data accepted")
	}
	if _, err := encryptBackup(v, "tiny"); err == nil {
		t.Fatal("short password accepted")
	}
}
