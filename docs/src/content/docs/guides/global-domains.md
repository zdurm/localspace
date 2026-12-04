---
title: Use a domain across worktrees
description: Generate service addresses from a global DNS suffix and select the workspace that owns the root address.
---

## Set the global domain

Set the domain in the dashboard's public URL settings or in `config.yaml`:

```yaml
proxy:
  domain: dev.example.com
  host: "{service}.{workspace}"
  https: true
```

Run `lo proxy dns setup` once for the new domain. Localspace resolves the root and all names below it. No service-specific hosts entries are required.

A service `api` in workspace `backend--feature-a` gets `https://api.backend--feature-a.dev.example.com:7443` with the default HTTPS port. Port 443 is omitted.

## Select the workspace for a fixed sign-in address

Select an exposed service to receive requests for the domain itself:

```sh
lo proxy root frontend--feature-a web
```

The selected service also keeps its generated address. Other workspaces retain their separate addresses. Switching the root releases the previous workspace's root route, even when it recorded that URL at startup.

The dashboard exposes the same selection under public URL settings. Restart affected services after a change if their callback URLs must change. Selecting a stopped workspace does not start it.

```sh
lo proxy root --clear
```

This removes the root route. Generated workspace addresses remain available.

## Connect sibling groups in one branch

Give each group template a `group` name. Use the group name for the base workspace and `<group>--<branch>` for each parallel workspace.

A UI template can refer to the API workspace in the same branch:

```yaml
group: frontend
imports:
  api:
    workspace: "backend{scope}"
    service: api
    auto_start: true
```

For workspace `frontend--feature-a`, `{scope}` becomes `--feature-a`. The target is `backend--feature-a`. For base workspace `frontend`, the target is `backend`.

Create the sibling workspaces before starting their consumers. Missing mandatory siblings cause an error. Localspace does not select the base workspace instead. An optional import can define an explicit HTTP or HTTPS `fallback`.

A repository's `.localspace.yaml` can also declare `group`. Running `lo up` inside a Git worktree then registers `<group>--<branch>`. Slashes in the branch name become dashes. Each group keeps its existing resource isolation rules.

Public references such as `${api.public_url}` and `${api.websocket_url}` can resolve a registered sibling before it starts. Internal references require a running target or an explicit fallback. A mandatory import starts its target and local dependencies. Localspace protects them while another running workspace requires them.
