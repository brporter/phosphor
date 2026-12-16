package auth

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/x509"
	"encoding/pem"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"github.com/go-jose/go-jose/v4"
)

func TestAppleKeyValidation(t *testing.T) {
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.MarshalPKCS8PrivateKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	p8 := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})
	for _, data := range [][]byte{p8, append(p8, '!'), pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE"}), pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: []byte("bad")})} {
		if _, err := ParseP8PrivateKey(data); err == nil {
			t.Fatal("invalid signing key accepted")
		}
	}
}

type testRoundTrip func(*http.Request) (*http.Response, error)

func (f testRoundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestPollingFailuresAndRetryIntervals(t *testing.T) {
	orig := http.DefaultClient
	defer func() { http.DefaultClient = orig }()
	synctest.Test(t, func(t *testing.T) {
		responses := []string{`{"error":"authorization_pending"}`, `{"error":"slow_down"}`, `{"access_token":"sample"}`, `{"error":"internal"}`}
		http.DefaultClient = &http.Client{Transport: testRoundTrip(func(r *http.Request) (*http.Response, error) {
			if len(responses) == 0 {
				return nil, fmt.Errorf("offline")
			}
			data := responses[0]
			responses = responses[1:]
			return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(data))}, nil
		})}
		start := time.Now()
		const endpoint = "https://example.invalid/token"
		tok, err := PollForToken(t.Context(), endpoint, "client", "device")
		if err != nil || tok.AccessToken != "sample" || time.Since(start) != 15*time.Second {
			t.Fatal(tok, err, time.Since(start))
		}
		if _, err := PollForToken(t.Context(), endpoint, "client", "code"); err == nil || !strings.Contains(err.Error(), "internal") {
			t.Fatal(err)
		}
		for _, target := range []string{endpoint, ":bad"} {
			if _, err := PollForToken(t.Context(), target, "client", "code"); err == nil {
				t.Fatal("expected polling error")
			}
			if _, err := RequestDeviceCode(t.Context(), target, "client", nil); err == nil {
				t.Fatal("expected request error")
			}
		}
	})
}

func TestMissingDiscoveryData(t *testing.T) {
	v := NewVerifier(nil)
	v.providers["test"] = &providerEntry{provider: &oidc.Provider{}}
	if _, ok := v.GetAuthEndpoint("test"); ok {
		t.Fatal("accepted missing authorization endpoint")
	}
	if _, ok := v.GetTokenEndpoint("test"); ok {
		t.Fatal("accepted missing token endpoint")
	}
	if _, err := signAppleSecret("team", "client", "kid", jose.SigningKey{}); err == nil || !strings.Contains(err.Error(), "create signer") {
		t.Fatal(err)
	}
}
