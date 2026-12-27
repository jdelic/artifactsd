# CLI reference (`artifactctl`)

`artifactctl` is a thin, scriptable client over the [HTTP API](http-api.md). It
is built to be a pleasure for humans and friendly to agents: interactive prompts
and progress bars when attached to a terminal, plain or JSON output otherwise.

## Configuration

The client resolves its server URL and token from three sources (later
overrides earlier):

1. **Config file** — `~/.config/artifactctl/config.yaml` (or
   `$ARTIFACTCTL_CONFIG`).
2. **Environment** — `ARTIFACTSD_BASE_URL`, `ARTIFACTSD_TOKEN`.
3. **Flags** — `--base-url`, `--token`, `--profile <name>`.

The config file supports named profiles for multiple servers:

```yaml
current: default
profiles:
  default:
    base_url: https://artifacts.example.com
    token: tok_...
  staging:
    base_url: https://staging.example.com
    token: tok_...
```

Select one with `--profile staging`.

Prefer `ARTIFACTSD_TOKEN` or a profile over `--token`, which leaves the secret
in shell history and the process list. The token is a management API token
(e.g. the `admin`-scoped one seeded from `ARTIFACTSD_BOOTSTRAP_TOKEN`), not the
admin UI login. `artifactctl help config` repeats all of this,
`artifactctl token --help` explains where tokens come from, and
`artifactctl token create --help` explains each scope.

## Visibility and access

`artifactctl meta --help` explains the four visibility levels
(`public`, `unlisted`, `protected`, `private`), object auth
(`--bearer-token`/`--basic`), and the listing/crawl/index flags;
`artifactctl share create --help` explains how shares interact with them. In
short:

| Visibility | Served on `/c/...` | Listed / in sitemap |
|------------|--------------------|---------------------|
| `public` | to anyone with the URL | if `--list` / `--index` |
| `unlisted` | to anyone with the URL | never |
| `protected` | only with the object's auth (no auth entry → always 404) | never |
| `private` | never (404); reachable via the API and share links | never |

"Never listed" means an object is left out of its **parent's** listing. Inside
a folder that has listing enabled (`--list`) and that you reached by its URL,
the contents are listed even when they inherit `unlisted` from that folder,
its collection, or a share. Only children that are marked `unlisted`
themselves stay hidden. So an `unlisted` share with listing on shows its files.

A listing under a share link (`/s/<share-id>/`) is titled "Index of shared
files". Its paths are relative to the share and never name the collection or
the shared folder's real location.

> This client config is distinct from the **server**, which takes flags and env
> only ([Configuration](configuration.md)).

## Global flags

| Flag | Meaning |
|------|---------|
| `--base-url` | artifactsd server base URL (or `ARTIFACTSD_BASE_URL`). |
| `--token` | management API token (or `ARTIFACTSD_TOKEN`). |
| `--profile <name>` | config profile to use. |
| `--output text\|json` | output format (`text` default; `json` for scripts/agents: stdout is exactly one JSON document, also for deletes and revokes). |
| `-q`, `--quiet` | suppress non-essential output. |
| `-v`, `--verbose` | verbose output. |
| `--insecure` | skip TLS verification (dev only). |

Exit codes: `0` ok, `1` generic error, `2` usage, `4` auth, `5` not-found.

## Commands

### Collections

```
artifactctl collection create <name> [--public|--unlisted|--protected|--private]
                                     [--bearer-token <t>|--generate-bearer-token] [--basic <user:pass>]
                                     [--list] [--no-list]
                                     [--crawlable] [--no-crawlable] [--index] [--no-index]
                                     [--expires <ts>] [--expires-in <dur>]
artifactctl collection list
artifactctl collection show <name>
artifactctl collection delete <name> [--force]
```

`--force` is required to delete a non-empty collection (its tree cascades).

### Files

