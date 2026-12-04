package host

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestFetchStaysOnHTTPSAndLimitsTheSize(t *testing.T) {
	plain := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("echo hi")) }))
	defer plain.Close()
	secure := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/redirect":
			http.Redirect(w, r, plain.URL+"/script", http.StatusFound)
		case "/big":
			w.Write([]byte(strings.Repeat("x", 64)))
		default:
			w.Write([]byte("echo hi"))
		}
	}))
	defer secure.Close()
	roots := x509.NewCertPool()
	roots.AddCert(secure.Certificate())
	savedTLS, savedMax := fetchTLS, maxScript
	t.Cleanup(func() { fetchTLS, maxScript = savedTLS, savedMax })
	fetchTLS = &tls.Config{RootCAs: roots}
	maxScript = 32
	ctx := context.Background()
	if data, err := fetch(ctx, secure.URL+"/script"); err != nil || string(data) != "echo hi" {
		t.Fatalf("https fetch: %q %v", data, err)
	}
	for _, url := range []string{plain.URL + "/script", secure.URL + "/redirect", secure.URL + "/big"} {
		if data, err := fetch(ctx, url); err == nil {
			t.Errorf("%s: want a refusal, got %q", url, data)
		}
	}
}
