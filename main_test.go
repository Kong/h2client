package main

import (
	"crypto/tls"
	"crypto/x509"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func protocolServer(t *testing.T, protocol string, handler http.Handler) *httptest.Server {
	t.Helper()
	server := httptest.NewUnstartedServer(handler)
	switch protocol {
	case "h2c":
		server.Config.Protocols = new(http.Protocols)
		server.Config.Protocols.SetUnencryptedHTTP2(true)
		server.Start()
	case "h2":
		server.EnableHTTP2 = true
		server.StartTLS()
	case "TLS without ALPN":
		server.TLS = &tls.Config{NextProtos: []string{}}
		server.StartTLS()
	case "http1":
		server.Start()
	default:
		t.Fatalf("unknown server protocol %q", protocol)
	}
	t.Cleanup(server.Close)
	return server
}

func TestPostProtocols(t *testing.T) {
	for _, tc := range []struct {
		name, redirectFrom, target string
		http1                      bool
		wantProtocol               string // Empty when the POST must fail before delivery.
	}{
		{"direct TLS", "", "h2", false, "HTTP/2.0"},
		{"direct cleartext", "", "h2c", false, "HTTP/2.0"},
		{"explicit HTTP1", "", "h2", true, "HTTP/1.1"},
		{"TLS without ALPN", "", "TLS without ALPN", false, ""},
		{"TLS to TLS", "h2", "h2", false, "HTTP/2.0"},
		{"cleartext to cleartext", "h2c", "h2c", false, "HTTP/2.0"},
		{"TLS to cleartext HTTP2", "h2", "h2c", false, ""},
		{"TLS to cleartext HTTP1", "h2", "http1", false, ""},
		{"cleartext to TLS", "h2c", "h2", false, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var deliveries atomic.Int32
			target := protocolServer(t, tc.target, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				deliveries.Add(1)
				body, err := io.ReadAll(r.Body)
				if err != nil {
					t.Error(err)
				}
				if r.Proto != tc.wantProtocol || r.Method != "POST" || r.ContentLength != 5 || string(body) != "hello" {
					t.Errorf("received %s %s, Content-Length %d, body %q", r.Proto, r.Method, r.ContentLength, body)
				}
			}))
			source := target
			var redirects atomic.Int32
			if tc.redirectFrom != "" {
				source = protocolServer(t, tc.redirectFrom, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					redirects.Add(1)
					http.Redirect(w, r, target.URL, http.StatusTemporaryRedirect)
				}))
			}

			client := newClient(tc.http1, tc.target == "TLS without ALPN", 5*time.Second)
			defer client.CloseIdleConnections()
			roots := x509.NewCertPool()
			for _, s := range []*httptest.Server{source, target} {
				if s.TLS != nil {
					roots.AddCert(s.Certificate())
				}
			}
			client.Transport.(*http.Transport).TLSClientConfig.RootCAs = roots
			resp, err := client.Post(source.URL, "text/plain", strings.NewReader("hello"))
			if resp != nil {
				_ = resp.Body.Close()
			}
			if tc.redirectFrom != "" && redirects.Load() != 1 {
				t.Errorf("redirect endpoint received %d requests, want 1", redirects.Load())
			}
			if tc.wantProtocol == "" {
				if err == nil || deliveries.Load() != 0 {
					t.Errorf("expected request to fail before delivery: err=%v, deliveries=%d", err, deliveries.Load())
				}
			} else if err != nil || deliveries.Load() != 1 {
				t.Errorf("expected one successful delivery: err=%v, deliveries=%d", err, deliveries.Load())
			}
		})
	}
}
