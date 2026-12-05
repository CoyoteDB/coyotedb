# CoyoteDB in Docker

Run CoyoteDB as a Linux container on any computer that has Docker: Linux, a
Mac or a Windows PC. Every computer then runs the same Linux and the same
PostgreSQL 18 build, whatever the host is. Linux is the recommended system
for computers that hold the database, and this is the easy way to get it on
a Mac or a Windows PC.

Run one container on each computer.

## 1. Get the image

The image is on Docker Hub as `coyotedb/coyote`, one image for 64-bit
Intel/AMD (amd64) and ARM (arm64); Docker picks the right one. Tested on
Linux (Intel/AMD) with Docker, Windows with Docker Desktop, and Apple
silicon Macs with Docker Desktop:

```bash
docker pull coyotedb/coyote:0.3.3
```

Tags: `0.3.3` is the newest release (use the same version on every
computer), `latest` the newest release, `edge` the main branch (not a
release), and `sha-<commit>` one fixed build.

All commands below use `coyotedb/coyote:0.3.3`. To build the image yourself
instead, see "Build the image yourself" near the end.

## 2. Easiest: the setup page

On each computer, start the container with `setup`. It needs no address and
no invite code on the command line: you give those on the page.

```bash
docker run -d --name coyote --restart unless-stopped \
  --stop-timeout 120 --shm-size 256m \
  -p 127.0.0.1:7480:7480 -p 7481:7481 -p 5432:5432 -v coyote-data:/data \
  coyotedb/coyote:0.3.3 setup
```

Then get the sign-in link and open it in a browser **on this computer**:

```bash
docker logs coyote                     # shows the link (works once, for 2 minutes)
docker exec coyote coyote dashboard    # a fresh link, any time
```

The page asks:

- **Start a new database, or join one.** To join, paste an invite code made
  on a computer that is already in: "Add a computer" in its control panel,
  or `docker exec coyote coyote invite`.
- **A name**, and **backups** (new database only).
- **This computer's address.** coyote runs inside Docker and cannot see it,
  so type the computer's LAN address (like `192.168.1.10`) or its Tailscale
  address (`100.x.y.z`). The page leaves Docker's own addresses
  (`172.17.x.x`) out, and refuses `127.0.0.1` and the container's own
  address, which other computers cannot reach.

Leave the command as it is: when Docker restarts the container (or you run
the same command again on the same volume), `setup` sees this computer is
already set up and just starts it.

**The control panel** stays at `http://127.0.0.1:7480` on this computer.
Sign in with a fresh link from `docker exec coyote coyote dashboard`.

How it is kept safe:

- The port is published on the host's `127.0.0.1` only, so no other
  computer can reach it.
- Nothing gets in without a one-time sign-in link (single use, 2 minutes),
  which only a command inside the container can make.
- The page is plain HTTP. That is why it must never be published on
  `0.0.0.0` (`-p 7480:7480`).
- Inside the container the page listens on `0.0.0.0:7480` because the image
  sets `COYOTE_DASHBOARD_LISTEN=0.0.0.0:7480`. coyote uses that only inside
  a container on Docker's own network (not with `--network host`). To turn
  it off: `-e COYOTE_DASHBOARD_LISTEN=` (then there is no page from the
  host; use the command line way below).

**The control panel from another computer:** do not publish the port
wider. Use an SSH tunnel from that computer, then open the link there:

```bash
ssh -L 7480:127.0.0.1:7480 you@this-computer
# in that SSH session: docker exec coyote coyote dashboard
```

With Tailscale on both computers, the same tunnel works over the Tailscale
address (`ssh -L 7480:127.0.0.1:7480 you@100.x.y.z`).

**The sign-in link is in `docker logs`.** Anyone who can read this
container's logs (Docker's log files on this computer, or a log collector
you set up) sees it. It is still of no use to them: it works once, for 2
minutes, and only from a browser on this computer. If you would rather no
link ever reached the logs, use the command line way below: `up`, `join`
and `witness` print none, and `docker exec coyote coyote dashboard` prints
one only to your terminal.

## 3. The command line way: first computer

Replace `192.168.1.10` with an address of **this computer** that the other
computers can reach (its LAN address, or its Tailscale address
`100.x.y.z`).

