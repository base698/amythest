# Deploying Amythest

Amythest is a single binary. A typical small-server deployment:

1. Build: `make assets && GOOS=linux GOARCH=arm64 go build -o amythest ./cmd/amythest`
   (pick your GOARCH; pure Go, no cgo).
2. Copy the binary and `deploy/amythest.service` to the host
   (`./deploy/deploy.sh user@host` stages both).
3. Create `~/.config/amythest/env` from `deploy/amythest.env.example`
   (kanban credentials, MCP token — omit either to disable that feature).
4. `systemctl --user daemon-reload && systemctl --user enable --now amythest`.
5. Put a TLS-terminating proxy in front (Tailscale Serve, Caddy, nginx).
   Amythest binds loopback by default. If it serves under a path prefix,
   pass `-base-url /amythest`; the server accepts both stripped and unstripped
   request paths, so the proxy may forward either form. Proxies should send
   `X-Forwarded-Prefix` (the kanban SPA uses it to point its asset URLs at
   the public mount). Serve everything from one prefix — do not add a
   second top-level route into the same instance.

With boards enabled, link the dashboard to `/amythest/` for Now or
`/amythest/notes` for the vault. In private mode, set `auth_public_url` to the
full HTTPS address including the mount. After a move, the optional
`previous_base_url` (for example `/notes`) lets Strand recognize existing
absolute card references on the same host. This setting does not create a
route. Redirect old page bookmarks at the proxy and keep existing API
clients working during the migration. A mount change refreshes cached note
links on the first scan.

Monitoring: `/metrics` exposes Prometheus series (request histograms,
vault gauges, rescan health). A reasonable alert is resident memory
sustained above ~300MB — normal steady state is well under 100MB with
`GOMEMLIMIT=150MiB` set (the provided unit sets it).

The data directory can contain authoritative `auth.db` credentials and sessions.
Do not delete it to rebuild an index. See [authentication.md](../docs/authentication.md)
for private-mode setup, long-lived sessions, pairing and backup requirements.
