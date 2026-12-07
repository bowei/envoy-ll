package envoyio

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/envoy-little-lang/ell/internal/diag"
)

func TestNewAdminClientValidation(t *testing.T) {
	tests := []struct {
		name     string
		opts     AdminOptions
		wantCode string
	}{
		{
			name:     "empty_url",
			opts:     AdminOptions{},
			wantCode: CodeInvalidAdminURL,
		},
		{
			name:     "invalid_scheme",
			opts:     AdminOptions{BaseURL: "ftp://127.0.0.1:9901"},
			wantCode: CodeInvalidAdminURL,
		},
		{
			name:     "missing_host",
			opts:     AdminOptions{BaseURL: "http:///config_dump"},
			wantCode: CodeInvalidAdminURL,
		},
		{
			name:     "tls_flag_with_http",
			opts:     AdminOptions{BaseURL: "http://127.0.0.1:9901", TLS: true},
			wantCode: CodeInvalidTLSConfig,
		},
		{
			name:     "ca_cert_with_http",
			opts:     AdminOptions{BaseURL: "http://127.0.0.1:9901", CACertPath: "/tmp/ca.pem"},
			wantCode: CodeInvalidTLSConfig,
		},
		{
			name:     "missing_ca_cert_file",
			opts:     AdminOptions{BaseURL: "https://127.0.0.1:9901", CACertPath: filepath.Join(t.TempDir(), "nope.pem")},
			wantCode: CodeInvalidTLSConfig,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := NewAdminClient(tc.opts)
			if err == nil {
				t.Fatalf("expected error, got nil")
			}
			var ioErr *IOError
			if !errors.As(err, &ioErr) {
				t.Fatalf("expected *IOError, got %T: %v", err, err)
			}
			if ioErr.Diagnostic.Code != tc.wantCode {
				t.Fatalf("code = %q, want %q (msg: %s)", ioErr.Diagnostic.Code, tc.wantCode, ioErr.Diagnostic.Message)
			}
			if ioErr.Category != CategoryUsage {
				t.Fatalf("category = %v, want CategoryUsage", ioErr.Category)
			}
		})
	}
}

func TestAdminClientURLConstruction(t *testing.T) {
	tests := []struct {
		name       string
		baseURL    string
		includeEDS bool
		wantURL    string
	}{
		{
			name:    "plain_root",
			baseURL: "http://127.0.0.1:9901",
			wantURL: "http://127.0.0.1:9901/config_dump",
		},
		{
			name:       "include_eds",
			baseURL:    "http://127.0.0.1:9901/",
			includeEDS: true,
			wantURL:    "http://127.0.0.1:9901/config_dump?include_eds",
		},
		{
			name:       "preserve_proxy_prefix",
			baseURL:    "https://ops.internal/envoy-admin/",
			includeEDS: true,
			wantURL:    "https://ops.internal/envoy-admin/config_dump?include_eds",
		},
		{
			name:    "already_ends_with_config_dump",
			baseURL: "http://127.0.0.1:9901/config_dump",
			wantURL: "http://127.0.0.1:9901/config_dump",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			c, err := NewAdminClient(AdminOptions{
				BaseURL:    tc.baseURL,
				IncludeEDS: tc.includeEDS,
			})
			if err != nil {
				t.Fatalf("NewAdminClient error: %v", err)
			}
			if got := c.EndpointURL(); got != tc.wantURL {
				t.Fatalf("EndpointURL() = %q, want %q", got, tc.wantURL)
			}
		})
	}
}