```
artifactctl put <collection>/<path> <localfile> [--large-upload-threshold <bytes>]
        [--content-type <ct>] [--header k=v ...]
        [--public|--protected|--bearer-token <t>|--generate-bearer-token|--basic <user:pass>]
        [--expires <ts>] [--expires-in <dur>] [--no-index]
artifactctl put-tree <collection> <localdir>
        [--content-type-auto] [--public] [--no-index] [--header k=v ...]
        [--include glob] [--exclude glob] [--large-upload-threshold <bytes>]
artifactctl get <collection>/<path> [-o <localfile>]
artifactctl rm [-r] <collection>/<path>
```

- `put` / `put-tree` print server warnings on stderr, e.g. when a file lands
  where an admin turned the sandbox off but is served sandboxed until an admin
  re-approves it. `tree` marks such items `[sandbox off]` or
  `[sandbox off: awaiting admin approval]`; `meta explain` shows
  `sandbox_state`.
- `put` infers content type from the file extension unless `--content-type` is
  given. Re-uploading a file **without** metadata flags keeps its existing
  metadata; any metadata flag replaces the stored document with the one the
  flags describe.
- `--generate-bearer-token` creates a random token and prints it **once**;
  `--bearer-token <t>` takes an explicit value. With `--output json` the token
  is the `generated_bearer_token` field of the command's JSON object.
- `put-tree` walks the directory, applies `--include`/`--exclude` globs, and
  uploads each file under `<collection>/<relative-path>`. Both `put` and
  `put-tree` switch to large-upload sessions for files at or over
  `--large-upload-threshold` (default 8 MiB). `put-tree` shows progress on a
  TTY and prints a summary; its metadata flags apply to every uploaded file.
- `rm` deletes a single file; deleting a folder and its contents requires the
  explicit `rm -r`.

### Metadata

```
artifactctl meta get <collection>[/<path>]
artifactctl meta set <collection>[/<path>] [--visibility ...] [--expires ...]
                                           [--bearer-token <t>|--generate-bearer-token]
                                           [--basic <user:pass>] [--clear-auth]
                                           [--header k=v] [--list] [--no-list]
                                           [--crawlable] [--no-crawlable]
                                           [--index] [--no-index]
artifactctl meta explain <collection>[/<path>] [--full-chain]
```

`meta get` shows both the object's own and the resolved effective metadata.
A bare `<collection>` targets the collection's own metadata, a trailing slash
(`demo/docs/`) targets a folder (materializing it on `set`), and any other
path targets the file.

`meta explain` shows where every effective property comes from:

```console
$ artifactctl meta explain demo/docs/a.html
effective:
  visibility:              "unlisted"             (from folder docs)
  expires_at:              "2026-07-11T12:57:17Z" (from file docs/a.html)
  headers.Cache-Control:   "no-store"             (from file docs/a.html)
  crawlable:               false                  (from defaults)
  ...
```

`--full-chain` additionally prints each inheritance layer's own metadata,
lowest precedence first (server defaults → collection → folders → file).

### Shares

```
artifactctl share create <collection>[/<path>]
        [--unlisted|--protected] [--bearer-token <t>|--generate-bearer-token] [--basic <user:pass>]
        [--expires-in <dur>] [--expires <ts>]
artifactctl share list <collection>
artifactctl share revoke <share-id>
```

Omit the `/<path>` to share the whole collection. `create` prints the
`/s/{share_id}/` URL.

### Upload request links

Shareable `/r/{id}` capability URLs that let third parties (humans via a
browser form, or agents) upload files without API credentials:

```
artifactctl upload-request create <collection>
        [--target-folder <path>] [--label <text>] [--description <text>]
        [--style modern|retro]
        [--expires <ts>] [--expires-in <dur>]
        [--max-files <n>] [--max-file-size <size>]
        [--public|--unlisted|--protected|--private]
        [--crawlable|--no-crawlable] [--index|--no-index]
        [--single-use] [--use-submission-folders] [--allow-uploader-access]
        [--allow-overwrite] [--notify <email>[,<email>...]]
artifactctl upload-request list
artifactctl upload-request show <request-id>
artifactctl upload-request update <request-id>    # any create flag, plus --collection
        [--collection <name>] [--no-expiry]       # and --no-expiry; only flags given change
artifactctl upload-request close <request-id>     # stop new uploads; keep files
artifactctl upload-request revoke <request-id>    # permanent
artifactctl upload-request submissions <request-id>
```

