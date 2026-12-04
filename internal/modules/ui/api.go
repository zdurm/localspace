package ui

import (
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"time"

	"github.com/sanlilab/localspace/internal/contract"
)

const (
	eventsPoll      = 250 * time.Millisecond
	eventsBatch     = 500
	eventsBacklog   = 50
	heartbeatPeriod = 15 * time.Second
)

// api holds the handlers; each calls the core and writes what it returns.
type api struct {
	core    contract.Core
	plugins contract.Plugins
	mcp     contract.MCP
	sampler *sampler
}

// routes are the workspace routes, then the machine's: shared instances, templates, settings, plugins and MCP.
func (a *api) routes(mux *http.ServeMux) {
	core := a.core
	mux.HandleFunc("GET /api/connections", handle(func(r *http.Request) (any, error) {
		return core.Connections(r.Context(), r.URL.Query().Get("workspace"))
	}))
	mux.HandleFunc("PUT /api/connections/mode", handleBody(func(r *http.Request, change contract.ConnectionModeChange) (any, error) {
		return core.SetConnectionMode(detached(r), change)
	}))

	// Reads use the request's context; what changes state uses detached, so a closed tab stops nothing halfway.
	mux.HandleFunc("GET /api/workspaces", handle(func(r *http.Request) (any, error) { return core.List(r.Context()) }))
	mux.HandleFunc("POST /api/workspaces", handleBody(func(r *http.Request, req contract.NewRequest) (any, error) {
		return core.New(detached(r), req)
	}))
	mux.HandleFunc("GET /api/workspaces/{ws}", handle(func(r *http.Request) (any, error) {
		return core.Get(r.Context(), r.PathValue("ws"))
	}))
	mux.HandleFunc("DELETE /api/workspaces/{ws}", handle(func(r *http.Request) (any, error) {
		return core.Remove(detached(r), r.PathValue("ws"), flag(r, "force"))
	}))
	mux.HandleFunc("POST /api/workspaces/{ws}/up", handleBody(func(r *http.Request, req upRequest) (any, error) {
		return core.Up(detached(r), contract.UpRequest{
			Name: r.PathValue("ws"), Services: req.Services, Env: req.Env, Anyway: req.Anyway,
		})
	}))

	// need is what up would take on average and what the machine has free, for the dialog that asks before a start
	// the machine looks short for.
	mux.HandleFunc("GET /api/workspaces/{ws}/need", handle(func(r *http.Request) (any, error) {
		return core.StartNeed(
			r.Context(),
			contract.UpRequest{Name: r.PathValue("ws"), Services: r.URL.Query()["service"]},
		)
	}))
	mux.HandleFunc("POST /api/workspaces/{ws}/down", handleBody(func(r *http.Request, req downRequest) (any, error) {
		return core.Down(detached(r), r.PathValue("ws"), req.Services)
	}))
	mux.HandleFunc(
		"POST /api/workspaces/{ws}/set",
		handleBody(func(r *http.Request, in contract.SetRequest) (any, error) {
			in.Name = r.PathValue("ws")

			return core.Set(detached(r), in)
		}),
	)
	mux.HandleFunc("POST /api/workspaces/{ws}/checkout", handle(func(r *http.Request) (any, error) {
		return core.Checkout(detached(r), r.PathValue("ws"))
	}))

	// checkoutPlan is what POST would do, for the dialog that confirms it.
	mux.HandleFunc("GET /api/workspaces/{ws}/checkout", handle(func(r *http.Request) (any, error) {
		return core.CheckoutPlan(r.Context(), r.PathValue("ws"))
	}))

	// checkouts are the canonical ports forwarded now; DELETE is `lo checkout --release`.
	mux.HandleFunc(
		"GET /api/checkouts",
		handle(func(r *http.Request) (any, error) { return core.Checkouts(r.Context()) }),
	)
	mux.HandleFunc("DELETE /api/checkouts", handle(func(r *http.Request) (any, error) {
		return core.ReleaseCheckout(detached(r))
	}))
	mux.HandleFunc("POST /api/workspaces/{ws}/resources/{res}/reset", handle(func(r *http.Request) (any, error) {
		return core.DBReset(detached(r), r.PathValue("ws"), r.PathValue("res"))
	}))

	// data-sizes is how much data each resource holds, `lo db size`; slow enough that the page asks for it on its own.
	mux.HandleFunc("GET /api/workspaces/{ws}/data-sizes", handle(func(r *http.Request) (any, error) {
		return core.DataSizes(r.Context(), r.PathValue("ws"))
	}))
	mux.HandleFunc("GET /api/workspaces/{ws}/services/{svc}/env", handle(func(r *http.Request) (any, error) {
		return core.Env(r.Context(), r.PathValue("ws"), r.PathValue("svc"), flag(r, "reveal"))
	}))
	mux.HandleFunc("GET /api/workspaces/{ws}/services/{svc}/source", handle(a.serviceSource))

	// One commit, `lo commit`.
	mux.HandleFunc("GET /api/workspaces/{ws}/services/{svc}/commits/{sha}", handle(func(r *http.Request) (any, error) {
		return core.ServiceCommit(r.Context(), r.PathValue("ws"), r.PathValue("svc"), r.PathValue("sha"))
	}))

	// Restart stops services and starts them again, `lo restart`: those in ?service= (every unit of the workspace
	// when none is named), in one down and one up; their containers are created anew.
	mux.HandleFunc("POST /api/workspaces/{ws}/restart", handle(a.restart))
	mux.HandleFunc("GET /api/workspaces/{ws}/services/{svc}/shell", a.shell)
	mux.HandleFunc("GET /api/workspaces/{ws}/services/{svc}/editors", handle(func(r *http.Request) (any, error) {
		return core.Editors(r.Context(), r.PathValue("ws"), r.PathValue("svc"))
	}))

	// open is `lo edit`: ?editor= names the app, else the suggested IDE opens.
	mux.HandleFunc("POST /api/workspaces/{ws}/services/{svc}/open", handle(func(r *http.Request) (any, error) {
		return core.OpenIn(r.Context(), r.PathValue("ws"), r.PathValue("svc"), r.URL.Query().Get("editor"))
	}))
	mux.HandleFunc("GET /api/workspaces/{ws}/units/{unit}/runs", handle(func(r *http.Request) (any, error) {
		return core.LogRuns(r.Context(), r.PathValue("ws"), r.PathValue("unit"))
	}))
	mux.HandleFunc("GET /api/workspaces/{ws}/units/{unit}/runs/{run}", a.run)
	mux.HandleFunc("DELETE /api/workspaces/{ws}/units/{unit}/runs", handle(a.removeRuns))
	mux.HandleFunc("DELETE /api/workspaces/{ws}/units/{unit}/runs/{run}", handle(a.removeRuns))
	mux.HandleFunc("GET /api/workspaces/{ws}/logs", a.logs)

	a.machineRoutes(mux)
}

