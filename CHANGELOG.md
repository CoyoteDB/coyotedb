# Changelog

## 0.3.3 (2026-12-05)

**New**
- Update in Docker with one line, the same on every computer:
  `docker run --rm -u 0 -v /var/run/docker.sock:/var/run/docker.sock coyotedb/coyote:X.Y.Z update`.
  Paste it on each computer in the order it prints (the copies, the
  witness, the main computer last). On the main computer it first
  switches over to an updated copy by itself. It checks that the
  database is healthy and the order is right before it touches anything,
  makes the container again with every setting it had (only the image
  changes), keeps the old container aside until the new one is back, and
  never goes back to an older version on data a newer one ran on. If it
  stops halfway, run the line again. Docker Compose setups get the
  Compose steps printed instead. The manual steps still work.
- The control panel has an Update page: each computer's version, the
  order, which are done, and the line for the next one. The Overview
  says when the computers run different versions. Nothing is fetched
  from the internet.
- `coyote status --json` and the panel show each computer's version.

**Changed**
- In Docker, `coyote conninfo` prints the string for an app outside the
  container, with the `docker cp` line for the certificate (`--inside`
  gives the old one). `COYOTE_APP_HOSTS` tells it the outside addresses
  when the computers know each other only by container names.
- `coyote status` on a copy right after the main computer stops says the
  others are choosing a new main computer, instead of "Down".
- Moving in from `localhost` inside Docker says to use
  `host.docker.internal` (Docker Desktop) or the computer's address.
- Times on the command line and in the control panel are local, with the
  zone.
- Connect your app: the Node.js (pg) snippet tries each computer, so the
  app keeps working when the main computer changes; Prisma and Rails say
  plainly what they support. In Docker the panel prints the `docker exec`
  and `docker cp` lines, and the sign-in page the Docker sign-in command.
- Connect your app: every snippet on the page was run as printed against
  three computers in Docker, through a takeover, with the certificate
  checked. The Rails tab now says to leave `DATABASE_URL` unset (Rails
  reads it first and stops on a string with several computers); the
  Prisma tab says it carries on when another computer stops and connects
  again by itself once its own computer is back.

**Fixed**
- In Docker on a network whose addresses look like a home network
  (192.168.x or 10.x: a network you made with `--subnet`, or one Docker
  hands out once its usual range is used up), the control panel could
  not be opened from the computer, while the log said it could. It now
  opens like on Docker's default network. With `--network host` it stays
  on the computer only, as before.
- A computer that is starting no longer takes and then drops new
  database connections in its first second or two: its port stays
  closed until it is back in contact with the others, so psql and other
  apps given every computer's address go on to the next one instead of
  failing.
- The update line run without `--name` lists only CoyoteDB computers,
  not one-off helper containers that have finished, and its example
  names one it can update.
- Connect your app, `.env` tab: says to leave the quotes out for
  `docker run --env-file`, which keeps them as part of the string.
- In Docker, when `coyote conninfo` cannot know the address an app
  outside uses (the computers reach each other by container names, or by
  `host.docker.internal` on Linux), it now gives the exact
  `docker exec -e COYOTE_APP_HOSTS=...` line to run and the `-e` to add
  when making the container, and names each address once.

**Updating from 0.3.2**
- The normal update, or the new line. From 0.3.2 or
  earlier the main computer cannot yet see the other computers'
  versions, so on it the line asks you to confirm with `--yes` that the
  others are done.

## 0.3.2 (2026-12-04)

0.3.1's Docker image was published without the control panel; 0.3.2 puts
it back. Nothing else changed. Your data is not affected.

Carries PostgreSQL 18.7, the same as 0.3.1.

**Fixed**
- The Docker image serves the control panel again: the setup page (the
  sign-in link from `docker logs`), Add a computer, Connect your app and
  Move a database in. With 0.3.1 the link opened a page saying "The
  dashboard is not included in this build". The database itself worked;
  everything the command line does was unaffected.
- The image now builds the control panel from its source every time, and
  a release build stops if the panel is missing, so this cannot happen
  again.

**Updating from 0.3.1**
- The normal update (docker/README.md, "Updating to a new version"): one
  computer at a time, the same `docker run` with the new tag. Your data
  and settings stay as they are.

## 0.3.1 (2026-11-30)

Carries PostgreSQL 18.7, the same as 0.3.0. Only `coyote agent-setup` and
its printed next steps change; nothing in the database or failover code.