```bash
docker run -d --name coyote --restart unless-stopped \
  --stop-timeout 120 --shm-size 256m \
  -p 7481:7481 -p 5432:5432 -v coyote-data:/data \
  coyotedb/coyote:0.3.3 up --name node1 --advertise 192.168.1.10:7481
```

Then get an invite code for the next computer (it works once, for one
hour):

```bash
docker exec coyote coyote invite
```

## 4. The command line way: each other computer

**Quickest (Docker on Linux):** `docker exec coyote coyote invite` (add
`--witness` for a witness) prints one line for the new computer, under
"Linux with Docker". Paste it there as it is:

```bash
docker run -d --name coyote-witness --restart unless-stopped --stop-timeout 120 --network host -v coyote-witness:/data coyotedb/coyote:0.3.3 setup; echo coyote-XXXX... | docker exec -i coyote-witness coyote witness
```

It starts the container, hands it the code through a pipe (the code is not
in `docker inspect` or on any command line) and prints each step until the
computer has joined. `--network host` lets CoyoteDB see the computer's own
address, so there is nothing to type. The restart policy starts it again
after a restart. If the other computers cannot reach it, it says so in one
sentence, nothing is changed and the same line works again once that is
fixed. On Docker Desktop (Mac, Windows) `--network host` does not reach the
computer's own network: use the "Docker Desktop" line instead, also printed by `invite`. Paste it
in the Mac Terminal, or in PowerShell on Windows (not cmd):

```bash
docker run -d --name coyote-witness --hostname "$(hostname)" --restart unless-stopped --stop-timeout 120 -p 7481:7481 -v coyote-witness:/data coyotedb/coyote:0.3.3 setup; echo coyote-XXXX... | docker exec -i coyote-witness coyote witness
```

It publishes port 7481 with the same number on both sides. Inside the
container CoyoteDB only has the container's own address, so it gives
none, and your database looks for it at the address it sees that
computer at; when the computer answers there (proven with its key), it
joins with that address and says "Using ADDRESS: the address your
database sees this computer at." Port 7481 of that computer must be free
and reachable from the other computers. In Windows PowerShell 5.1 the
line works as printed (`;`, `"$(hostname)"` and the pipe to `docker exec
-i`); cmd does not fill in `$(hostname)`. `--hostname "$(hostname)"`
gives the container the computer's own name, so it shows up under that
name (lowercase, up to the first dot), not a random container id; if
another computer in the database already has that name, the join is
refused and says so: run the `echo CODE | docker exec -i …` half again
with `--name NAME` at the end (the same code still works). If the
computer it joins through (the first address in the invite) runs in
Docker Desktop itself, that computer sees every connection as coming from
Docker's own network and cannot find the address: give it with
`--advertise` (the form below).

The same with every choice written out:

```bash
docker run -d --name coyote --restart unless-stopped \
  --stop-timeout 120 --shm-size 256m \
  -p 7481:7481 -p 5432:5432 -v coyote-data:/data \
  -e COYOTE_INVITE=coyote-XXXX... \
  coyotedb/coyote:0.3.3 join --name node2 --advertise 192.168.1.11:7481
```

A **witness** holds no data; it only helps the others agree. With two
computers that hold the database, a witness on a third (any small
computer) lets the copy take over by itself when the main computer dies.
It needs only the cluster port:

```bash
docker run -d --name coyote-witness --restart unless-stopped \
  -p 7481:7481 -v coyote-witness:/data \
  -e COYOTE_INVITE=coyote-XXXX... \
  coyotedb/coyote:0.3.3 witness --name witness --advertise 192.168.1.12:7481
```

With exactly two computers and no witness, if the main computer dies the
database waits until it is back, with every saved write. Add a witness and
the copy takes over by itself.

Leave the command as it is: when Docker restarts the container, `join` and
`witness` see this computer already joined and just start it. The code goes
in `COYOTE_INVITE` (or `--invite-file FILE` from a mounted file), not on the
command line, where other programs could read it.

## 5. Use it

```bash
docker exec coyote coyote status            # which computer is the main one, are the copies healthy?
docker exec coyote coyote conninfo          # the connection string for your app
docker cp coyote:/data/coyote/ca.crt .      # the certificate your app checks
```

