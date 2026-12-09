# RustDesk API Server Design

Date: 2026-12-09 — Status: awaiting review

## 1. Goal

Provide a standalone API server for self-hosted open-source RustDesk (hbbs/hbbr) so that the **unmodified official client** can:

1. Log in with a username and password.
2. Use a personal address book (devices, tags, aliases, notes) synced across devices.
3. See every device logged in to the same account on the device-group ("my devices") tab, for quick connection.

Success criterion: with RustDesk client 1.5.5 pointed at this server, all three work, and neither the client UI nor its log shows a JSON parsing error.

### Out of scope

OIDC, 2FA, email-code login, shared address books, device groups, strategy push, stored audit logs, session recording upload, web client, HTTPS termination (users put nginx / cloudflared in front).

### Constraints

- Independent implementation. The open-source client (AGPL-3.0) is read only as protocol documentation; none of its code is copied. RustDesk Server Pro is not consulted. This repository stays MIT.
- The README states that this is an unofficial project with no affiliation to RustDesk, and does not use its logo.
- `ds4a/rustdesk-address-book` was surveyed only; nothing from it is reused.
- All documentation is written in English.

## 2. Technology

| Item | Choice | Reason |
|---|---|---|
| Language | Go (latest stable) | Static single binary; cross-compiles to amd64/arm64 without QEMU |
| HTTP | Standard library `net/http` (method + path routing, Go 1.22+) | Fewer than 30 endpoints; no framework needed |
| Storage | SQLite via `modernc.org/sqlite` | Pure Go, no CGO; one data file, backup is a file copy |
| Password hashing | `golang.org/x/crypto/bcrypt` | Mature and sufficient |
| Tokens | 32 random bytes, opaque; only the SHA-256 is stored | Individually revocable; no "JWT secret not configured" class of problem |
| Web page | Embedded static HTML, CSS, and vanilla JS files (`embed`) | No frontend build chain |
| Image | Multi-stage build, runtime `gcr.io/distroless/static`; starts as root and drops to an unprivileged user before serving | Small, no shell |

The two Go modules above are the only external dependencies.

## 3. Layout

```
cmd/rustdesk-api-server/main.go   startup, configuration, graceful shutdown, health check
internal/config/                  environment variable parsing
internal/store/                   SQLite: migrations and per-table read/write functions
internal/auth/                    password hashing, token generation, login throttling (pure helpers)
internal/server/                  every HTTP handler: client endpoints, admin endpoints, embedded admin page
Dockerfile
.github/workflows/ci.yml
.github/workflows/docker-publish.yml
VERSION
README.md
```

Dependency direction: `server` → `auth`, `store`. `store` knows nothing about HTTP; `server` writes no SQL; `auth` depends on neither. Client and admin handlers share one package because they share the authentication middleware and JSON helpers.

## 4. Data model

- `users(id, name UNIQUE, password_hash, display_name, email, note, is_admin, status, ab_guid UNIQUE, created_at)`
  - `status`: 1 active, 0 disabled.
  - `ab_guid`: guid of the user's personal address book, a UUID generated when the user is created.
- `tokens(token_hash PK, user_id, device_id, device_uuid, created_at, last_used_at)`
- `devices(id PK, uuid, user_id NULL, hostname, username, os, cpu, memory, version, info_json, last_online_at, created_at, refused_user, refused_at)`
  - `id` is the RustDesk ID; a NULL `user_id` means the device is not yet bound to an account.
- `ab_peers(user_id, id, data_json, PRIMARY KEY(user_id, id))`
  - Each user has exactly one personal address book, so `user_id` is the key.
  - `data_json` is the peer object as the client sent it. The server never queries individual peer fields, so storing the object whole keeps unknown and future client fields intact without schema changes.
- `ab_tags(user_id, name, color, PRIMARY KEY(user_id, name))`

Migrations: built-in SQL scripts applied in order, tracked in `schema_version`.

## 5. Client API contract

Derived from the RustDesk client 1.5.5 source. Unless noted, authentication is `Authorization: Bearer <token>`; failure returns `401 {"error": "..."}` (the client logs itself out on 401).

General rules:

