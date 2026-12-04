package ui_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/sanlilab/localspace/internal/contract"
	"github.com/sanlilab/localspace/internal/modules/ui"
)

// Any web page the user opens can send requests to 127.0.0.1; the API must refuse a foreign Host (DNS rebinding),
// a request without the session, and a state change from another origin, or a page could drive `lo rm`.
func TestAPIRefusesRequestsFromOtherPages(t *testing.T) {
	t.Parallel()

	h := ui.NewHandler(ui.Options{Port: 7090, Token: "secret", Dist: fstest.MapFS{"index.html": {}}})

	cases := []struct {
		name   string
		host   string
		cookie bool
		origin string
		want   int
	}{
		{"foreign host", "evil.example:7090", true, "", http.StatusForbidden},
		{"no session", "127.0.0.1:7090", false, "", http.StatusUnauthorized},
		{"foreign origin", "127.0.0.1:7090", true, "http://localhost:3000", http.StatusForbidden},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			req := httptest.NewRequestWithContext(t.Context(), http.MethodDelete, "/api/workspaces/shop-a",
				strings.NewReader(""))
			req.Host = tc.host

			if tc.cookie {
				req.AddCookie(&http.Cookie{Name: "lo_session", Value: "secret"})
			}

			if tc.origin != "" {
				req.Header.Set("Origin", tc.origin)
			}

			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)

			if rec.Code != tc.want {
				t.Fatalf("got %d, want %d: %s", rec.Code, tc.want, rec.Body)
			}
		})
	}
}

// pageCore holds one workspace whose name could end a script element; only the layout's reads are called.
type pageCore struct {
	eventsCore
}

func (pageCore) List(context.Context) ([]contract.Workspace, error) {
	return []contract.Workspace{{Name: "</script><script>alert(1)</script>"}}, nil
}

func (pageCore) SharedList(context.Context) ([]contract.SharedInstance, error) { return nil, nil }

func (pageCore) Settings(context.Context) (contract.Settings, error) { return contract.Settings{}, nil }

// index.html carries the page's data only for a signed-in browser, or any local page could read the workspaces by
// loading it; and a value in that data must not end its script element, or a workspace name could run a script.
func TestPageCarriesDataOnlyWithASession(t *testing.T) {
	t.Parallel()

	h := ui.NewHandler(ui.Options{
		Core: pageCore{}, Port: 7090, Token: "secret",
		Dist: fstest.MapFS{"index.html": {Data: []byte("<html><head></head><body></body></html>")}},
	})

	get := func(cookie bool) string {
		req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/", nil)
		req.Host = "127.0.0.1:7090"

		if cookie {
			req.AddCookie(&http.Cookie{Name: "lo_session", Value: "secret"})
		}

		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)

		return rec.Body.String()
	}

	if page := get(false); strings.Contains(page, "lo-preload") {
		t.Fatalf("page without a session carries data: %s", page)
	}

	page := get(true)
	if !strings.Contains(page, `\u003c/script\u003e\u003cscript\u003ealert(1)`) {
		t.Fatalf("page lacks its data: %s", page)
	}

	if strings.Count(page, "</script>") != 1 {
		t.Fatalf("a value ends the script element: %s", page)
	}
}

func TestLANAccessKeepsHostOriginAndSessionChecks(t *testing.T) {
	t.Parallel()
	h := ui.NewHandler(ui.Options{Port: 7090, Hosts: []string{"192.168.1.10:7090"}, Token: "secret", Dist: fstest.MapFS{"index.html": {}}})
	for _, tc := range []struct {
		name, host, origin, path string
		want                     int
	}{
		{"LAN health", "192.168.1.10:7090", "", "/api/health", http.StatusOK},
		{"unknown host", "evil.example:7090", "", "/api/health", http.StatusForbidden},
		{"session required", "192.168.1.10:7090", "", "/api/workspaces", http.StatusUnauthorized},
		{"foreign origin", "192.168.1.10:7090", "http://evil.example:7090", "/api/session", http.StatusForbidden},
		{"LAN session", "192.168.1.10:7090", "http://192.168.1.10:7090", "/api/session", http.StatusOK},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, tc.path, strings.NewReader(`{"token":"secret"}`))
			if tc.path == "/api/health" {
				req.Method = http.MethodGet
			}
			req.Host = tc.host
			req.Header.Set("Content-Type", "application/json")
			if tc.origin != "" {
				req.Header.Set("Origin", tc.origin)
			}
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			if rec.Code != tc.want {
				t.Fatalf("got %d, want %d: %s", rec.Code, tc.want, rec.Body)
			}
		})
	}
}