func (a *api) machineRoutes(mux *http.ServeMux) {
	core, plugins, mcp := a.core, a.plugins, a.mcp

	mux.HandleFunc(
		"GET /api/shared",
		handle(func(r *http.Request) (any, error) { return core.SharedList(r.Context()) }),
	)
	mux.HandleFunc("DELETE /api/shared/{name}", handle(func(r *http.Request) (any, error) {
		return core.SharedRemove(detached(r), r.PathValue("name"), flag(r, "force"))
	}))
	mux.HandleFunc("GET /api/graph", handle(func(r *http.Request) (any, error) { return core.Graph(r.Context()) }))
	mux.HandleFunc(
		"GET /api/templates",
		handle(func(r *http.Request) (any, error) { return core.Templates(r.Context()) }),
	)
	mux.HandleFunc("GET /api/templates/{t}/validate", handle(func(r *http.Request) (any, error) {
		return core.ValidateTemplate(r.Context(), r.PathValue("t"))
	}))
	mux.HandleFunc("GET /api/templates/{t}/branches", handle(func(r *http.Request) (any, error) {
		return core.TemplateBranches(r.Context(), r.PathValue("t"), r.URL.Query().Get("match"))
	}))
	mux.HandleFunc("GET /api/secrets", handle(func(r *http.Request) (any, error) { return core.Secrets(r.Context()) }))
	mux.HandleFunc("PUT /api/secrets/{path...}", handleBody(func(r *http.Request, req secretRequest) (any, error) {
		path := r.PathValue("path")

		return secretSet{Path: path}, core.SetSecret(r.Context(), path, req.Value)
	}))
	mux.HandleFunc("GET /api/events", a.events)
	mux.HandleFunc("GET /api/usage", a.usage)
	mux.HandleFunc(
		"GET /api/settings",
		handle(func(r *http.Request) (any, error) { return core.Settings(r.Context()) }),
	)
	mux.HandleFunc("PUT /api/settings/proxy", handleBody(func(r *http.Request, req contract.ProxyConfig) (any, error) {
		return core.SetProxy(detached(r), req)
	}))

	// usage says whether what workspaces use is recorded.
	mux.HandleFunc("PUT /api/settings/usage", handleBody(func(r *http.Request, req contract.UsageConfig) (any, error) {
		return core.SetUsage(detached(r), req)
	}))
	mux.HandleFunc("POST /api/settings/proxy/restart", handle(func(r *http.Request) (any, error) {
		return core.RestartProxy(detached(r))
	}))

	// The terminal routes are WebSockets to `lo proxy dns setup`, `lo proxy trust` and `lo setup`.
	mux.HandleFunc("GET /api/settings/dns/setup", a.dnsSetup)
	mux.HandleFunc("GET /api/settings/ca/trust", a.caTrust)
	mux.HandleFunc("GET /api/settings/setup", a.setup)

	// about is the version and paths, and with ?check=true, the newest release.
	mux.HandleFunc("GET /api/about", handle(func(r *http.Request) (any, error) {
		return core.About(r.Context(), r.URL.Query().Get("check") == "true")
	}))

	// Plugins: `lo plugin ls`, `install` (what it provides is usable at once) and `rm` (what it provided stops being).
	mux.HandleFunc("GET /api/plugins", handle(func(r *http.Request) (any, error) { return plugins.List(r.Context()) }))
	mux.HandleFunc("POST /api/plugins", handleBody(func(r *http.Request, req contract.PluginInstall) (any, error) {
		return plugins.Install(detached(r), req)
	}))
	mux.HandleFunc("DELETE /api/plugins/{name}", handle(func(r *http.Request) (any, error) {
		return plugins.Remove(detached(r), r.PathValue("name"))
	}))

	// mcp tells how to register `lo mcp` in an agent's client and which tools it offers; PUT turns it on or off.
	mux.HandleFunc("GET /api/mcp", handle(func(r *http.Request) (any, error) { return mcp.Info(r.Context()) }))
	mux.HandleFunc("PUT /api/mcp", handleBody(func(r *http.Request, req mcpState) (any, error) {
		return mcp.SetEnabled(detached(r), req.Enabled)
	}))
}

