package research

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestDisabledClient(t *testing.T) {
	c := New("", "")
	if c.Enabled() {
		t.Fatal("an empty client must not be enabled")
	}
	if _, err := c.Search(context.Background(), "x", 3); !errors.Is(err, ErrDisabled) {
		t.Fatalf("err = %v, want ErrDisabled", err)
	}
}

func TestSearchDropsUnsafeURLs(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`[
			{"title":"ok","url":"https://example.com/a","snippet":"s"},
			{"title":"bad","url":"file:///etc/passwd","snippet":"s"},
			{"title":"js","url":"javascript:alert(1)","snippet":"s"}
		]`))
	}))
	defer srv.Close()
	c := New(srv.URL, "tok")
	results, err := c.Search(context.Background(), "q", 5)
	if err != nil {
		t.Fatal(err)
	}
	if len(results) != 1 || results[0].URL != "https://example.com/a" {
		t.Fatalf("results = %+v", results)
	}
}

func TestSearchUnavailableAndRefused(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotImplemented)
		_, _ = w.Write([]byte(`{"code":"search_unavailable"}`))
	}))
	defer srv.Close()
	if _, err := New(srv.URL, "tok").Search(context.Background(), "q", 3); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("err = %v, want ErrUnavailable", err)
	}

	refuse := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte(`{"code":"private_address"}`))
	}))
	defer refuse.Close()
	_, err := New(refuse.URL, "tok").Fetch(context.Background(), "http://169.254.169.254/latest/meta-data/")
	if !errors.Is(err, ErrRefused) {
		t.Fatalf("err = %v, want ErrRefused", err)
	}
}

func TestFetchRejectsNonHTTP(t *testing.T) {
	c := New("http://127.0.0.1:1", "tok")
	if _, err := c.Fetch(context.Background(), "gopher://example.com/"); !errors.Is(err, ErrRefused) {
		t.Fatalf("err = %v, want ErrRefused", err)
	}
}