- **Any unmatched path under `/api/` returns `404` with JSON `{"error":"Not found"}` — never HTML.**
- Paginated endpoints read query parameters `current` (1-based) and `pageSize`, and return `{"total": N, "data": [...]}`.
- "Action" endpoints must return **`200` with an empty body** on success, and `{"error": "..."}` on failure.

### 5.1 Account

| Method and path | Request | Response |
|---|---|---|
| `GET /api/login-options` (no auth) | — | `[]` |
| `POST /api/login` (no auth) | `{username, password, id, uuid, type:"account", autoLogin, deviceInfo:{os,type,name}}` | Success: `{"type":"access_token","access_token":"…","user":{User}}`; failure: `{"error":"…"}` |
| `POST /api/currentUser` | `{id, uuid}` | `{User}` |
| `POST /api/logout` | `{id, uuid}` | `200`; revokes the current token |

`User` = `{name, display_name, avatar:"", email, note, status:1, is_admin}`.

On login and on `currentUser`, if the request carries `id`/`uuid`, that device is bound to the user (`devices.user_id`). A login request whose `type` is present and not `account` returns `400 {"error":"Unsupported login type"}`. Wrong credentials return `401`, a throttled user name `429`; the client shows the `error` text in every case.

### 5.2 Personal address book

| Method and path | Request | Response |
|---|---|---|
| `POST /api/ab/settings` | empty | `{"max_peer_one_ab": N}` (default 0 = unlimited) |
| `POST /api/ab/personal` | empty | `{"guid":"<user's ab_guid>"}` |
| `POST /api/ab/shared/profiles?current&pageSize` | empty | `{"total":0,"data":[]}` |
| `POST /api/ab/peers?current&pageSize&ab=<guid>` | empty | `{"total":N,"data":[Peer…]}` |
| `POST /api/ab/tags/{guid}` | empty | `[{"name":"…","color":<int>}…]` |
| `POST /api/ab/peer/add/{guid}` | a `Peer` object | action |
| `PUT /api/ab/peer/update/{guid}` | `{"id":…, plus any subset of: tags, alias, note, hash, username, hostname, platform}` | action |
| `DELETE /api/ab/peer/{guid}` | `["id1","id2"]` | action |
| `POST /api/ab/tag/add/{guid}` | `{"name","color"}` | action |
| `PUT /api/ab/tag/rename/{guid}` | `{"old","new"}` | action; also rewrites the tag on every peer |
| `PUT /api/ab/tag/update/{guid}` | `{"name","color"}` | action |
| `DELETE /api/ab/tag/{guid}` | `["tag"]` | action; also removes the tag from every peer |

`Peer` = `{id, hash, username, hostname, platform, alias, tags:[…], note}`. Other fields the client sends (such as `forceAlwaysRelay`, `rdpPort`, `rdpUsername`) are stored and returned along with the rest of the object.

`{guid}` must equal the current user's `ab_guid`, otherwise `403`. Update changes only the fields present in the request. Adding a peer that is already in the book merges the two: an empty value (null, `""`, or an empty list) in the request does not replace a stored one, so a client with an out-of-date list cannot wipe an alias, tags, or a note. The string fields the client reads without checking (`hash`, `password`, `username`, `hostname`, `platform`, `alias`, `note`, `forceAlwaysRelay`, `rdpPort`, `rdpUsername`, `loginName`, `device_group_name`) must be strings or null and `same_server` must be a boolean or null; anything else is rejected with `400`.

The legacy `GET/POST /api/ab` (whole-book read/write) is not implemented: the client only falls back to it when `/api/ab/personal` returns 404.

### 5.3 My devices

| Method and path | Request | Response |
|---|---|---|
| `POST /api/heartbeat` (no auth) | `{id, uuid, ver, conns?, modified_at}` | `{"modified_at": <echoed>}`; adds `"sysinfo": true` when the device is unknown, so the client uploads it |
| `POST /api/sysinfo` (no auth) | `{id, uuid, version, hostname, username, os, cpu, memory, …}` | plain text `SYSINFO_UPDATED` |
| `POST /api/sysinfo_ver` (no auth) | empty | plain text, a fixed version string |
| `GET /api/peers?current&pageSize&accessible&status` | — | `{"total":N,"data":[Device…]}`, only the current user's devices |
| `GET /api/users?current&pageSize&accessible&status` | — | `{"total":1,"data":[the current user's User]}` |
| `GET /api/device-group/accessible?current&pageSize` | — | `{"total":0,"data":[]}` |

