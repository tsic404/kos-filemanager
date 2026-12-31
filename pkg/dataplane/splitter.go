// The splitter mirrors kosd's pkg/windowrouting reference. This module pins an
// older kosd revision that predates that package, so the data plane carries
// the reference locally until the dependency is upgraded.
package dataplane

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"
)

// Splitter wiring the deployment injects (KOSD-C-130). The values are the only
// source: package defaults and application configuration cannot supply them.
const (
	EnvAssetUpstream      = "KOS_APP_ASSET_UPSTREAM"
	EnvAssetUpstreamCA    = "KOS_APP_ASSET_UPSTREAM_CA_PEM"
	EnvAssetConfigUID     = "KOS_APP_ASSET_CONFIG_UID"
	EnvAssetConfigVersion = "KOS_APP_ASSET_CONFIG_VERSION"
	EnvAssetPodUID        = "KOS_APP_ASSET_POD_UID"

	AssetStatusPath = "/internal/app-assets/status"
	AssetReadyPath  = "/internal/app-assets/ready"
	AssetSubtree    = "/app-assets"

	AssetCredentialCookieName = "kos_asset_grant"
)

type pathClass int

const (
	pathBackend pathClass = iota
	pathAsset
)

// classifyPath applies the KOSD-C-130 raw-path rules before any rewrite. The
// returned class is the decoded first segment's exact match; ok is false when
// the path must be rejected with 400 and sent to neither upstream.
func classifyPath(rawPath string) (pathClass, bool) {
	if rawPath == "" || rawPath[0] != '/' || strings.HasPrefix(rawPath, "//") {
		return pathBackend, false
	}
	rest := rawPath[1:]
	var segments []string
	if rest != "" {
		segments = strings.Split(rest, "/")
	}
	decoded := make([]string, len(segments))
	for index, segment := range segments {
		if segment == "" {
			// Only a trailing empty segment is allowed.
			if index != len(segments)-1 {
				return pathBackend, false
			}
			continue
		}
		value, valid := decodeSegmentOnce(segment)
		if !valid {
			return pathBackend, false
		}
		decoded[index] = value
	}
	if len(decoded) > 0 && decoded[0] == "app-assets" {
		return pathAsset, true
	}
	return pathBackend, true
}

// decodeSegmentOnce decodes %HH escapes exactly once and rejects the shapes
// KOSD-C-130 forbids: bad escapes, invalid UTF-8, control characters,
// backslash, a decoded slash or percent, and whole-segment dot segments.
func decodeSegmentOnce(segment string) (string, bool) {
	decoded := make([]byte, 0, len(segment))
	for index := 0; index < len(segment); index++ {
		character := segment[index]
		if character == '%' {
			if index+2 >= len(segment) {
				return "", false
			}
			high, okHigh := hexValue(segment[index+1])
			low, okLow := hexValue(segment[index+2])
			if !okHigh || !okLow {
				return "", false
			}
			decoded = append(decoded, high<<4|low)
			index += 2
			continue
		}
		decoded = append(decoded, character)
	}
	if !utf8.Valid(decoded) {
		return "", false
	}
	value := string(decoded)
	if value == "." || value == ".." || strings.ContainsAny(value, "/\\%") {
		return "", false
	}
	for _, runeValue := range value {
		if runeValue < 0x20 || runeValue == 0x7f {
			return "", false
		}
	}
	return value, true
}

func hexValue(character byte) (byte, bool) {
	switch {
	case character >= '0' && character <= '9':
		return character - '0', true
	case character >= 'a' && character <= 'f':
		return character - 'a' + 10, true
	case character >= 'A' && character <= 'F':
		return character - 'A' + 10, true
	default:
		return 0, false
	}
}

// SplitterConfig is the snapshot one splitter instance loads from its injected
// environment. Valid is false when any required value is missing or malformed;
// an unbound splitter still serves the business branch and refuses asset
// requests with 503.
type SplitterConfig struct {
	Valid      bool
	Reason     string
	Upstream   string
	UpstreamCA string
	Roots      []*x509.Certificate
	ConfigUID  string
	Version    string
	PodUID     string
}

// LoadSplitterConfig reads the five injected values from a getenv function.
func LoadSplitterConfig(getenv func(string) string) SplitterConfig {
	config := SplitterConfig{
		Upstream:   getenv(EnvAssetUpstream),
		UpstreamCA: getenv(EnvAssetUpstreamCA),
		ConfigUID:  getenv(EnvAssetConfigUID),
		Version:    getenv(EnvAssetConfigVersion),
		PodUID:     getenv(EnvAssetPodUID),
	}
	if config.Upstream == "" || config.UpstreamCA == "" || config.ConfigUID == "" ||
		config.Version == "" || config.PodUID == "" {
		config.Reason = "splitter configuration is incomplete"
		return config
	}
	if _, err := validateUpstreamOrigin(config.Upstream); err != nil {
		config.Reason = "asset upstream is invalid"
		return config
	}
	roots, err := parseUpstreamCA(config.UpstreamCA)
	if err != nil {
		config.Reason = "asset upstream CA is invalid"
		return config
	}
	config.Roots = roots
	config.Valid = true
	return config
}

