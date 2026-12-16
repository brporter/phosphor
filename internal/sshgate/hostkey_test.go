package sshgate

import (
	"golang.org/x/crypto/ssh"
	"log/slog"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestStableHostKey(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "key")
	key, err := LoadOrCreateHostKey(path)
	if err != nil {
		t.Fatal(err)
	}
	saved, err := LoadOrCreateHostKey(path)
	if err != nil || ssh.FingerprintSHA256(saved.PublicKey()) != ssh.FingerprintSHA256(key.PublicKey()) {
		t.Fatal("key did not persist", err)
	}
	registry := NewRegistry()
	gate := NewServer(registry, nil, key, slog.New(slog.DiscardHandler))
	if registry.Count() != 0 || gate.HostPublicKey().Type() != "ssh-ed25519" {
		t.Fatal("unexpected gateway state")
	}
	if err := gate.ListenAndServe(t.Context(), "missing-port"); err == nil {
		t.Fatal("unexpected listener")
	}
	if err := os.WriteFile(path, []byte("bad"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{path, dir, filepath.Join(dir, "missing", "key")} {
		if _, err := LoadOrCreateHostKey(name); err == nil {
			t.Fatalf("unexpected host key %s", name)
		}
	}
}

func TestChannelAddresses(t *testing.T) {
	c := &channelConn{}
	if c.LocalAddr().String() != "ssh-tunnel" || c.RemoteAddr().Network() != "ssh-tunnel" {
		t.Fatal("wrong network")
	}
	if c.SetDeadline(time.Time{}) != nil || c.SetReadDeadline(time.Time{}) != nil || c.SetWriteDeadline(time.Time{}) != nil {
		t.Fatal("unexpected deadline error")
	}
}