`Device` = `{id, info:{username, os, device_name}, status:1, user:<username>, user_name:<username>, device_group_name:"", note:""}`.

`heartbeat` updates `last_online_at`. `heartbeat` and `sysinfo` are unauthenticated (the client sends no token), so any device that can reach the server can register itself; a device only belongs to a user once that user logs in from it, and unbound devices are visible only on the admin page. An unauthenticated request can never change which installation an ID belongs to: `sysinfo` and `heartbeat` with a `uuid` that does not match the registered one change nothing. Because registration is unauthenticated, whoever reports an ID first holds its record, so a login must be able to reclaim it: when a user logs in from a device whose `uuid` differs from the registered one, the record moves to the new `uuid` if nobody owns it or the same user owns it (for example after an OS reinstall), and the details reported under the old `uuid` are discarded. A record owned by another user is left untouched; an admin must unbind or delete it first. The login itself still succeeds and the client shows nothing, so the refusal (user name and time) is recorded on the device and shown on the admin page until the device is unbound or rebound. The server cannot verify which installation really holds an ID (only hbbs can), so this is a trade-off: any account holder can claim an ID that no account owns yet, which needs a valid account and is undone by an admin, in exchange for unauthenticated callers being unable to lock a device out.

Online status is queried by the client from hbbs; this server is not involved.

### 5.4 Accepted and ignored

`POST /api/audit/{conn,file,alarm}` and `POST /api/record` return `200` with an empty body and discard the payload. `POST /api/switch-grant` returns `{"accepted": true}` and discards the grant: the client registers one when the user switches sides and logs an error on any other answer, and nothing in an open-source deployment reads it. `POST /api/oidc/auth` and `GET /api/oidc/auth-query` return `{"error":"OIDC is not supported"}`.

## 6. Administration