func TestAdminClientFetchConfigDumpSuccessAndIncludeEDS(t *testing.T) {
	var gotPath, gotRawQuery string
	payload := `{"configs":[{"@type":"type.googleapis.com/envoy.admin.v3.ClustersConfigDump","static_clusters":[{"cluster":{"name":"c1"}}]}]}`

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotRawQuery = r.URL.RawQuery
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(payload))
	}))
	defer srv.Close()

	// Without include_eds, with proxy base path.
	c, err := NewAdminClient(AdminOptions{BaseURL: srv.URL + "/proxy/envoy"})
	if err != nil {
		t.Fatal(err)
	}
	body, diags := c.FetchConfigDump(context.Background())
	if diag.HasErrors(diags) {
		t.Fatalf("unexpected errors: %v", diags)
	}
	if len(diags) != 0 {
		t.Fatalf("expected zero diagnostics for static-only dump, got %v", diags)
	}
	if string(body) != payload {
		t.Fatalf("body = %q, want %q", string(body), payload)
	}
	if gotPath != "/proxy/envoy/config_dump" || gotRawQuery != "" {
		t.Fatalf("got path=%q query=%q", gotPath, gotRawQuery)
	}

	// With include_eds.
	cEDS, err := NewAdminClient(AdminOptions{BaseURL: srv.URL, IncludeEDS: true})
	if err != nil {
		t.Fatal(err)
	}
	body, diags = cEDS.FetchConfigDump(context.Background())
	if diag.HasErrors(diags) || string(body) != payload {
		t.Fatalf("unexpected result: body=%q diags=%v", string(body), diags)
	}
	if gotPath != "/config_dump" || gotRawQuery != "include_eds" {
		t.Fatalf("got path=%q query=%q, want /config_dump ?include_eds", gotPath, gotRawQuery)
	}
}

