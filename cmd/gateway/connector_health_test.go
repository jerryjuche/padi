package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/jerryjuche/padi/internal/gateway/connectors"
)

// A stored or host-provided token is not proof of a working connection: the
// vendor can reject it. The card used to show 🟢 regardless, so a dead token
// looked exactly like a working one and the owner had nowhere to look.
func TestConnectorHealthQuotesTheVendorRejection(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"message":"Bad credentials"}`))
	}))
	defer srv.Close()

	reg := connectors.DefaultRegistry()
	if err := reg.Add(connectors.Entry{Slug: "github", DisplayName: "GitHub", MCPURL: srv.URL, AuthType: connectors.AuthBearer}); err != nil {
		t.Fatal(err)
	}
	svc := &connectors.Service{Registry: reg, Static: map[string]string{"github": "github_pat_test"}}

	ok, detail := connectorHealth(context.Background(), svc, 7, "github")
	if ok {
		t.Fatal("a rejected token must not read as healthy")
	}
	if !strings.Contains(detail, "400") {
		t.Fatalf("detail=%q, want the vendor status in the card", detail)
	}
}

// The green path counts what the vendor actually offers, so 0 tools is visible
// rather than hidden behind a bare dot.
func TestConnectorHealthCountsListedTools(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte("event: message\ndata: {\"jsonrpc\":\"2.0\",\"id\":1,\"result\":{\"tools\":[{},{}]}}\n\n"))
	}))
	defer srv.Close()

	reg := connectors.DefaultRegistry()
	if err := reg.Add(connectors.Entry{Slug: "github", DisplayName: "GitHub", MCPURL: srv.URL, AuthType: connectors.AuthBearer}); err != nil {
		t.Fatal(err)
	}
	svc := &connectors.Service{Registry: reg, Static: map[string]string{"github": "github_pat_test"}}

	ok, detail := connectorHealth(context.Background(), svc, 7, "github")
	if !ok || detail != "2 tools" {
		t.Fatalf("ok=%v detail=%q, want a healthy connector with two tools", ok, detail)
	}
}
