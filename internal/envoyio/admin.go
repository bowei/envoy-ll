package envoyio

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
	"unicode"

	"github.com/envoy-little-lang/ell/internal/diag"
)

const (
	// DefaultAdminTimeout is the default end-to-end timeout for Admin API calls.
	DefaultAdminTimeout = 10 * time.Second
	// DefaultMaxAdminBodyBytes is the default 128 MiB safety cap for /config_dump bodies.
	DefaultMaxAdminBodyBytes int64 = 128 * 1024 * 1024

	maxErrorBodySnippet = 256
)

// AdminOptions configures the Envoy Admin HTTP/HTTPS client.
type AdminOptions struct {
	BaseURL      string        // e.g. "http://127.0.0.1:9901"
	IncludeEDS   bool          // Appends ?include_eds when true
	Timeout      time.Duration // Default: 10s
	TLS          bool          // Require TLS / HTTPS
	CACertPath   string        // Optional PEM CA bundle path
	MaxBodyBytes int64         // Default: 128 MiB
}

// AdminFetcher retrieves a raw Envoy Admin /config_dump JSON payload.
type AdminFetcher interface {
	FetchConfigDump(ctx context.Context) ([]byte, []diag.Diagnostic)
}

// AdminClient fetches live Envoy configurations from the Envoy Admin HTTP/HTTPS
// `/config_dump` endpoint.
type AdminClient struct {
	client       *http.Client
	endpointURL  string
	timeout      time.Duration
	maxBodyBytes int64
	includeEDS   bool
}

var _ AdminFetcher = (*AdminClient)(nil)

// NewAdminClient validates opts and constructs a dedicated AdminClient with
// isolated HTTP transport timeouts and optional custom TLS CA roots.
func NewAdminClient(opts AdminOptions) (*AdminClient, error) {
	rawBase := strings.TrimSpace(opts.BaseURL)
	if rawBase == "" {
		return nil, &IOError{
			Diagnostic: diag.Diagnostic{
				Code:     CodeInvalidAdminURL,
				Severity: diag.SeverityError,
				Message:  "Envoy Admin URL is empty",
				Hint:     "provide a valid http:// or https:// URL via --admin-url (e.g., http://127.0.0.1:9901)",
			},
			Category: CategoryUsage,
		}
	}

	u, err := url.Parse(rawBase)
	if err != nil || u.Host == "" {
		return nil, &IOError{
			Diagnostic: diag.Diagnostic{
				Code:     CodeInvalidAdminURL,
				Severity: diag.SeverityError,
				Message:  fmt.Sprintf("invalid Envoy Admin URL %q", rawBase),
				Hint:     "provide a full URL including scheme and host (e.g., http://127.0.0.1:9901)",
			},
			Category: CategoryUsage,
			Cause:    err,
		}
	}

	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return nil, &IOError{
			Diagnostic: diag.Diagnostic{
				Code:     CodeInvalidAdminURL,
				Severity: diag.SeverityError,
				Message:  fmt.Sprintf("unsupported Envoy Admin URL scheme %q (expected http or https)", u.Scheme),
				Hint:     "use an http:// or https:// URL for --admin-url",
			},
			Category: CategoryUsage,
		}
	}
	u.Scheme = scheme

	if opts.TLS && scheme != "https" {
		return nil, &IOError{
			Diagnostic: diag.Diagnostic{
				Code:     CodeInvalidTLSConfig,
				Severity: diag.SeverityError,
				Message:  fmt.Sprintf("--tls requires an https:// admin URL, got %q", rawBase),
				Hint:     "change --admin-url to https:// or omit --tls",
			},
			Category: CategoryUsage,
		}
	}
	if opts.CACertPath != "" && scheme != "https" {
		return nil, &IOError{
			Diagnostic: diag.Diagnostic{
				Code:     CodeInvalidTLSConfig,
				Severity: diag.SeverityError,
				Message:  fmt.Sprintf("--ca-cert cannot be used with plain http:// admin URL %q", rawBase),
				Hint:     "use an https:// admin URL when specifying --ca-cert",
			},
			Category: CategoryUsage,
		}
	}

	var tlsCfg *tls.Config
	if scheme == "https" || opts.TLS {
		tlsCfg, err = buildTLSConfig(opts.CACertPath)
		if err != nil {
			return nil, err
		}
	}

	// Preserve any base path prefix (e.g., reverse proxy mount) and append /config_dump.
	trimmedPath := strings.TrimRight(u.Path, "/")
	if !strings.HasSuffix(trimmedPath, "/config_dump") {
		u.Path = trimmedPath + "/config_dump"
	} else {
		u.Path = trimmedPath
	}
	u.RawPath = ""

	if opts.IncludeEDS {
		if u.RawQuery == "" {
			u.RawQuery = "include_eds"
		} else if !u.Query().Has("include_eds") {
			u.RawQuery += "&include_eds"
		}
	}

	timeout := opts.Timeout
	if timeout <= 0 {
		timeout = DefaultAdminTimeout
	}
	maxBody := opts.MaxBodyBytes
	if maxBody <= 0 {
		maxBody = DefaultMaxAdminBodyBytes
	}

	transport := &http.Transport{
		Proxy: http.ProxyFromEnvironment,
		DialContext: (&net.Dialer{
			Timeout:   timeout,
			KeepAlive: 30 * time.Second,
		}).DialContext,
		TLSHandshakeTimeout:   timeout,
		ResponseHeaderTimeout: timeout,
		TLSClientConfig:       tlsCfg,
		DisableKeepAlives:     true,
	}

	return &AdminClient{
		client:       &http.Client{Transport: transport},
		endpointURL:  u.String(),
		timeout:      timeout,
		maxBodyBytes: maxBody,
		includeEDS:   opts.IncludeEDS,
	}, nil
}

