# CoyoteDB dashboard

The web dashboard that ships inside the `coyote` binary. The local agent serves
it. It is written for people who are not database experts. Every screen
answers one question: *is my data safe right now, and what should I do?*

- **Stack:** Preact + TypeScript (strict), built with Vite. No UI kit, no CDN,
  and no requests to anything except the local agent. Fonts are self-hosted
  (Aleo, Host Grotesk and Azeret Mono, all OFL; see
  `src/assets/fonts/LICENSES.txt`).
- **Contract:** [`API.md`](API.md) is the full `/v1` HTTP API: auth, SSE,
  error codes, which endpoints exist today and which are new.
  `src/api/types.ts` and `src/api/client.ts` mirror it, so change all three
  together.

Node ≥ 22.23.4 is required. On this machine, prefix commands with
`PATH="$HOME/.local/node/bin:$PATH"`.

## Run against the mock

```sh
npm ci
npm run dev        # Vite on http://127.0.0.1:4330, mock API on :4331
```

Open the sign-in link printed in the terminal. It is single-use and lasts
120 s, like the real `coyote dashboard`. To get a new one:
`curl http://127.0.0.1:4331/__mock/login-link`. In dev mode, a bar at the
bottom of the page switches scenarios.

To try the production build exactly as the agent will serve it (same CSP and
headers):

```sh
npm run build && npm run mock   # http://127.0.0.1:4330
```

Mock options: `--port`, `--scenario <id>`, `--quiet`. `MOCK_SPEED=4` makes timed processes
(setup, copying, failover) run faster.

`--real-features` (or `MOCK_REAL_FEATURES=1`) makes the mock serve exactly the
`features` of today's real agent (`GET /v1/version`): `setup`,
`invite_probe`, `invite_cancel`, `app_password`, `set_address`, `backups`, `migrate`
and `agents` (the agent kit, D71) are on;
the routes of the others answer 501 `not_yet_available` like the agent does
(rename, invite role, forced promote, cluster name, remote dashboard;
invites are listed as `data`, and a create with a
`cluster_name` is refused). Without it every feature is on, including the
forced promote. `/v1/agents*` answers 501 in both modes, like the agent.

In both modes the setup routes match the real agent (`internal/agent/setup.go`,
`dash_invite.go`): before this computer is a member only session, version,
setup, addresses, check-invite, create, join, reset and the stream answer,
and every other `/v1` route is 409 `not_set_up`. The step order is the
agent's (create: download, verify, prepare, start; join: download, verify,
contact, copy, follow; witness: contact, start; a later try skips the
download), the invite probe has the real shape (`reachable`, `via`,
`cluster_verified`, `wrong_cluster`, `tried`, `message`; no cluster name or
system), a stream opened before membership carries `setup` events only,
and `DELETE /v1/invites/{id}` answers 204 / 404 `unknown_invite` / 409
`secret_used` / `secret_expired` and lists the invite as `cancelled`. A
join named `node-a` stops with `duplicate_name`.

### Scenario presets