// validateUpstreamOrigin accepts one HTTPS origin and nothing else: no
// credentials, path, query, fragment or trailing slash.
func validateUpstreamOrigin(raw string) (string, error) {
	parsed, err := url.Parse(raw)
	if err != nil {
		return "", fmt.Errorf("must be an absolute https origin")
	}
	if parsed.Scheme != "https" || parsed.Host == "" || parsed.Opaque != "" ||
		parsed.User != nil || parsed.Path != "" || parsed.RawPath != "" ||
		parsed.RawQuery != "" || parsed.Fragment != "" {
		return "", fmt.Errorf("must be a single https origin without credentials, path, query or fragment")
	}
	if parsed.Hostname() == "" {
		return "", fmt.Errorf("must carry a DNS host")
	}
	if port := parsed.Port(); port == "0" {
		return "", fmt.Errorf("port must be a valid TLS port")
	}
	if strings.TrimSpace(raw) != raw || strings.ContainsAny(raw, " \t\r\n") {
		return "", fmt.Errorf("must not carry whitespace")
	}
	return raw, nil
}

// parseUpstreamCA parses a dedicated CA bundle: at least one certificate, every
// block a CA certificate, and no private key or other PEM block.
func parseUpstreamCA(raw string) ([]*x509.Certificate, error) {
	remaining := []byte(raw)
	roots := make([]*x509.Certificate, 0, 1)
	for {
		block, rest := pem.Decode(remaining)
		if block == nil {
			break
		}
		if block.Type != "CERTIFICATE" || len(block.Headers) != 0 {
			return nil, fmt.Errorf("contains a %q PEM block; only CA certificates are allowed", block.Type)
		}
		certificate, err := x509.ParseCertificate(block.Bytes)
		if err != nil {
			return nil, fmt.Errorf("contains an invalid certificate: %w", err)
		}
		if !certificate.IsCA {
			return nil, fmt.Errorf("contains a certificate that is not a CA")
		}
		roots = append(roots, certificate)
		remaining = rest
	}
	if len(strings.TrimSpace(string(remaining))) > 0 {
		return nil, fmt.Errorf("contains trailing data that is not a PEM certificate")
	}
	if len(roots) == 0 {
		return nil, fmt.Errorf("must contain at least one PEM CA certificate")
	}
	return roots, nil
}

// upstreamTransport trusts only the configured CA bundle and verifies the peer
// against the configured DNS name.
func upstreamTransport(upstream, caPEM string) (*http.Transport, error) {
	parsed, err := url.Parse(upstream)
	if err != nil {
		return nil, err
	}
	roots, err := parseUpstreamCA(caPEM)
	if err != nil {
		return nil, err
	}
	pool := x509.NewCertPool()
	for _, certificate := range roots {
		pool.AddCert(certificate)
	}
	return &http.Transport{
		Proxy: nil,
		DialContext: (&net.Dialer{
			Timeout: 5 * time.Second,
		}).DialContext,
		TLSClientConfig: &tls.Config{
			MinVersion: tls.VersionTLS12,
			RootCAs:    pool,
			ServerName: parsed.Hostname(),
		},
	}, nil
}

// assetSplitter is the KOSD-C-130 path split: asset requests go to the BFF's
// internal asset service, business requests go to this data plane, and the
// private readiness endpoint reports what one splitter instance loaded.
type assetSplitter struct {
	config      SplitterConfig
	backend     http.Handler
	transport   http.RoundTripper
	probeClient *http.Client
}

func newAssetSplitter(config SplitterConfig, backend http.Handler) *assetSplitter {
	splitter := &assetSplitter{config: config, backend: backend}
	if config.Valid {
		if transport, err := upstreamTransport(config.Upstream, config.UpstreamCA); err == nil {
			splitter.transport = transport
			splitter.probeClient = &http.Client{
				Transport: transport,
				Timeout:   5 * time.Second,
				CheckRedirect: func(*http.Request, []*http.Request) error {
					return http.ErrUseLastResponse
				},
			}
		} else {
			splitter.config.Valid = false
			splitter.config.Reason = err.Error()
		}
	}
	return splitter
}

func (s *assetSplitter) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	rawPath := rawPathOf(r)
	class, ok := classifyPath(rawPath)
	if !ok {
		writeFailure(w, http.StatusBadRequest, CodePathInvalid, "请求路径不合法")
		return
	}
	if class == pathAsset {
		s.serveAsset(w, r, rawPath)
		return
	}
	s.serveBackend(w, r, rawPath)
}

func rawPathOf(r *http.Request) string {
	target := r.RequestURI
	if target == "" {
		if r.URL.RawPath != "" {
			return r.URL.RawPath
		}
		return r.URL.EscapedPath()
	}
	if index := strings.IndexByte(target, '?'); index >= 0 {
		return target[:index]
	}
	return target
}

