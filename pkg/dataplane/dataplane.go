// Package dataplane is the file manager's own service (NG10): it lists the
// volumes a window's account may open, reports the status each volume's
// projection carries (FILE-C-1, FILE-C-2), serves browsing and preview inside
// those volumes (FILE-C-3), carries uploads and downloads at their target names
// (FILE-C-4), and performs the rename, copy, move and delete a window asks for
// (FILE-C-5).
//
// Every request is authorized by the window instance's application token
// (KOSD-C-75); the console session cookie is never read, so it cannot act as
// an identity here. The service keeps no index and re-reads its facts on every
// request, so a volume that recovers — or a directory another window changed —
// is current on the next browse without reopening the window.
package dataplane

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"sort"
	"sync"
	"time"

	"github.com/tsic404/kosd/api/v1beta1"

	"github.com/tsic404/kos-filemanager/pkg/product"
)

// Errors the data plane answers with. They name refusals of this service, not
// of the control plane.
const (
	// CodeUnauthenticated refuses a request that carries no application token.
	CodeUnauthenticated = "unauthenticated"
	// CodeTokenInvalid refuses a token that expired, was revoked, or belongs to
	// a window that is gone (KOSD-C-75).
	CodeTokenInvalid = "token_invalid"
	// CodeServiceUnavailable answers a token whose validity cannot be
	// determined right now: an unreachable, refused or unconfirmable private
	// verification channel is not a refusal of the token (KOSD-C-131).
	CodeServiceUnavailable = "service_unavailable"
	// CodeOriginForbidden refuses a request whose origin is not the entry
	// origin, or a non-GET/HEAD request that omits it (KOSD-C-130).
	CodeOriginForbidden = "origin_forbidden"
	// CodeTokenForeignApp refuses a token minted for another application.
	CodeTokenForeignApp = "token_foreign_app"
	// CodeVolumeNotFound refuses a volume the cluster does not hold.
	CodeVolumeNotFound = "volume_not_found"
	// CodeVolumeUnauthorized refuses a volume another account owns (FILE-C-1).
	CodeVolumeUnauthorized = "volume_unauthorized"
	// CodeVolumeUnavailable refuses an operation on a volume whose projection is
	// not Bound (FILE-C-2).
	CodeVolumeUnavailable = "volume_unavailable"
	// CodeVolumesUnreadable refuses a request whose volume read failed; it is
	// never answered with an empty list (KOSD-C-13).
	CodeVolumesUnreadable = "volumes_unreadable"
)

// Binding is what one application token authorizes (KOSD-C-75): the account,
// the application, the window instance and the token's expiry.
type Binding struct {
	// AppID is the application the token belongs to.
	AppID string
	// Account is the account that opened the window.
	Account string
	// WindowID is the window instance the token is bound to.
	WindowID string
	// ExpiresAt is the moment the token stops being usable.
	ExpiresAt time.Time
}

// Authenticator resolves one application token. A standalone deployment asks
// the control plane's private per-request verification entry (KOSD-C-131); an
// in-process window host resolves it against the tokens it minted (KOSD-C-75).
type Authenticator interface {
	Authenticate(ctx context.Context, value string) (Binding, error)
}

// ObservedVolume is one volume read from its source and the moment the source
// observed it (KOSD-C-13).
type ObservedVolume struct {
	// Volume is the volume object as stored.
	Volume v1beta1.Volume
	// ObservedAt is when the source observed this object.
	ObservedAt time.Time
}

// VolumeSource reads the volumes the data plane serves. It returns every volume
// it can see; the service decides which ones the account may open.
type VolumeSource interface {
	// List returns the volumes the source can observe.
	List(ctx context.Context) ([]ObservedVolume, error)
	// Get returns one volume; ok is false when the cluster does not hold it.
	Get(ctx context.Context, namespace, name string) (ObservedVolume, bool, error)
}

// PreferenceSource reads the account's file-manager preferences (DASH-C-27).
type PreferenceSource interface {
	// Preferences returns the declared keys that hold a value.
	Preferences(ctx context.Context, account string) (map[string]string, error)
}

// Config wires the data plane to its facts.
type Config struct {
	// Tokens verifies the application tokens every request carries; required.
	Tokens Authenticator
	// EntryOrigin is the window entry's origin. When set, requests from any
	// other origin, and non-GET/HEAD requests without one, are refused before
	// any token check (KOSD-C-130).
	EntryOrigin string
	// Volumes reads the volume objects; required.
	Volumes VolumeSource
	// Preferences reads the account's preferences; nil serves the defaults.
	Preferences PreferenceSource
	// Roots locates the directory served for one volume; nil serves no files,
	// so every browse answers the reason instead of an empty directory.
	Roots VolumeRoots
	// Log records a failure the caller must not learn about; nil discards it.
	Log *slog.Logger
	// Now supplies the response clock; defaults to time.Now.
	Now func() time.Time
	// Splitter is the deployment-injected KOSD-C-130 snapshot; an unbound
	// snapshot still serves the business branch and refuses assets with 503.
	Splitter SplitterConfig
}

