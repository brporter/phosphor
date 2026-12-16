package relay

import (
	"bufio"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/brporter/phosphor/internal/auth"
	"github.com/brporter/phosphor/internal/store"
	"github.com/coder/websocket"
	"github.com/google/uuid"
)

var errOffline = errors.New("storage offline")

type unavailableSessions struct {
	AuthSessionStoreI
	allowGet bool
}

func (unavailableSessions) Create(context.Context, string, string, string) (AuthSessionData, error) {
	return AuthSessionData{}, errOffline
}
func (s unavailableSessions) Get(context.Context, string) (AuthSessionData, bool, error) {
	if s.allowGet {
		return AuthSessionData{}, true, nil
	}
	return AuthSessionData{}, false, errOffline
}
func (unavailableSessions) SetProvider(context.Context, string, string, string) error {
	return errOffline
}
func (unavailableSessions) Consume(context.Context, string) (string, bool, error) {
	return "", false, errOffline
}

type unavailableStore struct {
	DataStore
	failUser, failMachine bool
}

func (s unavailableStore) GetOrCreateUser(ctx context.Context, p, id, email string) (*store.User, error) {
	if s.failUser {
		return nil, errOffline
	}
	return s.DataStore.GetOrCreateUser(ctx, p, id, email)
}
func (s unavailableStore) GetMachine(ctx context.Context, id uuid.UUID) (*store.Machine, error) {
	if s.failMachine {
		return nil, errOffline
	}
	return s.DataStore.GetMachine(ctx, id)
}
func (unavailableStore) CreateMachine(context.Context, uuid.UUID, string, string, string) (*store.Machine, error) {
	return nil, errOffline
}
func (unavailableStore) ListMachines(context.Context, uuid.UUID) ([]*store.Machine, error) {
	return nil, errOffline
}
func (unavailableStore) RenameMachine(context.Context, uuid.UUID, string) error { return errOffline }
func (unavailableStore) DeleteMachine(context.Context, uuid.UUID) error         { return errOffline }
func (unavailableStore) RecordAPIKey(context.Context, string, uuid.UUID) error  { return errOffline }
func (unavailableStore) IsAPIKeyRevoked(context.Context, string) (bool, error) {
	return false, errOffline
}

func requestStatus(t *testing.T, h http.Handler, status int, method, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if w.Code != status {
		t.Errorf("%s %s got %d want %d: %s", method, path, w.Code, status, w.Body.String())
	}
	if strings.Contains(w.Body.String(), errOffline.Error()) {
		t.Errorf("storage error leaked to client")
	}
	return w
}

func TestSessionFailureResponses(t *testing.T) {
	s := newTestAuthServer(t)
	h := s.Handler()
	s.authSessions = unavailableSessions{}
	requestStatus(t, h, 500, "POST", "/api/auth/cli-start", "")
	requestStatus(t, h, 500, "POST", "/api/auth/login", `{"provider":"dev"}`)
	requestStatus(t, h, 500, "POST", "/api/auth/login", `{"provider":"test"}`)
	requestStatus(t, h, 500, "GET", "/api/auth/authorize?session=abc", "")
	requestStatus(t, h, 500, "GET", "/api/auth/poll?session=abc", "")
	requestStatus(t, h, 500, "GET", "/api/auth/cli-login?session=abc", "")
	requestStatus(t, h, 500, "POST", "/api/auth/cli-choose", "provider=test")
	bad := requestStatus(t, h, 200, "GET", "/api/auth/callback?code=c&state=abc", "")
	if !strings.Contains(bad.Body.String(), "Authentication Failed") {
		t.Fatal("missing failed login page")
	}
	s.authSessions = unavailableSessions{allowGet: true}
	requestStatus(t, h, 500, "POST", "/api/auth/cli-choose", "provider=test")
	requestStatus(t, h, 500, "GET", "/api/auth/authorize?session=abc", "")
}

