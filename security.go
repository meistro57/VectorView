package main

import (
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strings"
	"unicode"

	"github.com/gorilla/websocket"
)

// ── Collection names ──────────────────────────────────────────────────────────

// collectionPath builds a Qdrant REST path for a collection. The name is always
// path-escaped, so characters like "/", "?" and "#" can never redirect a request
// to a different Qdrant endpoint (e.g. turning a scroll into points/delete).
func collectionPath(name, suffix string) string {
	return "/collections/" + url.PathEscape(name) + suffix
}

var errInvalidCollection = errors.New("invalid collection name")

// validateCollectionName rejects names that are empty, absurdly long, or carry
// characters Qdrant never allows in a collection name. collectionPath escapes
// regardless; this exists so callers get a clear 400 instead of a confusing 404.
func validateCollectionName(name string) error {
	if name == "" {
		return fmt.Errorf("%w: empty", errInvalidCollection)
	}
	if len(name) > 255 {
		return fmt.Errorf("%w: longer than 255 bytes", errInvalidCollection)
	}
	for _, r := range name {
		if unicode.IsControl(r) {
			return fmt.Errorf("%w: contains a control character", errInvalidCollection)
		}
		if strings.ContainsRune(`/\?#%<>:"|*`, r) {
			return fmt.Errorf("%w: contains %q", errInvalidCollection, r)
		}
	}
	return nil
}

// requireCollection validates a collection name and writes a 400 when it is bad.
// It returns false when the handler should stop.
func requireCollection(w http.ResponseWriter, name string) bool {
	if err := validateCollectionName(name); err != nil {
		writeJSONError(w, http.StatusBadRequest, errCodeBadRequest, err.Error())
		return false
	}
	return true
}

// ── Origin policy (CORS, cross-site blocking, websocket origin) ───────────────

// originPolicy decides which browser origins may call /api/*. Same-origin
// requests (the bundled UI) are always allowed; other origins must be listed in
// VECTORVIEW_CORS_ORIGINS. "*" restores the old allow-everyone behaviour.
type originPolicy struct {
	allowAll bool
	allowed  map[string]bool
}

func newOriginPolicy(origins []string) *originPolicy {
	p := &originPolicy{allowed: map[string]bool{}}
	for _, o := range origins {
		o = strings.TrimRight(strings.ToLower(strings.TrimSpace(o)), "/")
		switch o {
		case "":
			continue
		case "*":
			p.allowAll = true
		default:
			p.allowed[o] = true
		}
	}
	return p
}

// sameOrigin reports whether the Origin header points at the host serving this
// request, i.e. the request came from VectorView's own UI.
func sameOrigin(r *http.Request, origin string) bool {
	u, err := url.Parse(origin)
	if err != nil || u.Host == "" {
		return false
	}
	return strings.EqualFold(u.Host, r.Host)
}

func (p *originPolicy) listed(origin string) bool {
	if p == nil {
		return false
	}
	if p.allowAll {
		return true
	}
	return p.allowed[strings.TrimRight(strings.ToLower(origin), "/")]
}

// allows reports whether a request may proceed under this policy.
func (p *originPolicy) allows(r *http.Request) bool {
	origin := strings.TrimSpace(r.Header.Get("Origin"))
	if origin == "" {
		// No Origin: curl, scripts, other agents, or a same-origin GET. Modern
		// browsers still flag cross-site subresource loads (<img>, <script>)
		// with Sec-Fetch-Site, so honour that when present.
		if r.Header.Get("Sec-Fetch-Site") == "cross-site" {
			return p != nil && p.allowAll
		}
		return true
	}
	return sameOrigin(r, origin) || p.listed(origin)
}

// websocketCheckOrigin is the gorilla CheckOrigin hook for /api/ws.
func (p *originPolicy) websocketCheckOrigin(r *http.Request) bool {
	return p.allows(r)
}

// corsMiddleware enforces the origin policy on /api/* and answers preflights.
// It must wrap the auth middleware so OPTIONS preflights (which never carry a
// token) are answered before auth runs.
func corsMiddleware(p *originPolicy, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.URL.Path, "/api/") {
			next.ServeHTTP(w, r)
			return
		}
		w.Header().Add("Vary", "Origin")
		if !p.allows(r) {
			writeJSONError(w, http.StatusForbidden, errCodeForbidden, "cross-origin request blocked (add the origin to VECTORVIEW_CORS_ORIGINS to allow it)")
			return
		}
		if origin := strings.TrimSpace(r.Header.Get("Origin")); origin != "" && !sameOrigin(r, origin) {
			w.Header().Set("Access-Control-Allow-Origin", origin)
			w.Header().Set("Access-Control-Allow-Methods", "GET, POST, OPTIONS")
			w.Header().Set("Access-Control-Allow-Headers", "Authorization, Content-Type, "+tokenHeaderName)
			w.Header().Set("Access-Control-Max-Age", "600")
		}
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func newWebsocketUpgrader(p *originPolicy) *websocket.Upgrader {
	return &websocket.Upgrader{CheckOrigin: p.websocketCheckOrigin}
}

// ── Bind address ──────────────────────────────────────────────────────────────

// isLoopbackHost reports whether a listen host only accepts local connections.
func isLoopbackHost(host string) bool {
	host = strings.Trim(strings.TrimSpace(host), "[]")
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// checkBindSafety refuses to expose an unauthenticated server beyond loopback
// unless the operator explicitly opts in.
func checkBindSafety(host, token string, allowOpen bool) error {
	if isLoopbackHost(host) || strings.TrimSpace(token) != "" || allowOpen {
		return nil
	}
	shown := host
	if shown == "" {
		shown = "all interfaces"
	}
	return fmt.Errorf("refusing to listen on %s without VECTORVIEW_TOKEN: set a token, bind VECTORVIEW_HOST=127.0.0.1, or set VECTORVIEW_ALLOW_OPEN_BIND=true", shown)
}

// bindState describes the listen host for the startup report.
func bindState(host string) string {
	if isLoopbackHost(host) {
		return "local only"
	}
	return "reachable from the network"
}

// corsState describes the cross-origin policy for the startup report.
func corsState(origins []string) string {
	if len(origins) == 0 {
		return "same-origin only"
	}
	return "same-origin + " + strings.Join(origins, ", ")
}
