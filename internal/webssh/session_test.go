//go:build js && wasm

package webssh

import (
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"io"
	"strings"
	"syscall/js"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
)

// Pair two JavaScript sockets in memory. The first text message is handled
// like a relay acknowledgement, while binary frames carry a real SSH session.
func pairedSocket(t *testing.T) (*wsConn, <-chan struct{}) {
	t.Helper()
	client, server := socket(), socket()
	client.Set("readyState", 1)
	client.Set("peer", server)
	server.Set("peer", client)
	started := make(chan struct{})
	first := js.FuncOf(func(this js.Value, args []js.Value) any { close(started); return nil })
	t.Cleanup(first.Release)
	client.Set("first", first)
	send := function("data", `
 if(typeof data==='string'){this.onmessage({data:'{"ok":true}'}); return}
 if(this.first){this.first();delete this.first}
 if(!this.peer.closed)this.peer.onmessage({data})
 `)
	client.Set("send", send)
	server.Set("send", send)
	old := js.Global().Get("WebSocket")
	js.Global().Set("WebSocket", function("socket", "return function WebSocket(){return socket}").Invoke(client))
	t.Cleanup(func() { js.Global().Set("WebSocket", old) })
	conn := newWSConn(server)
	t.Cleanup(func() { conn.Close() })
	return conn, started
}

func TestSession(t *testing.T) {
	Register()
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(key)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ deny, want string }{
		{"password", "ssh handshake"}, {"challenge", "ssh handshake"}, {"session", "opening session"}, {"pty-req", "requesting pty"}, {"shell", "starting shell"}, {"", ""},
	} {
		t.Run("deny_"+tc.deny, func(t *testing.T) {
			conn, ready := pairedSocket(t)
			cfg := &ssh.ServerConfig{
				PasswordCallback: func(_ ssh.ConnMetadata, p []byte) (*ssh.Permissions, error) {
					if string(p) != "sample" {
						t.Errorf("unexpected password")
					}
					return nil, errors.New("challenge required")
				},
				KeyboardInteractiveCallback: func(_ ssh.ConnMetadata, challenge ssh.KeyboardInteractiveChallenge) (*ssh.Permissions, error) {
					answers, err := challenge("test", "prompt", []string{"code?"}, []bool{false})
					if err != nil {
						return nil, err
					}
					if len(answers) != 1 || answers[0] != "answer" {
						return nil, errors.New("invalid answer")
					}
					return nil, nil
				},
			}
			cfg.AddHostKey(signer)
			opened := make(chan ssh.Channel, 1)
			resized := make(chan struct{}, 1)
			go func() {
				<-ready
				server, channels, requests, err := ssh.NewServerConn(conn, cfg)
				if err != nil {
					return
				}
				defer server.Close()
				go ssh.DiscardRequests(requests)
				for pending := range channels {
					if tc.deny == "session" {
						pending.Reject(ssh.Prohibited, "denied")
						continue
					}
					ch, reqs, err := pending.Accept()
					if err != nil {
						return
					}
					opened <- ch
					for req := range reqs {
						if req.Type == "window-change" {
							resized <- struct{}{}
						}
						req.Reply(tc.deny != req.Type, nil)
					}
				}
			}()
			cb := object()
			cb.Set("onPassword", function("return 'sample'"))
			cb.Set("onKeyboardInteractive", function("return ['answer']"))
			if tc.deny == "password" {
				cb.Set("onKeyboardInteractive", js.Undefined())
				cb.Set("onPassword", function("return Promise.reject(new Error('cancel'))"))
			}
			if tc.deny == "challenge" {
				cb.Set("onKeyboardInteractive", function("return Promise.reject(new Error('cancel'))"))
			}
			cb.Set("onClose", function("state", "return ()=>{state.closed=true}").Invoke(cb))
			h, err := await(js.Global().Get("phosphorSSH").Call("connect", map[string]any{"username": "test", "callbacks": cb}))
			if tc.want != "" {
				if err == nil || !strings.Contains(err.Error(), tc.want) {
					t.Fatal(err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			ch := <-opened
			h.Call("write")
			h.Call("resize")
			for _, data := range []any{"x", js.Global().Get("Uint8Array").New([]any{120})} {
				h.Call("write", data)
				var buf [1]byte
				if _, err := io.ReadFull(ch, buf[:]); err != nil || buf[0] != 'x' {
					t.Fatal(buf, err)
				}
			}
			h.Call("resize", 100, 30)
			select {
			case <-resized:
			case <-time.After(time.Second):
				t.Fatal("resize not received")
			}
			h.Call("disconnect")
			for deadline := time.Now().Add(time.Second); !cb.Get("closed").Truthy(); {
				if time.Now().After(deadline) {
					t.Fatal("close not received")
				}
				time.Sleep(time.Millisecond)
			}
		})
	}
}
