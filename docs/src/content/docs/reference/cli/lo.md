---
title: lo
description: "Isolated local environments for systems that span many repositories."
sidebar:
  label: Overview
  order: 0
---

<!-- Generated from lo's commands by `make docs-cli`. Change the command, not this file. -->

Isolated local environments for systems that span many repositories.

## Usage

```sh
lo
```

## Options of all commands

| Option | Description |
| --- | --- |
| `--json` | Print results, and errors, as JSON. |

## Commands

| Command | Description |
| --- | --- |
| [lo about](/localspace/reference/cli/lo-about/) | Show the version of this localspace and where it keeps things, and look for a newer release with --check. |
| [lo checkout](/localspace/reference/cli/lo-checkout/) | Forward the ports of the template (3000, 5432, ...) to this workspace, or stop forwarding them. |
| [lo commit](/localspace/reference/cli/lo-commit/) | Show one commit of a service's source: its message, the files it changed and its patch. |
| [lo commits](/localspace/reference/cli/lo-commits/) | Show where a service's code comes from, work not saved elsewhere, and its latest commits. |
| [lo connections](/localspace/reference/cli/lo-connections/) | Inspect and select local or remote service profiles for the next start. |
| [lo db](/localspace/reference/cli/lo-db/) | Work with a workspace's resources. |
| [lo doctor](/localspace/reference/cli/lo-doctor/) | Run the checks of all modules. |
| [lo down](/localspace/reference/cli/lo-down/) | Stop the processes and containers of a workspace, and keep its worktrees, data and ports. |
| [lo edit](/localspace/reference/cli/lo-edit/) | Open a service's directory in an editor, IDE, file manager or terminal (lo editors lists them). |
| [lo editors](/localspace/reference/cli/lo-editors/) | List the apps on this machine in which lo edit can open the directory of a service. |
| [lo env](/localspace/reference/cli/lo-env/) | Print the resolved env of a service and mask the secrets. |
| [lo exec](/localspace/reference/cli/lo-exec/) | Run a command in the directory of a service with its env, or in its container. |
| [lo graph](/localspace/reference/cli/lo-graph/) | Show each workspace and shared instance with the references of its services. |
| [lo init](/localspace/reference/cli/lo-init/) | Draft a template from the git repositories in the current directory and below it (experimental). |
| [lo logs](/localspace/reference/cli/lo-logs/) | Print the logs of a workspace's services and resources. |
| [lo ls](/localspace/reference/cli/lo-ls/) | List workspaces. |
| [lo mcp](/localspace/reference/cli/lo-mcp/) | Serve lo's tools to a coding agent over MCP on stdin and stdout. |
| [lo module](/localspace/reference/cli/lo-module/) | Inspect the modules built into lo. |
| [lo new](/localspace/reference/cli/lo-new/) | Resolve a workspace's sources and resources and record it. |
| [lo open](/localspace/reference/cli/lo-open/) | Open a service's public URL in the browser. |
| [lo plugin](/localspace/reference/cli/lo-plugin/) | List, install and remove plugins. |
| [lo proxy](/localspace/reference/cli/lo-proxy/) | Work with the proxy that serves public URLs. |
| [lo restart](/localspace/reference/cli/lo-restart/) | Stop and start the units of a workspace, or only the named services, and make new containers. |
| [lo rm](/localspace/reference/cli/lo-rm/) | Stop a workspace, drop its resources, remove its owned worktrees and forget it. |
| [lo runs](/localspace/reference/cli/lo-runs/) | List the logs of the earlier runs of a unit, print one, or delete them with --rm. |
| [lo secret](/localspace/reference/cli/lo-secret/) | Store the values behind ${secret:...} references. |
| [lo set](/localspace/reference/cli/lo-set/) | Switch the sources of a workspace's repos and keep the data. |
| [lo settings](/localspace/reference/cli/lo-settings/) | Show the machine settings that the dashboard's settings page edits: how public URLs are named, and the DNS that they must have. |
| [lo setup](/localspace/reference/cli/lo-setup/) | Set up this machine one time for names in the domain and HTTPS certificates, with sudo and a password prompt. |
| [lo shared](/localspace/reference/cli/lo-shared/) | Work with service instances that some workspaces share. |
| [lo skill](/localspace/reference/cli/lo-skill/) | Print the guide coding agents follow to use localspace. |
| [lo stats](/localspace/reference/cli/lo-stats/) | Show the CPU and memory that each running service and resource uses, or those of one workspace. |
| [lo template](/localspace/reference/cli/lo-template/) | Work with templates. |
| [lo ui](/localspace/reference/cli/lo-ui/) | Open the web dashboard, and start lo ui serve if it is not running. |
| [lo up](/localspace/reference/cli/lo-up/) | Get the sources, set up the resources and start the services until they are ready. |
| [lo version](/localspace/reference/cli/lo-version/) | Print the version of lo. |
