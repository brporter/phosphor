package observe

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestDisabledAndHTTP(t *testing.T) {
	t.Setenv("OTEL_EXPORTER_OTLP_METRICS_ENDPOINT", "")
	stop, err := Start(nil, nil)
	if stop != nil || err != nil {
		t.Fatal("disabled exporter unexpectedly initialized")
	}
	out := httptest.NewRecorder()
	HTTP(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(403) })).ServeHTTP(out, httptest.NewRequest("GET", "/private", nil))
	if out.Code != 403 {
		t.Fatal(out.Code)
	}
}
