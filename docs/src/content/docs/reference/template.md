---
title: Template file
description: All fields of localspace.yaml and .localspace.yaml, with the type, the default and the meaning of each field.
---

A template is a YAML file that tells localspace which services and resources make up a system. This page lists each field. To learn how to write a template, see the [templates guide](/localspace/guides/templates/).

## Files and modes

localspace reads the template in one of two modes. The mode decides the file name and where each service gets its code.

| File               | Mode          | Location                                                                                                                        | Source of the code                                       |
| ------------------ | ------------- | ------------------------------------------------------------------------------------------------------------------------------- | -------------------------------------------------------- |
| `localspace.yaml`  | Template mode | In a template directory: `<templates directory>/<name>/localspace.yaml`. The name of the directory is the name of the template. | Each service names a repo from `repos`.                  |
| `.localspace.yaml` | Worktree mode | At the root of a git repository.                                                                                                | Each service runs from the worktree that holds the file. |

The machine setting [`templates`](/localspace/reference/config/#templates) lists the directories that hold templates.

localspace reads the file in strict mode:

- An unknown field is a problem.
- A value of the incorrect type is a problem.
- Each problem has the line and the column of the value.

`lo template validate` lists all problems. A template that has a problem does not start. See [`lo template validate`](/localspace/reference/cli/lo-template-validate/).

Relative paths in the file, such as a seed file, start at the directory of the template. In worktree mode they start at the root of the repository. A path that starts with `~/` is in your home directory.

## Top-level fields

| Field       | Type                        | Default                                                                  | Meaning                                                                                              |
| ----------- | --------------------------- | ------------------------------------------------------------------------ | ---------------------------------------------------------------------------------------------------- |
| `defaults`  | mapping                     | none                                                                     | Values that apply to all services. See [defaults](#defaults).                                        |
| `repos`     | mapping of name to path     | none                                                                     | The git repositories of the template. Template mode only. See [repos](#repos).                       |
| `https`     | boolean                     | The machine setting [`proxy.https`](/localspace/reference/config/#proxy) | Set to `true` or `false` to select the scheme of the public URLs of the workspaces of this template. |
| `services`  | mapping of name to service  | none                                                                     | The processes and containers of the system. See [services](#services).                               |
| `resources` | mapping of name to resource | none                                                                     | The stateful dependencies of the system. See [resources](#resources).                                |

An empty file is a problem. A service and a resource must not have the same name, because a reference to it is then ambiguous.

### Names

The key of a service or a resource becomes a host name and a container alias. It must have these properties:

- It has lowercase letters, digits and dashes only.
- It starts and ends with a letter or a digit.
- It has 63 characters or fewer.

### Defaults

| Field          | Type   | Default | Meaning                                                              |
| -------------- | ------ | ------- | -------------------------------------------------------------------- |
| `defaults.ref` | string | none    | The branch or ref that each repo uses when nothing else selects one. |

When no field selects a ref for a repo and `defaults.ref` is empty, the command fails with the code `invalid`. See [errors](/localspace/reference/errors/).

### Repos

`repos` maps the name of a repo to the path of a local git checkout of that repo. The path starts with `/` or `~/`. A service names one of these repos in its `repo` field.

In worktree mode, `repos` must not be present. Each service runs from the worktree that holds `.localspace.yaml`.

## Services

A service is one process or one container. The key in `services` is the name of the service.

A service runs in one of two ways:

- A source service runs code from a repo, or from the worktree in worktree mode. It has no `image` field.
- An image service runs a prebuilt container image. It has the `image` field.

| Field        | Type                             | Default                                                      | Meaning                                                                                                                                |
| ------------ | -------------------------------- | ------------------------------------------------------------ | -------------------------------------------------------------------------------------------------------------------------------------- |
| `image`      | string                           | none                                                         | A prebuilt container image, such as `chrislusf/seaweedfs:4.55`. The service always runs as a container.                                |
| `repo`       | string                           | none                                                         | The name of a repo in `repos`. Necessary for a source service in template mode. Invalid in worktree mode and with `image`.             |
| `dir`        | string                           | The root of the repo                                         | A directory in the repo that holds the code. It must stay in the repository. Invalid with `image`.                                     |
| `run`        | `container` or `process`         | `container` if the source has a Dockerfile, if not `process` | How the service runs. `process` runs on the host. `container` must have a Dockerfile in the source. `process` is invalid with `image`. |
| `command`    | string                           | Found by discovery for a process                             | The command that starts the service. See [command and setup](#command-and-setup).                                                      |
| `setup`      | string                           | none                                                         | A command that runs before each start of the service. Invalid with `image`.                                                            |
| `port`       | integer, 0 to 65535              | `0` (no port)                                                | The port on which the service listens. localspace also gives it to the service in the variable `PORT`.                                 |
| `expose`     | boolean                          | `false`                                                      | Give the service a public URL. The service must have a `port`.                                                                         |
| `env`        | mapping of string to string      | none                                                         | The environment variables of the service. The values can have [references](/localspace/reference/references/).                         |
| `ready`      | string                           | A connection to the `port`                                   | How localspace tells that the service is ready. See [ready](#ready).                                                                   |
| `on_switch`  | `restart`, `rebuild` or `none`   | `restart`                                                    | The action that `lo set` takes to a running service when the code changes. Invalid with `image`.                                       |
| `rebuild_on` | list of strings                  | none                                                         | Paths that make `lo set` rebuild the service when they change. Invalid with `image`.                                                   |
| `shareable`  | boolean                          | `false`                                                      | Let workspaces share one instance of the service.                                                                                      |
| `shared`     | boolean                          | `false`                                                      | Share one instance by default. It implies `shareable`.                                                                                 |
| `mounts`     | mapping of resource name to path | none                                                         | Volumes to mount in the container. The service must run as a container. See [mounts](#mounts).                                         |

### Command and setup

For a process, localspace runs `command` with `sh -c` in the directory of the service. When `command` is empty, discovery reads the code and finds a command for a known framework. If discovery finds none, the start fails with the code `invalid`.

For a container, `command` replaces the command of the image. localspace runs `sh -c <command>`, so the image must have `/bin/sh`.

`setup` runs before each start. For a process, it runs on the host in the directory of the service. For a container, it runs one time in a container of the same image. When discovery finds an install command, such as `composer install`, that command runs first. Then `setup` runs.

The two commands get the environment of the service.

The service reads its port from the variable `PORT`. The value is the port in the container for a container. It is the host port for a process.

### Ready

`ready` has three forms:

| Value                         | How localspace tests the service                                                                                                                                          |
| ----------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Empty                         | It opens a connection to the host port of the service. The service is ready when it answers. A service without a `port` is ready when it starts.                          |
| A string that starts with `/` | It sends an HTTP GET request to that path on the host port. The service is ready when the status code is lower than 400.                                                  |
| Any other string              | It runs the string as a shell command on the host, in the directory of the service and with the environment of the service. The service is ready when the exit code is 0. |

localspace tests again each 250 milliseconds. The service fails when it is not ready after 120 seconds.

### Switch and rebuild rules

`lo set` moves a service to a different branch. It compares the changed files of the previous and the new source.

1. If a changed path matches a `rebuild_on` entry, the service rebuilds. The image build does not use the cache.
2. If not, the action in `on_switch` applies.

An entry of `rebuild_on` is a path pattern, such as `package-lock.json` or `db/*.sql`. An entry that ends with `/` matches each path in that directory. With `on_switch: none`, a running service does not change. See [`lo set`](/localspace/reference/cli/lo-set/).

### Mounts

The key is the name of a resource of the kind `volume`. The value is an absolute path in the container. A key that is not a volume resource is a problem. A relative path is a problem. `mounts` is invalid when `run` is `process`.

### Problems in a service

- A source service in template mode must have a `repo`, and the repo must be in `repos`.
- `expose: true` is invalid without a `port`.
- A reference in `env` must name a service or a resource of the template. The attribute must be one that the service or the resource has. See [references](/localspace/reference/references/).

## Resources

A resource is a stateful dependency, such as a database. localspace makes it for each workspace. The key in `resources` is the name of the resource.

| Field           | Type              | Default                                               | Meaning                                                                                                       |
| --------------- | ----------------- | ----------------------------------------------------- | ------------------------------------------------------------------------------------------------------------- |
| `kind`          | string            | none                                                  | The kind of resource: `postgres`, `mongo`, `redis`, `s3` or `volume`. A plugin can add more kinds. Necessary. |
| `version`       | integer           | `16` for `postgres`, `8` for `mongo`, `7` for `redis` | The major version of the server image. `s3` and `volume` do not use it.                                       |
| `image`         | string            | official image for `version` | PostgreSQL image for instance isolation, such as `pgvector/pgvector:pg16`. The image must match `version` and its data directory. |
| `seed`          | string or mapping | none                                                  | The data to load when the resource is new. See [seed](#seed).                                                 |
| `readonly_role` | boolean           | `false`                                               | Make a read-only role in the database. It gives the attribute `readonly_url`. Only for `postgres`.            |

An unknown `kind` is a problem. The message lists the kinds that are installed.

### Resource kinds

| Kind       | Isolation              | Seed file                   | Attributes for references                                             |
| ---------- | ---------------------- | --------------------------- | --------------------------------------------------------------------- |
| `postgres` | `instance`, `database` | `.sql` or `.sql.gz` dump    | `url`, `readonly_url`, `host`, `port`, `name`                         |
| `mongo`    | `instance`, `database` | none                        | `url`, `host`, `port`, `name`                                         |
| `redis`    | `instance`, `database` | none                        | `url`                                                                 |
| `s3`       | `instance`, `database` | none                        | `url`, `host`, `port`, `bucket`, `region`, `access_key`, `secret_key` |
| `volume`   | `instance`             | `.tar.gz` or `.tgz` archive | `name`                                                                |

The isolation is a choice of the machine. See the setting [`resources`](/localspace/reference/config/#resources). The [resources guide](/localspace/guides/resources/) tells how isolation works.

### Seed

A seed is a file, a command, or the two together. When the two are present, the file loads first.

| Form      | Meaning                                                            |
| --------- | ------------------------------------------------------------------ |
| A string  | The path of a seed file. It is the same as `seed: {file: <path>}`. |
| A mapping | The fields `file`, `run` and `service`. Other keys are a problem.  |

| Field     | Type   | Meaning                                                                                                                                             |
| --------- | ------ | --------------------------------------------------------------------------------------------------------------------------------------------------- |
| `file`    | string | The path of a file that the resource loads. The file must be present.                                                                               |
| `run`     | string | A command that fills the resource. It runs in the directory or the container of `service`, with the environment of that service, after its `setup`. |
| `service` | string | The service that runs `run`. It must reference the resource in its `env` or in its `mounts`.                                                        |

`run` and `service` go together. A `service` without `run` is a problem. A `run` without `service` is a problem. `redis`, `mongo` and `s3` take no seed file, so seed them with `run`.

A seed command runs one time for each new resource. It runs again after `lo db reset`.

## Full example

```yaml title="localspace.yaml"
defaults:
  ref: develop

repos:
  booking-service: ~/code/booking-service
  customer-service: ~/code/customer-service
  frontend: ~/code/frontend

https: true

services:
  booking:
    repo: booking-service
    run: container
    port: 8080
    expose: true
    ready: /health
    env:
      DATABASE_URL: ${booking-db.url}
      CUSTOMER_URL: ${customer.internal_url}
      APP_KEY: ${secret:booking/app_key}
    rebuild_on:
      - Dockerfile
      - go.sum
  customer:
    repo: customer-service
    dir: server
    port: 8080
    shareable: true
    setup: npm ci
    command: npm start
    env:
      DATABASE_URL: ${customer-db.url}
  frontend:
    repo: frontend
    port: 3000
    expose: true
    env:
      VITE_BOOKING_URL: ${booking.public_url}
  storage:
    image: chrislusf/seaweedfs:4.55
    port: 8333

resources:
  booking-db:
    kind: postgres
    version: 16
    seed: seeds/booking.sql.gz
    readonly_role: true
  customer-db:
    kind: postgres
    seed:
      run: npm run seed
      service: customer
```

A repository in worktree mode has a shorter file. Each service has no `repo`, and the file has no `repos`:

```yaml title=".localspace.yaml"
services:
  web:
    port: 3000
    expose: true
    command: npm run dev -- --port $PORT
    env:
      DATABASE_URL: ${db.url}

resources:
  db:
    kind: postgres
```
