<p align="center"><a href="https://coyotedb.com"><img src="https://coyotedb.com/brand/lockup-light.png" alt="CoyoteDB" width="360"></a></p>

# CoyoteDB

**PostgreSQL 18 that stays up.** Run it on 2 or 3 computers and they stay in sync. If the main one dies, a copy takes over by itself, and no saved write is lost. Your apps connect as they always do.

**[Website](https://coyotedb.com)** · **[Docker guide](https://coyotedb.com/docs/docker/)** · **[How we test](https://coyotedb.com/testing/)** · **[Support the project](https://coyotedb.com/support/)**

> **Version 0.3.2.** Run one container on each computer. Test it with your own app before you trust it with data you cannot lose, and keep backups.

## Which tag

| Tag | What |
|---|---|
| `0.3.2` | This release. Use the same version on every computer |
| `latest` | The newest release (now 0.3.2) |
| `edge` | The newest build from the main branch, not a release |
| `sha-<commit>` | One fixed build |

**Runs on:** 64-bit Intel/AMD (amd64) and ARM (arm64), one image: Linux with Docker, Windows with Docker Desktop, or a Mac with Docker Desktop (Apple silicon or Intel). Tested on Linux (Intel/AMD), Windows and Apple silicon Macs.

## Easiest: the setup page

Run this on each computer:

```bash
docker run -d --name coyote --restart unless-stopped \
  --stop-timeout 120 --shm-size 256m \
  -p 127.0.0.1:7480:7480 -p 7481:7481 -p 5432:5432 -v coyote-data:/data \
  coyotedb/coyote:0.3.2 setup
```

Get the sign-in link and open it in a browser on the same computer:

```bash
docker logs coyote                    # the link (works once, for 2 minutes)
docker exec coyote coyote dashboard   # a fresh link, any time
```

The page lets you start a new database, or join one with an invite code from a computer already in it. It asks for **this computer's address** (its LAN address like `192.168.1.10`, or its Tailscale address `100.x.y.z`): inside Docker coyote cannot see it, so it does not guess.

Afterwards the same container keeps running coyote, also after restarts. The control panel stays at `http://127.0.0.1:7480`; sign in with `docker exec coyote coyote dashboard`.

**Keep `-p 127.0.0.1:7480:7480` exactly like that.** The page is plain HTTP behind a one-time sign-in link; never publish it as `-p 7480:7480`. From another computer, use an SSH tunnel: `ssh -L 7480:127.0.0.1:7480 you@this-computer`.

## Or the command line: first computer

Replace `192.168.1.10` with an address of **this computer** that the other computers can reach (its LAN address, or its Tailscale address `100.x.y.z`).

```bash
docker run -d --name coyote --restart unless-stopped \
  --stop-timeout 120 --shm-size 256m \
  -p 7481:7481 -p 5432:5432 -v coyote-data:/data \
  coyotedb/coyote:0.3.2 up --name node1 --advertise 192.168.1.10:7481
```

Get an invite code for the next computer (it works once, for one hour):

```bash
docker exec coyote coyote invite
```

## Each other computer: join

Quickest, on Linux: `docker exec coyote coyote invite` (or `invite --witness`) prints one line to paste on the new computer, under "Linux with Docker". It runs the container with `--network host` and a restart policy and passes the code through a pipe (`echo CODE | docker exec -i NAME coyote join`), so the code is not in `docker inspect`. On Docker Desktop (Mac or Windows) use its "Docker Desktop" line, in the Mac Terminal or in PowerShell (not cmd): it publishes port 7481 instead, the database finds the address it sees that computer at, and the container takes that computer's name. With every choice written out:

```bash
docker run -d --name coyote --restart unless-stopped \
  --stop-timeout 120 --shm-size 256m \
  -p 7481:7481 -p 5432:5432 -v coyote-data:/data \
  -e COYOTE_INVITE=coyote-XXXX... \
  coyotedb/coyote:0.3.2 join --name node2 --advertise 192.168.1.11:7481
```

Only two computers that hold the database? Add a **witness** on a third, any small computer. It holds no data; it only helps the others agree, so the copy can take over by itself when the main computer dies. Without one, the database waits until the main computer is back, with every saved write.

```bash
docker run -d --name coyote-witness --restart unless-stopped \
  -p 7481:7481 -v coyote-witness:/data \
  -e COYOTE_INVITE=coyote-XXXX... \
  coyotedb/coyote:0.3.2 witness --name witness --advertise 192.168.1.12:7481
```

Leave the commands as they are: when Docker restarts a container, it sees this computer has already joined and just starts it. Put the code in `COYOTE_INVITE`, not on the command line, where other programs could read it.

## Use it

```bash
docker exec coyote coyote status       # which computer is the main one, are the copies healthy
docker exec coyote coyote conninfo     # the connection string for your app
docker cp coyote:/data/coyote/ca.crt . # the certificate your app checks
```

Point your app at the connection string, with `sslrootcert` set to the `ca.crt` you copied. Port 5432 on any of the computers passes connections to the main computer.

## Things to know

- **Give the address** (`--advertise`, or `COYOTE_ADVERTISE`, or on the setup page). Inside a container, coyote only sees Docker's private address, which other computers cannot reach. It notices this and refuses to guess.
- **Keep the ports the same** inside and outside (`-p 7481:7481 -p 5432:5432`). Port 7480 (setup page, control panel) on `127.0.0.1` only.
- **Use a named volume** (`-v coyote-data:/data`) for the data, not a folder from your Mac or PC.
- **Let it stop cleanly.** `--stop-timeout 120` gives PostgreSQL time to shut down.
- PostgreSQL 18 is inside the image, checked against a pinned checksum, so nothing downloads when a container starts.

## Licence

Apache-2.0. PostgreSQL is under the PostgreSQL License.