// Service is the file manager's data plane.
type Service struct {
	tokens      Authenticator
	entryOrigin string
	volumes     VolumeSource
	preferences PreferenceSource
	roots       VolumeRoots
	log         *slog.Logger
	now         func() time.Time
	splitter    *assetSplitter
	// mu guards the transfer sessions this service hands out.
	mu        sync.Mutex
	transfers map[string]*transfer
}

// New builds the data plane.
func New(config Config) (*Service, error) {
	if config.Tokens == nil {
		return nil, errors.New("dataplane: an application token verifier is required")
	}
	if config.Volumes == nil {
		return nil, errors.New("dataplane: a volume source is required")
	}
	service := &Service{
		tokens:      config.Tokens,
		entryOrigin: "",
		volumes:     config.Volumes,
		preferences: config.Preferences,
		roots:       config.Roots,
		log:         config.Log,
		now:         config.Now,
		transfers:   map[string]*transfer{},
	}
	if config.EntryOrigin != "" {
		origin, ok := canonicalOrigin(config.EntryOrigin)
		if !ok {
			return nil, errors.New("dataplane: EntryOrigin is not an origin")
		}
		service.entryOrigin = origin
	}
	if service.log == nil {
		service.log = slog.New(slog.DiscardHandler)
	}
	if service.now == nil {
		service.now = time.Now
	}
	service.splitter = newAssetSplitter(config.Splitter, service.businessHandler())
	return service, nil
}

// Window is what a window instance opens with: the account's view preferences
// and the volumes it may actually open (FILE-C-1, DASH-C-27).
type Window struct {
	// View is the browser view, list or grid.
	View string `json:"view"`
	// InitialPath is the path the window opens at.
	InitialPath string `json:"initialPath"`
	// Volumes are the volumes this account owns, each with its projection state.
	Volumes []ListedVolume `json:"volumes"`
	// Problems lists non-fatal reads that fell back to a default.
	Problems []string `json:"problems,omitempty"`
}

// Handler serves the data plane. The paths stay outside /api/v1 because file
// access is not a control-plane resource API (NG10).
func (s *Service) Handler() http.Handler {
	return PublicHandler{public: s.splitter, status: s.splitter.StatusHandler()}
}

func (s *Service) businessHandler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET "+product.HealthPath, s.handleHealth)
	mux.Handle("GET /files/window", s.authorize(http.HandlerFunc(s.handleWindow)))
	mux.Handle("GET /files/volumes/{namespace}/{name}", s.authorize(http.HandlerFunc(s.handleVolume)))
	mux.Handle("GET /files/volumes/{namespace}/{name}/entries", s.authorize(http.HandlerFunc(s.handleListing)))
	mux.Handle("GET /files/volumes/{namespace}/{name}/preview", s.authorize(http.HandlerFunc(s.handlePreview)))
	mux.Handle("POST /files/volumes/{namespace}/{name}/transfers", s.authorize(http.HandlerFunc(s.handleTransferOpen)))
	mux.Handle("GET /files/volumes/{namespace}/{name}/transfers/{transfer}", s.authorize(http.HandlerFunc(s.handleTransferProgress)))
	mux.Handle("PUT /files/volumes/{namespace}/{name}/transfers/{transfer}/content", s.authorize(http.HandlerFunc(s.handleTransferContent)))
	mux.Handle("DELETE /files/volumes/{namespace}/{name}/transfers/{transfer}", s.authorize(http.HandlerFunc(s.handleTransferCancel)))
	mux.Handle("GET /files/volumes/{namespace}/{name}/download", s.authorize(http.HandlerFunc(s.handleDownload)))
	mux.Handle("POST /files/volumes/{namespace}/{name}/rename", s.authorize(http.HandlerFunc(s.handleRename)))
	mux.Handle("POST /files/volumes/{namespace}/{name}/copy", s.authorize(http.HandlerFunc(s.handleCopy)))
	mux.Handle("POST /files/volumes/{namespace}/{name}/move", s.authorize(http.HandlerFunc(s.handleMove)))
	mux.Handle("POST /files/volumes/{namespace}/{name}/delete", s.authorize(http.HandlerFunc(s.handleDelete)))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !validRequestPath(r) {
			writeFailure(w, http.StatusBadRequest, CodePathInvalid, "请求路径不合法")
			return
		}
		if r.Method == http.MethodOptions {
			if r.URL.Path == product.HealthPath || len(r.URL.Path) >= 7 && r.URL.Path[:7] == "/files/" {
				s.servePreflight(w, r)
				return
			}
		}
		mux.ServeHTTP(w, r)
	})
}

type bindingKey struct{}

