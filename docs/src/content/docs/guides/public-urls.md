---
title: Public URLs
description: Give a service a public URL, set up the machine for the names and certificates, and change how the URLs look.
---

A public URL is the address that you open in a browser to reach a service of a workspace. Each workspace has separate public URLs, so two workspaces of one template do not collide. This guide tells how to expose a service, set up your machine one time, and change the form of the URLs.

## How a public URL looks

A public URL has this form:

```text
https://<service>.<workspace>.<domain>:<port>
```

For example, the `storefront` service of the workspace `shop-a` has the URL `https://storefront.shop-a.lo:7443`. The default domain is `lo`. The default HTTPS port is `7443`. The default HTTP port is `7080`.

A proxy gives these URLs. The proxy is Caddy in a container. It receives the request, finds the service from the host name, and sends the request to the host port of that service. The proxy has a local certificate authority (CA). The CA signs the HTTPS certificates of the URLs.

```mermaid
flowchart LR
  B[Browser] -->|storefront.shop-a.lo:7443| D[DNS server]
  D -->|127.0.0.1| P[Caddy proxy]
  P --> S[storefront of shop-a]
  P --> T[storefront of shop-b]
```

A service that is not exposed has no public URL. Other services reach it through its internal URL.

## Expose a service

Set `expose: true` on the service in the template. A service that is exposed must also have a `port`.

```yaml title="localspace.yaml"
services:
  storefront:
    repo: storefront
    port: 3000
    expose: true
```

1. Run `lo up <workspace>`.
2. Run `lo open <workspace> <service>`. The browser opens the public URL of the service.

If the workspace has only one exposed service, you can leave out the service name. If it has more than one, `lo open` lists their names.

To give the URL to a different service, use the reference `${<service>.public_url}`. The service must have `expose: true`. See the [references](/localspace/reference/references/) for all the references.

The proxy starts with the first workspace that has a running exposed service. It stays up after that. A workspace that you stop loses its route, and the proxy sends a 404 response for the host name.

## Set up the machine

Your machine must do two things for the default URLs. It must send the names in the domain `.lo` to the DNS server of localspace. It must trust the certificate authority of the proxy. You do this one time with one command.

1. Run `lo setup`.
2. Enter your password when `sudo` prompts for it.

`lo` shows each command before `sudo` runs it. `lo setup` writes a resolver file for the domain. On macOS, the file is `/etc/resolver/<domain>`. On Linux, it is a file for `systemd-resolved`. It also adds the CA of the proxy to the trust store of the system.

If you want only one of the two tasks, use these commands:

| Command              | Task                                                                    |
| -------------------- | ----------------------------------------------------------------------- |
| `lo proxy dns`       | Shows if the names reach this machine, and the command that sets it up. |
| `lo proxy dns setup` | Writes the resolver file only.                                          |
| `lo proxy trust`     | Trusts the CA of the proxy only.                                        |

:::note
The proxy makes its CA when it first serves an HTTPS URL. If the CA is not there, run `lo up` for a workspace with an exposed service. Then run `lo setup` again.
:::

If a browser warns about the certificate, restart the browser. Firefox has a separate trust store and does not use the trust store of the system.

## Restart the proxy

If the proxy does not answer, run `lo proxy restart`. The command removes the container of the proxy and the container of the DNS server. Then it starts them again on the same ports. The CA stays, because it is in a volume.

## Change the form of the URLs

The machine settings in `~/.config/localspace/config.yaml` control the URLs. All keys are optional.

```yaml title="~/.config/localspace/config.yaml"
proxy:
  domain: lo
  https: true
  host: "{service}.{workspace}"
  address: domain
  ip: loopback
  http_port: 7080
  https_port: 7443
  dns_port: 7053
```

| Key                       | Default                 | Meaning                                                                                                                     |
| ------------------------- | ----------------------- | --------------------------------------------------------------------------------------------------------------------------- |
| `domain`                  | `lo`                    | The domain of the host names. It is a DNS suffix, for example `lo` or `dev.example.com`.                                              |
| `https`                   | `true`                  | The scheme of the URLs. A template can set `https: true` or `https: false` to override this value for its workspaces.       |
| `host`                    | `{service}.{workspace}` | The order of the names. The other value is `{workspace}.{service}`.                                                         |
| `address`                 | `domain`                | `domain` gives a host name through the proxy. `ip` gives an IP address and the host port of the service, and uses no proxy. |
| `ip`                      | `loopback`              | For `address: ip` only. `loopback` uses `127.0.0.1`. `lan` uses the address of this machine in your local network.          |
| `http_port`, `https_port` | `7080`, `7443`          | The ports of the proxy.                                                                                                     |
| `dns_port`                | `7053`                  | The port of the DNS server on `127.0.0.1`.                                                                                  |

The three ports must be different. If a port is busy, localspace uses the first free port of its port range and remembers it, so the URLs stay the same.

Use these facts when you select a value:

- With the domain `localhost`, the system resolves the names. The DNS server is not necessary and you do not run `lo setup` for the names.
- With `address: ip`, the URLs use HTTP and the host port of each service. There is no proxy, no DNS server and no CA.
- With `ip: lan`, other computers in your local network can reach the services at the address of this machine.
- A browser treats a domain other than `localhost` as a secure context only through HTTPS. Service workers and `Secure` cookies work only then.

Run `lo settings` to see the settings that are in force, an example URL, and the status of the DNS server. The **Settings** page of the dashboard changes the same settings.

When you change the settings, a service that runs keeps the URL that it started with. The earlier URL continues to work. `lo ls` shows `(restart for new URLs)`. Run `lo restart <workspace>` to give the services their new URLs.

## Related

- [Fixed ports](/localspace/guides/fixed-ports/) bind the ports of the template, such as 3000, to one workspace.
- [Reference of the machine settings](/localspace/reference/config/).
- [`lo setup`](/localspace/reference/cli/lo-setup/), [`lo proxy`](/localspace/reference/cli/lo-proxy/) and [`lo open`](/localspace/reference/cli/lo-open/).
