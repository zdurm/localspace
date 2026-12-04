---
title: lo connections
description: "Inspect and select local or remote service profiles for the next start."
sidebar:
  label: connections
---

<!-- Generated from lo's commands by `make docs-cli`. Change the command, not this file. -->

Inspect and select local or remote service profiles for the next start.

## Usage

```sh
lo connections [flags]
```

## Options

| Option | Description |
| --- | --- |
| `--workspace string` | Inspect a workspace's scoped connections and mode overrides. |

## Commands

| Command | Description |
| --- | --- |
| [lo connections reset](/localspace/reference/cli/lo-connections-reset/) | Remove a workspace override and inherit the global connection mode. |
| [lo connections set](/localspace/reference/cli/lo-connections-set/) | Persist a connection mode and report running consumers that need restart. |

## See also

- [lo](/localspace/reference/cli/lo/)
