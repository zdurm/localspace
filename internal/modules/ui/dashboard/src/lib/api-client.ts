// The dashboard's API: thin calls to `lo ui serve`, which answers with the JSON the CLI prints with --json.
import type * as c from "@/types/api"
import { decode } from "@/lib/decode"

/** ApiError is a refused request: the server's error code and message, as the CLI shows them. */
export class ApiError extends Error {
  readonly status: number
  readonly code: string

  constructor(status: number, code: string, message: string) {
    super(message)
    this.name = "ApiError"
    this.status = status
    this.code = code
  }

  /** conflict is a refusal that force overrides, such as unsaved work. */
  get conflict(): boolean {
    return this.status === 409
  }
}

async function request<T>(method: string, path: string, body?: unknown): Promise<T> {
  const res = await fetch(path, {
    method,
    headers: body === undefined ? undefined : { "Content-Type": "application/json" },
    body: body === undefined ? undefined : JSON.stringify(body),
  })

  if (!res.ok) {
    let parsed: { error?: c.Error } | null = null
    try {
      parsed = decode(await res.text())
    } catch {
      // Not the API's error body, such as a page from something else on the port; the status text says enough.
    }
    throw new ApiError(res.status, parsed?.error?.code ?? "", parsed?.error?.message ?? res.statusText)
  }

  return decode<T>(await res.text())
}

const enc = encodeURIComponent
const ws = (name: string) => `/api/workspaces/${enc(name)}`

export const api = {
  connections: (workspace: string) =>
    request<c.ConnectionState[]>("GET", `/api/connections?workspace=${enc(workspace)}`),
  setConnectionMode: (change: c.ConnectionModeChange) =>
    request<c.ConnectionChangeResult>("PUT", "/api/connections/mode", change),
  session: (token: string) => request<{ ok: boolean }>("POST", "/api/session", { token }),

  workspaces: () => request<c.Workspace[]>("GET", "/api/workspaces"),
  workspace: (name: string) => request<c.Workspace>("GET", ws(name)),
  create: (r: c.NewRequest) => request<c.Workspace>("POST", "/api/workspaces", r),
  remove: (name: string, force: boolean) => request<c.Removal>("DELETE", `${ws(name)}?force=${String(force)}`),
  /** up starts a workspace; without anyway, a start the machine looks short of memory or disk for is refused. */
  up: (name: string, services: string[] = [], anyway = false) =>
    request<c.UpResult>("POST", `${ws(name)}/up`, { services, anyway }),
  /** need is what starting these services, or the whole workspace, takes on average against what this machine has free. */
  need: (name: string, services: string[] = []) =>
    request<c.StartNeed>(
      "GET",
      `${ws(name)}/need?${new URLSearchParams(services.map((s) => ["service", s])).toString()}`
    ),
  down: (name: string, services: string[] = []) => request<c.Workspace>("POST", `${ws(name)}/down`, { services }),
  set: (name: string, picks: Record<string, string>, force: boolean) =>
    request<c.SetResult>("POST", `${ws(name)}/set`, { picks, force }),
  checkout: (name: string) => request<c.CheckoutResult>("POST", `${ws(name)}/checkout`),
  checkoutPlan: (name: string) => request<c.CheckoutPlan>("GET", `${ws(name)}/checkout`),
  checkouts: () => request<c.HeldPort[]>("GET", "/api/checkouts"),
  releaseCheckout: () => request<c.HeldPort[]>("DELETE", "/api/checkouts"),
  reset: (name: string, resource: string) =>
    request<c.ResourceState>("POST", `${ws(name)}/resources/${enc(resource)}/reset`),
  dataSizes: (name: string) => request<c.DataSize[]>("GET", `${ws(name)}/data-sizes`),
  env: (name: string, service: string, reveal: boolean) =>
    request<c.EnvVar[]>("GET", `${ws(name)}/services/${enc(service)}/env?reveal=${String(reveal)}`),
  editors: (name: string, service: string) =>
    request<c.Editor[]>("GET", `${ws(name)}/services/${enc(service)}/editors`),
  openIn: (name: string, service: string, editor: string) =>
    request<c.OpenedIn>("POST", `${ws(name)}/services/${enc(service)}/open?editor=${enc(editor)}`),
  logsURL: (name: string, units: string[], follow: boolean) => {
    const q = new URLSearchParams(units.map((u) => ["unit", u]))
    q.set("follow", String(follow))

    return `${ws(name)}/logs?${q.toString()}`
  },
  source: (name: string, service: string) =>
    request<c.SourceHistory>("GET", `${ws(name)}/services/${enc(service)}/source`),
  commit: (name: string, service: string, sha: string) =>
    request<c.CommitDetail>("GET", `${ws(name)}/services/${enc(service)}/commits/${enc(sha)}`),
  /** restartSome restarts these services in one down and one up; every unit of the workspace when none are named. */
  restartSome: (name: string, services: string[] = []) =>
    request<c.UpResult>(
      "POST",
      `${ws(name)}/restart?${new URLSearchParams(services.map((s) => ["service", s])).toString()}`
    ),
  runs: (name: string, unit: string) => request<c.LogRun[]>("GET", `${ws(name)}/units/${enc(unit)}/runs`),
  /** runURL is one kept run's log as plain text, to read or save. */
  runURL: (name: string, unit: string, id: string) => `${ws(name)}/units/${enc(unit)}/runs/${enc(id)}`,
  runText: async (name: string, unit: string, id: string) => {
    const res = await fetch(api.runURL(name, unit, id))
    if (!res.ok) {
      throw new ApiError(res.status, "", res.statusText)
    }

    return res.text()
  },
  removeRuns: (name: string, unit: string, id?: string) =>
    request<{ removed: number }>("DELETE", `${ws(name)}/units/${enc(unit)}/runs${id ? `/${enc(id)}` : ""}`),

  shared: () => request<c.SharedInstance[]>("GET", "/api/shared"),
  removeShared: (name: string, force: boolean) =>
    request<c.Removal>("DELETE", `/api/shared/${enc(name)}?force=${String(force)}`),
  graph: () => request<c.Graph>("GET", "/api/graph"),
  settings: () => request<c.Settings>("GET", "/api/settings"),
  saveProxy: (p: c.ProxyConfig) => request<c.Settings>("PUT", "/api/settings/proxy", p),
  setUsage: (u: c.UsageConfig) => request<c.Settings>("PUT", "/api/settings/usage", u),
  restartProxy: () => request<c.ProxyRestart>("POST", "/api/settings/proxy/restart"),
  about: (check: boolean) => request<c.About>("GET", `/api/about${check ? "?check=true" : ""}`),
  plugins: () => request<c.Plugin[]>("GET", "/api/plugins"),
  installPlugin: (r: c.PluginInstall) => request<c.Plugin>("POST", "/api/plugins", r),
  removePlugin: (name: string) => request<c.Plugin>("DELETE", `/api/plugins/${enc(name)}`),
  mcp: () => request<c.MCPInfo>("GET", "/api/mcp"),
  setMCP: (enabled: boolean) => request<c.MCPInfo>("PUT", "/api/mcp", { enabled }),

  templates: () => request<c.TemplateSummary[]>("GET", "/api/templates"),
  validate: (template: string) => request<c.TemplateReport>("GET", `/api/templates/${enc(template)}/validate`),
  branches: (template: string, match: string) =>
    request<c.RepoBranches[]>("GET", `/api/templates/${enc(template)}/branches?match=${enc(match)}`),

  secrets: () => request<string[]>("GET", "/api/secrets"),
  setSecret: (path: string, value: string) =>
    request<{ path: string }>(
      "PUT",
      `/api/secrets/${path
        .split("/")
        .map((p) => enc(p))
        .join("/")}`,
      { value }
    ),
}

