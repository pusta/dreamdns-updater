# dreamdns-updater

A small dynamic-DNS updater for DreamHost. Every hour (configurable) it checks
your public IPv4 address and updates a list of DreamHost DNS `A` records to
match it. A status page shows each hostname, the IP it currently points to,
and how many times it has been changed.

It uses DreamHost's current REST API (`https://api.dreamhost.com/v1`, Bearer
API keys), not the legacy `?cmd=dns-…` API.

- Single static Go binary, no dependencies, `scratch` image (~8 MB)
- Runs as a non-root user
- Change counts persist across restarts (`/data/state.json`)

## 1. Create an API key

In the DreamHost panel go to **API** (https://panel.dreamhost.com/?tree=api.dashboard)
and create a key with the **`dns:read`** and **`dns:write`** permissions.

## 2. Write `config.json`

```json
{
  "interval": "1h",
  "api_key": "${DREAMHOST_API_KEY}",
  "records": [
    { "domain": "example.com", "host": "@" },
    { "domain": "example.com", "host": "home" },
    { "domain": "example.org", "host": "vpn", "api_key": "another-key" }
  ]
}
```

| Field | Meaning |
|---|---|
| `interval` | How often to check, as a Go duration (`1h`, `30m`). Default `1h`, minimum `1m`. |
| `listen` | Status page address. Default `:8080`. |
| `api_key` | Default API key for every record. |
| `records[].domain` | The DNS zone as it appears in the DreamHost panel. |
| `records[].host` | Record name inside the zone. `@` (or empty) means the domain itself. |
| `records[].api_key` | Optional per-record key that overrides the default. |
| `state_file` | Default `/data/state.json`. |
| `ip_sources` | Optional list of URLs that return your IPv4 address as plain text. |

`${VAR}` anywhere in the file is replaced with that environment variable, so
the key can stay out of the file.

## 3. Run it

Images are published to `ghcr.io/pusta/dreamdns-updater` for
`linux/amd64`, `linux/arm64` and `linux/arm/v7`. Tags: `latest` (main),
`sha-<commit>`, and `X.Y.Z` / `X.Y` for `vX.Y.Z` git tags.

```bash
cp config.example.json config.json   # then edit it
docker compose up -d
```

Or without compose:

```bash
docker run -d --name dreamdns-updater --restart unless-stopped \
  -p 8080:8080 \
  -v "$PWD/config.json:/config/config.json:ro" \
  -v dreamdns-data:/data \
  ghcr.io/pusta/dreamdns-updater:latest
```

To build it yourself instead: `docker build -t dreamdns-updater .`

Open http://localhost:8080 to see the status page. Endpoints:

- `/`: HTML status page (auto-refreshes every minute, plus a **Check now** button)
- `/api/status`: the same data as JSON
- `/healthz`: liveness check

If you bind-mount a host folder to `/data` instead of a named volume, make it
writable by UID 65532 (`sudo chown 65532 ./data`).

## How it updates

On each check it:

1. Gets your public IPv4 from the first `ip_sources` URL that answers.
2. Lists the zone's `A` records (one API call per domain).
3. For each configured host:
   - Record already has the IP: nothing to do.
   - No `A` record: creates one.
   - One `A` record with a different IP: updates it in place.
   - Several `A` records, none matching: leaves them alone and reports an error.
   - A DreamHost-managed (protected) record, e.g. a hosted site: reports an error.
     Change the domain to "DNS only" in the panel first.

"Changes" counts every create or update this tool has made for that hostname.
It doesn't count changes made by hand in the panel.

DreamHost applies DNS changes asynchronously. The updater waits up to 90 s for
each change to finish. If the change is still pending after that, the next
check confirms it.

## Development

```bash
go test ./...
go run . -config config.json -once    # one check, then exit
```
