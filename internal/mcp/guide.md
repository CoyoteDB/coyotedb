# CoyoteDB guide for coding agents

CoyoteDB is real PostgreSQL 18 in one program, `coyote`. It runs on one, two,
three or more computers. One computer, the **main computer**, takes the writes;
the others keep live **copies** and one of them takes over when the main computer
stops, without losing a saved write. A **witness** is a small computer that
holds no data; it only helps the others agree.

## Connecting an app

- Apps log in as a normal user (never the superuser), over TLS only, with the
  server checked against the database's own certificate:
  `sslmode=verify-full&sslrootcert=<ca file>`.
- Every data computer has a client port (default 5432) that forwards to the
  main computer. The connection string lists all of them with
  `target_session_attrs=read-write`, so a libpq-style driver (psql, psycopg,
  Go pgx, JDBC with its own URL form) keeps connecting when one is down.
  Drivers that take one host (most Node.js drivers, Prisma) use one of them.
- `coyote conninfo` prints the shared app user's connection string. The MCP
  tools `get_connection_string`, `create_app_user` and `apply_project_plan`
  return one with the exact env-file line.
- On another computer: copy the CA file there and point `sslrootcert` at it.
- The connection string holds a password. Keep it in the project's env file
  (`.env`, `.env.local`), make sure `.gitignore` lists that file, and never
  commit it, log it, or paste it into code.

## The MCP server: `coyote mcp`

A coding tool starts `coyote mcp` on one of the database's computers (stdio). It
talks to the CoyoteDB running there. `coyote agent-setup` writes the config
for Claude Code and VS Code (both `.mcp.json`), Codex (`.codex/config.toml`),
Cursor (`.cursor/mcp.json`), Antigravity / Gemini CLI as one entry (both
`.agents/mcp_config.json` for Antigravity CLI `agy` and `.gemini/settings.json`
for Gemini CLI, since each reads only its own), Grok Build
(`.grok/config.toml`), OpenCode (`opencode.json`) and a block in `AGENTS.md`
(and `CLAUDE.md`, `GEMINI.md` where those tools read it); `--remove` takes it
out again, `--dry-run` shows what it would write, `--print` gives the command
for any other tool. The person, not the AI, runs it: it decides whether the
AI may make changes.

**In Docker** the coding tool on the host starts the server in the container:
`claude mcp add coyotedb -- docker exec -i coyote coyote mcp` (Codex: `codex
mcp add coyotedb -- docker exec -i coyote coyote mcp`; others: the command
`docker`, the arguments `exec -i coyote coyote mcp`; `--allow-writes` at the
end turns changes on). The app runs outside the container, so `ca_file` in
the tools' answers is a path it cannot open: save `ca_certificate` from the
answer as a file in the project and point `sslrootcert` at it.

Tools that only read (always on):

| Tool | What it does |
|---|---|
| `status` | Health in plain words: main computer, copies, problems with codes and fix commands |
| `explain_problem` | The long form of a problem code (`coyote explain CODE` offline) |
| `list_databases` | Databases, owners, sizes |
| `inspect_schema` | Tables, columns, types, keys, indexes, constraints, extensions |
| `run_readonly_sql` | One statement in a read-only transaction; rows and size are capped |
| `get_connection_string` | The shared app user's connection string and env line |
| `plan_project_database` | A step-by-step plan for a project's database; changes nothing |

Tools that change things (off unless the person turned them on):

| Tool | What it does |
|---|---|
| `apply_project_plan` | Creates the project's database and user; returns the env line and your steps |
| `create_database` | An empty database only its owner and its users can reach |
| `create_app_user` | A login for one database: `owner`, `read_write` or `read_only` |
| `apply_migration` | SQL in one transaction; deleting data needs `confirm_destructive` |
| `make_backup` | A full backup now (backups must be set up: `coyote backup on`) |

Prompt: `plan_project_database` walks the AI through look, plan, ask, apply.

## Safety defaults

- **Read-only unless allowed.** Changes are on only when the tool's config
  runs `coyote mcp --allow-writes`, which `coyote agent-setup --allow-writes`
  writes when the person says yes. Without it, change tools answer with how
  to turn them on and change nothing.
- **Read-only SQL is enforced by PostgreSQL**, not by reading the SQL: a
  read-only transaction that has already taken its snapshot, one statement
  per call, always rolled back, with a time limit. It runs as a separate
  read-only login (`coyote_reader`) that can read every database but
  cannot change anything, create tables, or end or cancel the app's
  connections.
- **Deleting data needs a yes.** `apply_migration` refuses DROP, TRUNCATE,
  DELETE or UPDATE without WHERE, dropping a column, DO blocks and CALL
  unless `confirm_destructive` is true; set it only after the person agreed,
  and offer `make_backup` first.
- **Plan first.** For a new project: `plan_project_database`, show the plan,
  wait for a yes, then `apply_project_plan`. The server never edits project
  files; writing the env file, wiring the ORM and running migrations are the
  AI's steps.
- **Users get the least they need.** `create_app_user` makes a login for one
  database. Its password is shown once and kept nowhere else.
- Creating a user needs the main computer (the app user may not create
  users; the superuser logs in only on that computer's own PostgreSQL).

## When something fails

Every answer says what to do next. `status` names problems with stable codes
(for example `address_gone`, `no_main`, `writes_waiting`) and the exact
command that fixes each. While the main computer changes (a few
seconds), calls may fail; try again after `status` names a main computer.

Plain words for people: "main computer", "copy", "witness", "computer", "database".
