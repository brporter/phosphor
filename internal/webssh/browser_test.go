//go:build js && wasm

package webssh

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"io"
	"strings"
	"syscall/js"
	"testing"
	"time"

	"github.com/brporter/phosphor/internal/sshkeys"
	"golang.org/x/crypto/ssh"
)

// Use the in-process JS runtime for callbacks. No test contacts a relay.
func object() js.Value              { return js.Global().Get("Object").New() }
func function(args ...any) js.Value { return js.Global().Get("Function").New(args...) }

func TestPromiseSettlement(t *testing.T) {
	promise := js.Global().Get("Promise")
	for _, v := range []js.Value{js.ValueOf("value"), promise.Call("resolve", "value")} {
		if got, err := await(v); err != nil || got.String() != "value" {
			t.Fatalf("value %v error %v", got, err)
		}
	}
	for _, tc := range []struct {
		reason js.Value
		want   string
	}{
		{js.Undefined(), "rejected"},
		{js.Global().Get("Error").New("cancelled"), "cancelled"},
		{object(), "<object>"},
	} {
		if _, err := await(promise.Call("reject", tc.reason)); err == nil || err.Error() != tc.want {
			t.Fatalf("%v", err)
		}
	}
}

func socket() js.Value {
	ws := object()
	ws.Set("addEventListener", function("name", "listener", `this["on" + name] = listener`))
	ws.Set("removeEventListener", function("name", "listener", `delete this["on" + name]`))
	ws.Set("send", function("bytes", "this.sent = bytes"))
	ws.Set("close", function("this.closed=true"))
	return ws
}

func TestSocketFrames(t *testing.T) {
	ws := socket()
	conn := newWSConn(ws)
	if conn.LocalAddr().String() != "websocket" || conn.RemoteAddr().Network() != "websocket" {
		t.Fatal("unexpected network")
	}
	if conn.SetDeadline(time.Time{}) != nil || conn.SetWriteDeadline(time.Time{}) != nil || conn.SetReadDeadline(time.Time{}) != nil {
		t.Fatal("unexpected deadline error")
	}
	if ws.Get("binaryType").String() != "arraybuffer" {
		t.Fatal("binary transport disabled")
	}
	payload := []byte("example")
	n, err := conn.Write(payload)
	if n != len(payload) || err != nil {
		t.Fatal(n, err)
	}
	ws.Call("onmessage", map[string]any{"data": "ignored"})
	ws.Call("onmessage", map[string]any{"data": ws.Get("sent")})
	ws.Call("onclose")
	ws.Call("onerror")
	got, err := io.ReadAll(conn)
	if err != nil || !bytes.Equal(got, payload) {
		t.Fatal(got, err)
	}
	if _, err := conn.Write(nil); err != io.ErrClosedPipe {
		t.Fatal(err)
	}
	conn.Close()
	if !ws.Get("closed").Bool() {
		t.Fatal("socket remained open")
	}
}

func TestCloseUnblocksRead(t *testing.T) {
	conn := newWSConn(socket())
	go func() { time.Sleep(time.Millisecond); conn.Close() }()
	if _, err := conn.Read(make([]byte, 1)); err != io.EOF {
		t.Fatal(err)
	}
}

func TestPrelude(t *testing.T) {
	for _, tc := range []struct{ event, message, want string }{
		{"message", `{"ok":true}`, ""},
		{"message", "bad", "invalid auth ack"},
		{"message", `{"ok":false,"error":"expired"}`, "expired"},
		{"message", "{}", "authentication rejected"},
		{"close", "", "websocket closed before auth"},
		{"error", "", "websocket error before auth"},
	} {
		t.Run(tc.event+tc.want, func(t *testing.T) {
			ws := socket()
			ws.Set("readyState", 1)
			go func() {
				time.Sleep(time.Millisecond)
				ws.Call("onopen")
				ws.Call("on"+tc.event, map[string]any{"data": tc.message})
			}()
			err := openAndAuth(ws, "sample")
			if err == nil && tc.want != "" || err != nil && err.Error() != tc.want {
				t.Fatal(err)
			}
			if ws.Get("sent").String() != `{"token":"sample"}` || !ws.Get("onmessage").IsUndefined() {
				t.Fatal("incorrect prelude or listeners remain")
			}
		})
	}
}

