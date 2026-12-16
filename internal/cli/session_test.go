package cli

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"golang.org/x/crypto/ssh"
)

type mockHTTP func(*http.Request) (*http.Response, error)

func (f mockHTTP) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

func TestAuthenticationPolling(t *testing.T) {
	oldOpen, oldHTTP := openBrowserFn, http.DefaultTransport
	defer func() { openBrowserFn, http.DefaultTransport = oldOpen, oldHTTP }()
	openBrowserFn = func(string) {}
	for _, tc := range []struct {
		name, start, content, want string
		device, unsaved            bool
	}{
		{"html", "<html>", "text/html", "does not support", false, false},
		{"bad", "!", "application/json", "decode", false, false},
		{"timeout", "{}", "application/json", "timed out", false, false},
		{"browser", "{}", "application/json", "", false, false},
		{"browser save", "{}", "application/json", "save token", false, true},
		{"device save", "{}", "application/json", "save token", true, true},
		{"fetch", "", "", "fetching ssh gateway info", false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			testHome(t)
			if tc.unsaved {
				t.Setenv("HOME", "")
				t.Setenv("USERPROFILE", "")
			}
			t.Setenv("PHOSPHOR_GOOGLE_CLIENT_ID", "local")
			http.DefaultTransport = mockHTTP(func(req *http.Request) (*http.Response, error) {
				body, status := "{}", 200
				switch req.URL.Path {
				case "/api/auth/cli-start":
					body = tc.start
				case "/api/auth/poll":
					if tc.name == "timeout" {
						return nil, io.EOF
					}
					body = `{"status":"complete","id_token":"saved"}`
				case "/api/machines":
					status = 201
				case "/api/ssh-info":
					return nil, io.EOF
				case "/device/code":
					body = `{"device_code":"sample"}`
				case "/token":
					body = `{"id_token":"saved"}`
				default:
					t.Fatal(req.URL.Path)
				}
				return &http.Response{Body: io.NopCloser(strings.NewReader(body)), StatusCode: status, Header: http.Header{"Content-Type": {tc.content}}}, nil
			})
			synctest.Test(t, func(t *testing.T) {
				var err error
				if tc.name == "fetch" {
					_, err = Enroll(t.Context(), EnrollOptions{APIKey: "sample", RelayURL: "https://example.invalid"})
				} else {
					err = Login(t.Context(), "google", "wss://example.invalid", tc.device)
				}
				if tc.want != "" {
					if err == nil || !strings.Contains(err.Error(), tc.want) {
						t.Fatal(err)
					}
				} else {
					if err != nil {
						t.Fatal(err)
					}
					got, err := LoadTokenCache()
					if err != nil || got.AccessToken != "saved" {
						t.Fatal(got, err)
					}
				}
			})
		})
	}
}

func TestBrowserCommand(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	url := "https://example.invalid/"
	openBrowser(url)
	for platform, name := range map[string]string{"darwin": "open", "windows": "rundll32", "linux": "xdg-open"} {
		args := browserCommand(platform, url).Args
		if args[0] != name || args[len(args)-1] != url {
			t.Error(args)
		}
	}
}

type heartbeat struct {
	outcome string
	closed  chan struct{}
	calls   int
}

func (h *heartbeat) Close() error { close(h.closed); return nil }
func (h *heartbeat) SendRequest(_ string, _ bool, _ []byte) (bool, []byte, error) {
	h.calls++
	switch h.outcome {
	case "error":
		return false, nil, errors.New("offline")
	case "timeout", "cancel":
		<-h.closed
	}
	return true, nil, nil
}

func TestKeepalive(t *testing.T) {
	for _, outcome := range []string{"ok", "timeout", "cancel", "error"} {
		t.Run(outcome, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				client := &heartbeat{outcome: outcome, closed: make(chan struct{})}
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				go keepalive(ctx, client, slog.New(slog.DiscardHandler))
				time.Sleep(keepaliveInterval + time.Second)
				synctest.Wait()
				if client.calls != 1 {
					t.Fatal(client.calls)
				}
				if outcome == "cancel" || outcome == "ok" {
					cancel()
					synctest.Wait()
					if outcome == "cancel" {
						client.Close()
					}
					return
				}
				time.Sleep(keepaliveTimeout)
				select {
				case <-client.closed:
				default:
					t.Fatal("keepalive did not close connection")
				}
			})
		})
	}
}

func TestConfigurationErrors(t *testing.T) {
	if err := saveJSON("unused", make(chan bool)); err == nil {
		t.Fatal("encoded a channel")
	}
	if _, err := registerMachine(t.Context(), "", "", "", EnrollOptions{}); err == nil || !strings.Contains(err.Error(), "name") {
		t.Fatal(err)
	}
	if _, err := pinGateway(t.Context(), http.DefaultClient, ":bad", "", EnrollOptions{}); err == nil {
		t.Fatal("accepted invalid gateway URL")
	}
}

func TestRetryUntilCancellation(t *testing.T) {
	testHome(t)
	signer, err := GenerateMachineKey()
	if err != nil {
		t.Fatal(err)
	}
	opts := TunnelOptions{Machine: &MachineConfig{SSHAddr: "missing-port", HostKey: string(ssh.MarshalAuthorizedKey(signer.PublicKey()))}, Signer: signer, Logger: slog.New(slog.DiscardHandler)}
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), 3*time.Minute)
		defer cancel()
		if err := RunTunnel(ctx, opts); err != nil || !errors.Is(ctx.Err(), context.DeadlineExceeded) {
			t.Fatal(err, ctx.Err())
		}
	})
}

func TestForwardRejected(t *testing.T) {
	testHome(t)
	key, err := GenerateMachineKey()
	if err != nil {
		t.Fatal(err)
	}
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	server := &ssh.ServerConfig{NoClientAuth: true}
	server.AddHostKey(key)
	done := make(chan error, 1)
	go func() {
		c, err := l.Accept()
		if err != nil {
			done <- err
			return
		}
		defer c.Close()
		c.SetDeadline(time.Now().Add(5 * time.Second))
		conn, _, reqs, err := ssh.NewServerConn(c, server)
		if err != nil {
			done <- err
			return
		}
		defer conn.Close()
		req := <-reqs
		if req == nil || req.Type != "tcpip-forward" {
			done <- errors.New("missing forward request")
			return
		}
		done <- req.Reply(false, nil)
	}()
	opts := TunnelOptions{Machine: &MachineConfig{SSHAddr: l.Addr().String(), MachineID: "local"}, Signer: key, Logger: slog.New(slog.DiscardHandler)}
	if err := runTunnelOnce(t.Context(), opts, key.PublicKey(), ""); err == nil || !strings.Contains(err.Error(), "requesting reverse forward") {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}
