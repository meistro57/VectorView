package main

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestCollectionPathEscapesInjection(t *testing.T) {
	got := collectionPath("mem/points/delete?wait=true#", "/points/scroll")
	if strings.ContainsAny(strings.TrimPrefix(got, "/collections/"), "?#") {
		t.Fatalf("collectionPath left URL syntax unescaped: %q", got)
	}
	if !strings.HasSuffix(got, "/points/scroll") {
		t.Fatalf("collectionPath lost its suffix: %q", got)
	}
	if got := collectionPath("frontpocket_memory", ""); got != "/collections/frontpocket_memory" {
		t.Fatalf("plain name changed: %q", got)
	}
}

func TestValidateCollectionName(t *testing.T) {
	for _, ok := range []string{"meta_reflections", "mb-chunks", "fp.reflections", "Discord Logs 2026"} {
		if err := validateCollectionName(ok); err != nil {
			t.Errorf("validateCollectionName(%q) = %v, want nil", ok, err)
		}
	}
	for _, bad := range []string{"", "a/b", "a?b", "a#b", "a%2Fb", "a\\b", "a\nb", strings.Repeat("x", 256)} {
		if err := validateCollectionName(bad); !errors.Is(err, errInvalidCollection) {
			t.Errorf("validateCollectionName(%q) = %v, want errInvalidCollection", bad, err)
		}
	}
}

// recordingQdrant fails the test if any request reaches it.
func recordingQdrant(t *testing.T) (*httptest.Server, func() []string) {
	t.Helper()
	var mu sync.Mutex
	var seen []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		seen = append(seen, r.Method+" "+r.URL.RequestURI())
		mu.Unlock()
		http.NotFound(w, r)
	}))
	t.Cleanup(srv.Close)
	return srv, func() []string {
		mu.Lock()
		defer mu.Unlock()
		return append([]string(nil), seen...)
	}
}

func TestHandlersRejectInjectedCollectionNames(t *testing.T) {
	qdrant, seen := recordingQdrant(t)
	app := &server{
		q:                 newQdrant(qdrant.URL, ""),
		projections:       newProjectionGuard(1, time.Second),
		flights:           newProjectionFlights(),
		defaultCollection: "meta_bridge",
		maxPoints:         10,
		qdrantURL:         qdrant.URL,
		python:            pythonBin(),
		hub:               newStreamHub(nil),
	}
	mux := app.routes()

	evil := "mem%2Fpoints%2Fdelete%3Fwait%3Dtrue%23"
	paths := []string{
		"/api/search?q=&collection=" + evil,
		"/api/points?collection=" + evil,
		"/api/semantic-search?q=x&collection=meta_bridge&target_collection=" + evil,
		"/api/collections/" + evil + "/points/p1",
		"/api/collections/" + evil + "/points/p1/similar",
		"/api/collections/" + evil + "/points/p1/similar-radius",
	}
	for _, p := range paths {
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, p, nil))
		if rec.Code != http.StatusBadRequest {
			t.Errorf("GET %s = %d, want 400 (body=%s)", p, rec.Code, rec.Body.String())
		}
	}
	if got := seen(); len(got) != 0 {
		t.Fatalf("injected collection names reached Qdrant: %v", got)
	}
}

func TestCORSMiddleware(t *testing.T) {
	inner := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusOK) })
	// Auth sits inside CORS in production; preflights must not need a token.
	handler := corsMiddleware(newOriginPolicy([]string{"https://allowed.example/"}), newAuthMiddleware("secret", inner))

	type tc struct {
		name, method, origin, fetchSite string
		token                           bool
		want                            int
		wantACAO                        string
	}
	cases := []tc{
		{name: "same origin UI", method: "GET", origin: "http://vv.local:7433", token: true, want: 200},
		{name: "no origin (curl/agent)", method: "GET", token: true, want: 200},
		{name: "foreign site blocked", method: "GET", origin: "https://evil.example", token: true, want: 403},
		{name: "cross-site subresource blocked", method: "GET", fetchSite: "cross-site", token: true, want: 403},
		{name: "listed origin allowed", method: "GET", origin: "https://allowed.example", token: true, want: 200, wantACAO: "https://allowed.example"},
		{name: "listed preflight skips auth", method: "OPTIONS", origin: "https://allowed.example", want: 204, wantACAO: "https://allowed.example"},
		{name: "foreign preflight blocked", method: "OPTIONS", origin: "https://evil.example", want: 403},
	}
	for _, c := range cases {
		req := httptest.NewRequest(c.method, "http://vv.local:7433/api/collections", nil)
		if c.origin != "" {
			req.Header.Set("Origin", c.origin)
		}
		if c.fetchSite != "" {
			req.Header.Set("Sec-Fetch-Site", c.fetchSite)
		}
		if c.token {
			req.Header.Set("Authorization", "Bearer secret")
		}
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != c.want {
			t.Errorf("%s: status = %d, want %d", c.name, rec.Code, c.want)
		}
		if got := rec.Header().Get("Access-Control-Allow-Origin"); got != c.wantACAO {
			t.Errorf("%s: ACAO = %q, want %q", c.name, got, c.wantACAO)
		}
	}
}

