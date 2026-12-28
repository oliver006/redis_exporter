"""Run make test-ipv6 on Linux with a local Docker daemon and IPv6 loopback."""

import json
import re
import signal
import socket
import subprocess
import sys
import tempfile
import time
from contextlib import ExitStack
from http.client import HTTPConnection
from urllib.parse import urlencode

PORTS = (19000, 19001, 19002)
TARGETS = [f"redis://[::1]:{port}" for port in PORTS]
# Slots 5061, 6469 and 12182. SET without -c below verifies each owner.
KEYS = {"bar": 11, "zap": 22, "foo": 33}


def output(*args):
    return subprocess.check_output(args, text=True, timeout=60).strip()


def wait_for(description, ready):
    for _ in range(60):
        if ready():
            return
        time.sleep(0.5)
    raise RuntimeError(f"Timed out waiting for {description}")


def start_cluster(stack):
    # Host networking has no port mappings. Check data and cluster bus ports.
    with ExitStack() as reservations:
        for port in PORTS:
            for number in (port, port + 10000):
                try:
                    reservations.enter_context(socket.create_server(("::1", number), family=socket.AF_INET6))
                except OSError as exc:
                    raise RuntimeError(f"Cannot bind [::1]:{number}: {exc}") from exc

    nodes = []
    for port in PORTS:
        node = output(
            "docker", "create", "--network", "host", "redis:7.4",
            "redis-server", "--bind", "::1", "--port", str(port),
            "--cluster-enabled", "yes", "--cluster-announce-ip", "::1",
            "--cluster-announce-port", str(port),
            "--cluster-announce-bus-port", str(port + 10000),
        )
        stack.callback(output, "docker", "rm", "-fv", node)
        nodes.append(node)

    subprocess.run(["docker", "start", *nodes], check=True)

    def cli(port, *args):
        return output("docker", "exec", nodes[0], "redis-cli", "-h", "::1",
                      "-p", str(port), *args)

    def reachable():
        for node, port in zip(nodes, PORTS):
            if output("docker", "inspect", "-f", "{{.State.Running}}", node) != "true":
                subprocess.run(["docker", "logs", node])
                raise RuntimeError(f"Redis failed to start in {node}")
            try:
                if cli(port, "ping") != "PONG":
                    return False
            except subprocess.CalledProcessError:
                return False
        return True

    wait_for("Redis on IPv6 loopback", reachable)
    print(cli(PORTS[0], "--cluster", "create", *(f"::1:{p}" for p in PORTS),
              "--cluster-yes"))

    def ready():
        for port in PORTS:
            info = cli(port, "cluster", "info").splitlines()
            if "cluster_state:ok" not in info or "cluster_slots_ok:16384" not in info:
                return False
        return True

    wait_for("all primaries to serve all 16384 slots", ready)
    slots = json.loads(cli(PORTS[0], "--json", "cluster", "slots"))
    nodes_info = cli(PORTS[0], "cluster", "nodes")
    if sorted(row[2][:2] for row in slots) != [["::1", p] for p in PORTS]:
        raise RuntimeError(f"Unexpected CLUSTER SLOTS: {slots}")
    addresses = sorted(line.split()[1] for line in nodes_info.splitlines())
    if addresses != [f"::1:{p}@{p + 10000}" for p in PORTS]:
        raise RuntimeError(f"Unexpected CLUSTER NODES: {nodes_info}")

    for port, (key, value) in zip(PORTS, KEYS.items()):
        reply = cli(port, "set", key, str(value))
        if reply != "OK":
            raise RuntimeError(f"SET {key} on {port}: {reply}")

    def moved_count():
        total = 0
        for port in PORTS:
            stats = cli(port, "info", "errorstats")
            match = re.search(r"^errorstat_MOVED:count=(\d+)", stats, re.MULTILINE)
            if match:
                total += int(match[1])
        return total

    return moved_count


def check_exporter(binary, port, moved_count):
    def get(path):
        conn = HTTPConnection("::1", port, timeout=10)
        try:
            conn.request("GET", path)
            response = conn.getresponse()
            body = response.read().decode()
            if response.status != 200:
                raise RuntimeError(f"{path}: HTTP {response.status}: {body}")
            return body
        finally:
            conn.close()

    with subprocess.Popen([binary, "--is-cluster", "--redis.addr", TARGETS[0],
                           "--web.listen-address", f"[::1]:{port}"]) as exporter:
        def ready():
            if exporter.poll() is not None:
                raise RuntimeError("Exporter exited during startup")
            try:
                get("/health")
                return True
            except ConnectionRefusedError:
                return False

        try:
            wait_for("exporter", ready)
            groups = json.loads(get("/discover-cluster-nodes"))
            targets = sorted(t for group in groups for t in group["targets"])
            if targets != TARGETS:
                raise RuntimeError(f"Unexpected discovery targets: {targets}")

            # A failed MOVED can silently drop a key while redis_up stays 1.
            expected = {"redis_up 1"}
            for key, value in KEYS.items():
                labels = f'{{db="db0",key="{key}"}}'
                expected.add(f"redis_key_value{labels} {value}")
                expected.add(f"redis_key_size{labels} {len(str(value))}")
            before = moved_count()
            for target in targets:
                query = urlencode({"target": target, "check-single-keys": ",".join(KEYS)})
                missing = expected.difference(get("/scrape?" + query).splitlines())
                if missing:
                    raise RuntimeError(f"{target} missing metrics: {sorted(missing)}")
                print(f"{target} returned all key values and sizes")
            redirects = moved_count() - before
            if redirects <= 0:
                raise RuntimeError("No MOVED redirects during exporter scrapes")
            print(f"Redis reported {redirects} MOVED redirects during scrapes")
        finally:
            exporter.terminate()


if __name__ == "__main__":
    if sys.platform != "linux":
        sys.exit("test-ipv6 requires Linux Docker host networking")
    signal.signal(signal.SIGTERM, signal.default_int_handler)
    with tempfile.TemporaryDirectory() as tmp, ExitStack() as stack:
        binary = tmp + "/redis_exporter"
        subprocess.run(["go", "build", "-o", binary, "."], check=True)
        count_redirects = start_cluster(stack)
        with socket.socket(socket.AF_INET6) as listener:
            listener.bind(("::1", 0))
            port = listener.getsockname()[1]
        check_exporter(binary, port, count_redirects)