The visibility/crawl flags set the metadata applied to every uploaded file.
Without a visibility flag, uploaded files are **private**;
`--allow-uploader-access` needs `--public` or `--unlisted`.
Without `--use-submission-folders`, an upload whose name already exists is
refused (409); `--allow-overwrite` lets the link replace only files it uploaded
itself. `--notify` emails the listed addresses when an upload completes (at most
one email per link every 10 minutes, later uploads are summarized), with links
to the files that can be opened by URL; the server needs SMTP configured. `--max-file-size` takes human sizes (`10MB`, `500KiB`) — all units are
1024-based. `create` prints the shareable URL prominently. `ur` is a command
alias.

`--label` is the heading and browser-tab title of the upload page that
uploaders see (default "Upload files") and names the link in lists;
`--description` is shown below it. `--style` picks the look of the upload
page: `modern` (default) or `retro`, the terminal look of the admin UI.

`update` changes only the flags you pass: `--label ""` and `--notify ""` clear a setting,
`--max-files 0` / `--max-file-size 0` lift a limit, `--no-expiry` removes the
expiry, and booleans turn off with an explicit value (`--single-use=false`).
Visibility/crawl flags are merged into the link's existing file metadata.
`--collection` moves the link to another collection. New settings apply to
later uploads only: files already uploaded stay in their collection and folder
and keep the metadata they were uploaded with. The admin UI's upload request list links
each link to an edit page with the same settings.

### Listing & crawl

```
artifactctl tree <collection> [--path <p>] [--depth <n>]
artifactctl crawl <collection> [--path <p>] [--depth <n>]
```

`tree` is the management listing; `crawl` is the policy-filtered agent view.
For both, `--depth 0` (the default) returns the full tree; a positive value
limits the number of levels.

### Tokens

```
artifactctl token create <name> [--scope ...] [--expires-in <dur>]
artifactctl token create <name> --restricted [--grant <collection>=<scope>[,<scope>...]]...
artifactctl token list
artifactctl token revoke <id>
artifactctl token restrict <id>
artifactctl token grant <id> <collection> --scope <scope> [--scope ...]
artifactctl token ungrant <id> <collection>
```

`token create` prints the secret **once** — store it then. Available scopes:
`admin`, `collections:read`, `collections:write`, `collections:delete`,
`shares:read`, `shares:write`, `shares:delete` (`artifactctl token create
--help` explains each). `rm` and `share revoke` need the `:delete` scopes;
`:write` does not include them. Managing
tokens and upload requests requires `admin`.

A **restricted** token reaches only the collections it is granted, with
scopes per collection; to it, every other collection looks like it does not
exist. Give each agent its own restricted token:

```
artifactctl token create agent-reports --restricted \
    --grant reports=collections:read,collections:write
artifactctl token grant 7 scratch --scope collections:read   # add or replace
artifactctl token ungrant 7 scratch
```

`token grant` replaces that grant's scopes. Grant scopes are the
`collections:*` and `shares:*` scopes — never `admin`. Restricted tokens cannot
create collections: create one first, then grant it. `token list` shows
`restricted: reports=collections:read,collections:write; ...` instead of
scopes. `token restrict <id>` turns an existing non-admin token restricted: it
loses its scopes and reaches nothing until granted collections (one-way; admin
tokens cannot be restricted). In the admin UI, **Tokens** marks admin tokens,
offers **Restrict** for the other unrestricted ones, and links each restricted token to its own
grants page, where grants are added and removed, and a collection's **Shares**
screen lists the restricted tokens that can reach it.

### Maintenance & version

```
artifactctl maintenance cleanup    # trigger a janitor pass now
artifactctl version
```

### Skill install

```
artifactctl skill install <agent> [--global]
```

Installs the [`SKILL.md`](../SKILL.md) agent skill (teaching an AI assistant
how to publish artifacts with this CLI or MCP tools) into a coding agent's
tooling, so it's picked up automatically in that agent's sessions. Supported
agents: `claude`, `codex`, `copilot`, `crush`, `opencode`, `hermes`.