// mcpState is what PUT /api/mcp takes.
type mcpState struct {
	Enabled bool `json:"enabled"`
}

// handle adapts fn, which calls the core with what the request names, to a handler that writes what fn returns.
func handle(fn func(r *http.Request) (any, error)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		v, err := fn(r)
		respond(w, v, err)
	}
}

// handleBody is handle for a request whose JSON body is decoded into a Req first; a bad body is refused.
func handleBody[Req any](fn func(r *http.Request, req Req) (any, error)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var req Req
		if err := decode(r, &req); err != nil {
			respond(w, nil, err)

			return
		}

		v, err := fn(r, req)
		respond(w, v, err)
	}
}

// respond writes v, or the error with the status its code maps to.
func respond(w http.ResponseWriter, v any, err error) {
	if err != nil {
		writeError(w, err, statusOf(err))

		return
	}

	writeJSON(w, v)
}

// decode reads a JSON body into v; an empty body leaves v as it is.
func decode(r *http.Request, v any) error {
	b, err := io.ReadAll(r.Body)
	if err == nil && len(b) > 0 {
		err = json.Unmarshal(b, v)
	}

	if err != nil {
		return contract.Errorf(contract.Invalid, "request body: %w", err)
	}

	return nil
}

// detached keeps a state change running when the browser goes away, so closing a tab never stops an up halfway.
func detached(r *http.Request) context.Context {
	return context.WithoutCancel(r.Context())
}

func flag(r *http.Request, name string) bool {
	v, _ := strconv.ParseBool(r.URL.Query().Get(name))

	return v
}