func TestChooseProviderAndConsume(t *testing.T) {
	s := newTestAuthServer(t)
	h := s.Handler()
	requestStatus(t, h, 400, "POST", "/api/auth/callback", "code=%")
	requestStatus(t, h, 400, "POST", "/api/auth/cli-choose", "session=%")
	requestStatus(t, h, 400, "POST", "/api/auth/cli-choose", "session=unknown&provider=test")
	requestStatus(t, h, 400, "POST", "/api/auth/cli-choose", "session=unknown&provider=missing")
	requestStatus(t, h, 400, "GET", "/api/auth/cli-login", "")
	requestStatus(t, h, 400, "GET", "/api/auth/cli-login?session=unknown", "")
	for _, src := range []string{"cli", "mobile", "web"} {
		sess, err := s.authSessions.Create(t.Context(), "", "", src)
		if err != nil {
			t.Fatal(err)
		}
		id := url.QueryEscape(sess.ID)
		page := requestStatus(t, h, 200, "GET", "/api/auth/cli-login?session="+id, "")
		if !strings.Contains(page.Body.String(), "Sign in with Test") {
			t.Fatal("missing provider")
		}
		response := requestStatus(t, h, 302, "POST", "/api/auth/cli-choose", "session="+id+"&provider=test")
		if !strings.HasSuffix(response.Header().Get("Location"), "/api/auth/authorize?session="+id) {
			t.Fatal("incorrect redirect")
		}
		chosen, ok, err := s.authSessions.Get(t.Context(), sess.ID)
		if !ok || err != nil || chosen.Provider != "test" || chosen.CodeVerifier == "" {
			t.Fatal(chosen, ok, err)
		}
		expected := 302
		if src == "cli" {
			expected = 200
		}
		requestStatus(t, h, expected, "GET", "/api/auth/callback?code=test&state="+id, "")
		poll := requestStatus(t, h, 200, "GET", "/api/auth/poll?session="+id, "")
		if !strings.Contains(poll.Body.String(), "mock-id-token-value") {
			t.Fatal("token not returned")
		}
	}
}

func TestMachineStorageFailures(t *testing.T) {
	s, h := newMachinesTestServer(t)
	s.apiKeySecret = []byte(strings.Repeat("x", 32))
	s.devMode = false
	for _, m := range []string{"GET", "POST", "DELETE", "PATCH"} {
		path := "/api/machines"
		if m == "DELETE" || m == "PATCH" {
			path += "/id"
		}
		requestStatus(t, h, 401, m, path, "")
	}
	requestStatus(t, h, 401, "POST", "/api/auth/api-key", "")
	s.devMode = true
	requestStatus(t, h, 404, "DELETE", "/api/machines/missing", "")
	key := testAuthorizedKey(t)
	body := fmt.Sprintf(`{"name":"a","public_key":%q}`, key)
	create := requestStatus(t, h, 201, "POST", "/api/machines", body)
	var m machineJSON
	if err := json.Unmarshal(create.Body.Bytes(), &m); err != nil {
		t.Fatal(err)
	}
	path := "/api/machines/" + m.ID
	requestStatus(t, h, 400, "PATCH", path, "{}")
	requestStatus(t, h, 201, "POST", "/api/machines", fmt.Sprintf(`{"name":"b","public_key":%q}`, testAuthorizedKey(t)))
	requestStatus(t, h, 409, "PATCH", path, `{"name":"b"}`)
	offline := unavailableStore{DataStore: s.db}
	s.db = offline
	requestStatus(t, h, 500, "POST", "/api/auth/api-key", "")
	requestStatus(t, h, 500, "GET", "/api/machines", "")
	requestStatus(t, h, 500, "POST", "/api/machines", body)
	requestStatus(t, h, 500, "DELETE", path, "")
	requestStatus(t, h, 500, "PATCH", path, `{"name":"c"}`)
	offline.failMachine = true
	s.db = offline
	requestStatus(t, h, 500, "DELETE", path, "")
	offline.failUser = true
	s.db = offline
	requestStatus(t, h, 500, "POST", "/api/auth/api-key", "")
	token, _, err := GenerateAPIKey(s.apiKeySecret, "test", "test")
	if err != nil {
		t.Fatal(err)
	}
	s.devMode = false
	if _, _, _, err := s.verifyToken(t.Context(), "phk:"+token); !errors.Is(err, errOffline) {
		t.Fatal(err)
	}
}

