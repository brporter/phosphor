package main

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/brporter/phosphor/internal/cli"
)

func TestCommandDispatch(t *testing.T) {
	previous := os.Args
	defer func() { os.Args = previous }()
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("USERPROFILE", dir)
	os.Args = []string{"phosphor", "--help"}
	main()
	check := func(fail bool, args ...string) {
		t.Helper()
		os.Args = append([]string{"phosphor"}, args...)
		status := 0
		run(func(code int) { status = code })
		if (status != 0) != fail {
			t.Errorf("exit status %d for %v", status, args)
		}
	}
	check(true, "login", "--relay=")
	check(true, "login", "--relay=:invalid")
	check(true, "enroll", "--relay=")
	check(true, "enroll", "--relay=:invalid")
	check(true, "tunnel")
	check(false, "logout")
	if err := cli.SaveMachineConfig(&cli.MachineConfig{}); err != nil {
		t.Fatal(err)
	}
	check(true, "tunnel")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "POST" {
			w.WriteHeader(http.StatusCreated)
			fmt.Fprint(w, `{"id":"test"}`)
			return
		}
		fmt.Fprint(w, `{"addr":"localhost:0","host_key":"invalid"}`)
	}))
	defer srv.Close()
	check(false, "enroll", "--relay", srv.URL, "--api-key", "test")
	cfg, err := cli.LoadMachineConfig()
	if err != nil || cfg.MachineID != "test" {
		t.Fatalf("enrollment failed: %v %v", cfg, err)
	}
	check(true, "tunnel", "--debug")
	blocked := filepath.Join(dir, "blocked")
	if err := os.WriteFile(blocked, nil, 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", blocked)
	t.Setenv("USERPROFILE", blocked)
	check(true, "logout")
}
