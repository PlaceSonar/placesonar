#!/usr/bin/env python3
"""The example form, served the way a site would do it: the page, and the address where
it gets its tokens. Only for a try on this machine.

    python3 widget/example-server.py      then open http://localhost:8090

It reads the secret in .env, next to docker-compose.yml.
"""
import base64
import hashlib
import hmac
import json
import os
import re
import time
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path

WIDGET = Path(__file__).resolve().parent


def b64url(data):
    return base64.urlsafe_b64encode(data).rstrip(b"=").decode()


def sign(secret, payload):
    p = b64url(json.dumps(payload, separators=(",", ":")).encode())
    return p + "." + b64url(hmac.new(secret.encode(), p.encode(), hashlib.sha256).digest())


def browser_token(secret, origin, shop_id, ttl=600):
    # The origin comes from the settings of the site, never from the request: the token
    # only works on the pages of that origin.
    return sign(secret, {"o": origin, "sid": shop_id, "exp": int(time.time()) + ttl})


def setting(name, default=""):
    if name in os.environ:
        return os.environ[name]
    env = WIDGET.parent / ".env"
    found = re.search(rf"^{name}=(.+)$", env.read_text(), re.M) if env.exists() else None
    return found[1].strip() if found else default


class Site(BaseHTTPRequestHandler):
    def do_GET(self):
        if self.path == "/placesonar-token":
            # On a real site: only for the visitors of the form (session), with a limit.
            token = browser_token(SECRET, ORIGIN, "example")
            self.answer("application/json", json.dumps({"token": token}).encode())
        elif self.path == "/" or self.path.startswith("/?"):
            page = (WIDGET / "example.html").read_bytes()
            self.answer("text/html; charset=utf-8", page.replace(b"http://localhost:8080", SERVICE.encode()))
        elif self.path in ("/placesonar.js", "/placesonar.css"):
            kind = "text/css" if self.path.endswith("css") else "text/javascript"
            self.answer(kind + "; charset=utf-8", (WIDGET / self.path[1:]).read_bytes())
        else:
            self.send_error(404)

    def answer(self, kind, body):
        self.send_response(200)
        self.send_header("Content-Type", kind)
        self.send_header("Content-Length", str(len(body)))
        self.send_header("Cache-Control", "no-store")
        self.end_headers()
        self.wfile.write(body)

    def log_message(self, *args):
        pass


if __name__ == "__main__":
    SECRET = setting("PLACESONAR_HMAC_SECRET")
    SERVICE = setting("PLACESONAR_URL", f"http://localhost:{setting('PLACESONAR_PORT', '8080')}")
    if not SECRET:
        raise SystemExit("PLACESONAR_HMAC_SECRET is missing: start the service first (README, Quick start)")
    server = ThreadingHTTPServer(("127.0.0.1", int(os.environ.get("PORT", "8090"))), Site)
    ORIGIN = f"http://localhost:{server.server_port}"  # as the browser shows it: no path, no final slash
    print(f"Open {ORIGIN} (service: {SERVICE})", flush=True)
    try:
        server.serve_forever()
    except KeyboardInterrupt:
        pass