func TestBrowserAPI(t *testing.T) {
	Register()
	api := js.Global().Get("phosphorSSH")
	for _, value := range []js.Value{api.Call("publicKeyFromPem"), api.Call("publicKeyFromPem", "invalid", "abc")} {
		if value.Get("ok").Bool() || value.Get("error").String() == "" {
			t.Fatal("missing validation error")
		}
	}
	pair := api.Call("generateKeypair", "")
	pem := pair.Get("privateKeyPem").String()
	info := api.Call("publicKeyFromPem", pem)
	if !info.Get("ok").Bool() || info.Get("fingerprint").String() != pair.Get("fingerprint").String() {
		t.Fatal("key did not round trip")
	}
	cb := object()
	cb.Set("onPassword", function("return Promise.resolve('sample')"))
	cb.Set("onKeyboardInteractive", function("return ['answer']"))
	if methods := authMethods(connectOptions{privateKey: pem}, cb); len(methods) != 3 {
		t.Fatal(len(methods))
	}
	if methods := authMethods(connectOptions{privateKey: "invalid", keyPass: "sample"}, cb); len(methods) != 2 {
		t.Fatal(len(methods))
	}
	if _, err := await(api.Call("connect")); err == nil {
		t.Fatal("missing options accepted")
	}
	prev := js.Global().Get("WebSocket")
	defer js.Global().Set("WebSocket", prev)
	ws := socket()
	ws.Set("readyState", 1)
	ws.Set("send", function("this.onmessage({data:'{}'})"))
	js.Global().Set("WebSocket", function("socket", "return function WebSocket(){return socket}").Invoke(ws))
	if _, err := await(api.Call("connect", map[string]any{"rows": 20, "username": "test"})); err == nil || !strings.Contains(err.Error(), "rejected") {
		t.Fatal(err)
	}
	if !ws.Get("closed").Truthy() {
		t.Fatal("failed connection kept its socket open")
	}
}

func TestHostVerificationAndPump(t *testing.T) {
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	key, err := ssh.NewPublicKey(pub)
	if err != nil {
		t.Fatal(err)
	}
	cb := object()
	for _, tc := range []struct {
		result string
		accept bool
	}{
		{"", true}, {"return true", true}, {"return false", false}, {"return Promise.reject(new Error('cancelled'))", false},
	} {
		if tc.result != "" {
			cb.Set("onHostKey", function(tc.result))
		}
		if err := jsHostKeyCallback(cb)("host", wsAddr{}, key); (err == nil) != tc.accept {
			t.Fatal(err)
		}
	}
	var data []byte
	onData := js.FuncOf(func(this js.Value, args []js.Value) any {
		data = make([]byte, args[0].Length())
		js.CopyBytesToGo(data, args[0])
		return nil
	})
	defer onData.Release()
	s := session{onData: onData.Value}
	s.pump(strings.NewReader("test"))
	if string(data) != "test" {
		t.Fatal(data)
	}
}

func TestInvalidSessionPipes(t *testing.T) {
	for _, sess := range []*ssh.Session{{Stdin: strings.NewReader("")}, {Stdout: io.Discard}, {Stderr: io.Discard}} {
		conn := newWSConn(socket())
		if _, err := startShell(sess, conn, conn, object()); err == nil || !conn.closed {
			t.Fatal("duplicate pipe accepted")
		}
	}
}
func TestKeypairFailure(t *testing.T) {
	result := keypairResult(sshkeys.Keypair{}, io.ErrUnexpectedEOF)
	if result.Get("ok").Bool() || result.Get("error").String() != io.ErrUnexpectedEOF.Error() {
		t.Fatal("wrong error envelope")
	}
}
