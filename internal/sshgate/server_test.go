package sshgate

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/brporter/phosphor/internal/store"
	"github.com/google/uuid"
	"golang.org/x/crypto/ssh"
)

type timedOutListener struct {
	net.Listener
	calls int
}

func (l *timedOutListener) Accept() (net.Conn, error) {
	l.calls++
	if l.calls == 1 {
		return nil, os.ErrDeadlineExceeded
	}
	return nil, net.ErrClosed
}

func TestListenerRetriesOnlyTimeouts(t *testing.T) {
	l := &timedOutListener{}
	s := &Server{}
	if err := s.accept(t.Context(), l); !errors.Is(err, net.ErrClosed) || l.calls != 2 {
		t.Fatalf("%v after %d attempts", err, l.calls)
	}
}

type failingTouch struct {
	*store.Fake
	seen chan uuid.UUID
}

func (db failingTouch) TouchMachine(_ context.Context, id uuid.UUID) error {
	db.seen <- id
	return errors.New("storage offline")
}

func TestTouchFailureDoesNotBreakConnection(t *testing.T) {
	ctx := t.Context()
	db := failingTouch{store.NewFake(), make(chan uuid.UUID, 2)}
	user, err := db.GetOrCreateUser(ctx, "test", "sample", "")
	if err != nil {
		t.Fatal(err)
	}
	key, err := LoadOrCreateHostKey(filepath.Join(t.TempDir(), "key"))
	if err != nil {
		t.Fatal(err)
	}
	machine, err := db.CreateMachine(ctx, user.TenantID, "local", "localhost", ssh.FingerprintSHA256(key.PublicKey()))
	if err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	s := NewServer(NewRegistry(), db, key, slog.New(slog.DiscardHandler))
	go s.accept(ctx, ln)
	client, err := ssh.Dial("tcp", ln.Addr().String(), &ssh.ClientConfig{User: machine.ID.String(), Auth: []ssh.AuthMethod{ssh.PublicKeys(key)}, HostKeyCallback: ssh.FixedHostKey(key.PublicKey()), Timeout: 3 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	if ok, _, err := client.SendRequest("keepalive@openssh.com", true, nil); err != nil || !ok {
		t.Fatal(err)
	}
	client.Close()
	for range 2 {
		select {
		case got := <-db.seen:
			if got != machine.ID {
				t.Error("wrong machine")
			}
		case <-time.After(time.Second):
			t.Fatal("missing last-seen update")
		}
	}
}
