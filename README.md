# CoyoteDB

**PostgreSQL 18 that stays up.** Run it on 2 or 3 computers and they stay in
sync. If the main one dies, a copy takes over by itself, and no saved write
is lost. Your apps connect as they always do.

Website: https://coyotedb.com

> **Version 0.3.3.** Test it with your own app before you
> trust it with data you cannot lose, and keep backups (they are on by default).

## What it is

- One program, `coyote`. It runs real, unchanged PostgreSQL 18 for you.
- 1, 2, 3 or more computers. New computers join with a one-time invite code.
- Two computers need a small **witness** on a third for the copy to take
  over by itself. A witness holds no data; it only helps the others agree.
  With exactly two computers and no witness, if the main computer dies the
  database waits until it is back, with every saved write.
- Apps connect to port 5432 on any of the computers with any Postgres
  driver or tool; the connection is passed to the current main computer,
  over TLS.
- Traffic between the computers uses mutual TLS.
- Works over a LAN, Tailscale, or another private network.
- Linux, macOS and Windows; Linux is recommended for the computers that
  hold the database, and the Docker image gives you Linux on any computer.

## Quick start with Docker

The image is on Docker Hub as `coyotedb/coyote`, for 64-bit Intel/AMD
(amd64) and ARM (arm64) hosts: Linux with Docker, or Docker Desktop on
Windows and macOS (Apple silicon and Intel). Tags: `0.3.3` (this release;
use the same version on every computer), `latest` (the newest release),
`edge` (the main branch, not a release).

**Easiest: the setup page.** Run this on each computer:

```bash
docker run -d --name coyote --restart unless-stopped \
  --stop-timeout 120 --shm-size 256m \
  -p 127.0.0.1:7480:7480 -p 7481:7481 -p 5432:5432 -v coyote-data:/data \
  coyotedb/coyote:0.3.3 setup
```

Then get the sign-in link and open it in a browser on that computer:

```bash
docker logs coyote                     # shows the link (works once, for 2 minutes)
docker exec coyote coyote dashboard    # a fresh link, any time
```

The page lets you start a new database, or join one with an invite code
from a computer already in it, and asks for this computer's address. The
control panel then stays at `http://127.0.0.1:7480` on that computer.

**Prefer the command line?** First computer (replace `192.168.1.10` with an
address of this computer that the others can reach):

```bash
docker run -d --name coyote --restart unless-stopped \
  --stop-timeout 120 --shm-size 256m \
  -p 7481:7481 -p 5432:5432 -v coyote-data:/data \
  coyotedb/coyote:0.3.3 up --name node1 --advertise 192.168.1.10:7481

docker exec coyote coyote invite     # one-time code for the next computer
```

Each other computer:

```bash
docker run -d --name coyote --restart unless-stopped \
  --stop-timeout 120 --shm-size 256m \
  -p 7481:7481 -p 5432:5432 -v coyote-data:/data \
  -e COYOTE_INVITE=coyote-XXXX... \
  coyotedb/coyote:0.3.3 join --name node2 --advertise 192.168.1.11:7481
```

Then:

```bash
docker exec coyote coyote status     # which computer is the main one, are the copies healthy?
docker exec coyote coyote conninfo   # the connection string for your app
docker cp coyote:/data/coyote/ca.crt .
```

To try three database containers and a witness on one computer (from a copy
of this repository; it builds the image itself):

```bash
docker compose -f docker/docker-compose.yml up -d --build
```

The full guide (witness, the control panel, updating, Tailscale, things to
know) is in [`docker/README.md`](docker/README.md).

## Build from source

Needs Go (the version in `go.mod`). No C compiler.

```bash
go build -o bin/coyote ./cmd/coyote
./bin/coyote --help
```

`coyote` downloads the pinned PostgreSQL build on first start and checks it
against a checksum in the source.

The web control panel is built separately with Node (`dashboard/README.md`)
and embedded into the program; without it, a plain `go build` still works
and the program serves a short page instead.

Tests:

```bash
make test     # unit tests, no Postgres needed
make itest    # integration tests with real Postgres processes
make chaos    # kill / freeze / cut-off tests with a write checker
make check    # gofmt + vet + unit tests
```

## Docs

- [`docs/ARCHITECTURE.md`](docs/ARCHITECTURE.md): how it works and the
  safety rules
- [`docs/MIGRATE.md`](docs/MIGRATE.md): moving an existing Postgres database in
- [`docs/MIXED_OS.md`](docs/MIXED_OS.md): mixing operating systems
- [`docker/README.md`](docker/README.md): running CoyoteDB in Docker
- [`CHANGELOG.md`](CHANGELOG.md): release notes
- [`SECURITY.md`](SECURITY.md): security updates and reporting a problem

## Licence

Apache License 2.0, see [`LICENSE`](LICENSE) and [`NOTICE`](NOTICE).
PostgreSQL is under the PostgreSQL License.
