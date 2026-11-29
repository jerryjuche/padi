package gitops

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
)

// TestOpenPRUsesMasterBase proves a master-default repository opens its pull
// request against master, not a hardcoded main.
func TestOpenPRUsesMasterBase(t *testing.T) {
	captures := make(chan prRequest, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var payload prRequest
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			http.Error(w, "bad json", http.StatusBadRequest)
			return
		}
		captures <- payload
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"html_url":"https://github.com/owner/master-repo/pull/1"}`)
	}))
	defer srv.Close()

	g := &Git{APIURL: srv.URL, HTTPClient: srv.Client()}
	g.SetTokenFuncForTest(fakeTokenFunc())

	if _, err := g.OpenPRDraft(context.Background(), "owner/master-repo",
		"agent/master-base", "master", "Fix title", "Fix body", true); err != nil {
		t.Fatalf("open PR: %v", err)
	}
	payload := <-captures
	if payload.Base != "master" {
		t.Fatalf("base=%q want %q", payload.Base, "master")
	}
	if payload.Head != "agent/master-base" {
		t.Fatalf("head=%q", payload.Head)
	}
}
