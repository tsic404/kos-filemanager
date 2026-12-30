package dataplane

import (
	"net/http"
	"net/url"
	"strings"
)

// canonicalOrigin normalizes one origin to lower-case scheme://host. A value
// that is not an origin (a path, query, credentials or the opaque "null") is
// not usable (KOSD-C-130).
func canonicalOrigin(raw string) (string, bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || strings.EqualFold(trimmed, "null") {
		return "", false
	}
	parsed, err := url.Parse(trimmed)
	if err != nil || parsed.Scheme == "" || parsed.Host == "" {
		return "", false
	}
	if parsed.User != nil || (parsed.Path != "" && parsed.Path != "/") || parsed.RawQuery != "" || parsed.Fragment != "" {
		return "", false
	}
	return strings.ToLower(parsed.Scheme + "://" + parsed.Host), true
}

// validRequestPath applies the C-130 path rule before any upstream, origin or
// token decision: one leading slash, no empty segment, no dot segment, no
// backslash and no decoded "/" or "%" in any segment.
func validRequestPath(r *http.Request) bool {
	raw := r.URL.RawPath
	if raw == "" {
		raw = r.URL.EscapedPath()
	}
	if raw == "" || raw[0] != '/' {
		return false
	}
	if raw == "/" {
		return true
	}
	if strings.Contains(raw, "\\") {
		return false
	}
	for _, segment := range strings.Split(raw[1:], "/") {
		if segment == "" {
			return false
		}
		decoded, err := url.PathUnescape(segment)
		if err != nil {
			return false
		}
		if decoded == "." || decoded == ".." || strings.ContainsAny(decoded, "/\\%") {
			return false
		}
		for _, character := range decoded {
			if character < 0x20 || character == 0x7f {
				return false
			}
		}
	}
	return true
}

// allowsOrigin applies KOSD-C-130 to one protected request: the entry origin is
// the only accepted origin; a same-origin GET or HEAD may omit it, while every
// other request must present it exactly. A permitted origin receives the exact
// CORS header; a refused one gets none.
func (s *Service) allowsOrigin(w http.ResponseWriter, r *http.Request) bool {
	if s.entryOrigin == "" {
		return true
	}
	values := r.Header.Values("Origin")
	if len(values) == 0 {
		if r.Method == http.MethodGet || r.Method == http.MethodHead {
			return true
		}
		writeFailure(w, http.StatusForbidden, CodeOriginForbidden, "请求来源不被允许")
		return false
	}
	if len(values) != 1 {
		writeFailure(w, http.StatusForbidden, CodeOriginForbidden, "请求来源不被允许")
		return false
	}
	origin, ok := canonicalOrigin(values[0])
	if !ok || origin != s.entryOrigin {
		writeFailure(w, http.StatusForbidden, CodeOriginForbidden, "请求来源不被允许")
		return false
	}
	w.Header().Set("Access-Control-Allow-Origin", s.entryOrigin)
	w.Header().Add("Vary", "Origin")
	return true
}

// servePreflight answers a matching-origin OPTIONS preflight on a known route
// without verifying a token or performing an action (KOSD-C-130).
func (s *Service) servePreflight(w http.ResponseWriter, r *http.Request) {
	if s.entryOrigin == "" {
		http.NotFound(w, r)
		return
	}
	values := r.Header.Values("Origin")
	if len(values) != 1 {
		writeFailure(w, http.StatusForbidden, CodeOriginForbidden, "请求来源不被允许")
		return
	}
	origin, ok := canonicalOrigin(values[0])
	if !ok || origin != s.entryOrigin {
		writeFailure(w, http.StatusForbidden, CodeOriginForbidden, "请求来源不被允许")
		return
	}
	w.Header().Set("Access-Control-Allow-Origin", s.entryOrigin)
	w.Header().Set("Access-Control-Allow-Methods", "GET, HEAD, POST, PUT, DELETE, OPTIONS")
	w.Header().Set("Access-Control-Allow-Headers", "Authorization, Content-Type")
	w.Header().Set("Access-Control-Max-Age", "600")
	w.Header().Add("Vary", "Origin")
	w.WriteHeader(http.StatusNoContent)
}

// parseBearer enforces the single RFC 6750 §2.1 Bearer credential of
// KOSD-C-131: one Authorization header value, case-insensitive Bearer scheme,
// one or more ASCII spaces, then an opaque token made of the allowed character
// set with optional trailing '='. The token is never decoded.
func parseBearer(values []string) (string, bool) {
	if len(values) != 1 {
		return "", false
	}
	header := values[0]
	if len(header) < 6 || !strings.EqualFold(header[:6], "Bearer") {
		return "", false
	}
	rest := header[6:]
	spaces := 0
	for spaces < len(rest) && rest[spaces] == ' ' {
		spaces++
	}
	if spaces == 0 {
		return "", false
	}
	token := rest[spaces:]
	if token == "" {
		return "", false
	}
	body := strings.TrimRight(token, "=")
	if body == "" {
		return "", false
	}
	for index := 0; index < len(body); index++ {
		character := body[index]
		switch {
		case character >= 'a' && character <= 'z', character >= 'A' && character <= 'Z', character >= '0' && character <= '9':
		case character == '-', character == '.', character == '_', character == '~', character == '+', character == '/':
		default:
			return "", false
		}
	}
	return token, true
}
