# Seerr Dashboard

A fast poster-grid browser for your Seerr media (works with Seerr, Jellyseerr,
and Overseerr — same API). Seerr's own request list isn't easy to read or sort;
this gives you clean tabs of what's left **To Get**, what's **Partial**, what's
**In Library**, plus two custom marks Seerr has no concept of:

- **⬇ Downloading** — flag a To-Get title you're actively grabbing. Auto-clears
  the moment Seerr reports it reached the library.
- **🛒 To Buy** — flag *any* title you plan to purchase instead of download.
  Manual set and clear only — importing the title never silently erases the
  reminder. Its own tab keeps the shopping list in one place.

Marks and the Seerr connection are stored server-side in `/config`, so they
survive container updates and are shared by every browser/device. Neither mark
ever writes anything to Seerr itself.

Other features: search (`/`), Movies/TV filter, sort by date added / title /
year, poster density toggle, detail view with overview + "Open in Seerr" link,
right-click → copy name / original title (handy for foreign titles), an *Other*
tab that catches unknown/deleted statuses so nothing can silently disappear.
Posters come from Seerr's own image cache, so the dashboard only talks to your
Seerr box.

## Deploy

```yaml
services:
  seerr-dashboard:
    image: ghcr.io/wingedonezero/seerr-dashboard:latest
    container_name: seerr-dashboard
    restart: unless-stopped
    ports:
      - "8423:8423"
    volumes:
      - /srv/appdata/seerr-dashboard:/config
```

Open `http://<host>:8423`, enter your Seerr URL and API key
(**Seerr → Settings → General → API Key**) once — done. The key is kept on the
server and relayed, never stored in the browser.

| Env | Default | |
|---|---|---|
| `PORT` | `8423` | Listen port inside the container |
| `CONFIG_DIR` | `/config` | Where `settings.json` / `marks.json` live |

## Run from source (no Docker)

```
CONFIG_DIR=./config go run .
```

Needs Go 1.23+; the server is a single static binary with no dependencies
(stdlib only), and the page is embedded in it at build time.

## Build

Pushes to `main` build and publish `ghcr.io/wingedonezero/seerr-dashboard:latest`
via GitHub Actions; tags matching `v*` publish that tag too. The image is
built `FROM scratch` — just the binary and CA certs, ~10MB.
