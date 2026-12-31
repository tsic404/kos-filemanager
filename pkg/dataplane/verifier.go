package dataplane

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Failures the per-request window-token check distinguishes (KOSD-C-131): a
// token the control plane rejects is unauthenticated, while a channel that is
// unreachable, times out, refuses the deployment identity or answers an
// unconfirmable shape leaves validity undetermined (a service failure).
var (
	// ErrTokenInvalid marks a token the control plane rejected.
	ErrTokenInvalid = errors.New("dataplane: the application token was rejected")
	// ErrVerifyUnavailable marks a verification channel whose answer cannot be
	// confirmed now.
	ErrVerifyUnavailable = errors.New("dataplane: the window token verification channel is unavailable")
)

// Files the installation delivers to one approved backend (KOSD-C-131).
const (
	verificationCertFile    = "tls.crt"
	verificationKeyFile     = "tls.key"
	verificationCAFile      = "ca.crt"
	verificationAddressFile = "address"
	// verificationTimeout bounds one check; a slow control plane must answer
	// 503 rather than stall the request forever.
	verificationTimeout = 10 * time.Second
	// verificationResponseLimit bounds the answer the control plane may return:
	// it carries only the account and window identity.
	verificationResponseLimit = 8 << 10
)

// WindowVerification checks every protected request against the control plane's
// private HTTPS entry over mutual TLS (KOSD-C-131). It keeps no cache, so a
// closed window, a signed-out account or a revoked binding is observed on the
// next request.
type WindowVerification struct {
	// Address is the private HTTPS verification address; required.
	Address string
	// Client is the mutual-TLS HTTP client; required.
	Client *http.Client
}

// WindowVerificationFromDirectory builds the client from the identity secret
// the installation delivered: the client certificate and key, the authority
// that signs the control plane's serving certificate, and the private address.
func WindowVerificationFromDirectory(directory string, now func() time.Time) (*WindowVerification, error) {
	if directory == "" {
		return nil, fmt.Errorf("dataplane: the window verification directory is required")
	}
	addressBytes, err := os.ReadFile(filepath.Join(directory, verificationAddressFile))
	if err != nil {
		return nil, fmt.Errorf("dataplane: read the window verification address: %w", err)
	}
	address := strings.TrimSpace(string(addressBytes))
	parsed, err := url.Parse(address)
	if err != nil || parsed.Scheme != "https" || parsed.Host == "" || parsed.RawQuery != "" || parsed.Fragment != "" {
		return nil, fmt.Errorf("dataplane: the window verification address %q is not a private https address", address)
	}
	certificate, err := tls.LoadX509KeyPair(
		filepath.Join(directory, verificationCertFile),
		filepath.Join(directory, verificationKeyFile),
	)
	if err != nil {
		return nil, fmt.Errorf("dataplane: read the window verification client identity: %w", err)
	}
	caBytes, err := os.ReadFile(filepath.Join(directory, verificationCAFile))
	if err != nil {
		return nil, fmt.Errorf("dataplane: read the window verification authority: %w", err)
	}
	authority := x509.NewCertPool()
	if !authority.AppendCertsFromPEM(caBytes) {
		return nil, fmt.Errorf("dataplane: the window verification authority holds no certificate")
	}
	transport := &http.Transport{
		TLSClientConfig: &tls.Config{
			MinVersion:   tls.VersionTLS12,
			RootCAs:      authority,
			Certificates: []tls.Certificate{certificate},
			ServerName:   parsed.Hostname(),
		},
	}
	return &WindowVerification{
		Address: address,
		Client:  &http.Client{Transport: transport, Timeout: verificationTimeout},
	}, nil
}

// Authenticate asks the control plane about one opaque token. It carries the
// single token in the Authorization header, sends no body or query, and answers
// only 200 with an account and window identity or 401 as a rejection; every
// other result leaves validity undetermined.
func (v *WindowVerification) Authenticate(ctx context.Context, value string) (Binding, error) {
	if v == nil || v.Address == "" || v.Client == nil {
		return Binding{}, fmt.Errorf("%w: no verification client is configured", ErrVerifyUnavailable)
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, v.Address, nil)
	if err != nil {
		return Binding{}, fmt.Errorf("%w: build the verification request: %v", ErrVerifyUnavailable, err)
	}
	request.Header.Set("Authorization", "Bearer "+value)
	response, err := v.Client.Do(request)
	if err != nil {
		return Binding{}, fmt.Errorf("%w: %v", ErrVerifyUnavailable, err)
	}
	defer response.Body.Close()
	switch response.StatusCode {
	case http.StatusOK:
		return decodeVerificationAnswer(response.Body)
	case http.StatusUnauthorized:
		return Binding{}, ErrTokenInvalid
	default:
		return Binding{}, fmt.Errorf("%w: verification answered %d", ErrVerifyUnavailable, response.StatusCode)
	}
}

// decodeVerificationAnswer requires the exact answer shape KOSD-C-131 fixes:
// only the account and window identity, both non-empty.
func decodeVerificationAnswer(body io.Reader) (Binding, error) {
	raw, err := io.ReadAll(io.LimitReader(body, verificationResponseLimit+1))
	if err != nil {
		return Binding{}, fmt.Errorf("%w: read the verification answer: %v", ErrVerifyUnavailable, err)
	}
	if len(raw) > verificationResponseLimit {
		return Binding{}, fmt.Errorf("%w: the verification answer is too large", ErrVerifyUnavailable)
	}
	var document struct {
		Account  string `json:"account"`
		WindowID string `json:"windowId"`
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&document); err != nil {
		return Binding{}, fmt.Errorf("%w: decode the verification answer: %v", ErrVerifyUnavailable, err)
	}
	if err := decoder.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return Binding{}, fmt.Errorf("%w: the verification answer carries trailing content", ErrVerifyUnavailable)
	}
	if document.Account == "" || document.WindowID == "" {
		return Binding{}, fmt.Errorf("%w: the verification answer is missing the account or window identity", ErrVerifyUnavailable)
	}
	return Binding{Account: document.Account, WindowID: document.WindowID}, nil
}
