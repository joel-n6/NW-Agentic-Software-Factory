package main

import (
	"net"
	"os"
	"path/filepath"
	"testing"
)

func TestReviewSocketIsPrivateAndOwned(t *testing.T) {
	dir, err := os.MkdirTemp("/tmp", "factory-review-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	if err := os.Chmod(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if sock, _, err := listenReview(dir); err == nil {
		sock.Close()
		t.Fatal("open directory exposed reviewer")
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(t.TempDir(), "alias")
	if err := os.Symlink(dir, alias); err != nil {
		t.Fatal(err)
	}
	if sock, _, err := listenReview(alias); err == nil {
		sock.Close()
		t.Fatal("symlink was accepted as private review directory")
	}
	review, path, err := listenReview(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer review.Close()
	info, err := os.Lstat(path)
	if err != nil || info.Mode() != os.ModeSocket|0o600 {
		t.Fatalf("incorrect review socket mode: %v %v", info, err)
	}
	if other, _, err := listenReview(dir); err == nil {
		other.Close()
		t.Fatal("existing review socket was replaced")
	}
	conn, err := net.Dial("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	conn.Close()
	if err := review.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(path); !os.IsNotExist(err) {
		t.Fatalf("closed review socket was retained: %v", err)
	}
}
