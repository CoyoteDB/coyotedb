# Changelog

## 0.2.0 (2026-11-27)

Carries PostgreSQL 18.7, the same as 0.1.1.

**New**
- Coding agents (Claude Code, Codex, Cursor and other tools that speak
  MCP) can look at the database. `coyote mcp` is the server the tool
  starts on one of your computers; `coyote agent-setup` writes the tool's
  settings into a project (only with your yes, nothing secret in them);
  `coyote agent-guide` prints the guide the tool reads.
  - Read only by default: the tool can see the status, the databases and
    tables, run read-only SQL and get the connection string. Making
    databases, users and changes needs `coyote mcp --allow-writes`, which
    `agent-setup` adds only when you say yes; deleting data needs a second
    confirmation even then.
  - The read-only tools log in as their own read-only user,
    `coyote_reader`: it cannot write and cannot end or cancel your app's
    sessions. Stored password hashes and a live move's source password are
    refused or hidden (best effort).
  - With Docker: `docker exec -i coyote coyote mcp`. The tools hand the
    certificate over themselves, and `agent-setup` inside a container
    writes nothing and prints the commands to use instead.
- "Move a database in" in the control panel: paste the connection string
  of a PostgreSQL 12 to 18 database somewhere else, check it, then move it
  once or keep a live copy and switch over when you are ready. The
  password is kept only in memory. One move at a time per database.
- The control panel has a Coding agents page with the commands for
  Claude Code, Codex, Cursor and Docker.
- Connect your app shows a snippet per driver in a form that driver
  accepts (node-postgres, postgres.js, Prisma, Rails, psycopg, SQLAlchemy,
  Django, pgx, JDBC, Npgsql).

**Changed**
- The control panel, the setup page and the command line use the same
  plain words: computer, database, main computer, copy, witness (holds no
  data; it only helps the others agree), switch over, control panel.
- `coyote status` starts with one line: All good, Running on one copy,
  Switching over, Needs attention or Down, the same as the control panel.
  Then the computers and each problem with its next step. The technical
  view moved to `coyote status --details`. `coyote status --json` is
  unchanged.
- Exit codes, for scripts: `coyote status` now exits 1 when the database
  is Down (0 otherwise, 3 when CoyoteDB is not running here, as before).
  An unknown command or option exits 2 with one line and a suggestion.
- `coyote remove` and `coyote leave` ask you to type the computer's name
  first. `--yes` skips the question. Without a terminal and without
  `--yes` they do nothing and exit 2: scripts that ran them need `--yes`.
- A second `coyote up` on a running folder says so and exits 0 at once.
  `-h`, `--help` and `coyote help CMD` work on every command; a typo
  gets "Did you mean ...". `invite --ttl` takes days (`7d`).
  `--pg-cache` is remembered.
- When CoyoteDB is ready it says how to connect an app
  (`coyote conninfo`) and how to keep it running.
- The connection string from `coyote conninfo` waits as long as a
  computer holds new connections while there is no main computer
  (`connect_timeout=30` with the default settings, was 10), and on Linux
  gives up on a dead connection after 10 seconds
  (`tcp_user_timeout=10000`). Keep both as they are.
- Two computers without a witness: when the main computer is gone, the
  control panel now says the database waits until it is back (with every
  saved write) and how to add a witness. It no longer offers a switch-over
  that cannot be done. There is no by-hand takeover without a witness.
- Failing backups show Needs attention, never All good.

**Updating from 0.1.1**
- One computer at a time, copies first, then the witness, a switch-over,
  then the old main computer: docker/README.md, "Updating to a new
  version". The database stays up and no saved write is lost.
- While the main computer still runs 0.1.1, `coyote mcp` on an updated
  computer works, but its read-only tools say the read-only login is not
  ready yet and read nothing: the main computer makes `coyote_reader`
  once it runs 0.2.0. They work within seconds after the update.
- Scripts that read the plain `coyote status` output, rely on its exit
  code, or run `coyote remove` / `coyote leave`: see "Changed" above.

**Known limits**
- `coyote mcp` and `agent-setup` are tested with an MCP client in our
  tests (also through Docker), not yet with the real Claude Code, Codex
  or Cursor apps.
- New users for a project are made only from the main computer's
  `coyote mcp`; elsewhere the tool names the main computer.
- "Move a database in" is tested against real PostgreSQL 12 to 18, not
  against Supabase, Neon or Amazon RDS themselves.
- This release was tested on Linux and macOS; its new parts have not yet
  been run on Windows.
- No installers yet; Docker or a build from source.
- Copies are not backups: keep backups on another disk or in cloud storage.

## 0.1.1 (2026-11-25)

Carries PostgreSQL 18.7, the same as 0.1.0.

**Fixed**
- PostgreSQL minor updates (for example 18.7 to 18.8) now work one computer
  at a time, with the database up and no saved write lost. Before, a computer
  on the new PostgreSQL release was refused as "database programs changed",
  and a new computer on it could not join. Now a copy never copies a main
  computer that runs a newer PostgreSQL (it waits for its own update), a new
  computer must run the newest PostgreSQL of all the computers, and going back to
  an older one, another major version or an unknown build stays refused.
  The rule switches on once every computer runs 0.1.1.
- `coyote status --json` shows the PostgreSQL version of each computer that
  holds the database.

**Updating from 0.1.0**
- One computer at a time, copies first: docker/README.md, "Updating to a
  new version".

## 0.1.0 (2026-11-24)

The first release.

**What it does**
- Runs real, unchanged PostgreSQL 18 on 1, 2, 3 or more computers and keeps
  them in sync. A write counts as saved only once a copy has it too.
- When the main computer dies, another takes over by itself, usually in 12
  to 17 seconds in our tests. No saved write is lost. Two computers need a
  small witness for this (it holds no data; it only helps the others agree);
  three computers do it on their own.
- Apps connect to port 5432 on any computer with any Postgres driver; the
  connection goes to the current main computer, over TLS. While there is no
  main computer, a new connection waits up to 30 seconds instead of failing.
- New computers join with a one-time invite code. Traffic between computers
  uses mutual TLS. Works on a LAN, over Tailscale or another private network.
- A setup page and a control panel in the browser, and the same in the
  terminal: status, add a computer, switch over, change addresses, backups.
- Every problem has a code, a plain sentence and the exact fix
  (`coyote status --details`, `coyote explain CODE`), plus "Copy for your AI
  agent" in the control panel.
- Backups are on by default: every change within about a minute and a full
  copy each night, kept 7 days, to a folder or S3-compatible storage
  (encrypted). Restore to any moment into a new folder; `coyote backup check`
  proves a backup restores.
- `coyote migrate` moves an existing PostgreSQL 12 to 18 database in, once or
  as a live copy.
- An address never changes by itself: if a computer gets a new address,
  CoyoteDB says so and shows the one command (or button) that fixes it.

**How to run it**
- The Docker image `coyotedb/coyote:0.1.0`, one image for 64-bit Intel/AMD
  and ARM. Tested on Linux with Docker, Windows with Docker Desktop and Apple
  silicon Macs with Docker Desktop. See README.md and docker/README.md.
- From source: `go build -o bin/coyote ./cmd/coyote` (Go 1.27).

**Known limits**
- No installers yet; Docker or a build from source.
- Test it with your own app before you trust it with data you cannot lose.
  Copies are not backups: keep backups on another disk or in cloud storage.
