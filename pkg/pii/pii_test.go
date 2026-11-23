package pii

import (
	"bytes"
	"testing"
)

func key(b byte) []byte { return bytes.Repeat([]byte{b}, 32) }

func TestSealOpenRotateAndAAD(t *testing.T) {
	v1, err := New(map[uint16][]byte{1: key(1)}, 1, key(9))
	if err != nil {
		t.Fatal(err)
	}
	old := v1.Seal("13812345678", "user.phone")
	if bytes.Contains(old, []byte("13812345678")) {
		t.Fatal("plaintext leaked")
	}
	v2, _ := New(map[uint16][]byte{1: key(1), 2: key(2)}, 2, key(9))
	if got, err := v2.Open(old, "user.phone"); err != nil || got != "13812345678" {
		t.Fatalf("open old = %q, %v", got, err)
	}
	fresh := v2.Seal("x", "a")
	if fresh[0] != 0 || fresh[1] != 2 {
		t.Fatalf("version prefix = %v", fresh[:2])
	}
	if _, err := v2.Open(old, "address.detail"); err == nil {
		t.Fatal("opened with wrong aad")
	}
	if _, err := v1.Open(fresh, "a"); err == nil {
		t.Fatal("opened unknown version")
	}
	if !bytes.Equal(v1.Digest("13812345678"), v2.Digest("13812345678")) || bytes.Equal(v1.Digest("1"), v1.Digest("2")) {
		t.Fatal("digest not stable or not distinct")
	}
	if MaskPhone("13812345678") != "138****5678" {
		t.Fatal("mask")
	}
}
