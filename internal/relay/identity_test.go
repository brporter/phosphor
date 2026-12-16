package relay

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/brporter/phosphor/internal/auth"
	"github.com/go-jose/go-jose/v4"
	"github.com/go-jose/go-jose/v4/jwt"
)

func TestVerifiedIdentityToAPIKey(t *testing.T) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	issuer := httptest.NewServer(mux)
	defer issuer.Close()
	mux.HandleFunc("/.well-known/openid-configuration", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]any{"issuer": issuer.URL, "jwks_uri": issuer.URL + "/keys", "id_token_signing_alg_values_supported": []string{"ES256"}})
	})
	mux.HandleFunc("/keys", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(jose.JSONWebKeySet{Keys: []jose.JSONWebKey{{Key: &key.PublicKey}}})
	})
	signer, err := jose.NewSigner(jose.SigningKey{Key: key, Algorithm: jose.ES256}, nil)
	if err != nil {
		t.Fatal(err)
	}
	token, err := jwt.Signed(signer).Claims(map[string]any{"sub": "user", "email": "test@example.org", "aud": "sample", "iss": issuer.URL, "exp": time.Now().Add(time.Minute).Unix()}).Serialize()
	if err != nil {
		t.Fatal(err)
	}
	s := newTestAuthServer(t)
	if err := s.verifier.AddProvider(t.Context(), auth.ProviderConfig{Name: "example", Issuer: issuer.URL, ClientID: "sample"}); err != nil {
		t.Fatal(err)
	}
	s.devMode = false
	s.apiKeySecret = []byte(strings.Repeat("a", 32))
	req := httptest.NewRequest("POST", "/api/auth/api-key", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	w := httptest.NewRecorder()
	handler := auth.Middleware(s.verifier, false)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id := auth.IdentityFromContext(r.Context())
		if id == nil || id.Provider != "example" || id.Sub != "user" || id.Email != "test@example.org" {
			t.Fatal("unexpected identity", id)
		}
		s.HandleGenerateAPIKey(w, r)
	}))
	handler.ServeHTTP(w, req)
	var out map[string]string
	if err := json.NewDecoder(w.Body).Decode(&out); err != nil || w.Code != 200 {
		t.Fatal(w.Code, err)
	}
	p, id, _, err := s.verifyToken(t.Context(), out["api_key"])
	if err != nil || p != "example" || id != "test@example.org" {
		t.Fatal(p, id, err)
	}
}

func TestInvalidSignedClaims(t *testing.T) {
	s := newTestAuthServer(t)
	s.devMode = false
	s.apiKeySecret = []byte(strings.Repeat("x", 32))
	user, err := s.db.GetOrCreateUser(t.Context(), "example", "user", "")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.db.RecordAPIKey(t.Context(), "active", user.ID); err != nil {
		t.Fatal(err)
	}
	signer, err := jose.NewSigner(jose.SigningKey{Algorithm: jose.HS256, Key: s.apiKeySecret}, nil)
	if err != nil {
		t.Fatal(err)
	}
	for issuer, want := range map[string]string{"other": "invalid issuer", "phosphor": "invalid subject"} {
		token, err := jwt.Signed(signer).Claims(apiKeyClaims{Issuer: issuer, Subject: "bad", KeyID: "active"}).Serialize()
		if err != nil {
			t.Fatal(err)
		}
		if _, _, _, err := s.verifyToken(t.Context(), "phk:"+token); err == nil || !strings.Contains(err.Error(), want) {
			t.Fatal(err)
		}
	}
}

func TestCLIStartAndEmptySecret(t *testing.T) {
	s := newTestAuthServer(t)
	h := s.Handler()
	w := requestStatus(t, h, 200, "POST", "/api/auth/cli-start", "")
	var session map[string]string
	if err := json.NewDecoder(w.Body).Decode(&session); err != nil || session["session_id"] == "" {
		t.Fatal(session, err)
	}
	s.apiKeySecret = nil
	requestStatus(t, h, 500, "POST", "/api/auth/api-key", "")
}

func TestAPISigningFailures(t *testing.T) {
	id := func(...int) (string, error) { return "sample", nil }
	failed := func(...int) (string, error) { return "", errOffline }
	if _, _, err := signAPIKey("test", "user", jose.SigningKey{}, failed); err == nil || !strings.Contains(err.Error(), "key ID") {
		t.Fatal(err)
	}
	if _, _, err := signAPIKey("test", "user", jose.SigningKey{}, id); err == nil || !strings.Contains(err.Error(), "creating signer") {
		t.Fatal(err)
	}
	wrongKey, err := ecdsa.GenerateKey(elliptic.P384(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := signAPIKey("test", "user", jose.SigningKey{Algorithm: jose.ES256, Key: wrongKey}, id); err == nil || !strings.Contains(err.Error(), "signing token") {
		t.Fatal(err)
	}
}
