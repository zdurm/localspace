// Package ui is the web dashboard: its static files, embedded in the binary, and the HTTP API they call, thin
// handlers over contract.Core that return the same JSON the CLI prints. `lo ui serve`
// runs it on loopback; `lo ui` opens it.
package ui

import (
	"crypto/subtle"
	"encoding/json/v2"
	"io/fs"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/sanlilab/localspace/internal/contract"
)

const (
	sessionCookie = "lo_session"
	apiPrefix     = "/api/"
	maxBody       = 1 << 20
)

// Options configure the dashboard's handler.
type Options struct {
	Core contract.Core
	// Plugins lists and installs plugins.
	Plugins contract.Plugins
	// MCP is lo's MCP server, which the settings show how to register.
	MCP contract.MCP
	// Port is where the server listens on 127.0.0.1; the Host and Origin checks expect it.
	Port int
	// Hosts adds explicit authorities accepted for LAN access.
	Hosts []string
	// Token is the per-install secret that opens a session.
	Token string
	// Dist holds the built frontend: index.html and its assets.
	Dist fs.FS
}

// NewHandler returns the dashboard's HTTP handler: the API under /api/ and the frontend everywhere else.
func NewHandler(o Options) http.Handler {
	mux := http.NewServeMux()
	a := &api{core: o.Core, plugins: o.Plugins, mcp: o.MCP, sampler: newSampler(o.Core)}

	mux.HandleFunc("POST /api/session", func(w http.ResponseWriter, r *http.Request) { session(w, r, o.Token) })
	mux.HandleFunc("GET /api/health", func(w http.ResponseWriter, _ *http.Request) { writeJSON(w, health{OK: true}) })
	a.routes(mux)
	mux.Handle("/", frontend(o.Dist, a, o.Token))

	return guard(o, mux)
}

type health struct {
	OK bool `json:"ok"`
}

// guard refuses requests that are not the dashboard's own: a Host other than the server's address (DNS
// rebinding), an API call without the session cookie, and a state change sent from another origin.
func guard(o Options, next http.Handler) http.Handler {
	port := strconv.Itoa(o.Port)
	hosts := append([]string{"127.0.0.1:" + port, "localhost:" + port}, o.Hosts...)

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !slices.Contains(hosts, r.Host) {
			writeError(w, contract.Errorf(contract.Invalid, "host %s is not this dashboard", r.Host),
				http.StatusForbidden)

			return
		}

		if origin := r.Header.Get("Origin"); origin != "" && r.Method != http.MethodGet &&
			r.Method != http.MethodHead && !slices.Contains(hosts, strings.TrimPrefix(origin, "http://")) {
			writeError(w, contract.Errorf(contract.Invalid, "requests from %s are refused", origin),
				http.StatusForbidden)

			return
		}

		public := r.URL.Path == "/api/session" || r.URL.Path == "/api/health"
		if strings.HasPrefix(r.URL.Path, apiPrefix) && !public && !validSession(r, o.Token) {
			writeError(w, contract.Errorf(contract.Invalid, "open the dashboard with lo ui"), http.StatusUnauthorized)

			return
		}

		r.Body = http.MaxBytesReader(w, r.Body, maxBody)
		next.ServeHTTP(w, r)
	})
}

func validSession(r *http.Request, token string) bool {
	c, err := r.Cookie(sessionCookie)

	return err == nil && subtle.ConstantTimeCompare([]byte(c.Value), []byte(token)) == 1
}

type sessionRequest struct {
	Token string `json:"token"`
}

// session turns the token lo ui put in the page's URL into a cookie scripts cannot read.
func session(w http.ResponseWriter, r *http.Request, token string) {
	var req sessionRequest
	if err := json.UnmarshalRead(r.Body, &req); err != nil ||
		subtle.ConstantTimeCompare([]byte(req.Token), []byte(token)) != 1 {
		writeError(w, contract.Errorf(contract.Invalid, "wrong token; open the dashboard with lo ui"),
			http.StatusUnauthorized)

		return
	}

	// Plain HTTP on loopback, so not Secure; HttpOnly and SameSite=Strict keep it from scripts and other sites.
	http.SetCookie(w, &http.Cookie{ //nolint:gosec // G124: see above.
		Name: sessionCookie, Value: token, Path: "/", HttpOnly: true, SameSite: http.SameSiteStrictMode,
	})
	writeJSON(w, health{OK: true})
}

const notBuilt = `<!doctype html><meta charset="utf-8"><title>localspace</title>
<p>This lo was built without the dashboard. Build it with <code>make build</code>, which needs Node and pnpm.</p>`

// frontend serves the built single-page app: files that exist, and index.html for every other path so that the
// app's own routes load. With a session, index.html carries the page's data (preload).
func frontend(dist fs.FS, a *api, token string) http.Handler {
	files := http.FileServerFS(dist)

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, err := fs.Stat(dist, "index.html"); err != nil {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = w.Write([]byte(notBuilt))

			return
		}

		name := strings.TrimPrefix(r.URL.Path, "/")
		if name != "" {
			if _, err := fs.Stat(dist, name); err == nil {
				if strings.HasPrefix(name, "assets/") {
					w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
				}

				files.ServeHTTP(w, r)

				return
			}
		}

		w.Header().Set("Cache-Control", "no-cache")

		// Without a session the API refuses these reads too; the page signs in, then loads them itself.
		if !validSession(r, token) {
			http.ServeFileFS(w, r, dist, "index.html")

			return
		}

		page, err := fs.ReadFile(dist, "index.html")
		if err == nil {
			page, err = withPreload(page, a.preload(r.Context(), r.URL.Path))
		}

		if err != nil {
			writeError(w, err, http.StatusInternalServerError)

			return
		}

		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write(page)
	})
}

// writeJSON writes v with encoding/json/v2, so empty slices and maps are [] and {}, never null.
func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.MarshalWrite(w, v)
}

type errorBody struct {
	Error *contract.Error `json:"error"`
}

// statusOf maps an error's code to its HTTP status.
func statusOf(err error) int {
	switch asContractError(err).Code {
	case contract.Invalid:
		return http.StatusBadRequest
	case contract.NotFound:
		return http.StatusNotFound
	case contract.Conflict:
		return http.StatusConflict
	case contract.Unavailable:
		return http.StatusServiceUnavailable
	default:
		return http.StatusInternalServerError
	}
}

// writeError writes {"error": {"code", "message"}}, the body the CLI prints with --json.
func writeError(w http.ResponseWriter, err error, status int) {
	e := asContractError(err)

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.MarshalWrite(w, errorBody{Error: e})
}
