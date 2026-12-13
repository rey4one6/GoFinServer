// The server — a tiny Node host for the TypeScript web face.
// Node's built-in http only: no framework, no runtime
// dependencies. It does two jobs:
//   1. serve the built face (static/),
//   2. proxy /api/* and /img/* to the GoFin server, so the
//      face's calls are same-origin and shaped exactly as
//      the shipped TV app shapes them (the proxy strips its
//      prefix and forwards the rest untouched).

import * as http from "http";
import * as fs from "fs";
import * as path from "path";

const PORT = parseInt(process.env.PORT || "8084", 10);
const UPSTREAM = (process.env.GOFIN_BASE || "http://127.0.0.1:8096").replace(/\/+$/, "");
const STATIC_DIR = process.env.STATIC_DIR || path.join(__dirname, "..", "..", "static");

const MIME: Record<string, string> = {
  ".html": "text/html; charset=utf-8",
  ".js": "text/javascript; charset=utf-8",
  ".css": "text/css; charset=utf-8",
  ".json": "application/json",
  ".png": "image/png",
  ".jpg": "image/jpeg",
  ".svg": "image/svg+xml",
  ".webp": "image/webp",
  ".ico": "image/x-icon",
};

function serveStatic(req: http.IncomingMessage, res: http.ServerResponse, urlPath: string): void {
  const rel = urlPath === "/" ? "index.html" : urlPath.replace(/^\/+/, "");
  const file = path.join(STATIC_DIR, rel);
  if (!file.startsWith(STATIC_DIR)) {
    res.writeHead(403, { "Content-Type": "text/plain" });
    res.end("forbidden");
    return;
  }
  fs.readFile(file, (err, data) => {
    if (err) {
      res.writeHead(404, { "Content-Type": "text/plain" });
      res.end("not found");
      return;
    }
    res.writeHead(200, { "Content-Type": MIME[path.extname(file)] || "application/octet-stream" });
    if (req.method === "HEAD") res.end();
    else res.end(data);
  });
}

// Forward the request to GoFin, streaming both ways. Only the
// headers the face's API shapes rely on are passed through —
// plus Range: the player's direct-play <video> asks
// for byte ranges when it seeks, and a proxy that drops the
// header serves every seek from byte zero.
function proxy(req: http.IncomingMessage, res: http.ServerResponse, upstreamPath: string): void {
  const headers: Record<string, string> = {};
  const token = req.headers["x-emby-token"];
  if (typeof token === "string") headers["X-Emby-Token"] = token;
  const ctype = req.headers["content-type"];
  if (typeof ctype === "string") headers["Content-Type"] = ctype;
  const range = req.headers["range"];
  if (typeof range === "string") headers["Range"] = range;

  const up = http.request(
    UPSTREAM + upstreamPath,
    { method: req.method || "GET", headers },
    (upRes) => {
      const out: Record<string, string> = {};
      const uct = upRes.headers["content-type"];
      if (typeof uct === "string") out["Content-Type"] = uct;
      const ucl = upRes.headers["content-length"];
      if (typeof ucl === "string") out["Content-Length"] = ucl;
      const ucr = upRes.headers["content-range"];
      if (typeof ucr === "string") out["Content-Range"] = ucr;
      const uar = upRes.headers["accept-ranges"];
      if (typeof uar === "string") out["Accept-Ranges"] = uar;
      res.writeHead(upRes.statusCode || 502, out);
      upRes.pipe(res);
    }
  );
  up.on("error", (e) => {
    if (!res.headersSent) {
      res.writeHead(502, { "Content-Type": "application/json" });
      res.end(JSON.stringify({ error: "GoFin unreachable: " + e.message }));
    } else {
      res.destroy();
    }
  });
  req.pipe(up);
}

const server = http.createServer((req, res) => {
  const raw = req.url || "/";
  if (raw.startsWith("/api/") || raw === "/api") {
    proxy(req, res, raw.slice(4) || "/");
    return;
  }
  if (raw.startsWith("/img/")) {
    proxy(req, res, raw.slice(4));
    return;
  }
  if (req.method !== "GET" && req.method !== "HEAD") {
    res.writeHead(405, { "Content-Type": "text/plain" });
    res.end("method not allowed");
    return;
  }
  serveStatic(req, res, raw.split("?")[0]);
});

server.listen(PORT, () => {
  console.log(`gofin-web-face-ts: listening on :${PORT}, GoFin at ${UPSTREAM}`);
});
