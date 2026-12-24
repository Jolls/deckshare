# Deploying DeckShare

DeckShare ships as one multi-arch (amd64 + arm64) image, `ghcr.io/jolls/deckshare`, run beside
Postgres with Docker Compose. The image carries its own migrations and applies them at startup, so
there is no separate migration step.

**Requirements:** Docker with Compose v2, and a reverse proxy that terminates TLS (step 4).

## 1. Get the compose file

Copy [`deploy/compose.yaml`](../deploy/compose.yaml) and [`deploy/.env.example`](../deploy/.env.example)
to the server, into one directory. Rename `.env.example` to `.env`.

## 2. Configure `.env`

| Variable | Required | Meaning |
|---|---|---|
| `POSTGRES_PASSWORD` | yes | Database password, e.g. `openssl rand -hex 24`. |
| `ORIGIN` | yes | The public URL users reach the app at, e.g. `https://deckshare.example`. The CSRF check compares each state-changing request's `Origin` against it. |
| `TRUSTED_PROXY` | no | CIDRs of the reverse proxy whose `X-Forwarded-For` the server may trust. Without it every request appears to come from the proxy and the per-IP login/signup limiters collapse into one bucket. |
| `SIGNUP_MODE` | no | `open` (default) lets anyone who can reach the app register; `closed` stops new sign-ups. The image has no tool for creating the first account, so leave it `open` until your accounts exist, then set `closed` and `docker compose up -d`. |
| `LOG_FORMAT` | no | `json` (default in this compose file) or `text`. |
| `DECKSHARE_VERSION` | no | Image tag to run. Pin a release rather than following `latest`. |
| `BIND_ADDR` / `APP_PORT` | no | Where the app port is published on the host. Defaults to `127.0.0.1:3000`. |

## 3. Start

```
docker compose pull
docker compose up -d
```

Migrations run automatically before the app listens. If the database is unreachable or a migration
fails, the app exits non-zero and compose restarts it; see `docker compose logs app`. Postgres is
not published on a host port.

## 4. Put a TLS proxy in front

The app serves plain HTTP on `BIND_ADDR:APP_PORT` and does not terminate TLS. Point your reverse
proxy (Caddy, nginx, Traefik, …) at it, set `ORIGIN` to the public URL, and set `TRUSTED_PROXY` to
the proxy's address range.

## 5. Upgrade

Take a [backup](#6-back-up-and-restore), bump `DECKSHARE_VERSION`, then
`docker compose pull && docker compose up -d`. Migrations are forward-only: to go back to an older
image you [restore the backup](#go-back-to-an-older-version) you took before upgrading.

### Moving from Postgres 18 to 19

`compose.yaml` now runs Postgres 19, which refuses to start on a data directory created by 18.
New installs need nothing. On an existing one, before replacing `compose.yaml`, stop the app and dump
the database:

```
docker compose stop app
docker compose exec -T db pg_dump -U deckshare deckshare > deckshare.sql
tail -n 5 deckshare.sql   # must include "PostgreSQL database dump complete"
```

Set the old data directory aside (it stays in the `pgdata` volume), then stop Postgres:

```
docker compose stop db
docker compose run --rm --no-deps --entrypoint mv db /var/lib/postgresql/18/docker /var/lib/postgresql/18/docker-old
docker compose down
```

Switch to the new `compose.yaml` (or change `postgres:18` to `postgres:19`), then restore before
starting the app:

```
docker compose pull
docker compose up -d --wait db
docker compose exec -T db psql -U deckshare -v ON_ERROR_STOP=1 --single-transaction deckshare < deckshare.sql
docker compose up -d
```

To go back, run `docker compose down`, return to `postgres:18`, and move `docker-old` back to
`docker` the same way. Anything saved since the switch is lost. Once you are happy with 19, the old
directory can be deleted.

## 6. Back up and restore

A backup has two halves: the database, and the `media` volume holding uploaded and imported images
and sound. Neither is any use alone, and review history can't be recreated, so take both together.

### Back up

Stop the app first. While it runs, an hourly cleanup deletes media that nothing uses any more, so a
file can vanish between the two steps and leave the database pointing at a missing image. Run these
in the directory that holds `compose.yaml`:

```
docker compose stop app
docker compose exec -T db pg_dump -U deckshare deckshare > deckshare.sql
docker run --rm --volumes-from "$(docker compose ps -aq app)" postgres:19 tar -C /var/lib/deckshare -czf - media > media.tar.gz
docker compose start app
```

Check both files before relying on them:

```
tail -n 5 deckshare.sql   # must include "PostgreSQL database dump complete"
tar -tzf media.tar.gz > /dev/null && echo ok
```

Keep the two files together, off this server, with a copy of `.env` and `compose.yaml`. All of them
are sensitive: the dump holds every user's data and `.env` holds the database password.

### Restore

This is for an empty install: a new server, or one whose volumes are gone. Put `.env`,
`compose.yaml` and the two backup files in one directory. `DECKSHARE_VERSION` must be the version the
backup came from, or a newer one.

Restore both halves before starting the app. Once the app has been up for an hour, its cleanup
deletes any media file older than 24 hours that the database doesn't know about, which is every
restored file if the database isn't back yet.

```
docker compose pull
docker compose create
docker compose up -d --wait db
docker compose exec -T db psql -U deckshare -v ON_ERROR_STOP=1 --single-transaction deckshare < deckshare.sql
docker run --rm -i --volumes-from "$(docker compose ps -aq app)" postgres:19 tar -C /var/lib/deckshare -xzf - < media.tar.gz
docker compose up -d
```

If the `psql` step reports that something already exists, this database isn't empty. Nothing was
changed, because the restore runs as a single transaction. Check which data you want to keep before
going on.

### Go back to an older version

This replaces everything with the backup you took before upgrading, so anything saved since is lost.
Back up the current state first, under different file names, if you may want it. Then:

1. Check that both files of the older backup pass the checks above.
2. Run `docker compose down -v`. This deletes the `pgdata` and `media` volumes.
3. Set `DECKSHARE_VERSION` in `.env` to the version the backup came from.
4. Follow [Restore](#restore).

## Maintainers

Pushing a `v*` tag runs the `publish` job, which pushes `:<version>`, `:<major>.<minor>` and
`:latest` to GHCR. A package is private the first time it is pushed: set it to public (and linked to
the repository) in the package's settings on GitHub.
