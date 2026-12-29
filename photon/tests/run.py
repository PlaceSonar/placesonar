#!/usr/bin/env python3
"""Tests of photon/entrypoint.sh: real supervisor, fake JVM, faulty mirror.

Needs Docker only (no Photon, no real dump), takes about a minute.
    python3 photon/tests/run.py [scenario…]
"""
import os
import subprocess
import sys
import time
import traceback
import urllib.request
from concurrent.futures import ThreadPoolExecutor

HERE = os.path.dirname(os.path.abspath(__file__))
PREFIX = f"photon-test-{os.getpid()}"
IMAGE = f"{PREFIX}:latest"
MIRROR = f"{PREFIX}-mirror"


def docker(*args, check=True):
    # Both streams in one pipe: keeps the lines of `docker logs` in order.
    r = subprocess.run(["docker", *args], stdout=subprocess.PIPE, stderr=subprocess.STDOUT, text=True)
    if check and r.returncode:
        raise RuntimeError(f"docker {' '.join(args)}: {r.stdout.strip()}")
    return r.stdout.strip()


class Photon:
    """A supervisor container, its volume and its path on the mirror."""

    def __init__(self, scenario, **env):
        self.name, self.scenario = f"{PREFIX}-{scenario}", scenario
        self.env = {"DUMP_URL": f"http://{MIRROR}:8000/{scenario}/dump.tar.bz2",
                    "UPDATE_INTERVAL": "1h", "DOWNLOAD_CHUNK_MB": "1", "DOWNLOAD_RETRY_DELAY": "0", **env}

    def mirror(self, **state):
        query = "&".join(f"{k}={v}" for k, v in state.items())
        with urllib.request.urlopen(f"http://127.0.0.1:{PORT}/ctl/{self.scenario}?{query}") as r:
            return int(r.read())

    def prepare(self, script):
        docker("run", "--rm", "-v", f"{self.name}:/data", "--entrypoint", "bash", IMAGE, "-ec", script)

    def start(self):
        env = [a for k, v in self.env.items() for a in ("-e", f"{k}={v}")]
        docker("run", "-d", "--name", self.name, "--network", PREFIX, "-v", f"{self.name}:/data", *env, IMAGE)
        return self

    def logs(self):
        return docker("logs", self.name)

    def wait_log(self, text, timeout=40, count=1):
        end = time.time() + timeout
        while self.logs().count(text) < count:
            assert time.time() < end, f"timeout waiting for {text!r}"
            time.sleep(0.2)

    def sh(self, script):
        return docker("exec", self.name, "bash", "-c", script, check=False)

    def serves(self, version):
        got = self.sh("curl -fsS http://localhost:2322/status")
        assert got == version, f"serves {got!r}, want {version!r}"

    def stop(self):
        start = time.time()
        docker("stop", "-t", "20", self.name)
        return time.time() - start, int(docker("inspect", "-f", "{{.State.ExitCode}}", self.name))


def expect(cond, msg):
    assert cond, msg


def in_order(text, *parts):
    pos = 0
    for p in parts:
        pos = text.find(p, pos)
        assert pos >= 0, f"{p!r} missing or out of order"


# --- Scenarios ---------------------------------------------------------------
def interrupted_download(p):
    """One transfer out of three is cut: only the lost chunks are sent again."""
    p.mirror(fault="cut")
    p.start().wait_log("ready index=v1")
    expect("retry 1/" in p.logs(), "no retry")
    sent = p.mirror()
    expect(sent < 10 << 20, f"{sent} bytes sent for a 6 MB dump")
    expect(p.sh("ls -A /data | grep -c dump_chunk") == "0", "chunk files left behind")


def replaced_during_download(p):
    p.mirror(fault="replace")
    p.start().wait_log("replaced upstream")
    p.wait_log("Initial download FAILED")
    seconds, code = p.stop()
    expect(seconds < 5, f"stop took {seconds:.1f}s")


def server_without_ranges(p):
    p.mirror(fault="norange")
    p.start().wait_log("ready index=v1")


def archive_without_index(p):
    p.mirror(file="NODIR")
    p.start().wait_log("does not contain a photon_data directory")
    expect("[java]" not in p.logs(), "Photon started without an index")


def update(p):
    """The JVM takes 2 s to stop: the swap must wait for it."""
    p.env.update(UPDATE_INTERVAL="3s", STOP_DELAY="2")
    p.start().wait_log("ready index=v1")
    p.mirror(file="v2")
    p.wait_log("previous index removed")
    in_order(p.logs(), "stopped cleanly index=v1", "Index swap in progress", "starting index=v2", "The new index answers")
    expect("FATAL" not in p.logs(), "port conflict")
    p.serves("v2")
    p.wait_log("already up to date")
    expect(p.sh("ls -d /data/photon_data_* /data/.validating") .count("No such file") == 2, "leftovers")


def frozen_jvm(p):
    p.env.update(UPDATE_INTERVAL="3s", STOP_DELAY="600", STOP_TIMEOUT="2")
    p.start().wait_log("ready index=v1")
    p.mirror(file="v2")
    p.wait_log("The new index answers")
    in_order(p.logs(), "SIGKILL", "Index swap in progress", "ready index=v2")


