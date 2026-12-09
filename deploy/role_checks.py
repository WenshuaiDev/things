"""Observe the packaged processes from their isolated internal Docker network."""
import json
import re
import socket
import sys
import time
import urllib.error
import urllib.request

VERSION = "/api/ui/v1/platform/version"


def get(host, path, port=9100, headers=None):
    req = urllib.request.Request(f"http://{host}:{port}{path}", headers=headers or {})
    try:
        response = urllib.request.urlopen(req, timeout=2)
    except urllib.error.HTTPError as error:
        response = error
    with response:
        return response.status, response.headers, response.read().decode()


def ready(host, expected, role=None, reason=None):
    prefix = f"/roles/{role}" if role else ""
    assert get(host, prefix + "/livez")[0] == 200
    status, _, body = get(host, prefix + "/readyz")
    payload = json.loads(body)
    assert status == (200 if expected else 503) and payload["ready"] is expected, body
    if role:
        assert [s["role"] for s in payload["roles"]] == [role], body
    if reason:
        assert reason in body, body
    for state in payload["roles"]:
        metrics = get(host, f'/roles/{state["role"]}/metrics')[2]
        assert f'things_role_ready{{role="{state["role"]}"}} {int(state["ready"])}' in metrics
    return payload["roles"]


def ports(host, api):
    for port in (8000, 9000):
        with socket.socket() as sock:
            sock.settimeout(1)
            assert (sock.connect_ex((host, port)) == 0) is api, (host, port)


def check(phase):
    if phase == "cold":
        for name in ("api", "pipeline", "worker"):
            ready(name, False, reason="PostgreSQL")
            ports(name, name == "api")
            ready("combined", False, name)
        ready("combined", False)
        assert get("api", VERSION, 8000)[0] == 503
        assert get("combined", VERSION, 8000)[0] == 503
        ports("gateway", False)
        ports("background", False)
        assert get("background", "/roles/api/readyz")[0] == 404
    elif phase == "waiting":
        ready("waiting", False)
    elif phase == "old":
        for name in ("api", "pipeline", "worker"):
            ready(name, False, reason="data-link current=0 expected=1")
            ready("combined", False, name, "data-link current=0 expected=1")
        assert get("api", VERSION, 8000)[0] == 503
    elif phase == "pg":
        ready("api", True)
        ready("combined", True, "api")
        ready("combined", False)
        ready("pipeline", False)
        ready("worker", False)
        assert get("combined", VERSION, 8000)[0] == 200
    elif phase in ("streams", "timeseries"):
        pipeline, = ready("pipeline", phase == "timeseries")
        worker, = ready("worker", False)
        assert pipeline["dependencies"]["rabbitmq_stream"]["up"]
        assert worker["dependencies"]["rabbitmq_amqp"]["up"]
        assert not worker["dependencies"]["valkey"]["up"]
        assert pipeline["dependencies"]["clickhouse"]["up"] == (phase == "timeseries")
        ready("combined", True, "api")
        ready("combined", False)
    elif phase == "postgres-down":
        for name in ("api", "pipeline", "worker"):
            state, = ready(name, False)
            assert not state["dependencies"]["postgres"]["up"]
        ready("gateway", True)
    elif phase in ("local", "broker-down"):
        state, = ready("gateway", True)
        assert state["dependencies"]["rabbitmq_stream"]["up"] is False and state["pending_segments"] == 2, state
        assert state["dependencies"]["rabbitmq_stream"]["failures"] > 0, state
        if phase == "broker-down":
            ready("pipeline", False, reason="stream authentication or connection unavailable")
            ready("worker", False, reason="AMQP authentication or connection unavailable")
            ready("combined", True, "api")
    elif phase == "rules":
        ready("gateway", False, reason="invalid local rules")
    elif phase == "readonly":
        ready("readonly", False, reason="spool is not writable")
    elif phase.startswith("spool-"):
        writable = phase != "spool-unwritable"
        visible = phase != "spool-hidden"
        state, = ready("spool", writable)
        deps = state["dependencies"]
        assert deps["spool"]["up"] is writable and deps["backlog"]["up"] is visible, state
        assert deps["backlog"]["required"] is False and deps["rabbitmq_stream"]["up"] is False, state
        assert state.get("pending_segments") == (1 if visible else None), state
        metrics = get("spool", "/roles/gateway/metrics")[2]
        assert ('things_gateway_pending_segments{role="gateway"}' in metrics) is visible, metrics
    elif phase == "all":
        for name in ("api", "pipeline", "worker", "gateway", "combined", "background"):
            statuses = ready(name, True)
            expected = {"combined": ["api", "pipeline", "worker"], "background": ["pipeline", "worker"]}.get(name, [name])
            assert [s["role"] for s in statuses] == expected
            assert all(d["up"] for s in statuses for d in s["dependencies"].values()), statuses
            for r in expected:
                status, headers, metrics = get(name, f"/roles/{r}/metrics")
                assert status == 200 and "text/plain" in headers["Content-Type"]
                assert f'things_role_ready{{role="{r}"}} 1' in metrics
                assert "things_dependency_retries_total{" in metrics
                for line in metrics.splitlines():
                    if not line.startswith("#"):
                        assert re.fullmatch(r'[a-z_:][a-z0-9_:]*\{[^}]+\} [0-9]+', line), line
            assert get(name, "/metrics")[0] == 200
        status, headers, body = get("api", VERSION, 8000, {"X-Request-ID":"req-13", "X-Task-ID":"task-13", "X-Raw-Record-ID":"raw-13"})
        assert status == 200 and headers.get("x-request-id") == "req-13" and json.loads(body)["commit"]
        assert get("api", "/metrics", 8000)[0] == 404
    else:
        raise ValueError(phase)


if sys.argv[1] == "logs":
    rows = [json.loads(line) for line in sys.stdin if line.strip()]
    assert rows and all("msg" in row and "level" in row for row in rows)
    assert any(row.get("msg") == "draining" for row in rows)
    if sys.argv[2] == "api":
        assert any((r.get("request_id"),r.get("task_id"),r.get("raw_record_id")) == ("req-13","task-13","raw-13") for r in rows)
        assert any(r.get("request_id") == "rpc-13" and r.get("raw_record_id") == "rpc-raw" for r in rows)
else:
    deadline = time.monotonic() + 45
    while True:
        try:
            check(sys.argv[1])
            break
        except (AssertionError, OSError, ValueError) as error:
            if time.monotonic() >= deadline:
                raise
            time.sleep(0.2)
print(f"Role acceptance passed: {' '.join(sys.argv[1:])}")
