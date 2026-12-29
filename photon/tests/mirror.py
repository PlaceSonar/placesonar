#!/usr/bin/env python3
"""Faulty dump mirror. Each scenario has its own path and its own faults.

GET /ctl/<scenario>?file=<version>&fault=<fault>   changes what is served
GET /ctl/<scenario>                                returns the bytes sent
GET /<scenario>/dump.tar.bz2[.md5]                 the dump
"""
import bz2
import hashlib
import http.server
import io
import os
import re
import socket
import tarfile
import threading
import time
import urllib.parse

SIZE = 6 << 20


def dump(version):
    out = io.BytesIO()
    with tarfile.open(fileobj=out, mode="w") as tar:
        root = "elsewhere" if version == "NODIR" else "photon_data"
        for name, data in (("VERSION", version.encode()), ("segment", os.urandom(SIZE))):
            info = tarfile.TarInfo(f"{root}/{name}")
            info.size = len(data)
            tar.addfile(info, io.BytesIO(data))
    return bz2.compress(out.getvalue(), 1)


FILES = {v: dump(v) for v in ("v1", "v2", "v3", "BAD", "MUTE", "NODIR")}
STATE = {}
LOCK = threading.Lock()


class Handler(http.server.BaseHTTPRequestHandler):
    def log_message(self, *_):
        pass

    def reply(self, code, body=b"", headers=()):
        self.send_response(code)
        for k, v in headers:
            self.send_header(k, v)
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        if self.command != "HEAD":
            self.wfile.write(body)

    def do_HEAD(self):
        self.do_GET()

    def do_GET(self):
        url = urllib.parse.urlsplit(self.path)
        parts = url.path.strip("/").split("/")
        control = parts[0] == "ctl"
        with LOCK:
            st = STATE.setdefault(parts[1] if control else parts[0],
                                  {"file": "v1", "fault": "", "gets": 0, "sent": 0})
            if control:
                st.update(urllib.parse.parse_qsl(url.query))
                return self.reply(200, str(st["sent"]).encode())
            if self.command == "GET" and not self.path.endswith(".md5"):
                st["gets"] += 1
                if st["fault"] == "replace" and st["gets"] == 4:
                    st["file"] = "v2"
            n, fault, body = st["gets"], st["fault"], FILES[st["file"]]
        md5 = hashlib.md5(body).hexdigest()
        if self.path.endswith(".md5"):
            return self.reply(200, f"{md5}  dump.tar.bz2\n".encode())

        headers = [("ETag", f'"{md5}"')]
        if fault != "norange":
            headers.append(("Accept-Ranges", "bytes"))
        if self.command == "HEAD":
            self.send_response(200)
            for k, v in headers + [("Content-Length", str(len(body)))]:
                self.send_header(k, v)
            return self.end_headers()
        if self.headers.get("If-Match", f'"{md5}"') != f'"{md5}"':
            return self.reply(412)

        code = 200
        rng = re.fullmatch(r"bytes=(\d+)-(\d+)", self.headers.get("Range", ""))
        if rng and fault != "norange":
            code, body = 206, body[int(rng[1]):int(rng[2]) + 1]
        self.send_response(code)
        for k, v in headers + [("Content-Length", str(len(body)))]:
            self.send_header(k, v)
        self.end_headers()
        if fault == "slow":
            time.sleep(3)
        if fault == "stall" and n == 2:
            self.wfile.write(body[:1000])
            time.sleep(3600)
        cut = fault == "cut" and n % 3 == 0
        if cut:
            body = body[: len(body) // 2]
        try:
            self.wfile.write(body)
        except OSError:
            return
        with LOCK:
            st["sent"] += len(body)
        if cut:
            self.connection.shutdown(socket.SHUT_RDWR)


print("mirror ready", flush=True)
http.server.ThreadingHTTPServer(("", 8000), Handler).serve_forever()
