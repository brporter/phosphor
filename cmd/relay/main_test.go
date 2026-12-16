package main

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/pem"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/brporter/phosphor/internal/sshgate"
)

func TestGatewayAddress(t *testing.T) {
	t.Setenv("SSH_HOST_KEY_FILE", "")
	if sshHostKeyPath() != "/etc/phosphor/ssh_host_key" {
		t.Fatal("unexpected default key path")
	}
	t.Setenv("SSH_PUBLIC_ADDR", "")
	if got := sshPublicAddr("https://example.org", "127.0.0.1:1234"); got != "example.org:1234" {
		t.Fatal(got)
	}
	if got := sshPublicAddr(":", "invalid"); got != "localhost:2222" {
		t.Fatal(got)
	}
	t.Setenv("SSH_PUBLIC_ADDR", "example.net:443")
	if got := sshPublicAddr("", ""); got != "example.net:443" {
		t.Fatal(got)
	}
}
func TestDebugListenerStops(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	registry := sshgate.NewRegistry()
	logger := slog.New(slog.DiscardHandler)
	runDebugListener(ctx, "127.0.0.1:0", "", registry, logger)
	runDebugListener(ctx, "invalid", "machine", registry, logger)
	runDebugListener(ctx, "127.0.0.1:0", "machine", registry, logger)
}

type offlineTransport struct{}

func (offlineTransport) RoundTrip(*http.Request) (*http.Response, error) {
	return nil, fmt.Errorf("offline")
}
func TestStartupErrors(t *testing.T) {
	t.Chdir(t.TempDir())
	for _, name := range []string{"ADDR", "BASE_URL", "DATABASE_URL", "API_KEY_SECRET", "SSH_ADDR", "SSH_HOST_KEY_FILE", "SSH_DEBUG_LISTEN", "OTEL_EXPORTER_OTLP_METRICS_ENDPOINT", "APPLE_TEAM_ID", "APPLE_KEY_ID", "APPLE_PRIVATE_KEY"} {
		t.Setenv(name, "")
	}
	check := func() {
		status := 0
		run(func(code int) { status = code })
		if status != 1 {
			t.Errorf("exit code %d", status)
		}
	}
	check()
	t.Setenv("DATABASE_URL", "postgres://%")
	check()
	db := os.Getenv("TEST_DATABASE_URL")
	if db == "" {
		t.Skip("TEST_DATABASE_URL required for startup")
	}
	t.Setenv("DATABASE_URL", db)
	prev := http.DefaultTransport
	http.DefaultTransport = offlineTransport{}
	defer func() { http.DefaultTransport = prev }()
	for _, provider := range []string{"MICROSOFT", "GOOGLE", "APPLE"} {
		t.Setenv(provider+"_CLIENT_ID", "test")
	}
	dir := t.TempDir()
	t.Setenv("SSH_HOST_KEY_FILE", dir)
	check()
	t.Setenv("APPLE_TEAM_ID", "team")
	t.Setenv("APPLE_KEY_ID", "test")
	t.Setenv("APPLE_PRIVATE_KEY", "bad")
	check()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	data, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("APPLE_PRIVATE_KEY", string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: data})))
	t.Setenv("SSH_HOST_KEY_FILE", filepath.Join(dir, "host"))
	t.Setenv("ADDR", "missing-port")
	t.Setenv("SSH_ADDR", "127.0.0.1:0")
	t.Setenv("DEV_MODE", "1")
	t.Setenv("SSH_DEBUG_LISTEN", "missing-port")
	// Malformed listener addresses trigger graceful shutdown without opening a public port.
	receiver := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/x-protobuf")
	}))
	defer receiver.Close()
	t.Setenv("OTEL_EXPORTER_OTLP_METRICS_ENDPOINT", receiver.URL+"/v1/metrics")
	start := func() {
		done := make(chan struct{})
		go func() { main(); close(done) }()
		select {
		case <-done:
		case <-time.After(10 * time.Second):
			t.Fatal("shutdown timed out")
		}
	}
	start()
	// Fail the other listener and give the plaintext metrics endpoint a
	// TLS configuration, which the exporter must reject before connecting.
	t.Setenv("ADDR", "127.0.0.1:0")
	t.Setenv("SSH_ADDR", "missing-port")
	tls := httptest.NewTLSServer(http.NotFoundHandler())
	defer tls.Close()
	cert := filepath.Join(dir, "cert.pem")
	if err := os.WriteFile(cert, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: tls.Certificate().Raw}), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("OTEL_EXPORTER_OTLP_METRICS_CERTIFICATE", cert)
	start()
}

func TestDebugConnections(t *testing.T) {
	for _, offline := range []bool{true, false} {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		dial := func(machine string) (net.Conn, error) {
			if machine != "test" || offline {
				return nil, io.EOF
			}
			a, b := net.Pipe()
			go func() { defer b.Close(); io.Copy(b, b) }()
			return a, nil
		}
		go serveDebugConnections(ctx, ln, "test", dial, slog.New(slog.DiscardHandler))
		conn, err := net.DialTimeout("tcp", ln.Addr().String(), time.Second)
		if err != nil {
			t.Fatal(err)
		}
		defer conn.Close()
		conn.SetDeadline(time.Now().Add(time.Second))
		if !offline {
			if _, err := conn.Write([]byte("x")); err != nil {
				t.Fatal(err)
			}
		}
		var b [1]byte
		_, err = io.ReadFull(conn, b[:])
		if offline && err != io.EOF || !offline && (err != nil || b[0] != 'x') {
			t.Fatal(b, err)
		}
	}
}
