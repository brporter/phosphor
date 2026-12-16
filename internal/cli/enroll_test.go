package cli

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
)

func testHome(t *testing.T) string {
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("USERPROFILE", dir)
	return filepath.Join(dir, ".config", "phosphor")
}

func TestEnrollmentRoundTrip(t *testing.T) {
	dir := testHome(t)
	if err := SaveTokenCache(&TokenCache{AccessToken: "test"}); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "POST" && r.Header.Get("Authorization") != "Bearer test" {
			t.Error("cached token not supplied")
		}
		switch r.URL.Path {
		case "/api/machines":
			body, _ := io.ReadAll(r.Body)
			if r.Method != "POST" || !strings.Contains(string(body), "ssh-ed25519 ") {
				t.Errorf("unexpected enrollment request")
			}
			w.WriteHeader(201)
			fmt.Fprint(w, `{"id":"sample"}`)
		case "/api/ssh-info":
			fmt.Fprint(w, `{"addr":"host:2222","host_key":"public"}`)
		default:
			t.Error(r.URL.Path)
		}
	}))
	defer srv.Close()
	got, err := Enroll(t.Context(), EnrollOptions{RelayURL: srv.URL + "/", SSHDAddr: "localhost:2222"})
	if err != nil {
		t.Fatal(err)
	}
	want := MachineConfig{MachineID: "sample", RelayURL: srv.URL + "/", HostKey: "public", SSHAddr: "host:2222", SSHDAddr: "localhost:2222"}
	saved, err := LoadMachineConfig()
	if err != nil || *saved != want || *got != want {
		t.Fatalf("saved=%+v got=%+v err=%v", saved, got, err)
	}
	if _, err := LoadMachineKey(); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{machineKeyFile, machineConfigFile} {
		info, err := os.Stat(filepath.Join(dir, name))
		if err != nil || info.Mode().Perm()&0077 != 0 {
			t.Fatal("permissions", name, err)
		}
	}
	if httpBaseURL("wss://example/") != "https://example" || httpBaseURL("ws://example/") != "http://example" {
		t.Fatal("invalid base URL")
	}
}

func TestEnrollmentFailure(t *testing.T) {
	for _, tc := range []struct {
		status             int
		create, info, want string
	}{
		{400, "bad", "", "decoding enrollment"},
		{403, `{"error":"denied"}`, "", "denied"},
		{503, "{}", "", "503"},
		{201, "{}", "bad", "decoding ssh gateway"},
		{201, "{}", "{}", "did not provide"},
		{201, "{}", `{"addr":"host","host_key":"key"}`, "saving machine"},
	} {
		t.Run(tc.want, func(t *testing.T) {
			dir := testHome(t)
			if err := os.MkdirAll(filepath.Join(dir, machineConfigFile), 0700); err != nil {
				t.Fatal(err)
			}
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method == "POST" {
					w.WriteHeader(tc.status)
					fmt.Fprint(w, tc.create)
					return
				}
				fmt.Fprint(w, tc.info)
			}))
			defer srv.Close()
			_, err := Enroll(t.Context(), EnrollOptions{RelayURL: srv.URL, Name: "test", APIKey: "local"})
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatal(err)
			}
		})
	}
}

