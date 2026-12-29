"""The example server: tokens the service accepts, and nothing else served."""
import json
import os
import re
import runpy
import subprocess
import sys
import time
import urllib.error
import urllib.request
from pathlib import Path

SERVER = Path(__file__).resolve().parent.parent / "example-server.py"
module = runpy.run_path(str(SERVER))

# Made with openssl, the way scripts/gen-token.sh does.
expected = ("eyJvIjoiaHR0cHM6Ly9zaG9wLmV4YW1wbGUiLCJzaWQiOiI0MiIsImV4cCI6MTcwMDAwMDYwMH0"
            ".Paq-hjJ6FdmsHCOh7FMuDLr0Yo_-FPj5HKc8t3GzSRA")
got = module["sign"]("test-secret", {"o": "https://shop.example", "sid": "42", "exp": 1700000600})
assert got == expected, got

process = subprocess.Popen(
    [sys.executable, "-I", str(SERVER)], stdout=subprocess.PIPE, text=True,
    env={**os.environ, "PORT": "0", "PLACESONAR_HMAC_SECRET": "test-secret", "PLACESONAR_URL": "http://geo.test"})
try:
    port = re.search(r"localhost:(\d+)", process.stdout.readline())[1]

    def get(path):
        try:
            with urllib.request.urlopen(f"http://127.0.0.1:{port}{path}", timeout=10) as r:
                return r.status, r.read().decode()
        except urllib.error.HTTPError as e:
            return e.code, ""

    status, page = get("/")
    assert status == 200 and '"http://geo.test"' in page and "test-secret" not in page
    assert get("/placesonar.js")[0] == get("/placesonar.css")[0] == 200
    assert get("/../.env")[0] == get("/example-server.py")[0] == 404
    payload = module["base64"].urlsafe_b64decode(json.loads(get("/placesonar-token")[1])["token"].split(".")[0] + "==")
    payload = json.loads(payload)
    assert payload["o"] == f"http://localhost:{port}" and "aud" not in payload
    assert 500 < payload["exp"] - time.time() <= 600
finally:
    process.kill()
print("example server: ok")