/** keys are the query keys; an event invalidates every key under workspaces, shared and graph. */
export const keys = {
  workspaces: ["workspaces"] as const,
  workspace: (name: string) => ["workspaces", name] as const,
  env: (name: string, service: string, reveal: boolean) => ["workspaces", name, "env", service, reveal] as const,
  shared: ["shared"] as const,
  // Not under "workspaces": measuring takes Docker a second or two, so live updates must not refetch it.
  dataSizes: (name: string) => ["data-sizes", name] as const,
  graph: ["graph"] as const,
  // A change of the proxy settings changes every public URL: saving it invalidates workspaces too.
  settings: ["settings"] as const,
  // Asked right before a start and never kept: free memory and disk change by the second.
  need: (name: string, services: string[]) => ["need", name, services] as const,
  about: ["about"] as const,
  templates: ["templates"] as const,
  branches: (template: string, match: string) => ["templates", template, "branches", match] as const,
  source: (name: string, service: string) => ["workspaces", name, "source", service] as const,
  commit: (name: string, service: string, sha: string) => ["workspaces", name, "commit", service, sha] as const,
  runs: (name: string, unit: string) => ["workspaces", name, "runs", unit] as const,
  secrets: ["secrets"] as const,
  // Apps change outside the dashboard, so the list is not under workspaces and no event refreshes it.
  editors: (name: string, service: string) => ["editors", name, service] as const,
  // A plugin installed with the CLI shows when the list is read again, so no event refreshes it.
  plugins: ["plugins"] as const,
  // A plugin's tools join lo mcp's list, so installing or removing one refreshes it.
  mcp: ["mcp"] as const,
  // The ports checkout forwards; a checkout or a release in this dashboard refreshes them.
  checkouts: ["checkouts"] as const,
  checkoutPlan: (name: string) => ["checkout-plan", name] as const,
}
