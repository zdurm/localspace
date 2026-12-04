---
title: Select local or remote connections
description: Define endpoint and credential profiles once, then select auto, local, or remote for each workspace.
---

## Define a connection

Add a connection to the machine's `config.yaml`:

```yaml
connections:
  services:
    search:
      mode: auto
      local:
        workspace: "search{scope}"
        service: api
        values:
          token: "${secret:connections/search/local/token}"
          collection: local-documents
      remote:
        url: https://search.dev.example.com
        values:
          token: "${secret:connections/search/remote/token}"
          collection: shared-documents
```

Store credentials with `lo secret set`. Use secret references in profile values. Keep credentials out of endpoint URLs.

Reference the connection from a template:

```yaml
imports:
  search: {connection: search}
```

Set the consumer's environment from that alias:

```yaml
env:
  SEARCH_URL: "${search.internal_url}"
  SEARCH_TOKEN: "${search.value.token}"
  SEARCH_COLLECTION: "${search.value.collection}"
```

Environment keys bound to a named connection cannot be replaced with raw `--env` overrides. Change the connection profile or its workspace mode instead.

Localspace selects the endpoint and values from the same profile. Secret references remain masked in `lo env`, including indirect profile references.

A profile value can use `${endpoint.internal_url}` to refer to its own selected endpoint. This lets one connection mode control multiple endpoint roles, such as an API URL and a separate remote application URL.

The local workspace pattern supports `{scope}` for sibling groups and `{workspace}` for the consumer's slug. See [global domains](/localspace/guides/global-domains/).

## Select a mode

```sh
lo connections
lo connections set search remote
lo connections set search auto --workspace frontend--feature-a
lo connections --workspace frontend--feature-a
```

- `auto` uses the running local target in the same scope. Otherwise, it uses the remote profile. It does not start an application target with a remote profile.
- `local` requires the local target. It starts that target only when `local.start: true` is configured.
- `remote` uses the remote profile even when the local target runs. It never starts local dependencies.

Use `local.start: true` for required local data services. A local dependency remains protected while a running consumer requires it. An explicit request to start a workspace still starts its selected services, regardless of client connection modes.

Remove a workspace override to inherit the global mode:

```sh
lo connections reset search --workspace frontend--feature-a
```

The same controls are under **Settings > Connections**. Select a scope, choose a mode, and restart consumers marked **Restart required**.

## Apply a selection to running consumers

These settings configure local consumers. They do not change remote deployments. Run a consumer locally if it must call a dependency on your Mac.

Connection changes take effect at the consumer's next start. They do not redirect requests or move sessions while the consumer runs.

`lo connections` reports the next selection and counts consumers that need restart. The dashboard shows the applied source for each running consumer. These warnings survive dashboard reloads and CLI invocations.

```sh
lo restart frontend--feature-a --service web
```

Starting or stopping a local target can change the next `auto` selection. Restart the marked consumers to apply it. Rotating a secret behind an unchanged reference also requires a consumer restart.

Localspace does not switch from a missing branch workspace to the base workspace's data. If neither a permitted local target nor a remote profile is available, startup fails with a connection error. Selecting a remote profile does not verify VPN access, remote health, or credentials.

## Use a WebSocket endpoint

A local WebSocket service can set `local.scheme: ws`. Consumers inside containers then receive a host-reachable WebSocket URL through `${alias.internal_url}`.

`${alias.websocket_url}` returns the public WebSocket URL, including HTTPS-to-WSS conversion. Keep the appropriate API key and secret in that connection's profile values.

## Preserve existing templates

Legacy imports using `workspace`, `service`, `fallback`, and `auto_start` remain supported. A central `connection` reference cannot be combined with those fields. Migrate consumers to named connections to share mode selection and credentials.