By default it installs into the current project (the working directory);
`--global` installs into the agent's user-wide location instead.

| Agent | Local path | Global path (`--global`) |
|-------|------------|---------------------------|
| `claude` | `.claude/skills/artifactsd/SKILL.md` | `~/.claude/skills/artifactsd/SKILL.md` |
| `codex` | `.agents/skills/artifactsd/SKILL.md` | `~/.agents/skills/artifactsd/SKILL.md` |
| `opencode` | `.agents/skills/artifactsd/SKILL.md` | `~/.agents/skills/artifactsd/SKILL.md` |
| `copilot` | `.agents/skills/artifactsd/SKILL.md` | `~/.agents/skills/artifactsd/SKILL.md` |
| `hermes` | — (installs user-wide) | `~/.hermes/skills/artifactsd/SKILL.md` |
| `crush` | `AGENTS.md` (merged block) | `~/.config/crush/skills/artifactsd/SKILL.md` |

All of these agents implement the Agent Skills standard (a directory per
skill containing a `SKILL.md` with frontmatter), so the file is copied
verbatim wherever a skills directory exists. `codex`, `opencode`, and
`copilot` all discover skills in the cross-agent `.agents/skills/` and
`~/.agents/skills/` directories, so they share a single copy. Two agents
deviate:

- `hermes` has no project-local skills convention — it only reads
  `~/.hermes/skills/` — so installing without `--global` falls back to the
  user-wide location (with a notice).
- `crush` only discovers skills user-wide (`$XDG_CONFIG_HOME/crush/skills/`,
  honored by `--global`). Its project-local install instead merges the
  skill's body (YAML frontmatter stripped) into a marker-delimited block in
  `AGENTS.md`, which crush reads as a context file; the rest of the file —
  including content you wrote yourself — is left alone, and re-running
  `skill install` only updates that block.

## Recipes

Public, non-indexable report from a built site:

```console
$ artifactctl collection create quarterly-report --public --list --crawlable --no-index
$ artifactctl put-tree quarterly-report ./dist --content-type-auto
```

Private run with a short-lived share:

```console
$ artifactctl collection create run-8f31c2 --private --expires-in 14d
$ artifactctl put-tree run-8f31c2 ./outputs
$ artifactctl share create run-8f31c2 --unlisted --expires-in 48h
```

Protected PDF behind a bearer token:

```console
$ artifactctl put client-demo/report.pdf ./report.pdf \
    --content-type application/pdf --protected --bearer-token demo-token
```

Public assets with CORS and caching headers:

```console
$ artifactctl put-tree web-assets ./public --public \
    --header 'access-control-allow-origin=*' \
    --header 'cache-control=public, max-age=3600'
```

## Command → API mapping

| CLI | API |
|-----|-----|
| `collection create` | `POST /collections` |
| `put` | `PUT /collections/{c}/files/{path}` (or begin-upload for large files) |
| `put-tree` | many `PUT` / begin-upload |
| `get` | `GET /collections/{c}/files/{path}` |
| `rm` / `rm -r` | `DELETE .../files/{path}` / `DELETE .../folders/{path}` |
| `meta get/set/explain` | `GET`/`PATCH` `.../files/{path}?meta`, `.../folders/{path}?meta`, or `/collections/{c}/meta` |
| `share create/list/revoke` | `/collections/{c}/shares`, `/shares/{id}` |
| `upload-request create/list/show` | `/upload-requests`, `/upload-requests/{id}` |
| `upload-request update` | `PATCH /upload-requests/{id}` |
| `upload-request close` / `revoke` | `PATCH` status=closed / `DELETE /upload-requests/{id}` |
| `upload-request submissions` | `GET /upload-requests/{id}/submissions` |
| `tree` | `GET /collections/{c}/tree` |
| `crawl` | `GET /collections/{c}/crawl` |
| `token *` | `/tokens` |
| `maintenance cleanup` | `POST /maintenance/cleanup` |
