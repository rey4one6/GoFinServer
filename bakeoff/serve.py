#!/usr/bin/env python3
"""Static server for the GoFin HLS bake-off.

Serves the bake output with the two properties the experiment
depends on and a plain static server might not give:

  * explicit MIME types — .m3u8 -> application/vnd.apple.mpegurl,
    .ts -> video/mp2t (a wrong type would poison the test: the
    client, not the stream, would be at fault);
  * HTTP Range support (206 + Content-Range + Accept-Ranges),
    because AVFoundation issues range requests.

Usage: python3 serve.py [--root bakeoff-out] [--port 8097] [--host 0.0.0.0]
"""
import argparse
import os
import re
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

MIME = {
    ".m3u8": "application/vnd.apple.mpegurl",
    ".ts": "video/mp2t",
    ".html": "text/html; charset=utf-8",
}

RANGE_RE = re.compile(r"^bytes=(\d*)-(\d*)$")


class Handler(BaseHTTPRequestHandler):
    root = "."
    protocol_version = "HTTP/1.1"

    def log_message(self, fmt, *args):
        print("%s - %s" % (self.address_string(), fmt % args), flush=True)

    def _path(self):
        rel = self.path.split("?", 1)[0].split("#", 1)[0]
        rel = rel.lstrip("/")
        if rel == "":
            rel = "index.html"
        full = os.path.normpath(os.path.join(self.root, rel))
        if not full.startswith(os.path.normpath(self.root)):
            return None
        return full

    def _serve(self, head_only):
        full = self._path()
        if full is None or not os.path.isfile(full):
            self.send_error(404)
            return
        size = os.path.getsize(full)
        ext = os.path.splitext(full)[1].lower()
        ctype = MIME.get(ext, "application/octet-stream")

        start, end, status = 0, size - 1, 200
        range_hdr = self.headers.get("Range")
        if range_hdr:
            m = RANGE_RE.match(range_hdr.strip())
            if m:
                lo, hi = m.groups()
                if lo == "" and hi != "":
                    start = max(0, size - int(hi))
                elif lo != "":
                    start = int(lo)
                    if hi != "":
                        end = min(int(hi), size - 1)
                if start <= end and start < size:
                    status = 206
                else:
                    start, end = 0, size - 1

        length = end - start + 1
        self.send_response(status)
        self.send_header("Content-Type", ctype)
        self.send_header("Content-Length", str(length))
        self.send_header("Accept-Ranges", "bytes")
        if status == 206:
            self.send_header("Content-Range", "bytes %d-%d/%d" % (start, end, size))
        if ext == ".m3u8":
            self.send_header("Cache-Control", "no-cache")
        self.end_headers()
        if head_only:
            return
        with open(full, "rb") as f:
            f.seek(start)
            remaining = length
            while remaining > 0:
                chunk = f.read(min(65536, remaining))
                if not chunk:
                    break
                try:
                    self.wfile.write(chunk)
                except (BrokenPipeError, ConnectionResetError):
                    return
                remaining -= len(chunk)

    def do_GET(self):
        self._serve(False)

    def do_HEAD(self):
        self._serve(True)


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--root", default="bakeoff-out")
    ap.add_argument("--port", type=int, default=8097)
    ap.add_argument("--host", default="0.0.0.0")
    args = ap.parse_args()
    Handler.root = os.path.abspath(args.root)
    srv = ThreadingHTTPServer((args.host, args.port), Handler)
    print("serving %s on http://%s:%d/ (Ctrl-C to stop)" % (Handler.root, args.host, args.port), flush=True)
    try:
        srv.serve_forever()
    except KeyboardInterrupt:
        pass


if __name__ == "__main__":
    main()