// authorize resolves the application token and puts the binding on the request.
// A request without one is refused: the console session cookie is not an
// identity of this service (KOSD-C-75).
func (s *Service) authorize(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !s.allowsOrigin(w, r) {
			return
		}
		value, carried := parseBearer(r.Header.Values("Authorization"))
		if !carried {
			writeFailure(w, http.StatusUnauthorized, CodeUnauthenticated,
				"数据面只接受窗口实例的应用令牌，请重新打开窗口")
			return
		}
		binding, err := s.tokens.Authenticate(r.Context(), value)
		if err != nil {
			if errors.Is(err, ErrTokenInvalid) {
				writeFailure(w, http.StatusUnauthorized, CodeTokenInvalid,
					"应用令牌已失效，请重新打开窗口")
				return
			}
			if errors.Is(err, ErrVerifyUnavailable) {
				writeFailure(w, http.StatusServiceUnavailable, CodeServiceUnavailable,
					"无法确定应用令牌的有效性，请稍后重试")
				return
			}
			s.log.Warn("verify the application token", "error", err)
			writeFailure(w, http.StatusServiceUnavailable, CodeServiceUnavailable,
				"无法确定应用令牌的有效性，请稍后重试")
			return
		}
		if binding.AppID != "" && binding.AppID != product.AppID {
			writeFailure(w, http.StatusForbidden, CodeTokenForeignApp,
				"应用令牌不属于本应用")
			return
		}
		if !binding.ExpiresAt.IsZero() && !s.now().Before(binding.ExpiresAt) {
			writeFailure(w, http.StatusUnauthorized, CodeTokenInvalid,
				"应用令牌已失效，请重新打开窗口")
			return
		}
		ctx := context.WithValue(r.Context(), bindingKey{}, binding)
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

// handleHealth answers the health address the manifest declares (KOSD-C-73).
func (s *Service) handleHealth(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"application": product.AppID,
		"observedAt":  s.now().UTC(),
	})
}

// handleWindow opens one window instance: the declared preferences plus the
// volume list scoped to the token's account.
func (s *Service) handleWindow(w http.ResponseWriter, r *http.Request) {
	binding := bindingOf(r.Context())
	window := Window{View: product.DefaultView, Volumes: []ListedVolume{}}
	values, err := s.accountPreferences(r.Context(), binding.Account)
	if err != nil {
		s.log.Warn("read the file manager preferences", "account", binding.Account, "error", err)
		window.Problems = append(window.Problems, "偏好读取失败，已使用默认视图")
	} else {
		if stored := values[product.PreferenceView]; stored == product.ViewList || stored == product.ViewGrid {
			window.View = stored
		}
		window.InitialPath = values[product.PreferenceInitialPath]
	}
	observed, err := s.volumes.List(r.Context())
	if err != nil {
		s.log.Warn("read the volumes", "account", binding.Account, "error", err)
		writeFailure(w, http.StatusServiceUnavailable, CodeVolumesUnreadable,
			"读取卷失败，请稍后重试")
		return
	}
	now := s.now()
	for _, candidate := range observed {
		if listed, authorized := s.describe(candidate, binding.Account, now); authorized {
			window.Volumes = append(window.Volumes, listed)
		}
	}
	sort.Slice(window.Volumes, func(left, right int) bool {
		if window.Volumes[left].Namespace != window.Volumes[right].Namespace {
			return window.Volumes[left].Namespace < window.Volumes[right].Namespace
		}
		return window.Volumes[left].Name < window.Volumes[right].Name
	})
	writeJSON(w, http.StatusOK, window)
}

// handleVolume answers the state of one volume before any later browse handler
// touches its files. A volume that is not Bound is refused with the reason the
// projection carries (FILE-C-2).
func (s *Service) handleVolume(w http.ResponseWriter, r *http.Request) {
	binding := bindingOf(r.Context())
	namespace, name := r.PathValue("namespace"), r.PathValue("name")
	listed, rejected := s.readVolume(r.Context(), binding, namespace, name)
	if rejected != nil {
		rejected.write(w)
		return
	}
	if !listed.CanBrowse {
		writeBody(w, http.StatusConflict, map[string]any{
			"error":  map[string]any{"code": CodeVolumeUnavailable, "message": listed.Reason},
			"volume": listed,
		})
		return
	}
	writeJSON(w, http.StatusOK, listed)
}

// accountPreferences reads the declared keys; an unwired source answers the
// defaults instead of failing the window.
func (s *Service) accountPreferences(ctx context.Context, account string) (map[string]string, error) {
	if s.preferences == nil {
		return map[string]string{}, nil
	}
	return s.preferences.Preferences(ctx, account)
}

// bindingOf returns the resolved token binding of one request.
func bindingOf(ctx context.Context) Binding {
	binding, _ := ctx.Value(bindingKey{}).(Binding)
	return binding
}

// writeFailure answers one refusal in the envelope the console renders.
func writeFailure(w http.ResponseWriter, status int, code, message string) {
	writeBody(w, status, map[string]any{
		"error": map[string]any{"code": code, "message": message},
	})
}

// writeJSON answers one success.
func writeJSON(w http.ResponseWriter, status int, body any) {
	writeBody(w, status, body)
}

// writeBody writes one encoded answer.
func writeBody(w http.ResponseWriter, status int, body any) {
	encoded, err := json.Marshal(body)
	if err != nil {
		http.Error(w, "encode the answer", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_, _ = w.Write(append(encoded, '\n'))
}
