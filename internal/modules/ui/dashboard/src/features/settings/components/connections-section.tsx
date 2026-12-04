import { useState } from "react"

import { Button } from "@/components/ui/button"
import { Section } from "@/features/settings/components/section"
import { useConnections, useSetConnectionMode, useRestartConnectionConsumer } from "@/features/settings/api/connections"
import { useWorkspaces } from "@/api/workspaces"
import type * as c from "@/types/api"

const modes: c.ConnectionMode[] = ["auto", "local", "remote"]

export function ConnectionsSection() {
  const [workspace, setWorkspace] = useState("")
  const workspaces = useWorkspaces()
  const connections = useConnections(workspace)
  const change = useSetConnectionMode()
  const restart = useRestartConnectionConsumer()
  return (
    <Section
      title="Connections"
      description="Choose local or remote services globally or for one workspace. Selections and profile credentials take effect together when a consumer starts."
    >
      <div className="flex flex-col gap-5">
        <label className="flex flex-col gap-2 text-sm">
          Scope
          <select
            aria-label="Connection scope"
            className="rounded-md border bg-background p-2"
            value={workspace}
            onChange={(event) => {
              setWorkspace(event.target.value)
            }}
          >
            <option value="">Global defaults</option>
            {workspaces.data?.map((item) => (
              <option key={item.name} value={item.name}>
                {item.name}
              </option>
            ))}
          </select>
        </label>
        <p className="text-sm text-muted-foreground">
          Auto uses a running service in the same workspace scope, otherwise its remote profile. Local requires the
          local target. Remote always uses the remote profile. Data services can have an explicit local startup policy.
          These settings apply to local consumers; remote deployments are unchanged.
        </p>
        {connections.isPending && <p className="text-sm">Loading connections…</p>}
        {connections.error && (
          <p role="alert" className="text-sm text-destructive">
            {connections.error.message}
          </p>
        )}
        {restart.error && (
          <p role="alert" className="text-sm text-destructive">
            {restart.error.message}
          </p>
        )}
        {change.error && (
          <p role="alert" className="text-sm text-destructive">
            {change.error.message}
          </p>
        )}
        {connections.data?.length === 0 && (
          <p className="text-sm text-muted-foreground">
            No connections configured. Define connection profiles in config.yaml and reference them from template
            imports.
          </p>
        )}
        {connections.data?.map((connection) => (
          <ConnectionCard
            key={connection.name}
            connection={connection}
            workspace={workspace}
            change={change}
            restart={restart}
          />
        ))}
      </div>
    </Section>
  )
}

function ConnectionCard({
  connection,
  workspace,
  change,
  restart,
}: {
  connection: c.ConnectionState
  workspace: string
  change: ReturnType<typeof useSetConnectionMode>
  restart: ReturnType<typeof useRestartConnectionConsumer>
}) {
  return (
    <div className="flex flex-col gap-3 rounded-lg border p-4">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div>
          <p className="font-medium">{connection.name}</p>
          <p className="text-xs text-muted-foreground">
            {connection.inherited
              ? "Inherited global mode"
              : workspace === ""
                ? "Global default"
                : "Workspace override"}
          </p>
        </div>
        <div className="flex items-center gap-2">
          <select
            aria-label={`Mode for ${connection.name}`}
            className="rounded-md border bg-background p-2 text-sm"
            disabled={change.isPending || restart.isPending}
            value={connection.mode}
            onChange={(event) => {
              const mode = modes.find((item) => item === event.target.value)
              if (mode !== undefined) change.mutate({ name: connection.name, mode, workspace })
            }}
          >
            {modes.map((mode) => (
              <option key={mode} value={mode} disabled={mode === "remote" && !connection.remoteConfigured}>
                {mode}
              </option>
            ))}
          </select>
          {workspace !== "" && !connection.inherited && (
            <Button
              variant="outline"
              size="sm"
              disabled={change.isPending || restart.isPending}
              onClick={() => {
                change.mutate({ name: connection.name, mode: "", workspace })
              }}
            >
              Use global
            </Button>
          )}
        </div>
      </div>
      <p className="text-sm">
        Next start:{" "}
        <span className="font-medium">
          {connection.source}
          {connection.startOnDemand ? " · starts on demand" : ""}
        </span>
        {connection.url !== undefined && <code className="ml-2 text-xs break-all">{connection.url}</code>}
      </p>
      <p className="text-xs text-muted-foreground">
        Local target: {connection.localWorkspace}/{connection.localService}
      </p>
      {connection.problem !== undefined && <p className="text-sm text-destructive">{connection.problem}</p>}
      {connection.consumers.length > 0 && (
        <ul className="flex flex-col gap-1 text-xs text-muted-foreground">
          {connection.consumers.map((consumer) => (
            <li key={`${consumer.workspace}/${consumer.service}`}>
              {consumer.workspace}/{consumer.service}
              {consumer.appliedSource === undefined
                ? consumer.running
                  ? " · running"
                  : " · stopped"
                : ` · running with ${consumer.appliedSource}`}
              {consumer.restart && (
                <Button
                  className="ml-2"
                  variant="outline"
                  size="sm"
                  aria-label={`Restart ${consumer.workspace}/${consumer.service}`}
                  disabled={change.isPending || restart.isPending || connection.source === "unavailable"}
                  onClick={() => {
                    restart.mutate(consumer)
                  }}
                >
                  Restart required
                </Button>
              )}
            </li>
          ))}
        </ul>
      )}
    </div>
  )
}
