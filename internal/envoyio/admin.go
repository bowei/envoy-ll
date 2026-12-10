package envoyio

import (
	"bytes"
	"context"
	"crypto/tls"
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
	// defaultMaxAdminBodyBytes is the default 128 MiB safety cap for /config_dump bodies.
	defaultMaxAdminBodyBytes int64 = 128 * 1024 * 1024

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

// AdminClient fetches live Envoy configurations from the Envoy Admin HTTP/HTTPS
// `/config_dump` endpoint.
type AdminClient struct {
	client       *http.Client
	endpointURL  string
	timeout      time.Duration
	maxBodyBytes int64
}

// NewAdminClient validates opts and constructs a dedicated AdminClient with
// isolated HTTP transport timeouts and optional custom TLS CA roots.
func NewAdminClient(opts AdminOptions) (*AdminClient, error) {
	rawBase := strings.TrimSpace(opts.BaseURL)
	if rawBase == "" {
		return nil, newIOError(
			CodeInvalidAdminURL,
			"Envoy Admin URL is empty",
			"provide a valid http:// or https:// URL via --admin-url (e.g., http://127.0.0.1:9901)",
			nil,
		)
	}

	u, err := url.Parse(rawBase)
	if err != nil || u.Host == "" {
		return nil, newIOError(
			CodeInvalidAdminURL,
			fmt.Sprintf("invalid Envoy Admin URL %q", rawBase),
			"provide a full URL including scheme and host (e.g., http://127.0.0.1:9901)",
			err,
		)
	}

	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return nil, newIOError(
			CodeInvalidAdminURL,
			fmt.Sprintf("unsupported Envoy Admin URL scheme %q (expected http or https)", u.Scheme),
			"use an http:// or https:// URL for --admin-url",
			nil,
		)
	}
	u.Scheme = scheme

	if opts.TLS && scheme != "https" {
		return nil, newIOError(
			CodeInvalidTLSConfig,
			fmt.Sprintf("--tls requires an https:// admin URL, got %q", rawBase),
			"change --admin-url to https:// or omit --tls",
			nil,
		)
	}
	if opts.CACertPath != "" && scheme != "https" {
		return nil, newIOError(
			CodeInvalidTLSConfig,
			fmt.Sprintf("--ca-cert cannot be used with plain http:// admin URL %q", rawBase),
			"use an https:// admin URL when specifying --ca-cert",
			nil,
		)
	}

	var tlsCfg *tls.Config
	if scheme == "https" {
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
		maxBody = defaultMaxAdminBodyBytes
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
	}, nil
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
	if isDeadlineExceeded(err, ctx) {
		return true
	}
	var netErr net.Error
	return errors.As(err, &netErr) && netErr.Timeout()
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

type nonEmptyJSONArray bool

func (n *nonEmptyJSONArray) UnmarshalJSON(b []byte) error {
	b = bytes.TrimSpace(b)
	if len(b) >= 2 && b[0] == '[' && b[len(b)-1] == ']' {
		*n = len(bytes.TrimSpace(b[1:len(b)-1])) > 0
	}
	return nil
}

type configDumpEntryProbe struct {
	StaticClusters         nonEmptyJSONArray `json:"static_clusters"`
	StaticListeners        nonEmptyJSONArray `json:"static_listeners"`
	StaticRouteConfigs     nonEmptyJSONArray `json:"static_route_configs"`
	StaticEndpointConfigs  nonEmptyJSONArray `json:"static_endpoint_configs"`
	StaticSecrets          nonEmptyJSONArray `json:"static_secrets"`
	DynamicActiveClusters  nonEmptyJSONArray `json:"dynamic_active_clusters"`
	DynamicListeners       nonEmptyJSONArray `json:"dynamic_listeners"`
	DynamicRouteConfigs    nonEmptyJSONArray `json:"dynamic_route_configs"`
	DynamicEndpointConfigs nonEmptyJSONArray `json:"dynamic_endpoint_configs"`
	DynamicActiveSecrets   nonEmptyJSONArray `json:"dynamic_active_secrets"`
	Bootstrap              json.RawMessage   `json:"bootstrap"`
}

// hasMixedStaticAndDynamicConfigDump inspects a /config_dump JSON payload to
// detect whether both static and dynamic resource sections are non-empty.
func hasMixedStaticAndDynamicConfigDump(data []byte) bool {
	var dump struct {
		Configs []json.RawMessage `json:"configs"`
	}
	if err := json.Unmarshal(data, &dump); err != nil {
		return false
	}

	var hasStatic, hasDynamic bool
	for _, rawEntry := range dump.Configs {
		var entry configDumpEntryProbe
		if err := json.Unmarshal(rawEntry, &entry); err != nil {
			continue
		}
		if entry.StaticClusters || entry.StaticListeners || entry.StaticRouteConfigs ||
			entry.StaticEndpointConfigs || entry.StaticSecrets {
			hasStatic = true
		}
		if entry.DynamicActiveClusters || entry.DynamicListeners || entry.DynamicRouteConfigs ||
			entry.DynamicEndpointConfigs || entry.DynamicActiveSecrets {
			hasDynamic = true
		}
		if !hasStatic && len(entry.Bootstrap) > 0 {
			var bs struct {
				StaticResources struct {
					Listeners nonEmptyJSONArray `json:"listeners"`
					Clusters  nonEmptyJSONArray `json:"clusters"`
					Secrets   nonEmptyJSONArray `json:"secrets"`
				} `json:"static_resources"`
			}
			if json.Unmarshal(entry.Bootstrap, &bs) == nil &&
				(bs.StaticResources.Listeners || bs.StaticResources.Clusters || bs.StaticResources.Secrets) {
				hasStatic = true
			}
		}
		if hasStatic && hasDynamic {
			return true
		}
	}
	return false
}