**Changed**
- Antigravity and Gemini CLI are one entry in `coyote agent-setup`: either
  name sets up both `.agents/mcp_config.json` (Antigravity CLI) and
  `.gemini/settings.json` (Gemini CLI), since each reads only its own;
  `--remove` with either takes both out. A project with `.agents`,
  `.gemini` or `GEMINI.md` picks it by itself.
- Antigravity was tested for real (Antigravity CLI 1.5.20): from the file
  `agent-setup` writes, it lists the 12 tools and answers through them.
  The next step now says to check with `/mcp` inside `agy`.
- The Antigravity app (2.36) was tested too: with the folder added as a
  project, a conversation there starts coyotedb and answered through the
  `status` tool. The next step says so.

**Updating from 0.3.0**
- Nothing to do beyond the normal update. Project files written by 0.3.0's
  `agent-setup` keep working.

## 0.3.0 (2026-11-30)

Carries PostgreSQL 18.7, the same as 0.2.0.

**New**
- `coyote agent-setup` also sets up Antigravity, Gemini CLI, Grok Build,
  OpenCode and VS Code (with `--tools vscode`), next to Claude Code, Codex
  and Cursor. `coyote agent-setup --print` shows the command for any other
  tool that speaks MCP. After writing, it gives one next step per tool.
- The instructions for the AI also go into an existing `CLAUDE.md` and
  into `GEMINI.md`, where those tools read them.
- How each tool was tried: Claude Code end to end; Codex, Cursor, Gemini
  CLI, Grok Build and OpenCode connected to the database; VS Code (1.148)
  connected, listed the 12 tools and ran them, without an account;
  Antigravity follows its maker's instructions and was not run.
- For VS Code, `agent-setup --tools vscode` writes the `.mcp.json` in the
  project folder, the file VS Code's Copilot chat reads and starts by
  itself. Chatting needs your own Copilot sign-in.
- Adding a computer is one paste. `coyote invite` (and `coyote invite
  --witness`), and Add a computer in the control panel, print one line for
  the new computer: Linux, Docker on Linux, Docker Desktop, or any computer
  in an open window. The Linux and Docker lines also make it start again
  after a restart. With Docker there is no address, name or port to type.
- A new computer in Docker Desktop no longer needs its address typed in:
  the database tells it the address it sees it at, after checking that it
  really is that computer.
- `coyote status` and the control panel say what to add next: a second
  computer, then a witness ("2 minutes").
- `coyote help witness` and the control panel say where a witness can run.
- More than three computers are tested: 4, 5 and 7 computers with data take
  over by themselves like 3 do, and no saved write was lost in 353,327
  checked. With 5, a copy takes over again after a second failure; with 7,
  after a third, as long as each comes after the last takeover finished
  (about half a minute). If the main computer and a copy stop at the same
  moment, the database waits for one of them, with every saved write.
- `coyote invite --code-only` prints just the code, for scripts.
- A database takes at most 9 computers with data. A 10th is refused at
  once with a plain message (and `coyote invite` says so before making a
  code); a witness can still be added.

**Fixed**
- A computer the database cannot reach (firewall, wrong address) is now
  refused in about 5 seconds with what to fix, and the same code still
  works. Before, it was let in and its `join` never finished.
- `coyote join` or `coyote witness` with a code, while `coyote setup` (or
  the Docker image) was waiting, said "Nothing to do". It now joins.
- When a new computer cannot copy the data, the message now says why
  (before: only "pg_basebackup failed").
- "No copy is safe to take over" now names the copies that may have the
  newest writes and says that starting them also brings the database
  back.
- "Needs attention" names every copy that is not responding, not just
  the first.
- A settings file `agent-setup` cannot edit (for example one with
  comments) no longer stops the other tools from being set up; it is
  listed as skipped with what to do by hand.
- The `inspect_schema` tool no longer reports 0 rows for a new table
  PostgreSQL has not counted yet.

**Updating from 0.2.0**
- One computer at a time, copies first, then the witness, a switch-over,
  then the old main computer: docker/README.md, "Updating to a new
  version". The database stays up and no saved write is lost.
- New computers can join while some computers still run 0.2.0. A new
  computer that gives no address (Docker Desktop) may then be told to add
  `--advertise`; with it, it joins.
- The limit of 9 computers with data is enforced once the computer that
  leads the database runs 0.3.0.
- Scripts that read the code out of the plain `coyote invite` text: use
  `coyote invite --code-only` (the text changed).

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