func TestAdminClientMixedStaticDynamicWarningW5101(t *testing.T) {
	payload := `{
		"configs": [
			{"@type": "type.googleapis.com/envoy.admin.v3.BootstrapConfigDump", "bootstrap": {"static_resources": {"clusters": [{"name": "s1"}]}}},
			{"@type": "type.googleapis.com/envoy.admin.v3.ClustersConfigDump", "dynamic_active_clusters": [{"cluster": {"name": "d1"}}]}
		]
	}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(payload))
	}))
	defer srv.Close()

	c, err := NewAdminClient(AdminOptions{BaseURL: srv.URL})
	if err != nil {
		t.Fatal(err)
	}
	body, diags := c.FetchConfigDump(context.Background())
	if len(body) == 0 {
		t.Fatal("expected non-empty body")
	}
	if diag.HasErrors(diags) {
		t.Fatalf("unexpected error diags: %v", diags)
	}
	if len(diags) != 1 || diags[0].Code != CodeWarnMixedConfigDump || diags[0].Severity != diag.SeverityWarning {
		t.Fatalf("expected W5101 warning, got %v", diags)
	}
}

func TestAdminClientNon200StatusE5102(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte("internal\n\terror\x00   " + strings.Repeat("x", 500)))
	}))
	defer srv.Close()

	c, err := NewAdminClient(AdminOptions{BaseURL: srv.URL})
	if err != nil {
		t.Fatal(err)
	}
	body, diags := c.FetchConfigDump(context.Background())
	if body != nil {
		t.Fatalf("expected nil body on 500, got %d bytes", len(body))
	}
	if len(diags) != 1 || diags[0].Code != CodeAdminHTTPStatus {
		t.Fatalf("expected E5102, got %v", diags)
	}
	if ClassifyDiagnostics(diags) != CategoryEnvoyFailure {
		t.Fatalf("expected CategoryEnvoyFailure for E5102")
	}
	if !strings.Contains(diags[0].Message, "500") || !strings.Contains(diags[0].Message, "internal error") {
		t.Fatalf("expected status and sanitized body in message, got %q", diags[0].Message)
	}
	if strings.ContainsRune(diags[0].Message, '\n') || strings.ContainsRune(diags[0].Message, '\x00') {
		t.Fatalf("expected sanitized snippet without newlines/NUL, got %q", diags[0].Message)
	}
}

func TestAdminClientBodyTooLargeE5103(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(strings.Repeat("a", 2048)))
	}))
	defer srv.Close()

	c, err := NewAdminClient(AdminOptions{
		BaseURL:      srv.URL,
		MaxBodyBytes: 1024,
	})
	if err != nil {
		t.Fatal(err)
	}
	body, diags := c.FetchConfigDump(context.Background())
	if body != nil {
		t.Fatalf("expected nil body when limit exceeded")
	}
	if len(diags) != 1 || diags[0].Code != CodeAdminBodyTooLarge {
		t.Fatalf("expected E5103, got %v", diags)
	}
	if ClassifyDiagnostics(diags) != CategoryEnvoyFailure {
		t.Fatalf("expected CategoryEnvoyFailure for E5103")
	}
}

func TestAdminClientTimeoutE5104(t *testing.T) {
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-release:
		case <-r.Context().Done():
		}
	}))
	defer func() {
		close(release)
		srv.Close()
	}()

	c, err := NewAdminClient(AdminOptions{
		BaseURL: srv.URL,
		Timeout: 80 * time.Millisecond,
	})
	if err != nil {
		t.Fatal(err)
	}
	body, diags := c.FetchConfigDump(context.Background())
	if body != nil {
		t.Fatalf("expected nil body on timeout")
	}
	if len(diags) != 1 || diags[0].Code != CodeAdminTimeout {
		t.Fatalf("expected E5104, got %v", diags)
	}
	if ClassifyDiagnostics(diags) != CategoryEnvoyFailure {
		t.Fatalf("expected CategoryEnvoyFailure for E5104")
	}
}

func TestAdminClientConnectionErrorE5101(t *testing.T) {
	// Listen and immediately close to guarantee an unreachable local port.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	_ = ln.Close()

	c, err := NewAdminClient(AdminOptions{
		BaseURL: "http://" + addr,
		Timeout: 2 * time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}
	body, diags := c.FetchConfigDump(context.Background())
	if body != nil {
		t.Fatalf("expected nil body on connection refused")
	}
	if len(diags) != 1 || diags[0].Code != CodeAdminConnError {
		t.Fatalf("expected E5101, got %v", diags)
	}
	if ClassifyDiagnostics(diags) != CategoryEnvoyFailure {
		t.Fatalf("expected CategoryEnvoyFailure for E5101")
	}
}

func TestAdminClientTLSCustomCACert(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"configs":[]}`))
	}))
	defer srv.Close()

	// Write the server's self-signed cert as a PEM CA file.
	validCAPath := filepath.Join(t.TempDir(), "valid-ca.pem")
	pemBytes := pem.EncodeToMemory(&pem.Block{
		Type:  "CERTIFICATE",
		Bytes: srv.Certificate().Raw,
	})
	if err := os.WriteFile(validCAPath, pemBytes, 0o600); err != nil {
		t.Fatal(err)
	}

	// Valid CA succeeds.
	cOK, err := NewAdminClient(AdminOptions{
		BaseURL:    srv.URL,
		TLS:        true,
		CACertPath: validCAPath,
	})
	if err != nil {
		t.Fatalf("NewAdminClient(valid CA) failed: %v", err)
	}
	body, diags := cOK.FetchConfigDump(context.Background())
	if diag.HasErrors(diags) || string(body) != `{"configs":[]}` {
		t.Fatalf("expected TLS success, got body=%q diags=%v", string(body), diags)
	}

	// Wrong CA fails with E5101.
	wrongCAPath := writeSelfSignedCertPEM(t, "wrong-ca")
	cWrong, err := NewAdminClient(AdminOptions{
		BaseURL:    srv.URL,
		TLS:        true,
		CACertPath: wrongCAPath,
	})
	if err != nil {
		t.Fatalf("NewAdminClient(wrong CA) failed: %v", err)
	}
	body, diags = cWrong.FetchConfigDump(context.Background())
	if body != nil {
		t.Fatalf("expected nil body with wrong CA")
	}
	if len(diags) != 1 || diags[0].Code != CodeAdminConnError {
		t.Fatalf("expected E5101 for TLS untrusted CA, got %v", diags)
	}
	if !strings.Contains(diags[0].Hint, "--ca-cert") {
		t.Fatalf("expected --ca-cert hint on TLS failure, got %q", diags[0].Hint)
	}
}

func writeSelfSignedCertPEM(t *testing.T, cn string) string {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: cn},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(time.Hour),
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageDigitalSignature,
		BasicConstraintsValid: true,
		IsCA:                  true,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), cn+".pem")
	if err := os.WriteFile(path, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}
