package observe

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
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

func TestMetricsFlushToLocalReceiver(t *testing.T) {
	received := make(chan string, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Error(err)
		}
		received <- string(body)
		w.Header().Set("Content-Type", "application/x-protobuf")
	}))
	defer srv.Close()
	t.Setenv("OTEL_EXPORTER_OTLP_METRICS_ENDPOINT", srv.URL+"/v1/metrics")
	stop, err := Start(func() int { return 1 }, func() (int32, int32) { return 2, 3 })
	if err != nil {
		t.Fatal(err)
	}
	if err := stop(t.Context()); err != nil {
		t.Fatal(err)
	}
	select {
	case data := <-received:
		for _, name := range []string{"phosphor.machines", "phosphor.db.acquired", "phosphor.db.limit", "phosphor.go.goroutines", "phosphor.go.heap", "phosphor.go.gc"} {
			if !strings.Contains(data, name) {
				t.Errorf("missing metric %s", name)
			}
		}
	default:
		t.Fatal("no metric batch received")
	}
}
