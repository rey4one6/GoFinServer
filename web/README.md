# GoFin Web Face

The browser face for a GoFin media server — the TV app's layout, adapted
for the browser: library-first Home, two-pane browse, a series wheel,
item pages with poster art and badges, and a fullscreen player with
seek, next-episode and subtitle controls. Keyboard and mouse both work
throughout.

It is a small TypeScript app (no framework): a static page plus a tiny
Node proxy that forwards API and media requests to your GoFin server.

## Who it's for

Anyone running a GoFin server who wants to browse and play their library
from a desktop or laptop browser, with the same look and navigation as
the TV app.

## Run it

You need Docker (with Compose) and a GoFin server reachable from where
this runs.

```sh
docker compose up -d
```

The face is then served on port **8084**.

By default it proxies to a GoFin server at `http://127.0.0.1:8096`. To
point it at a server somewhere else, set `GOFIN_BASE`:

```sh
GOFIN_BASE=http://your-server:8096 docker compose up -d
```

## Develop

```sh
npm ci
npm run build   # compiles src/ into dist/ and static/app.js
npm start       # serves on port 8084
```

## Licence

AGPLv3 — see [LICENSE](LICENSE).