def broken_update(p):
    """A crashing index is rolled back, not downloaded again, then replaced."""
    p.env.update(UPDATE_INTERVAL="3s")
    p.start().wait_log("ready index=v1")
    p.mirror(file="BAD")
    p.wait_log("Restoring the previous index")
    p.wait_log("ready index=v1", count=2)
    p.serves("v1")
    p.wait_log("was rejected", count=2)
    expect(p.logs().count("New version detected") == 1, "rejected version downloaded again")
    p.mirror(file="v3")
    p.wait_log("ready index=v3")
    p.wait_log("The new index answers")


def mute_update(p):
    p.env.update(UPDATE_INTERVAL="3s", VALIDATION_TIMEOUT="3")
    p.start().wait_log("ready index=v1")
    p.mirror(file="MUTE")
    p.wait_log("ready index=v1", count=2)
    p.serves("v1")


def stop_while_serving(p):
    p.env.update(STOP_DELAY="2")
    p.start().wait_log("ready index=v1")
    seconds, code = p.stop()
    expect(code == 0 and seconds < 6, f"code={code} in {seconds:.1f}s")
    in_order(p.logs(), "Shutdown signal received", "stopped cleanly", "supervisor terminated")


def stop_while_downloading(p):
    p.mirror(fault="slow")
    p.start().wait_log("Streaming download")
    time.sleep(1)
    seconds, code = p.stop()
    expect(code == 0 and seconds < 4, f"code={code} in {seconds:.1f}s")


INDEX = 'mk() { mkdir -p /data/$1; echo $2 > /data/$1/VERSION; echo $2 > /data/$3; }; '


def resume_between_renames(p):
    """Killed after DATA -> OLD, before NEW -> DATA."""
    p.prepare(INDEX + "mk photon_data_old v1 .old_md5; mk photon_data_new v2 .new_md5; touch /data/.swap_pending /data/.validating")
    p.start().wait_log("The new index answers")
    p.serves("v2")
    expect("Streaming" not in p.logs(), "index downloaded again")


def resume_pending_swap(p):
    """Killed between the end of the download and the swap; the new index is bad."""
    p.prepare(INDEX + "mk photon_data v1 .current_md5; mk photon_data_new BAD .new_md5; touch /data/.swap_pending")
    p.start().wait_log("ready index=v1")
    in_order(p.logs(), "starting index=BAD", "Restoring the previous index", "ready index=v1")
    expect(p.sh("cat /data/.current_md5 /data/.rejected_md5") == "v1\nBAD", "wrong version files")


def resume_validation(p):
    """Killed while the new index was being validated."""
    p.prepare(INDEX + "mk photon_data BAD .current_md5; mk photon_data_old v1 .old_md5; touch /data/.validating")
    p.start().wait_log("ready index=v1")


def resume_rollback(p):
    """Killed in the middle of a rollback."""
    p.prepare(INDEX + "mk photon_data_bad BAD .current_md5; mk photon_data_old v1 .old_md5; touch /data/.validating")
    p.start().wait_log("ready index=v1")
    expect("Streaming" not in p.logs(), "index downloaded again")


def invalid_interval(p):
    p.env.update(UPDATE_INTERVAL="1 day")
    p.start().wait_log("invalid UPDATE_INTERVAL")


SCENARIOS = [interrupted_download, replaced_during_download, server_without_ranges, archive_without_index, update,
             frozen_jvm, broken_update, mute_update, stop_while_serving, stop_while_downloading,
             resume_between_renames, resume_pending_swap, resume_validation, resume_rollback, invalid_interval]


def run(scenario):
    p = Photon(scenario.__name__)
    start = time.time()
    try:
        scenario(p)
        return True, f"ok    {scenario.__name__} ({time.time() - start:.0f}s)"
    except Exception as err:
        logs = docker("logs", "--tail", "40", p.name, check=False)
        return False, f"FAIL  {scenario.__name__}: {err}\n{traceback.format_exc(limit=-1)}\n{logs}\n"
    finally:
        docker("rm", "-f", p.name, check=False)
        docker("volume", "rm", p.name, check=False)


if __name__ == "__main__":
    wanted = [s for s in SCENARIOS if s.__name__ in sys.argv[1:]] or SCENARIOS
    try:
        docker("build", "-q", "-t", IMAGE, "-f", f"{HERE}/Dockerfile", f"{HERE}/..")
        docker("network", "create", PREFIX)
        docker("run", "-d", "--name", MIRROR, "--network", PREFIX, "-p", "127.0.0.1::8000",
               "--entrypoint", "python3", IMAGE, "/mirror.py")
        PORT = docker("port", MIRROR, "8000").rsplit(":", 1)[1]
        while "mirror ready" not in docker("logs", MIRROR):
            time.sleep(0.2)
        with ThreadPoolExecutor(8) as pool:
            results = list(pool.map(run, wanted))
    finally:
        docker("rm", "-f", MIRROR, check=False)
        docker("network", "rm", PREFIX, check=False)
        docker("rmi", IMAGE, check=False)
    print("\n".join(msg for _, msg in results))
    sys.exit(0 if all(ok for ok, _ in results) else 1)