// EndpointURL returns the fully resolved /config_dump request URL.
func (c *AdminClient) EndpointURL() string {
	if c == nil {
		return ""
	}
	return c.endpointURL
}

// FetchConfigDump sends GET /config_dump (with ?include_eds if configured) and
// returns the raw JSON body along with any structured diagnostics.
func (c *AdminClient) FetchConfigDump(ctx context.Context) ([]byte, []diag.Diagnostic) {
	if c == nil || c.client == nil {
		return nil, []diag.Diagnostic{{
			Code:     CodeAdminConnError,
			Severity: diag.SeverityError,
			Message:  "uninitialized Envoy Admin client",
		}}
	}
	if ctx == nil {
		ctx = context.Background()
	}

	reqCtx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()

	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, c.endpointURL, nil)
	if err != nil {
		return nil, []diag.Diagnostic{{
			Code:     CodeInvalidAdminURL,
			Severity: diag.SeverityError,
			Message:  fmt.Sprintf("failed to construct Envoy Admin request for %q: %v", c.endpointURL, err),
		}}
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "ell")

	resp, err := c.client.Do(req)
	if err != nil {
		return nil, []diag.Diagnostic{classifyAdminTransportError(err, reqCtx, c.endpointURL, c.timeout)}
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		snippetBytes, _ := io.ReadAll(io.LimitReader(resp.Body, maxErrorBodySnippet))
		snippet := sanitizeSnippet(snippetBytes)
		msg := fmt.Sprintf("Envoy Admin endpoint %q returned HTTP %s", c.endpointURL, resp.Status)
		if snippet != "" {
			msg = fmt.Sprintf("%s: %s", msg, snippet)
		}
		return nil, []diag.Diagnostic{{
			Code:     CodeAdminHTTPStatus,
			Severity: diag.SeverityError,
			Message:  msg,
			Hint:     "verify that --admin-url points to a live Envoy Admin listener serving /config_dump",
		}}
	}

	data, err := io.ReadAll(io.LimitReader(resp.Body, c.maxBodyBytes+1))
	if err != nil {
		return nil, []diag.Diagnostic{classifyAdminTransportError(err, reqCtx, c.endpointURL, c.timeout)}
	}
	if int64(len(data)) > c.maxBodyBytes {
		return nil, []diag.Diagnostic{{
			Code:     CodeAdminBodyTooLarge,
			Severity: diag.SeverityError,
			Message:  fmt.Sprintf("Envoy Admin /config_dump response from %q exceeded maximum body limit of %d bytes", c.endpointURL, c.maxBodyBytes),
			Hint:     "omit --include-eds for large endpoint tables or increase the size limit",
		}}
	}

	var diags []diag.Diagnostic
	if hasMixedStaticAndDynamicConfigDump(data) {
		diags = append(diags, diag.Diagnostic{
			Code:     CodeWarnMixedConfigDump,
			Severity: diag.SeverityWarning,
			Message:  "Envoy Admin /config_dump contains both static and dynamic resources",
			Hint:     "pass --include-static=false or --include-dynamic=false to filter the decompiled output",
		})
	}
	return data, diags
}