func (s *assetSplitter) serveAsset(w http.ResponseWriter, r *http.Request, rawPath string) {
	if !s.config.Valid || s.transport == nil {
		w.WriteHeader(http.StatusServiceUnavailable)
		return
	}
	upstream, err := url.Parse(s.config.Upstream)
	if err != nil {
		w.WriteHeader(http.StatusServiceUnavailable)
		return
	}
	decodedPath, err := url.PathUnescape(rawPath)
	if err != nil {
		writeFailure(w, http.StatusBadRequest, CodePathInvalid, "请求路径不合法")
		return
	}
	target := &url.URL{
		Scheme:   upstream.Scheme,
		Host:     upstream.Host,
		Path:     decodedPath,
		RawPath:  rawPath,
		RawQuery: r.URL.RawQuery,
	}
	outgoing, err := http.NewRequestWithContext(r.Context(), r.Method, target.String(), r.Body)
	if err != nil {
		w.WriteHeader(http.StatusServiceUnavailable)
		return
	}
	// The asset service keeps the public authority and the asset credential
	// cookie, but never the application bearer token.
	outgoing.Host = r.Host
	outgoing.Header = r.Header.Clone()
	outgoing.Header.Del("Authorization")
	outgoing.Header.Del("Cookie")
	if cookie := assetCredentialCookieHeader(r.Header); cookie != "" {
		outgoing.Header.Set("Cookie", cookie)
	}
	outgoing.ContentLength = r.ContentLength
	response, err := s.transport.RoundTrip(outgoing)
	if err != nil {
		w.WriteHeader(http.StatusServiceUnavailable)
		return
	}
	defer response.Body.Close()
	for key, values := range response.Header {
		for _, value := range values {
			w.Header().Add(key, value)
		}
	}
	w.WriteHeader(response.StatusCode)
	_, _ = io.Copy(w, response.Body)
}

func (s *assetSplitter) serveBackend(w http.ResponseWriter, r *http.Request, rawPath string) {
	if s.backend == nil {
		w.WriteHeader(http.StatusServiceUnavailable)
		return
	}
	copied := r.Clone(r.Context())
	copied.URL = &url.URL{Path: r.URL.Path, RawPath: r.URL.RawPath, RawQuery: r.URL.RawQuery}
	if r.URL.RawPath == "" {
		if decoded, err := url.PathUnescape(rawPath); err == nil {
			copied.URL.Path = decoded
		}
	}
	// The business branch never sees the asset credential cookie; it keeps the
	// method, path, body, Authorization and Origin untouched.
	copied.Header = r.Header.Clone()
	copied.Header.Del("Cookie")
	s.backend.ServeHTTP(w, copied)
}

// StatusHandler answers the private readiness endpoint on the asset-status
// port only; the Service and Ingress never expose this path.
func (s *assetSplitter) StatusHandler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET "+AssetStatusPath, func(w http.ResponseWriter, r *http.Request) {
		if !s.config.Valid {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		result := "unavailable"
		if s.probeReady(r.Context()) {
			result = "ready"
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]string{
			"podUID":                s.config.PodUID,
			"configUID":             s.config.ConfigUID,
			"configResourceVersion": s.config.Version,
			"result":                result,
		})
	})
	return mux
}

func (s *assetSplitter) probeReady(ctx context.Context) bool {
	if s.probeClient == nil {
		return false
	}
	probeCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	request, err := http.NewRequestWithContext(probeCtx, http.MethodGet,
		strings.TrimSuffix(s.config.Upstream, "/")+AssetReadyPath, nil)
	if err != nil {
		return false
	}
	response, err := s.probeClient.Do(request)
	if err != nil {
		return false
	}
	defer response.Body.Close()
	body, err := io.ReadAll(io.LimitReader(response.Body, 1))
	if err != nil || len(body) != 0 {
		return false
	}
	return response.StatusCode == http.StatusNoContent
}

// assetCredentialCookieHeader keeps only the asset grant cookie. Console
// session and BFF cookies are never forwarded to the asset upstream
// (KOSD-C-130, KOSD-C-84).
func assetCredentialCookieHeader(headers http.Header) string {
	kept := make([]string, 0, 1)
	for _, header := range headers.Values("Cookie") {
		for _, pair := range strings.Split(header, ";") {
			pair = strings.TrimSpace(pair)
			if pair == "" {
				continue
			}
			name, _, found := strings.Cut(pair, "=")
			if found && strings.TrimSpace(name) == AssetCredentialCookieName {
				kept = append(kept, pair)
			}
		}
	}
	return strings.Join(kept, "; ")
}

// PublicHandler serves the public data plane and exposes the private readiness
// endpoint to the process that mounts it on the asset-status port.
type PublicHandler struct {
	public http.Handler
	status http.Handler
}

func (h PublicHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	h.public.ServeHTTP(w, r)
}

func (h PublicHandler) StatusHandler() http.Handler { return h.status }