// upRequest is the body of POST .../up.
type upRequest struct {
	Services []string                     `json:"services"`
	Env      map[string]map[string]string `json:"env"`
	// Anyway starts although the machine looks short for it, once the user agreed.
	Anyway bool `json:"anyway"`
}

// downRequest is the body of POST .../down.
type downRequest struct {
	Services []string `json:"services"`
}

// secretRequest is the body of PUT /api/secrets/{path}.
type secretRequest struct {
	Value string `json:"value"`
}

// secretSet is what PUT /api/secrets/{path} returns; never the value.
type secretSet struct {
	Path string `json:"path"`
}

// sse writes server-sent events.
type sse struct {
	w  http.ResponseWriter
	rc *http.ResponseController
}

func startSSE(w http.ResponseWriter) *sse {
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.WriteHeader(http.StatusOK)

	s := &sse{w: w, rc: http.NewResponseController(w)}
	_ = s.rc.Flush()

	return s
}

// send writes one event; id and event are omitted when empty, and an event without a name reaches onmessage.
func (s *sse) send(id, event string, v any) error {
	data, err := json.Marshal(v)
	if err != nil {
		return fmt.Errorf("encode %s: %w", event, err)
	}

	if id != "" {
		if _, err = fmt.Fprintf(s.w, "id: %s\n", id); err != nil {
			return fmt.Errorf("write event: %w", err)
		}
	}

	if event != "" {
		if _, err = fmt.Fprintf(s.w, "event: %s\n", event); err != nil {
			return fmt.Errorf("write event: %w", err)
		}
	}

	if _, err = fmt.Fprintf(s.w, "data: %s\n\n", data); err != nil {
		return fmt.Errorf("write event: %w", err)
	}

	if err = s.rc.Flush(); err != nil {
		return fmt.Errorf("flush event: %w", err)
	}

	return nil
}

func (s *sse) heartbeat() error {
	if _, err := io.WriteString(s.w, ": ping\n\n"); err != nil {
		return fmt.Errorf("write heartbeat: %w", err)
	}

	if err := s.rc.Flush(); err != nil {
		return fmt.Errorf("flush heartbeat: %w", err)
	}

	return nil
}

// logs streams log lines as `line` events, then `end`, or `error` when the core refuses.
func (a *api) logs(w http.ResponseWriter, r *http.Request) {
	s := startSSE(w)

	err := a.core.Logs(r.Context(), r.PathValue("ws"), r.URL.Query()["unit"], flag(r, "follow"),
		func(line contract.LogLine) error { return s.send("", "line", line) })
	if err != nil && r.Context().Err() == nil {
		_ = s.send("", "error", errorBody{Error: asContractError(err)})

		return
	}

	_ = s.send("", "end", struct{}{})
}

func asContractError(err error) *contract.Error {
	if e, ok := errors.AsType[*contract.Error](err); ok {
		return e
	}

	return &contract.Error{Message: err.Error()}
}

// events streams every recorded event as it is written, by any lo process, as unnamed messages whose data carries
// the type: the event's seq is its SSE id, so a reconnecting browser sends Last-Event-ID and misses nothing. A new
// stream starts with the newest events.
func (a *api) events(w http.ResponseWriter, r *http.Request) {
	after := int64(-1)

	for _, v := range []string{r.Header.Get("Last-Event-ID"), r.URL.Query().Get("after")} {
		if n, err := strconv.ParseInt(v, 10, 64); err == nil {
			after = n

			break
		}
	}

	s := startSSE(w)
	poll := time.NewTicker(eventsPoll)
	beat := time.NewTicker(heartbeatPeriod)

	defer poll.Stop()
	defer beat.Stop()

	for {
		limit := eventsBatch
		if after < 0 {
			limit = eventsBacklog
		}

		events, err := a.core.Events(r.Context(), after, limit)
		if err != nil {
			return
		}

		for _, e := range events {
			if err = s.send(strconv.FormatInt(e.Seq, 10), "", e); err != nil {
				return
			}

			after = e.Seq
		}

		if after < 0 {
			after = 0
		}

		select {
		case <-r.Context().Done():
			return
		case <-beat.C:
			if s.heartbeat() != nil {
				return
			}
		case <-poll.C:
		}
	}
}