Point your app at the connection string, with `sslrootcert` set to the
`ca.crt` you copied. Port 5432 on any of the computers passes the
connection to the main computer.

To open a superuser `psql` inside the container (`psql` is in the image):

```bash
docker exec -it coyote psql "$(docker exec coyote coyote conninfo --admin)"
```

## Try it on one computer

`docker-compose.yml` runs 3 database containers and a witness on this
computer. It is for trying CoyoteDB out; it does not survive this computer
dying. It needs a copy of this repository and builds the image itself (a
few minutes the first time).

```bash
docker compose -f docker/docker-compose.yml up -d --build
docker compose -f docker/docker-compose.yml exec node1 coyote status
docker compose -f docker/docker-compose.yml exec node1 coyote conninfo
docker compose -f docker/docker-compose.yml cp node1:/data/coyote/ca.crt .
```

Apps on this computer connect to `localhost:5432`, `5433` or `5434`.
Remove it all, data included:

```bash
docker compose -f docker/docker-compose.yml down -v
```

## Updating to a new version

A new CoyoteDB release (and with it a new PostgreSQL 18 minor version,
which brings PostgreSQL's security fixes) goes on one computer at a time.
The database stays up the whole time and no saved write is lost: the
copies first, then a planned switch-over, then the old main computer. Our
test in `test/docker` does exactly this with writes running all the time.

The release notes (`CHANGELOG.md`) say when a release needs anything more.
Never go back to an older version on a computer that already ran the newer
one.

### The one line (from 0.3.3)

On each computer, the same line (`0.3.3` stands for the new version):

```bash
docker run --rm -u 0 -v /var/run/docker.sock:/var/run/docker.sock coyotedb/coyote:0.3.3 update
```

Start on any computer. The line says which computer is next; paste it
there, and so on. It does the steps below by itself:

- It finds this computer's CoyoteDB container. With more than one, it
  lists them; run it again with `--name CONTAINER`.
- It checks that every computer answers and every copy follows the main
  computer, and that the order is right: the copies and the witness
  first, the main computer last. If something is still settling it waits
  up to a minute; if not, it says why and changes nothing.
- On the main computer it first switches over to an updated copy.
- It makes the container again with every setting it had (ports, volume,
  networks, restart policy, environment); only the image changes. The
  old container waits aside as `NAME-before-update` until the new one is
  back, then it is removed. The data volume is never touched.
- With only one computer holding the database, the database is down
  while it restarts; the line asks you to confirm (`--yes`).
- Already on that version: it says so. An older version than the one
  running: refused.
- If the new version cannot start, the old container is put back as it
  was. If it stopped halfway (power, Ctrl-C), run the same line again: it
  picks up where it was.

The control panel's **Update CoyoteDB** page shows each computer's
version and the line for the next one.

Why `-u 0` and the socket: the line runs as a short-lived container of the
new image that asks Docker to stop, make and start your container. That
needs the Docker socket, which only root may use. It runs once and is
removed. If you would rather not give a container the socket, use the
steps below; they do the same by hand.

**Docker Compose:** the line does not change containers Compose runs (the
file would still name the old image). Run it anyway and it prints the
Compose steps for your project: set the new tag in the file (or
`COYOTE_IMAGE`), then `docker compose up -d --no-deps SERVICE` one
service at a time in the printed order, with the switch-over before the
main computer.

**Updating from 0.3.2 or earlier:** an older main computer cannot see
which version the other computers run, so on it the line asks you to
confirm with `--yes` that you updated the others first.

**Going back.** There is no undo. Once a computer is back on the new
version, the line removes its old container, and the line of an older
version refuses ("Going back to an older version is never done ...
Nothing was changed"; 0.3.2 and earlier have no line at all). If you
start a copy on the older version by hand anyway:

- when the new version brought a newer PostgreSQL, that copy does not
  copy the main computer: it waits, its database stopped, and
  `coyote status` says to update it;
- with the same PostgreSQL, it follows the main computer again.

Either way, run the new version's line on it and it is back on the new
version. In our tests no saved write was lost in either case. Going back
on the main computer, or on every computer, was not tested: do not.

If you switched over by hand before running the line on the old main
computer, run the line there as usual: it updates it, also while it
waits for a newer PostgreSQL.

### By hand

**0. Before you start.** Every computer healthy, and the new image on every
computer (pulling takes the longest; do it first):

```bash
docker exec coyote coyote status          # main computer, copies "following", no "!" lines
docker pull coyotedb/coyote:0.3.3         # on every computer
```

(`0.3.3` stands for the new version's tag throughout.)

**1. Each copy, one at a time.** On a computer that `coyote status` shows
as a copy (not the main one):

```bash
docker stop coyote        # stops PostgreSQL cleanly (give it the time it needs)
docker rm coyote          # the container only; the data stays in the volume
```

Then start it again with exactly the same `docker run` line you used to set
this computer up (the same volume, ports, name and `--advertise`); only the
image tag changes. For the setup page way that is:

```bash
docker run -d --name coyote --restart unless-stopped \
  --stop-timeout 120 --shm-size 256m \
  -p 127.0.0.1:7480:7480 -p 7481:7481 -p 5432:5432 -v coyote-data:/data \
  coyotedb/coyote:0.3.3 setup
```

`join` and `setup` need no invite code here: a volume that already joined
just starts. Then wait until `docker exec coyote coyote status` shows this
computer as a copy that is following again, before you go on to the next
computer. That takes seconds when the copy was only briefly away.

With only two computers that hold the database, writes wait while their one
copy restarts (a few seconds) and then carry on. If it stays away longer
than 30 seconds, writes carry on saved on the main computer alone until the
copy is back (`coyote status` says so); wait for it before step 3.

**2. The witness**, if you have one: the same three commands on its
computer (its own `docker run` line, `witness`, no port 5432).

**3. Switch over to an updated copy.** On any computer:

```bash
docker exec coyote coyote switch --to node2      # a copy you already updated
```

The switch-over waits until that copy has every saved write, stops the old
main computer and only then lets the new one take writes. Apps see their
connections closed once and reconnect; a new connection waits for the new
main computer instead of failing.

**4. The old main computer,** now a copy: step 1 on it. When the new
release brings a newer PostgreSQL, this computer does not copy the new main
computer until it is updated (a copy must never run an older PostgreSQL
than the main computer); `coyote status` says it waits. Update it right
away; it then catches up by itself.

Copies first matters: a switch-over to an updated copy is refused while
another copy still runs the older PostgreSQL ("Update node3 first"), and a
new computer must run the newest PostgreSQL of all the computers to join.

**5. Check.** Every computer on the new version, and healthy:

```bash
docker exec coyote coyote version
docker exec coyote coyote status
```

**Only one computer holds the database:** there is no copy to take over,
so the database is down while the container restarts (seconds):
`docker stop`, `docker rm`, `docker run` with the new tag. No saved write
is lost.

## Things to know

**Give the address.**

- The setup page asks for it. On the command line it is `--advertise` (or
  `COYOTE_ADVERTISE`) with the host's address and the cluster port, like
  `192.168.1.10:7481`.
- Inside a container, coyote only sees Docker's private address (like
  `172.17.0.5`), which other computers cannot reach. It notices it runs in
  a container and refuses to start a new database on such an address.
- Keep the ports the same inside and outside (`-p 7481:7481`,
  `-p 5432:5432`): the address you give is also what apps on other
  computers are told to use.

**If the host's address changes.** coyote never changes an address by
itself. `coyote status` and the control panel say `address_gone`, show the
old and the new address, and give the exact command. Either:

- run `coyote node set-address NODE NEWHOST:7481` on any computer (a
  container started again with its old `--advertise` keeps that new
  address), or
- remove the container and run it again with the new `--advertise`. The
  data stays in the volume, and the same `join` command works without an
  invite code: a volume that already joined just starts.

**On Linux you can skip the ports and the address** with
`--network host`. Then coyote sees the real network, picks the address
itself at the first start (Tailscale first) and keeps it. The container
then also uses this computer's 127.0.0.1 ports 7432 (PostgreSQL) and 7480
(control panel), so do not also run coyote outside Docker on it. Docker
Desktop (Mac, Windows) needs the `-p` form.

**Keep the data in a named volume** (`-v coyote-data:/data`), not in a
folder of your computer (`-v ./data:/data`).

- On Docker Desktop a folder of your Mac or PC is shared into Docker's
  Linux system through a file-sharing layer: much slower for a database,
  and it does not give PostgreSQL the file permissions, locks and
  flush-to-disk guarantees it relies on. A named volume lives on Docker's
  own Linux disk.
- On a Linux host a folder works if it belongs to user 10001
  (`sudo chown 10001:10001 ./data`), but a named volume is still simpler.

**Stopping takes a few seconds; let it.** `docker stop` asks coyote to stop
PostgreSQL cleanly. Docker's default is to kill the container after 10
seconds, which is why the commands above say `--stop-timeout 120`.

**Laptops sleep.** With Docker Desktop on a laptop, a sleeping computer
cannot hold on to being the main one. If it was the main computer, a copy
takes over by itself while it sleeps (with a witness or a third computer);
it rejoins as a copy when it wakes.

**Tailscale.** Easiest: Tailscale on the host, and `--advertise` the host's
Tailscale address (`100.x.y.z:7481`); the `-p` ports are reachable on it.
Without Tailscale on the host, run the official `tailscale/tailscale`
container next to coyote and share its network:

```bash
docker run -d --name coyote-ts --hostname node1 \
  -e TS_AUTHKEY=tskey-... -e TS_STATE_DIR=/var/lib/tailscale \
  -v coyote-ts:/var/lib/tailscale tailscale/tailscale
docker run -d --name coyote --network container:coyote-ts --restart unless-stopped \
  --stop-timeout 120 --shm-size 256m -v coyote-data:/data \
  coyotedb/coyote:0.3.3 up --name node1 --advertise node1:7481
```

(`node1` is then the computer's Tailscale name; no `-p` needed. This
sidecar setup has not been through our tests yet; the host-Tailscale way
uses the tested `-p` path.)

**The control panel with the command line way.** Add
`-p 127.0.0.1:7480:7480` to the `up` / `join` / `witness` run lines above
and sign in with `docker exec coyote coyote dashboard`. The image already
listens on the container's port 7480 (`COYOTE_DASHBOARD_LISTEN`, see
section 2). Publish it on `127.0.0.1` only, never `-p 7480:7480`. Commands
that control coyote (`coyote status`, `coyote invite`, ...) run inside the
container, with `docker exec`.

## Build the image yourself (optional)

Only if you want to build from source instead of using Docker Hub. From
the repository root:

```bash
docker build -f docker/Dockerfile -t coyotedb/coyote:local .
```

Then use `coyotedb/coyote:local` in place of `coyotedb/coyote:0.3.3` in
every command above. Use the same build on every computer.

It takes a few minutes the first time. PostgreSQL is downloaded during the
build and checked against the checksum pinned in coyote's source, so the
container never downloads anything when it starts. The control panel is
built from its source in the same build (a pinned Node image and the
exact packages in `dashboard/package-lock.json`); nothing has to be built
before it.

Ubuntu's `docker.io` package has no BuildKit; the build still works there
(the classic builder), for the processor of that computer.

## What is in the image

- Debian 13 slim, pinned by digest; `tini` as the first process.
- `coyote` (static, no cgo) in `/usr/local/bin`.
- PostgreSQL 18.7 from `/opt/coyote/pg` (`postgres`, `psql`, `pg_*` on the
  `PATH`), read-only for the database user.
- pgvector (`CREATE EXTENSION vector`) when the image was built with the
  pgvector archives in `docker/extensions/` (built by
  `scripts/extensions/build-linux.sh`, checked against the sha256 pinned
  in coyote's source). Without them the build prints a warning and the
  image has no pgvector. The archives are not in the repository.
- Runs as user `coyote` (uid 10001), never root. Data folder
  `/data/coyote` (the `/data` volume).
- Ports: 7481 (cluster, mutual TLS), 5432 (apps, TLS) and 7480 (setup page
  and control panel, plain HTTP with a one-time sign-in; publish on
  `127.0.0.1` only). PostgreSQL itself listens on 127.0.0.1 inside the
  container only.
- Default command: `setup`: the setup page on an empty volume, and coyote
  itself on a volume that is already set up.
- Health check: `coyote status` (healthy while waiting for the setup page).