func TestClockDrivenCleanup(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		sessions := NewMemoryAuthSessionStore(time.Second)
		defer sessions.Stop()
		session, err := sessions.Create(t.Context(), "test", "", "web")
		if err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		time.Sleep(31 * time.Second)
		synctest.Wait()
		if _, ok := sessions.sessions[session.ID]; ok {
			t.Error("expired session retained")
		}
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		a, b := net.Pipe()
		c, d := net.Pipe()
		defer b.Close()
		defer d.Close()
		go pipe(ctx, a, c, cancel)
		synctest.Wait()
		time.Sleep(bridgeIdleTimeout + time.Second)
		synctest.Wait()
		if ctx.Err() == nil {
			t.Fatal("idle bridge still open")
		}
	})
}

func TestWebSocketFailures(t *testing.T) {
	for _, kind := range []string{"disconnect", "invalid", "unauthenticated", "user", "machine", "bad-id"} {
		t.Run(kind, func(t *testing.T) {
			s, h := newMachinesTestServer(t)
			requestStatus(t, h, 503, "GET", "/ws/ssh/test", "")
			s.tunnels = &stubTunnels{}
			requestStatus(t, h, 426, "GET", "/ws/ssh/test", "")
			srv := httptest.NewServer(h)
			defer srv.Close()
			id := uuid.NewString()
			payload := "{}"
			status := websocket.StatusPolicyViolation
			switch kind {
			case "invalid":
				payload = "!"
			case "unauthenticated":
				s.devMode = false
			case "bad-id":
				id = "invalid"
			default:
				status = websocket.StatusInternalError
				s.db = unavailableStore{DataStore: s.db, failUser: kind == "user", failMachine: kind == "machine"}
			}
			conn := dialBridge(t, srv, id)
			defer conn.CloseNow()
			if kind == "disconnect" {
				conn.CloseNow()
				return
			}
			ctx, cancel := context.WithTimeout(t.Context(), time.Second*5)
			defer cancel()
			if err := conn.Write(ctx, websocket.MessageText, []byte(payload)); err != nil {
				t.Fatal(err)
			}
			_, _, err := conn.Read(ctx)
			if websocket.CloseStatus(err) != status {
				t.Fatal(err)
			}
		})
	}
}

