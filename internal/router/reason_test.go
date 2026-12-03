package router

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/jerryjuche/padi/internal/router/limiter"
	"github.com/jerryjuche/padi/internal/router/upstream"
)

// A 503 provider_exhausted must say whether the upstream answered at all: a
// 502 means the provider is broken, no status means the request timed out
// before the first byte (the first_byte_timeout case).
func TestHandlerExhaustedKeepsUpstreamStatus(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
	}))
	defer srv.Close()

	h := NewHandler(testCfg(srv.URL), limiter.NewFakeClock(time.Unix(100, 0)))
	w := serve(h, chatRequest(`{"model":"agent-chat","stream":false,"messages":[]}`))
	if w.Code != http.StatusServiceUnavailable {
		t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
	}
	if !strings.Contains(w.Body.String(), "retryable_502") {
		t.Fatalf("503 body lost the upstream status: %s", w.Body.String())
	}
}

func TestRetryableReason(t *testing.T) {
	cases := []struct {
		res  upstream.Result
		want string
	}{
		{upstream.Result{}, "retryable_no_response"},
		{upstream.Result{Status: 503}, "retryable_503"},
		{upstream.Result{Status: 200}, "retryable_200"},
	}
	for _, c := range cases {
		if got := retryableReason(c.res); got != c.want {
			t.Fatalf("retryableReason(%+v)=%q want %q", c.res, got, c.want)
		}
	}
}