func TestLocalFilesAndInvalidURLs(t *testing.T) {
	dir := testHome(t)
	if _, err := LoadMachineKey(); !os.IsNotExist(err) {
		t.Fatal(err)
	}
	if _, err := LoadMachineConfig(); !os.IsNotExist(err) {
		t.Fatal(err)
	}
	for _, name := range []string{machineConfigFile, "tokens.json"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("!"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := LoadMachineConfig(); err == nil {
		t.Fatal("accepted invalid config")
	}
	if _, err := LoadTokenCache(); err == nil {
		t.Fatal("accepted invalid cache")
	}
	for _, opts := range []EnrollOptions{{RelayURL: ":bad"}, {APIKey: "sample", RelayURL: ":bad"}, {APIKey: "sample", RelayURL: "invalid://example"}} {
		if _, err := Enroll(t.Context(), opts); err == nil {
			t.Fatal("accepted invalid URL")
		}
	}
	if err := Login(t.Context(), "google", ":bad", false); err == nil {
		t.Fatal("accepted invalid login URL")
	}
	if err := os.Remove(filepath.Join(dir, machineKeyFile)); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(dir, machineKeyFile), 0700); err != nil {
		t.Fatal(err)
	}
	if _, err := GenerateMachineKey(); err == nil {
		t.Fatal("key path is a directory")
	}
	t.Setenv("HOME", "")
	t.Setenv("USERPROFILE", "")
	_, a := LoadMachineConfig()
	_, b := LoadMachineKey()
	_, c := GenerateMachineKey()
	_, d := LoadTokenCache()
	_, e := Enroll(t.Context(), EnrollOptions{APIKey: "sample"})
	for i, err := range []error{a, b, c, d, e, SaveMachineConfig(nil), SaveTokenCache(nil), ClearTokenCache()} {
		if err == nil {
			t.Fatalf("expected missing home error %d", i)
		}
	}
}

func TestDeviceLoginWithLocalProvider(t *testing.T) {
	testHome(t)
	orig := deviceCodeConfigs["google"]
	defer func() { deviceCodeConfigs["google"] = orig }()
	p := orig
	t.Setenv(p.ClientIDEnv, "local")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/device":
			fmt.Fprint(w, `{"device_code":"example"}`)
		case "/token":
			fmt.Fprint(w, `{"access_token":"test","refresh_token":"second"}`)
		default:
			http.Error(w, "invalid", 400)
		}
	}))
	defer srv.Close()
	p.DeviceAuthURL = srv.URL + "/device"
	p.TokenURL = srv.URL + "/token"
	deviceCodeConfigs["google"] = p
	if err := Login(t.Context(), "GOOGLE", "", true); err != nil {
		t.Fatal(err)
	}
	saved, err := LoadTokenCache()
	if err != nil || saved.AccessToken != "test" || saved.RefreshToken != "second" || saved.Provider != "google" {
		t.Fatal(saved, err)
	}
	p.TokenURL = srv.URL + "/invalid"
	deviceCodeConfigs["google"] = p
	if err := Login(t.Context(), "google", "", true); err == nil {
		t.Fatal("expected token error")
	}
	p.DeviceAuthURL = srv.URL + "/invalid"
	deviceCodeConfigs["google"] = p
	if err := Login(t.Context(), "google", "", true); err == nil {
		t.Fatal("expected device error")
	}
}

func TestTunnelLocalFailures(t *testing.T) {
	testHome(t)
	opts := TunnelOptions{Machine: &MachineConfig{}, Logger: slog.New(slog.DiscardHandler)}
	if err := RunTunnel(t.Context(), opts); err == nil {
		t.Fatal("expected missing gateway key")
	}
	signer, err := GenerateMachineKey()
	if err != nil {
		t.Fatal(err)
	}
	opts.Signer = signer
	opts.Machine.HostKey = string(ssh.MarshalAuthorizedKey(signer.PublicKey()))
	opts.Machine.SSHAddr = "missing-port"
	ctx, cancel := context.WithTimeout(t.Context(), time.Millisecond*50)
	defer cancel()
	if err := RunTunnel(ctx, opts); err != nil {
		t.Fatal(err)
	}
	a, b := net.Pipe()
	defer b.Close()
	bridgeToSSHD(ctx, a, "invalid", opts.Logger)
	if _, err := b.Read(make([]byte, 1)); err != io.EOF {
		t.Fatal(err)
	}
}

func TestClosedListener(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	l.Close()
	if err := forwardConnections(t.Context(), l, "", slog.Default()); err == nil {
		t.Fatal("closed listener accepted")
	}
}

// An empty source fails Ed25519 generation. Exactly one seed lets key
// generation succeed but leaves no bytes for the OpenSSH check value.
func TestKeyEntropyFailures(t *testing.T) {
	testHome(t)
	source := rand.Reader
	defer func() { rand.Reader = source }()
	for _, n := range []int64{0, ed25519.SeedSize} {
		rand.Reader = io.LimitReader(source, n)
		if _, err := GenerateMachineKey(); err == nil {
			t.Fatalf("key succeeded with only %d random bytes", n)
		}
	}
}