func TestServeBuiltApp(t *testing.T) {
	t.Chdir(t.TempDir())
	if err := os.MkdirAll("web/dist", 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile("web/dist/index.html", []byte("hello"), 0600); err != nil {
		t.Fatal(err)
	}
	s := &Server{}
	w := requestStatus(t, s.StaticHandler(), 200, "GET", "/machines/123", "")
	body, err := io.ReadAll(w.Result().Body)
	if err != nil || string(body) != "hello" {
		t.Fatal(string(body), err)
	}
}

func TestProviderSpecificParameters(t *testing.T) {
	s := newTestAuthServer(t)
	h := s.Handler()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	srv := httptest.NewServer(mux)
	defer srv.Close()
	mux.HandleFunc("/.well-known/openid-configuration", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]string{"issuer": srv.URL, "authorization_endpoint": srv.URL + "/auth", "token_endpoint": srv.URL + "/token"})
	})
	mux.HandleFunc("/token", func(w http.ResponseWriter, r *http.Request) {
		if r.FormValue("client_secret") == "" || r.FormValue("code_verifier") != "test" {
			t.Error("missing client credentials or verifier")
		}
		fmt.Fprint(w, r.FormValue("code"))
	})
	wrongCurve, err := ecdsa.GenerateKey(elliptic.P384(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.verifier.AddProvider(t.Context(), auth.ProviderConfig{Name: "apple", Issuer: srv.URL, PrivateKey: wrongCurve}); err != nil {
		t.Fatal(err)
	}
	invalid, err := s.authSessions.Create(t.Context(), "apple", "", "cli")
	if err != nil {
		t.Fatal(err)
	}
	result := requestStatus(t, h, 200, "GET", "/api/auth/callback?state="+invalid.ID+"&code=test", "")
	if !strings.Contains(result.Body.String(), "internal error") {
		t.Fatal(result.Body.String())
	}
	for _, p := range []string{"apple", "microsoft"} {
		err := s.verifier.AddProvider(t.Context(), auth.ProviderConfig{Name: p, Issuer: srv.URL, ClientID: "client", ClientSecret: "test", KeyID: "abc", TeamID: "team", PrivateKey: key})
		if err != nil {
			t.Fatal(err)
		}
		session, err := s.authSessions.Create(t.Context(), p, "test", "cli")
		if err != nil {
			t.Fatal(err)
		}
		w := requestStatus(t, h, 302, "GET", "/api/auth/authorize?session="+session.ID, "")
		if !strings.Contains(w.Header().Get("Location"), map[string]string{"apple": "response_mode=form_post", "microsoft": "prompt=select_account"}[p]) {
			t.Fatal(w.Header())
		}
		for code, expected := range map[string]string{"bad": "invalid token response", "{}": "no id_token", `{"error":"declined"}`: "token error: declined", `{"id_token":"test"}`: "Authentication Complete"} {
			result := requestStatus(t, h, 200, "GET", "/api/auth/callback?state="+session.ID+"&code="+url.QueryEscape(code), "")
			if !strings.Contains(result.Body.String(), expected) {
				t.Errorf("%q missing in %s", expected, result.Body.String())
			}
		}
	}
	sess, err := s.authSessions.Create(t.Context(), "unknown", "", "cli")
	if err != nil {
		t.Fatal(err)
	}
	missing := requestStatus(t, h, 200, "GET", "/api/auth/callback?code=example&state="+sess.ID, "")
	if !strings.Contains(missing.Body.String(), "provider token endpoint not found") {
		t.Fatal(missing.Body.String())
	}
	srv.Close()
	sess, err = s.authSessions.Create(t.Context(), "apple", "", "cli")
	if err != nil {
		t.Fatal(err)
	}
	unavailable := requestStatus(t, h, 200, "GET", "/api/auth/callback?code=example&state="+sess.ID, "")
	if !strings.Contains(unavailable.Body.String(), "token exchange failed") {
		t.Fatal(unavailable.Body.String())
	}
}

// Let the HTTP upgrade finish, then fail the first WebSocket write.
type failedUpgradeWriter struct {
	http.ResponseWriter
	failed chan struct{}
}

func (w failedUpgradeWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	c, b, err := w.ResponseWriter.(http.Hijacker).Hijack()
	if err != nil {
		return nil, nil, err
	}
	b.Writer.Reset(failedWriter{w.failed})
	return c, b, nil
}

type failedWriter struct{ failed chan struct{} }

func (w failedWriter) Write([]byte) (int, error) {
	select {
	case w.failed <- struct{}{}:
	default:
	}
	return 0, io.ErrClosedPipe
}

func TestFailedBridgeAcknowledgement(t *testing.T) {
	s, h := newMachinesTestServer(t)
	machine := createMachine(t, h, "example:alice", "box", testAuthorizedKey(t))
	s.tunnels = &stubTunnels{online: map[string]bool{machine.ID: true}}
	failed := make(chan struct{}, 1)
	done := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer close(done)
		h.ServeHTTP(failedUpgradeWriter{w, failed}, r)
	}))
	defer srv.Close()
	conn := dialBridge(t, srv, machine.ID)
	defer conn.CloseNow()
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	if err := conn.Write(ctx, websocket.MessageText, []byte(`{"token":"example:alice"}`)); err != nil {
		t.Fatal(err)
	}
	select {
	case <-done:
	case <-ctx.Done():
		t.Fatal("handler blocked on failed acknowledgement")
	}
	select {
	case <-failed:
	default:
		t.Fatal("failed write was not attempted")
	}
}

type brokenPipe struct {
	net.Conn
	failedWriter
}

func (p brokenPipe) Write(b []byte) (int, error) { return p.failedWriter.Write(b) }

func TestFailedBridgeWriteStopsBothDirections(t *testing.T) {
	a, b := net.Pipe()
	c, d := net.Pipe()
	defer b.Close()
	defer d.Close()
	ctx, cancel := context.WithTimeout(t.Context(), time.Second*3)
	defer cancel()
	failed := make(chan struct{}, 1)
	done := make(chan struct{})
	go func() {
		pipe(ctx, a, brokenPipe{c, failedWriter{failed}}, cancel)
		close(done)
	}()
	if _, err := b.Write([]byte("payload")); err != nil {
		t.Fatal(err)
	}
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("handler blocked on write failure")
	}
	if !errors.Is(ctx.Err(), context.Canceled) {
		t.Fatal(ctx.Err())
	}
	select {
	case <-failed:
	default:
		t.Fatal("failed write was not attempted")
	}
}