- The admin page is at `/admin`; log in with an admin account (same `/api/login` as the client).
- Admin endpoints live under `/api/admin/*` and require `is_admin`:
  - Users: list, create, change password, enable/disable, delete (deleting also removes the user's tokens and address book, and unbinds their devices).
  - Devices: list all (including unbound), delete, unbind.
  - An admin cannot disable or delete their own account, so at least one active admin always exists.
- Any logged-in user can change their own password at `/admin` (`PUT /api/self/password`), see the devices bound to their own account (`GET /api/self/devices`), and remove one from the account (`POST /api/self/devices/{id}/unbind`; a device that is missing or belongs to someone else gives the same `404`). The device record stays, unbound, and is bound again at the next login on that device.
- Passwords are 8 to 72 bytes (72 is bcrypt's limit). User names are 1 to 64 characters from `A-Z a-z 0-9 . _ @ -`, unique case-insensitively.
- The page has one section per task, chosen from a navigation list and addressed by URL fragment: Address book, My devices, and Account for every user; Users and All devices for administrators only. Questions and forms use in-page `<dialog>` elements, not browser prompts.
- The Address book section lets a user see and manage their own address book: add an entry by RustDesk ID, edit alias, tags, and note, delete entries, and add, rename, recolor, or delete tags. It uses the client endpoints of section 5.2 (`/api/ab/*`) and no others, so the page and the client always work on the same data and the same validation applies. Tag colors are the client's ARGB integers.
- The admin page is served with a Content-Security-Policy that forbids inline script, and renders all server data as text: device details come from unauthenticated clients.
- Initial admin: on first start with no users in the database, one is created from `RDAPI_ADMIN_USERNAME` (default `admin`) and `RDAPI_ADMIN_PASSWORD`; if the password is unset, a random one is generated and printed to the log once.

## 7. Configuration

| Environment variable | Default | Description |
|---|---|---|
| `RDAPI_LISTEN` | `:21114` | Listen address. 21114 is the port the client uses when no API server is configured separately |
| `RDAPI_DATA_DIR` | `/data` | Directory holding the SQLite file |
| `RDAPI_ADMIN_USERNAME` | `admin` | First start only |
| `RDAPI_ADMIN_PASSWORD` | random | First start only |
| `RDAPI_MAX_PEERS_PER_AB` | `0` | Device limit per address book; 0 = unlimited |

One client behavior the README must document: when the API server is set to `https://host:21114`, the client strips `:21114`, so an HTTPS reverse proxy should listen on 443.

## 8. Security

- The server speaks plain HTTP only. When exposed to the internet it must sit behind an HTTPS reverse proxy; the README says so prominently.
- Login throttling: 5 consecutive failures for a username lock it for 5 minutes (in-memory counter). Unknown username and wrong password return the same error message. Wrong current-password attempts on `PUT /api/self/password` count toward the same limit.
- Request bodies are capped at 1 MB; read and write timeouts are set. A body that is JSON `null`, or valid JSON followed by anything else, is rejected with `400`.
- Unauthenticated input is bounded: device IDs must match `[A-Za-z0-9_-]{1,32}`, device uuids are at most 256 bytes, each reported device detail is cut to 256 bytes and unknown sysinfo fields are dropped, and the login throttle never stores a name longer than an account name can be or evicts a lock that is in force. The number of device records is not limited.
- Known limitation: the login lock is per user name, so it can be used to keep a known name locked out.
- A token is revoked on logout, password change, and user disable/delete; it is replaced when the same user logs in again from the same device (same `id` and `uuid`); and it expires after 180 days without use. Expired rows are deleted at the next login.
- The server never serves as root. The image starts as root for one purpose: to read the owner of the data directory and become that user before the database or the listening socket is opened. A directory owned by root is handed to UID/GID 65532 and the server runs as 65532. This makes a host directory mounted at `/data` work as it is (version 0.1.0 ran as a fixed UID 65532 and failed on such a mount with SQLite's `unable to open database file`). Started with `--user`, the server runs as that user and changes nothing. Before opening the database the server checks that the data directory is writable and, if not, fails with a message that names the user and the remedy.
- The image has a Docker health check. The runtime image has no shell, so the binary checks itself (`rustdesk-api-server healthcheck`), probing loopback when `RDAPI_LISTEN` is a wildcard address and the configured address otherwise.

## 9. Error handling

- Every `/api/*` error is JSON `{"error": "..."}` with status 400 (malformed request), 401 (not logged in or invalid token), 403 (forbidden), 404 (not found), or 500 (internal; details go to the log only).
- Logging uses `log/slog` to stdout; heartbeats are not logged individually.
- On SIGTERM the server stops accepting requests, waits for in-flight requests, closes the database, and exits.

## 10. Testing

- `store`: read/write tests against a temporary SQLite file.
- `api` / `admin`: start the whole server with `httptest` and assert method, status code, and response shape for every endpoint in section 5. Emphasis on the points the surveyed project got wrong: POST methods, empty bodies from action endpoints, `/api/login-options` returning a JSON array, unknown `/api/*` paths returning JSON, the plain-text `sysinfo` response, and rejection of access to another user's guid.
- One end-to-end scenario: log in → get guid → add tag → add peer → change alias → list → delete; device sysinfo → login binds it → visible in `/api/peers`.
- A manual pass with a real 1.5.5 client before release (automated tests cannot replace this).

## 11. Release

Follows the practice in `SecretNest/VisualStore`:

- `ci.yml`: on push / PR, run `go vet` and `go test`, and build the image without pushing.
- Actions in both workflows are pinned to commit SHAs.
- `docker-publish.yml`: manual trigger; runs `go vet` and `go test` first and pushes nothing if they fail; version read from the `VERSION` file (overridable in the form); platforms `linux/amd64` + `linux/arm64`; tags are the version and optionally `latest`.
  - Push to `ghcr.io/secretnest/rustdesk-api-server` (`GITHUB_TOKEN`).
  - Push to `${ACR_REGISTRY}/secretnest/rustdesk-api-server` (org secrets `ACR_REGISTRY`, `ACR_USERNAME`, `ACR_PASSWORD`).
  - Provenance and SBOM off (ACR rejects attestation manifests).
- After the first publish, the GHCR package must be made public on GitHub, and the org secrets must be visible to this repository.