func TestCORSWildcardRestoresOpenAccess(t *testing.T) {
	handler := corsMiddleware(newOriginPolicy([]string{"*"}), http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	req := httptest.NewRequest(http.MethodGet, "http://vv.local/api/points", nil)
	req.Header.Set("Origin", "https://anything.example")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || rec.Header().Get("Access-Control-Allow-Origin") != "https://anything.example" {
		t.Fatalf("wildcard policy: status=%d ACAO=%q", rec.Code, rec.Header().Get("Access-Control-Allow-Origin"))
	}
}

func TestStaticFilesIgnoreOriginPolicy(t *testing.T) {
	handler := corsMiddleware(newOriginPolicy(nil), http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	req := httptest.NewRequest(http.MethodGet, "http://vv.local/index.html", nil)
	req.Header.Set("Origin", "https://evil.example")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("static path status = %d, want 200", rec.Code)
	}
}

func TestWebsocketCheckOrigin(t *testing.T) {
	p := newOriginPolicy(nil)
	same := httptest.NewRequest(http.MethodGet, "http://vv.local:7433/api/ws", nil)
	same.Header.Set("Origin", "http://vv.local:7433")
	if !p.websocketCheckOrigin(same) {
		t.Error("same-origin websocket rejected")
	}
	foreign := httptest.NewRequest(http.MethodGet, "http://vv.local:7433/api/ws", nil)
	foreign.Header.Set("Origin", "https://evil.example")
	if p.websocketCheckOrigin(foreign) {
		t.Error("foreign websocket accepted")
	}
}

func TestCheckBindSafety(t *testing.T) {
	cases := []struct {
		host, token string
		allowOpen   bool
		wantErr     bool
	}{
		{"127.0.0.1", "", false, false},
		{"localhost", "", false, false},
		{"::1", "", false, false},
		{"", "", false, true},
		{"0.0.0.0", "", false, true},
		{"192.168.1.20", "", false, true},
		{"0.0.0.0", "secret", false, false},
		{"0.0.0.0", "", true, false},
	}
	for _, c := range cases {
		err := checkBindSafety(c.host, c.token, c.allowOpen)
		if (err != nil) != c.wantErr {
			t.Errorf("checkBindSafety(%q, token=%t, open=%t) = %v, wantErr %t", c.host, c.token != "", c.allowOpen, err, c.wantErr)
		}
	}
}

// The projection workers must gate on the guard they are given (the server's
// configured guard), not a hidden package global.
func TestProjectionWorkersUseGivenGuard(t *testing.T) {
	guard := newProjectionGuard(1, 30*time.Millisecond)
	if err := guard.acquire(context.Background()); err != nil {
		t.Fatalf("prime guard: %v", err)
	}
	defer guard.release()

	_, err := runProjectionOnPoints(context.Background(), guard, "python3-should-not-run", nil, "pca", "")
	if !errors.Is(err, errProjectionBusy) {
		t.Fatalf("runProjectionOnPoints with a full guard = %v, want errProjectionBusy", err)
	}
	_, err = runGPUPCA(context.Background(), guard, "python3-should-not-run", func(string, loadProgress) {}, "c", 10, "http://unused", "pca", "", "")
	if !errors.Is(err, errProjectionBusy) {
		t.Fatalf("runGPUPCA with a full guard = %v, want errProjectionBusy", err)
	}
	if guard.inUse() != 1 {
		t.Fatalf("guard inUse = %d, want 1", guard.inUse())
	}
}
