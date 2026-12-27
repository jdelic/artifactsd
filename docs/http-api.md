# HTTP API reference

The HTTP management API under `/api/v1` is the **canonical interface** to
artifactsd; `artifactctl` and the MCP adapter are both clients of it. Public
file serving (`/c/...`, `/s/...`) and crawler endpoints are covered at the
[end of this page](#public-serving-endpoints).

## Conventions

- **Auth** — every `/api/v1` endpoint requires `Authorization: Bearer
  <api-token>` (or an authenticated admin session). Tokens carry scopes; a
  request needs the scope listed for its endpoint or it gets `403`.
- **Scopes** — `admin`, `collections:read`, `collections:write`,
  `collections:delete`, `shares:read`, `shares:write`, `shares:delete`.
  `:write` and `:delete` each imply the matching `:read`, but **`:write` does
  not imply `:delete`**: deleting collections, folders, files and shares needs
  the explicit delete scope (replacing a file with `PUT` is a write). A `403`
  names the missing scope ("insufficient scope: requires collections:delete").
  `admin` implies the rest, and is the only
  scope for tokens, upload requests, audit, stats, and maintenance;
  `<resource>:write` implies `<resource>:read`.
- **Restricted tokens** — a token created with `"restricted": true` reaches
  only the collections it holds a **grant** for, each grant with its own
  scopes (see [Tokens](#tokens-audit--maintenance-admin-scoped)). Any other
  collection answers `404` exactly as if it did not exist — including shares
  addressed by `share_id`, `GET /collections` and `GET /crawl`, which list only
  granted collections. A granted collection without the needed scope is a
  `403` ("insufficient scope: requires collections:write on reports"); a scope
  no grant holds is a `403` before any collection is looked up. Restricted
  tokens cannot create collections and can never be `admin`.
- **Errors** — a consistent JSON envelope:
  ```json
  { "error": { "code": "not_found", "message": "collection does not exist" } }
  ```
  Codes: `bad_request`, `unauthorized`, `forbidden`, `not_found`, `conflict`,
  `payload_too_large`, `unsupported_media_type`, `rate_limited`, `internal`.
- **Timestamps** — RFC3339 UTC. **Durations** — `30d`, `48h`, `2w`.
- **Idempotency** — `PUT` of a file is a full, idempotent replace; `PATCH ...?meta`
  merges.
- **Pagination** — `GET /collections` takes `?limit=&cursor=` and returns
  `{ "items": [...], "next_cursor": "..." }`. The other list endpoints use the
  same `items` envelope but are unpaginated (their result sets stay small at
  artifactsd's intended scale).
- **Tree depth** — `?depth=` (on `tree` and `crawl`) omitted or `0` returns
  the full tree; a positive value limits the number of levels below the base
  path; anything else is a `400`.
- **Metadata** in request/response bodies is the JSON metadata document (access,
  content, crawl, expiry blocks). **Only admin-scoped tokens may set
  `content.sandbox`** (to `true` or `false`) anywhere — collection, folder,
  file, share, large upload; other tokens get `403` "content.sandbox can only
  be set with an admin-scoped token". Documents that leave it out are fine, and
  a non-admin metadata replacement keeps the admin's setting.
  An admin setting `sandbox: false` on a file, folder, collection or share
  unsandboxes the content **currently** under it — no re-upload needed. Content
  a non-admin writes or replaces afterwards is served sandboxed until an admin
  sets `sandbox: false` again (a metadata change, not an upload).
- **Sandbox state** is reported wherever it matters:
  - file writes (`PUT`, large upload, upload links) return
    `"warnings": [...]` (upload links: a per-file `warning`) when the content is
    served sandboxed although the sandbox is turned off where it lives;
  - metadata views (`GET …?meta`) add `effective.sandbox_state`
    (`sandboxed` | `unsandboxed` | `awaiting_approval`) and, while awaiting
    approval, `effective.sandbox_note`;
  - `GET /collections/{c}/tree` items carry `"sandbox": "unsandboxed"` or
    `"awaiting_approval"` (omitted when sandboxed).
  Share-level overrides apply only through that share and are not reflected.

## Collections

```
POST   /api/v1/collections                 create                 collections:write
GET    /api/v1/collections                 list (paginated)       collections:read
GET    /api/v1/collections/{c}             get one (+ metadata)   collections:read
GET    /api/v1/collections/{c}/meta        own + effective meta   collections:read
PATCH  /api/v1/collections/{c}/meta        merge metadata         collections:write
DELETE /api/v1/collections/{c}             delete (cascades)      collections:delete
```

Create body:

```json
{ "name": "sales-demo-2026",
  "metadata": {
    "access": { "visibility": "public", "directory_listing": true },
    "crawl":  { "crawlable": true, "indexable": false }
  } }
```

Returns `201` with the created collection, or `409 conflict` if the name exists.
`DELETE` cascades to the whole tree; pass `?force=` to delete a non-empty
collection.

## Files

```
PUT    /api/v1/collections/{c}/files/{path...}        upload/replace   collections:write
GET    /api/v1/collections/{c}/files/{path...}        download         collections:read
GET    /api/v1/collections/{c}/files/{path...}?meta   read metadata    collections:read
PATCH  /api/v1/collections/{c}/files/{path...}?meta   merge metadata   collections:write
DELETE /api/v1/collections/{c}/files/{path...}        delete           collections:delete
```

**Upload (`PUT`)** — the body is the raw file bytes. The request `Content-Type`
sets `content.content_type` unless metadata overrides it. To attach a full
metadata document alongside a binary body, send it base64url-encoded in the
`Artifactsd-Metadata` header. **Replacing an existing file without the header
keeps its metadata** (visibility, auth, expiry, headers, …) and, when the
request carries no usable `Content-Type`, its content type; sending the header
replaces the stored metadata. `Artifactsd-Metadata: e30` (`{}`) is the explicit
way to reset a file's metadata. The same rule applies to large uploads: a
session begun without `metadata` keeps the replaced file's metadata. The path
is normalized and traversal-checked; parent folders are implied. Oversized
bodies get `413`. Response:

```json
{ "collection": "sales-demo-2026", "path": "report.pdf", "size": 18422,
  "content_type": "application/pdf", "checksum": "sha256:...",
  "url": "https://artifacts.example.com/c/sales-demo-2026/report.pdf",
  "updated_at": "2026-06-21T10:15:00Z" }
```

**Addressing metadata.** File and folder metadata is addressed with the `meta`
query parameter (any or empty value): `GET|PATCH .../files/{path}?meta` and
`GET|PATCH .../folders/{path}?meta`. Without it, `GET .../files/{path}`
downloads the file for **any** path, including one that ends in `/meta`;
`PATCH .../files/{path}` and `GET|PATCH .../folders/{path}` answer `400` "add
?meta to address metadata". The collection's own metadata keeps its fixed route
`/collections/{c}/meta`. (The former `.../meta` path suffix was removed.)

**Metadata (`GET ...?meta`; `GET /collections/{c}/meta` for a collection)** — available at all three levels (collection,
folder, file) in one shape: the object's own metadata, the resolved
**effective** metadata (flat view, secrets redacted to presence booleans), and
provenance — `chain` (the inheritance layers, lowest precedence first) and
`sources` (which layer determined each effective property; headers per-key).
This backs `artifactctl meta explain`:

```json
{ "path": "report.pdf",
  "own": { "access": { "visibility": "protected" } },
  "effective": {
    "visibility": "protected", "directory_listing": false,
    "content_type": "application/pdf",
    "headers": { "Cache-Control": "no-store" },
    "sandbox": true, "crawlable": false, "indexable": false,
    "auth": [ { "type": "bearer", "configured": true } ],
    "expires_at": "2026-07-01T00:00:00Z" },
  "chain": [
    { "scope": "defaults",   "meta": { "...": "..." } },
    { "scope": "collection", "meta": { "...": "..." } },
    { "scope": "file", "path": "report.pdf", "meta": { "...": "..." } } ],
  "sources": { "visibility": "file report.pdf",
               "headers.Cache-Control": "file report.pdf",
               "crawlable": "defaults" } }
```

`PATCH ...?meta` takes a partial document and merges it. Setting
`access.auth[].token` or `password` in cleartext causes server-side hashing; the
cleartext is never stored.

## Folders

```
GET    /api/v1/collections/{c}/folders/{path...}?meta   read folder metadata     collections:read
PATCH  /api/v1/collections/{c}/folders/{path...}?meta   set/merge (materializes) collections:write
DELETE /api/v1/collections/{c}/folders/{path...}        delete subtree           collections:delete
GET    /api/v1/collections/{c}/tree?path=&depth=        structured listing       collections:read
```

`tree` returns nodes with kind/size/content-type/expiry for the admin UI and the
CLI `tree` command. It is the management listing — distinct from the
policy-filtered crawl API below.

Deletes are kind-checked in both directions: `DELETE .../files/{path}` on a
folder and `DELETE .../folders/{path}` on a file each return `409` — recursive
subtree deletion only happens through the folders route.

## Large uploads

For files too big to stream in one request, begin a session, then `PUT` the
bytes to the returned capability URL:

```
POST   /api/v1/collections/{c}/uploads     begin session → upload_url   collections:write
PUT    /api/v1/uploads/{upload_id}         stream bytes                 (no auth — see below)
GET    /api/v1/uploads/{upload_id}         session status               (no auth)
DELETE /api/v1/uploads/{upload_id}         abort session                (no auth)
```

Begin body and response:

```json
{ "path": "audio/summary.mp3",
  "metadata": { "content": { "content_type": "audio/mpeg" },
                "expiry":  { "delete_after_creation": "14d" } } }
```
```json
{ "upload_url": "https://artifacts.example.com/api/v1/uploads/upl_8f31c2",
  "upload_id": "upl_8f31c2", "method": "PUT",
  "expires_at": "2026-06-21T11:00:00Z" }
```

The `upload_url` carries an unguessable `upload_id` and needs **no additional
auth** — possession is the capability, so an agent can be handed the URL and
`PUT` directly. Sessions are single-use with a short TTL (`ARTIFACTSD_UPLOAD_TTL`);
unfinished ones are reaped by the janitor. A `PUT` that fails to write the file
(e.g. `409` because a file now occupies a parent path) does **not** consume the
session: fix the cause and retry the same URL. Creating a session whose path is
already blocked returns `409` immediately.

## Shares

```
POST   /api/v1/collections/{c}/shares      create share          shares:write
GET    /api/v1/collections/{c}/shares      list shares           shares:read
GET    /api/v1/shares/{share_id}           get share             shares:read
PATCH  /api/v1/shares/{share_id}           update policy/expiry  shares:write
DELETE /api/v1/shares/{share_id}           revoke                shares:delete
```

Create body — `target_path: ""` shares the whole collection:

```json
{ "target_path": "report.pdf",
  "metadata": {
    "access": { "visibility": "unlisted", "directory_listing": false,
                "auth": [ { "type": "bearer", "token": "demo-token" } ] },
    "expiry": { "expires_at": "2026-07-01T00:00:00Z" } } }
```

The response includes the share URL `https://.../s/{share_id}/`.

## Upload request links

Shareable capability URLs (`/r/{request_id}`) that let third parties — humans
via a browser form, or agents programmatically — upload files into a
designated collection/folder **without any API credentials**. Distinct from
upload sessions above: persistent, multi-file, multi-submitter. Management is
admin-scoped:

```
POST   /api/v1/upload-requests                          create                admin
GET    /api/v1/upload-requests                          list                  admin
GET    /api/v1/upload-requests/{id}                     get one               admin
PATCH  /api/v1/upload-requests/{id}                     change settings, or   admin
                                                        close (status=closed)
DELETE /api/v1/upload-requests/{id}                     revoke                admin
GET    /api/v1/upload-requests/{id}/submissions         list submissions      admin
```

Create body (all fields except `collection` optional):

```json
{ "collection": "inbox", "target_folder": "q2-deliverables",
  "label": "Q2 Deliverables", "description": "PDF or DOCX please.",
  "style": "modern",
  "file_metadata": { "access": { "visibility": "private" } },
  "allow_uploader_access": false, "single_use": false,
  "use_submission_folders": true, "allow_overwrite": false,
  "notify_emails": ["alice@example.com", "bob@example.com"],
  "max_files": 50, "max_file_size": 52428800,
  "expires_at": "2026-08-01T00:00:00Z" }
```

The response includes the shareable `url` (`https://.../r/{request_id}`).
`file_metadata` is applied to every uploaded file. **Uploaded files are
private** unless `file_metadata.access.visibility` says otherwise;
`allow_uploader_access: true` requires `public` or `unlisted` (else `400`), and
a URL is only returned when the file is actually reachable anonymously (no
private collection or parent folder). `use_submission_folders`
nests each submission under `{target_folder}/{submission_id}/`. Without
submission folders, uploading a name that already exists is refused with `409`;
`allow_overwrite: true` lets the link replace files **it uploaded itself** (never
files from any other writer or link, and replacements don't count toward
`max_files`). Every holder of the link can then replace the others' files, so
prefer `use_submission_folders` for links shared with several people. **Closing**
(`PATCH {"status":"closed"}`) stops new uploads and keeps the files;
**revoking** (`DELETE`) is the permanent form and also escalates an
already-closed link. Neither deletes uploaded files.

`notify_emails` (up to 20 bare addresses) are emailed about completed uploads,
with each uploaded file's name and size. The first upload is announced at once.
Uploads through the same link in the 10 minutes after an email are collected
into one summary, sent when the 10 minutes are over.
A file gets a link (`{base_url}/c/{collection}/{path}`) only when that link can
work for the recipient: its effective visibility is `public` or `unlisted`, or
`protected` with credentials configured, and neither the collection nor a
parent folder is private. Private files are listed without a link. The upload
link URL itself is never included. Notifications need SMTP configured on the
server (see [configuration](configuration.md#email-notifications-smtp));
otherwise a non-empty `notify_emails` is refused with `400`. `PATCH` with
`notify_emails` replaces the list; `[]` turns notifications off. Failed or
rejected uploads send nothing.

`label` is the heading and browser-tab title of the upload page that uploaders
see (default "Upload files"); it also names the link in lists. `description`
is shown below it. Neither changes the uploaded files. `style` picks the look
of the upload page: `modern` (the default, a plain card layout) or `retro` (the
terminal look of the admin UI).

**Editing** (`PATCH`) takes any create field; omitted fields keep their value.
`collection` moves the link to another existing collection (`404` if it does
not exist). `""` clears `target_folder` (collection root), `label`,
`description` and `expires_at`, `[]` clears `notify_emails`; `0` lifts `max_files` and `max_file_size`.
`file_metadata` replaces the stored document (send the whole document; files
again default to private), and the same validation as on create applies, e.g.
`allow_uploader_access` still needs public or unlisted files. `expires_at` must
be in the future. The changes apply to uploads from then on: **files already
uploaded stay in their collection and folder and keep the metadata they were
uploaded with.** After a move, the new collection's own settings apply to new
uploads, and `files_uploaded` keeps counting toward `max_files`. `PATCH
{"status":"closed"}` only closes an active link; a closed, revoked or expired
link keeps its status.

```json
{ "description": "Now also accepting ZIP files.", "max_files": 0,
  "expires_at": "2026-09-01T00:00:00Z" }
```

Public routes (no auth — possession of the URL is the capability):

```
GET  /r/{request_id}           upload form (HTML) or status (JSON clients)
POST /r/{request_id}           accept upload(s): multipart file parts, or a raw body
GET  /r/{request_id}/status    JSON status: active/closed/expired, counts
```

Status codes: `200` upload accepted · `404` unknown link · `410` expired,
closed, or revoked · `409` max-files quota reached, collection file limit
reached, or a path conflict · `400` duplicate file names in one request or more
than 100 files · `413` over the per-link or server size limit. A rejected
request stores none of its files: limits are checked for the whole request
before any file becomes visible.

## Crawl API

```
GET /api/v1/crawl                                 all crawlable collections   collections:read
GET /api/v1/collections/{c}/crawl?path=&depth=    crawl tree for one          collections:read
```

Returns a structured, **policy-filtered** listing for agents (so they don't
scrape HTML). Honors `crawl.crawlable`: non-crawlable objects are omitted unless
the token carries `admin` scope.

## Tokens, audit & maintenance (admin-scoped)

```
GET    /api/v1/tokens                  list API tokens (metadata only)   admin
POST   /api/v1/tokens                  create token → secret shown ONCE  admin
DELETE /api/v1/tokens/{id}             revoke token                      admin
POST   /api/v1/tokens/{id}/restrict    restrict an existing token        admin
PUT    /api/v1/tokens/{id}/grants/{c}  create/replace a grant {"scopes":[…]} admin
DELETE /api/v1/tokens/{id}/grants/{c}  remove a grant                    admin
GET    /api/v1/audit?since=&action=    audit log                         admin
GET    /api/v1/stats                   counts and storage usage          admin
POST   /api/v1/maintenance/cleanup     run a janitor pass now            admin
```

The created token secret is returned **once** at creation and never again.

A **restricted** token is limited to the collections it is granted
(design/16). Create one with grants instead of token-level scopes:

```json
POST /api/v1/tokens
{ "name": "agent-reports", "restricted": true,
  "grants": [ { "collection": "reports",
                "scopes": ["collections:read", "collections:write"] } ] }
```

Grant scopes are `collections:read|write|delete` and `shares:read|write|delete`
(never `admin`). Token listings show `"restricted"` and each grant's collection
and scopes. Grants bind to the collection, not its name: deleting a collection
removes its grants, and a new collection with the same name is not covered. A
restricted token without grants reaches nothing. `400` for unknown collections,
empty or `admin` grant scopes, token-level `scopes` on a restricted token,
grants on an unrestricted one, or `admin` together with `restricted`. Grant
changes are audited as `token.grant` / `token.ungrant`; requests outside a
token's grants are only logged at debug level.

`POST /api/v1/tokens/{id}/restrict` restricts an existing token: its
token-level scopes are dropped and it reaches nothing until granted collections
with `PUT …/grants/{c}`. It returns the token and cannot be undone. `400` for an
admin token (admin tokens cannot be restricted), `409` for a token that is
already restricted or revoked, `404` for an unknown one. Audited as
`token.restrict`.

> **Downgrades:** an artifactsd release older than token grants ignores the
> restriction, so restricted tokens would reach every collection. Revoke them
> before rolling back.
The audit log records deletions and admin actions (and authenticated access to
protected objects). There is no access-log endpoint — access logs stream to
stdout. OIDC and admin auth are configured via [environment](configuration.md),
not management endpoints.

## Status codes

| Situation | Code |
|-----------|------|
| Success (read/replace) | `200` |
| Created | `201` |
| Bad input / header not in the allowlist ([configuration](configuration.md#allowed-response-headers)) / bad path | `400` |
| Missing or invalid API token | `401` |
| Valid token, insufficient scope | `403` |
| Unknown object, private/expired on a public route, or a collection outside a restricted token's grants | `404` |
| Name or share conflict | `409` |
| New file in a collection at `ARTIFACTSD_MAX_FILES_PER_COLLECTION` ("collection has reached its file limit (N)") | `409` |
| Over `max_upload_size` | `413` |
| Auth-failure rate limit tripped | `429` |

## Public serving endpoints

These are unauthenticated by default (policy is enforced per object) and are not
under `/api/v1`:

```
GET|HEAD /c/{collection}/{path...}    serve a collection file (or directory listing)
GET|HEAD /s/{share_id}/{path...}      serve via a share URL
GET|POST /r/{request_id}              upload request link (form / accept uploads)
GET|HEAD /robots.txt                  generated crawl policy
GET|HEAD /sitemap.xml                 generated sitemap (public, indexable URLs only)
GET      /healthz, /readyz            liveness / readiness probes
GET      /version                     running build: {"version", "commit", "date"}
```

Protected and private objects, and expired ones, return `404` on these routes so
their existence isn't leaked.

**OIDC-protected objects in a browser.** When an object's `access.auth` has an
`oidc` entry for the server's own issuer (`ARTIFACTSD_OIDC_ISSUER`) and client
(`audience` = `ARTIFACTSD_OIDC_CLIENT_ID`, or `insecure_skip_audience_check`),
a browser `GET` without a session is redirected to
`/auth/oidc/login?purpose=view&return_to=<object>`. After signing in, a viewer
session cookie (`artifactsd_viewer`, 8 h) brings the browser back to the object.
A signed-in viewer whom the entry doesn't admit gets `403` ("Signed in as …"),
not another redirect. Entries for other allowlisted issuers are Bearer-only
(`401`, `WWW-Authenticate: Bearer`, no redirect). Responses served because of a
session or credentials carry `Cache-Control: private` (unless the object sets
its own) and `Vary: Cookie, Authorization`. The viewer cookie is never accepted
by the admin UI or `/api/v1`. See [`.agent-docs/design/05-serving-crawl.md`](../.agent-docs/design/05-serving-crawl.md)
for the serving and crawl details.