| id | What it shows |
|---|---|
| `fresh` | New install, setup wizard (start new or join) |
| `fresh-docker` | New install inside Docker: the agent suggests the container ID as the name (the field starts empty), the host address is asked for, backups stay in the Docker volume |
| `docker` | 2 nodes, this one in Docker: Settings and Coding agents show the container forms; its clock is UTC, so Backups shows the schedule converted to the browser’s time |
| `docker-one` | One computer in Docker, database `app` not empty: Connect (one address, `docker cp` for the certificate) and Move a database in (`host.docker.internal`, the command line way) |
| `docker-try` | The try-it compose file: three computers in Docker named `node1`..`node3`, no `COYOTE_APP_HOSTS`; Connect says those names may work only inside Docker and gives `docker exec 3f9c1a2b7d4e coyote conninfo` |
| `docker-try-env` | The try-it compose file with `COYOTE_APP_HOSTS` (ports 25432..25434): Connect prints the string `coyote conninfo` prints (`127.0.0.1` hosts, `sslrootcert=./coyote-ca.crt`), no choice per computer (D89) |
| `docker-utc` | Docker, copy down, backups failing, a one-way address: the agent's texts carry UTC times and the panel shows the browser's time in their place (D89) |
| `single` | One computer, no copy |
| `two-healthy` | Main node + copy, in sync |
| `two-copy-down` | Copy not responding: "running on one copy" |
| `two-main-down` | 2 nodes, no witness, main gone, seen from the copy: the real agent's problems (no leader). With `--real-features`, no switch-over is offered (the "start it again" text); without, the forced switch-over with typed confirmation |
| `two-witness` | 2 data computers + witness |
| `three-healthy` | 3 data computers |
| `failover` | Automatic takeover in progress; finishes by itself |
| `rejoining` | A copy re-copying data, with progress |
| `needs-reclone` | A copy that was away too long |
| `needs-attention` | A copy whose database keeps stopping (agent state `needs-attention`) |
| `no-quorum` | Not enough computers to agree; database paused |
| `platform-mismatch` | Join from a different OS/CPU: `mixed_os_off`, "join anyway" ends in `platform_mismatch`, witness works |
| `invite-bad` | Expired/garbled codes caught on paste; join fails "already used" |
| `join-unreachable` | The invite check gets no answer; the join stops with `unreachable` |
| `join-wrong-cluster` | Another machine answers on the invite's address (`wrong_cluster`) |
| `unfinished-join` | An earlier join did not finish (state `failed`, `unfinished_join`) |
| `update-mixed` | Update, in Docker: 3 data computers, opened on `node-b` (0.3.3); `node-a` (main) and `node-c` on an earlier version: `node-c` is next |
| `update-last` | Update: only the main computer left, on an earlier version: its line gets `--yes` |
| `update-done` | Update: every computer runs 0.3.3; typing a newer version starts again with the copies |
| `update-native` | Update as `update-mixed`, not in Docker: the order and versions, no line, a link to the update steps |
| `update-two-witness` | Update: 2 data computers + a witness; the copy is updated, the witness is next |
| `update-single` | Update: one computer (0.3.3): the database is down while it restarts |
| `agent-down` | The agent stops answering (lost-contact and unreachable states) |
| `backups-first` | Backups just on, no full backup yet (a fresh create starts here too) |
| `backups-attention` | Saving changes fails (a USB drive that is gone): "needs attention" |
| `backups-off` | Backups turned off |
| `backups-s3` | Cloud storage, encrypted, with a backup key |
| `backups-incomplete` | One full backup is incomplete |
| `backups-check-fails` | A backup check finds damage |
| `backups-witness` | The dashboard opened on a witness (no backups there) |
| `migrate-running` | Move a database in: a one-time move copying (resume on reload) |
| `migrate-live` | A live copy in sync, ready to switch |
| `migrate-live-replace` | A live copy into `app`, which is not empty: the switch asks for the database's name |
| `migrate-look-failed` | The first look at the cluster fails; the page tries again by itself and shows the live copy |
| `migrate-live-elsewhere` | A live copy that runs on the main node `node-a` (this is `node-b`) |
| `migrate-cutover-pending` | A switch stopped partway: switch again or cancel |
| `migrate-cancel-pending` | A cancel stopped partway: cancel again |
| `migrate-done` | A finished move: the result and "Change your app to use this" |
| `migrate-failed` | A move that failed (`main_changed`), with what is left behind |
| `migrate-not-main` | This computer is not the main node: a live copy is not possible here |
| `migrate-busy` | Another move holds the cluster's lock (`coyote migrate on node-a`) |
| `migrate-witness` | The page opened on a witness (`not_data_node`) |

Every Docker scenario reports the container ID `3f9c1a2b7d4e` (`GET /v1/version`
`container_id` and the session-less `GET /v1/sign-in-help`, D89): the panel's
`docker exec` and `docker cp` lines use it, and the sign-in page shows the
Docker command even in a browser that never signed in. The coding agents'
MCP command keeps the name `coyote` (a tool stores it; the ID changes when
the container is made again).

Backups in the mock (`mock/backups.mjs`): folder paths starting `/mnt/`,
`/Volumes/` or `/media/` are another disk, `/readonly…` cannot be written,
`/full…` is too full; the S3 secret `wrong` and the bucket `missing` are
refused, an endpoint with `nowhere` cannot be reached. A restore into
`/var/lib/coyote`, `/etc…` or `/home/sam/notes` is "not empty".

Moving a database in, in the mock (`mock/migrate.mjs`): the password
`wrong` is refused, a host starting `nowhere` cannot be reached, a host
`new.example` runs PostgreSQL 19 (too new), anything not shaped like a
connection string is a bad string. The source database's name picks the
case: `postgis` needs a missing extension (cleared by "leave it out"),
`nowal` cannot be live-copied (`wal_level`), `big` is 5 GB (live copy
recommended), `slow` copies ten times slower (for Cancel), `mismatch` fails
the check against the source. After one finished move, database `app` is
"not empty" until "Replace what is there". The mock never keeps the
password.

Mock-only routes (`/__mock/*`): `scenarios`, `scenario` (POST `{id}`),
`login-link`, `codes` (sample valid, expired, garbled and messy invites),
`expire-sessions`, `features` (GET, or POST `{"real": true|false}` to switch
real-features mode), `update` (POST `{"name", "version"}`: that computer runs
the update line; the main computer first switches over to a following copy,
then the computer restarts and comes back on that version).

In the mock, "Change addresses" succeeds for an address on port 7481 of a
computer that is up, and fails for one in a documentation range
(`192.0.2.x`, `198.51.100.x`, `203.0.113.x`).

## Checks

```sh
npm run typecheck   # tsc --noEmit, strict
npm run lint        # eslint (typescript-eslint strict + react-hooks)
npm test            # vitest: health sentences per scenario, invite codec (Go test vector), formatting, snippets, wording, setup failures, update order
npm run build       # typecheck, vite build to dist/, gzip size report (fails above 400 KB)
npm run e2e         # Playwright against the mock serving dist/ (run build first)
```