func classifyAdminTransportError(err error, reqCtx context.Context, endpoint string, timeout time.Duration) diag.Diagnostic {
	if isTimeoutError(err, reqCtx) {
		return diag.Diagnostic{
			Code:     CodeAdminTimeout,
			Severity: diag.SeverityError,
			Message:  fmt.Sprintf("Envoy Admin request to %q timed out after %s: %v", endpoint, timeout, err),
			Hint:     "increase --timeout or verify Envoy Admin responsiveness",
		}
	}
	hint := "verify that Envoy is running and reachable at --admin-url"
	if isTLSError(err) {
		hint = "verify TLS settings and supply the server's CA bundle via --ca-cert"
	}
	return diag.Diagnostic{
		Code:     CodeAdminConnError,
		Severity: diag.SeverityError,
		Message:  fmt.Sprintf("failed to fetch Envoy Admin /config_dump from %q: %v", endpoint, err),
		Hint:     hint,
	}
}

func isTimeoutError(err error, ctx context.Context) bool {
	if errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	if ctx != nil && errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return true
	}
	var netErr net.Error
	return errors.As(err, &netErr) && netErr.Timeout()
}

func isTLSError(err error) bool {
	var certErr x509.UnknownAuthorityError
	var hostErr x509.HostnameError
	var invErr x509.CertificateInvalidError
	var recErr tls.RecordHeaderError
	if errors.As(err, &certErr) || errors.As(err, &hostErr) || errors.As(err, &invErr) || errors.As(err, &recErr) {
		return true
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "x509:") || strings.Contains(msg, "tls:")
}

func sanitizeSnippet(b []byte) string {
	s := strings.Map(func(r rune) rune {
		if r == '\n' || r == '\r' || r == '\t' {
			return ' '
		}
		if !unicode.IsPrint(r) {
			return -1
		}
		return r
	}, string(b))
	fields := strings.Fields(s)
	return strings.Join(fields, " ")
}

// hasMixedStaticAndDynamicConfigDump inspects a /config_dump JSON payload using
// a streaming token scan (O(1) memory) to detect whether both static and dynamic
// resource sections are non-empty.
func hasMixedStaticAndDynamicConfigDump(data []byte) bool {
	dec := json.NewDecoder(bytes.NewReader(data))
	tok, err := dec.Token()
	if err != nil {
		return false
	}
	if d, ok := tok.(json.Delim); !ok || d != '{' {
		return false
	}

	var hasStatic, hasDynamic bool
	for dec.More() {
		keyTok, err := dec.Token()
		if err != nil {
			return false
		}
		key, ok := keyTok.(string)
		if !ok {
			return false
		}
		if key != "configs" {
			if err := skipJSONValue(dec); err != nil {
				return false
			}
			continue
		}
		// Expect array of config dump entries.
		arrTok, err := dec.Token()
		if err != nil {
			return false
		}
		if d, ok := arrTok.(json.Delim); !ok || d != '[' {
			return false
		}
		for dec.More() {
			s, dyn, err := scanConfigDumpEntry(dec)
			if err != nil {
				return false
			}
			if s {
				hasStatic = true
			}
			if dyn {
				hasDynamic = true
			}
			if hasStatic && hasDynamic {
				return true
			}
		}
		// Consume closing ']'.
		if _, err := dec.Token(); err != nil {
			return false
		}
	}
	return hasStatic && hasDynamic
}

