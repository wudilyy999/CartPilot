package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestPrepareRejectsExistingInvalidOperationsKey(t *testing.T) {
	dir := t.TempDir()
	if err := prepare(dir); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "settlement_rpc_key")
	if err := os.WriteFile(path, []byte("malformed\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := prepare(dir); err == nil {
		t.Fatal("部署预检应拒绝格式错误的密钥")
	}
	if got, err := os.ReadFile(path); err != nil || string(got) != "malformed\n" {
		t.Fatalf("预检必须保留原文件，读取错误：%v", err)
	}
}

func TestPrepareRejectsSharedOperationsKey(t *testing.T) {
	dir := t.TempDir()
	if err := prepare(dir); err != nil {
		t.Fatal(err)
	}
	key, err := os.ReadFile(filepath.Join(dir, "arbitration_rpc_key"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "order_lookup_rpc_key"), key, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := prepare(dir); err == nil {
		t.Fatal("订单与售后不应共用运营密钥")
	}
}

func TestPrepareRejectsLookupKeyForReviewReplay(t *testing.T) {
	dir := t.TempDir()
	if err := prepare(dir); err != nil {
		t.Fatal(err)
	}
	key, err := os.ReadFile(filepath.Join(dir, "order_lookup_rpc_key"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "order_review_replay_rpc_key"), key, 0600); err != nil {
		t.Fatal(err)
	}
	if err := prepare(dir); err == nil {
		t.Fatal("查单和评价重放凭据必须分开")
	}
}

func TestPrepareReplacesLegacyCredentialWithoutEditingSource(t *testing.T) {
	dir := t.TempDir()
	oldPath := filepath.Join(dir, "operations_rpc_key")
	const old = "1234567890abcdef1234567890abcdef1234567890abcdef1234567890abcdef\n"
	if err := os.WriteFile(oldPath, []byte(old), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := prepare(dir); err != nil {
		t.Fatal(err)
	}
	currentPath := filepath.Join(dir, "settlement_rpc_key")
	current, err := os.ReadFile(currentPath)
	if err != nil || len(current) == 0 || string(current) == old {
		t.Fatalf("必须生成独立的结算密钥，读取错误：%v", err)
	}
	if err := prepare(dir); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(currentPath); err != nil || string(got) != string(current) {
		t.Fatalf("重复预检必须复用新密钥，读取错误：%v", err)
	}
	if got, err := os.ReadFile(oldPath); err != nil || string(got) != old {
		t.Fatalf("原文件应保留用于核对，读取错误：%v", err)
	}
	if err := os.WriteFile(currentPath, []byte(old), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := prepare(dir); err == nil {
		t.Fatal("预检应拒绝把旧共享值复制为结算密钥")
	}
}
