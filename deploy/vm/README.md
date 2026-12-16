# Relay deployment

The relay runs as a Docker Compose stack on a single Linux VM:

- **caddy** — terminates TLS for `phosphor.betaporter.dev` (automatic Let's Encrypt) and reverse-proxies HTTP + the `/ws/*` WebSocket routes to the relay. Caddy fronts HTTP/WS **only**; the raw SSH gateway port is exposed directly (see below).
- **relay** — use the public GHCR image pinned by digest. Supply secrets at runtime. Listens on `:8080` (HTTP, behind Caddy) and `:2222` (SSH gateway, exposed directly). Persists its SSH host key on the `phosphor-etc` volume so the fingerprint is stable across redeploys.
- **postgres** — durable state (tenants, users, machines, API keys) on the `pg-data` volume.

After a verified PR merges into main, CI publishes `ghcr.io/brporter/phosphor-relay` with the merge SHA and `latest` tags. Use the digest in the workflow summary for a reproducible release.

Relay restarts interrupt browser sessions. Verify tunnel reconnects and the SSH host fingerprint.

## Runtime requirements

Provide a reverse proxy, a private PostgreSQL database and a persistent
host key volume. Configure the relay using [the template](.env-template)
and protect the environment file with mode 600. Set `SSH_PUBLIC_ADDR` to
the hostname and port clients should dial. Route HTTP and WebSocket
requests through the proxy and expose the SSH gateway directly.

## Enrolling a machine

On any machine you want to reach:

```sh
phosphor enroll --relay https://phosphor.betaporter.dev
phosphor tunnel      # run under systemd/launchd to keep it alive
```

The machine must run an SSH daemon (OpenSSH; on Windows, enable OpenSSH Server).

## Operations

The publication workflow also builds CLI release binaries.

| Task | Command (from `/opt/phosphor`) |
|---|---|
| Status | `sudo docker compose ps` |
| Relay logs | `sudo docker compose logs -f relay` |
| Back up the database | `sudo docker compose exec postgres pg_dump -U phosphor phosphor > backup.sql` |
| Restart everything | `sudo docker compose restart` |

Health check: `curl https://phosphor.betaporter.dev/health`