func scanConfigDumpEntry(dec *json.Decoder) (hasStatic, hasDynamic bool, err error) {
	tok, err := dec.Token()
	if err != nil {
		return false, false, err
	}
	if d, ok := tok.(json.Delim); !ok || d != '{' {
		if ok && d == '[' {
			return false, false, skipRemainingArray(dec)
		}
		return false, false, nil
	}
	for dec.More() {
		keyTok, err := dec.Token()
		if err != nil {
			return false, false, err
		}
		key, ok := keyTok.(string)
		if !ok {
			return false, false, fmt.Errorf("unexpected token")
		}
		switch key {
		case "static_clusters", "static_listeners", "static_route_configs",
			"static_endpoint_configs", "static_secrets":
			nonEmpty, err := isNonEmptyJSONArray(dec)
			if err != nil {
				return false, false, err
			}
			if nonEmpty {
				hasStatic = true
			}
		case "dynamic_active_clusters", "dynamic_listeners", "dynamic_route_configs",
			"dynamic_endpoint_configs", "dynamic_active_secrets":
			nonEmpty, err := isNonEmptyJSONArray(dec)
			if err != nil {
				return false, false, err
			}
			if nonEmpty {
				hasDynamic = true
			}
		case "bootstrap":
			nonEmpty, err := scanBootstrapStaticResources(dec)
			if err != nil {
				return false, false, err
			}
			if nonEmpty {
				hasStatic = true
			}
		default:
			if err := skipJSONValue(dec); err != nil {
				return false, false, err
			}
		}
	}
	// Consume closing '}'.
	if _, err := dec.Token(); err != nil {
		return false, false, err
	}
	return hasStatic, hasDynamic, nil
}

func scanBootstrapStaticResources(dec *json.Decoder) (bool, error) {
	tok, err := dec.Token()
	if err != nil {
		return false, err
	}
	if d, ok := tok.(json.Delim); !ok || d != '{' {
		if ok && d == '[' {
			return false, skipRemainingArray(dec)
		}
		return false, nil
	}
	var found bool
	for dec.More() {
		keyTok, err := dec.Token()
		if err != nil {
			return false, err
		}
		key, ok := keyTok.(string)
		if !ok {
			return false, fmt.Errorf("unexpected token")
		}
		if key != "static_resources" {
			if err := skipJSONValue(dec); err != nil {
				return false, err
			}
			continue
		}
		stTok, err := dec.Token()
		if err != nil {
			return false, err
		}
		if d, ok := stTok.(json.Delim); !ok || d != '{' {
			if ok && d == '[' {
				if err := skipRemainingArray(dec); err != nil {
					return false, err
				}
			}
			continue
		}
		for dec.More() {
			subKeyTok, err := dec.Token()
			if err != nil {
				return false, err
			}
			subKey, _ := subKeyTok.(string)
			switch subKey {
			case "listeners", "clusters", "secrets":
				nonEmpty, err := isNonEmptyJSONArray(dec)
				if err != nil {
					return false, err
				}
				if nonEmpty {
					found = true
				}
			default:
				if err := skipJSONValue(dec); err != nil {
					return false, err
				}
			}
		}
		if _, err := dec.Token(); err != nil {
			return false, err
		}
	}
	if _, err := dec.Token(); err != nil {
		return false, err
	}
	return found, nil
}

func isNonEmptyJSONArray(dec *json.Decoder) (bool, error) {
	tok, err := dec.Token()
	if err != nil {
		return false, err
	}
	d, ok := tok.(json.Delim)
	if !ok {
		return false, nil
	}
	if d == '{' {
		return false, skipRemainingObject(dec)
	}
	if d != '[' {
		return false, nil
	}
	nonEmpty := dec.More()
	if err := skipRemainingArray(dec); err != nil {
		return false, err
	}
	return nonEmpty, nil
}

func skipJSONValue(dec *json.Decoder) error {
	tok, err := dec.Token()
	if err != nil {
		return err
	}
	d, ok := tok.(json.Delim)
	if !ok {
		return nil
	}
	switch d {
	case '{':
		return skipRemainingObject(dec)
	case '[':
		return skipRemainingArray(dec)
	default:
		return nil
	}
}

func skipRemainingObject(dec *json.Decoder) error {
	for dec.More() {
		if _, err := dec.Token(); err != nil {
			return err
		}
		if err := skipJSONValue(dec); err != nil {
			return err
		}
	}
	_, err := dec.Token()
	return err
}

func skipRemainingArray(dec *json.Decoder) error {
	for dec.More() {
		if err := skipJSONValue(dec); err != nil {
			return err
		}
	}
	_, err := dec.Token()
	return err
}
