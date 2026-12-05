---
title: lo proxy
description: "Work with the proxy that serves public URLs."
sidebar:
  label: proxy
---

<!-- Generated from lo's commands by `make docs-cli`. Change the command, not this file. -->

Work with the proxy that serves public URLs.

## Usage

```sh
lo proxy
```

## Commands

| Command | Description |
| --- | --- |
| [lo proxy dns](/localspace/reference/cli/lo-proxy-dns/) | Show if names in the domains reach this machine, and how to set that up. |
| [lo proxy restart](/localspace/reference/cli/lo-proxy-restart/) | Remove the containers of the proxy and the DNS server, and start them again on the same ports. |
| [lo proxy root](/localspace/reference/cli/lo-proxy-root/) | Route the global domain itself to the selected exposed service. |
| [lo proxy trust](/localspace/reference/cli/lo-proxy-trust/) | Trust the local CA of the proxy on this machine one time, for HTTPS URLs, with sudo and a password prompt. |

## See also

- [lo](/localspace/reference/cli/lo/)