`npm run e2e` goes through the wizard (create, join, bad codes, try again /
start over, mixed OS and witness, unreachable and wrong cluster, duplicate
name, unfinished join), every scenario in light and dark, every screen, and the
switch-over, promote, remove, settings, new password, CA certificate
download, change addresses and session flows, plus one pass in
real-features mode (screens and the setup page), and cancelling an invite. Each page gets axe
WCAG 2.1 AA checks, a sideways-scroll check and a CSP-violation check.
Screenshots at 360, 768 and 1440 px go to `screenshots/` (git-ignored). The
first run needs `npx playwright install --only-shell chromium`.

## How the embed works

`embed.go` is `package dashboard`:

- `//go:embed all:dist` embeds the build output.
- `FS()` returns it rooted at `dist/`.
- `Built()` reports whether `index.html` is there.
- `Fallback` (with `FallbackCSP`) is a self-contained page saying the
  dashboard was not included in this build.

`dist/` is git-ignored except for `dist/.gitkeep`, so `go build ./...` works
without Node and serves the fallback page. That is for developers only.
A release build uses `-tags release` (`release.go`, D86): it does not
compile unless `dist/index.html` and `dist/assets/` exist, so it can never
carry the fallback page. The Docker image builds this folder from source
itself (`npm ci && npm run build` in a pinned Node image) and never takes
`dist/` from the build machine. `make release-check` builds the panel and
runs the release-tagged tests (`release_test.go`, and the served-page
check in `internal/agent`).

`npm install` writes `node_modules/go.mod` (`scripts/go-ignore.mjs`) so that
`go vet ./...` skips a `.go` file that ships inside one npm package.

Serving rules (API.md §16 and §2.5):

- Files come from `FS()`, and any other GET outside `/v1/` gets
  `index.html`.
- `assets/*` (hashed names) is cached immutable; everything else is
  `no-cache`.
- Every response gets the strict CSP and security headers. The build has no
  inline scripts, so the CSP needs no `unsafe-inline`.

## What the Go side still has to implement

Exists today (`internal/agent/api.go`): `GET /v1/status`,
`POST /v1/invites`, `DELETE /v1/members/{node}`, `POST /v1/leave`,
`POST /v1/switch`, `GET`/`POST /v1/settings` and `/v1/dev/*`.

New (details in API.md, checklist in API.md §18):

1. Serve the dashboard (`dashboard.FS()`, SPA fallback, headers).
2. Session auth:
   - `POST /v1/session/links` (bearer only), the `coyote dashboard` command,
     and `POST`/`GET`/`DELETE /v1/session`.
   - Cookie accepted alongside the bearer token.
   - CSRF + Origin check and the Host allowlist.
3. Agent runs before setup:
   - `GET /v1/setup` and `GET /v1/addresses`.
   - `POST /v1/setup/check-invite`, `create`, `join` and `reset`, with step
     progress.
4. `GET /v1/stream` (SSE: status, setup, activity).
5. Additive status fields:
   - `cluster.{name,platform,stale}`
   - `nodes[].{platform,joined_at,last_seen,lag_seconds,eligible,eligible_reason,agent_version}`
   - `health.{failover_code,writes_blocked,writes_blocked_since,degrade_in_ms,switching,promote}`
6. `GET /v1/events` (activity log).
7. Invites: the `role` field and response fields; `GET /v1/invites` and
   `DELETE /v1/invites/{id}`.
8. `POST /v1/promote` (forced promote with `accept_data_loss`).
9. `GET`/`PATCH /v1/node` (dashboard access from other devices).
10. `GET /v1/connection` and `POST /v1/connection/reveal`.
11. The `cluster_name` setting, `PATCH /v1/members/{node}` (rename) and
    `GET /v1/version`.
12. M7: `/v1/backups*` is served (D63, D65; `mock/backups.mjs` plays every
    state). `/v1/agents*` stays 501 `not_yet_available` (D71 has no HTTP
    endpoint); the Coding agents page explains `coyote agent-setup` and
    calls no route.

The UI tolerates the fields that are not there yet: with only today's
`/v1/status`, the overview still works.

## Layout

```
API.md              the HTTP contract
embed.go            Go embed of dist/
index.html          entry (no inline scripts)
public/             favicon, theme-init.js (theme before first paint)
src/api/            types + typed client (mirror of API.md)
src/lib/            pure logic: health summary, invite codec, formatting, snippets, wording, problems
src/components/     UI pieces, node diagram, icons, ProblemBanner (problems with a code, API.md §5.1:
                    plain line, Show details, Copy for your AI agent, Use <new address>)
src/screens/        wizard, overview, add, connect, switch over, settings, activity, backups, agents, update, states
src/styles/         tokens (from the site) + app CSS
mock/               dependency-free mock agent (node mock/server.mjs); problems.mjs: problem
                    texts for the address-changed and address-one-way scenarios
tests/unit, tests/e2e
scripts/            dev runner, dist cleaner, size budget, go-ignore
```
