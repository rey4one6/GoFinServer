#!/usr/bin/env python3
"""WO 020 test rig: serve the GoFin TV app same-origin with the GoFin API.

Static app files come from APP_DIR; every other request is proxied to the
GoFin server on 127.0.0.1:8096, so the browser sees ONE origin and GoFin's
lack of CORS headers never comes into play. Test rig only — the real HTPC
install serves the app locally on the box.
"""
import http.client
import os
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

import sys
APP_DIR = sys.argv[3] if len(sys.argv) > 3 else "/var/lib/gofin/tvapp"
CTYPES = {".html": "text/html; charset=utf-8", ".js": "text/javascript; charset=utf-8",
          ".png": "image/png", ".jpg": "image/jpeg", ".json": "application/json",
          ".css": "text/css; charset=utf-8"}
UPSTREAM = (sys.argv[2].rsplit(":", 1)[0], int(sys.argv[2].rsplit(":", 1)[1])) if len(sys.argv) > 2 else ("127.0.0.1", 8096)
HOP = {"connection", "keep-alive", "proxy-authenticate", "proxy-authorization",
       "te", "trailers", "transfer-encoding", "upgrade", "host", "content-length"}


class Handler(BaseHTTPRequestHandler):
    protocol_version = "HTTP/1.1"

    def log_message(self, *args):
        pass

    def _serve_file(self, name):
        path = os.path.join(APP_DIR, name)
        try:
            with open(path, "rb") as f:
                body = f.read()
        except OSError:
            self.send_error(404)
            return
        ctype = CTYPES.get(os.path.splitext(name)[1].lower(), "application/octet-stream")
        self.send_response(200)
        self.send_header("Content-Type", ctype)
        self.send_header("Content-Length", str(len(body)))
        self.send_header("Cache-Control", "no-cache")
        self.end_headers()
        if self.command != "HEAD":
            self.wfile.write(body)

    def _proxy(self):
        length = int(self.headers.get("Content-Length") or 0)
        body = self.rfile.read(length) if length else None
        headers = {k: v for k, v in self.headers.items() if k.lower() not in HOP}
        conn = http.client.HTTPConnection(*UPSTREAM, timeout=120)
        try:
            conn.request(self.command, self.path, body=body, headers=headers)
            resp = conn.getresponse()
            data = resp.read()
            self.send_response(resp.status, resp.reason)
            for k, v in resp.getheaders():
                if k.lower() not in HOP:
                    self.send_header(k, v)
            self.send_header("Content-Length", str(len(data)))
            self.end_headers()
            if self.command != "HEAD":
                self.wfile.write(data)
        except Exception:
            try:
                self.send_error(502)
            except Exception:
                pass
        finally:
            conn.close()

    def _route(self):
        path = self.path.split("?", 1)[0]
        name = "index.html" if path == "/" else path.lstrip("/")
        if (self.command in ("GET", "HEAD") and name and "/" not in name
                and os.path.splitext(name)[1].lower() in CTYPES
                and os.path.isfile(os.path.join(APP_DIR, name))):
            self._serve_file(name)
        else:
            self._proxy()

    do_GET = _route
    do_HEAD = _route
    do_POST = _route
    do_PUT = _route
    do_DELETE = _route


if __name__ == "__main__":
    ThreadingHTTPServer(("0.0.0.0", int(sys.argv[1]) if len(sys.argv) > 1 else 8098), Handler).serve_forever()
