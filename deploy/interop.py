"""Compare both generated clients and the OpenAPI response with the built CLI."""

import argparse
import json
import os
from pathlib import Path
import subprocess
import sys
import time
import urllib.error
import urllib.request

import grpc
import yaml


HTTP = "127.0.0.1:18080"
GRPC = "127.0.0.1:19090"
ROUTE = "/api/ui/v1/platform/version"
BINARY = Path(".bin/platform").resolve()


def cli_version():
    lines = subprocess.check_output([BINARY, "version"], text=True).splitlines()
    version, commit = (line.split() for line in lines)
    if version[0] != "platform" or commit[0] != "commit":
        raise ValueError(f"Unexpected CLI identity: {lines}")
    return {"version": version[1], "commit": commit[1]}


def check_openapi(server, expected):
    spec = yaml.safe_load(Path("api/gen/openapi/openapi.yaml").read_text())
    operation = spec["paths"][ROUTE]["get"]
    deadline = time.monotonic() + 10
    while True:
        try:
            response = urllib.request.urlopen(f"http://{HTTP}{ROUTE}", timeout=2)
            break
        except urllib.error.HTTPError:
            raise
        except urllib.error.URLError:
            if server.poll() is not None or time.monotonic() >= deadline:
                raise
            time.sleep(0.1)
    with response:
        status, media = response.status, response.headers.get_content_type()
        payload = json.load(response)
    if (status, media) != (200, "application/json"):
        raise ValueError(f"Unexpected HTTP response: {status} {media}")
    schema_ref = operation["responses"][str(status)]["content"][media]["schema"]["$ref"]
    schema = spec
    for key in schema_ref.removeprefix("#/").split("/"):
        schema = schema[key]
    unexpected = payload.keys() - schema["properties"].keys()
    if unexpected:
        raise ValueError(f"HTTP returned fields absent from OpenAPI: {unexpected}")
    for key, value in expected.items():
        if schema["properties"][key]["type"] != "string" or payload.get(key) != value:
            raise ValueError(f"OpenAPI or response mismatch for {key}: {payload}")
    print(f"OpenAPI GET {ROUTE} -> {status} {media} {json.dumps(payload)}", flush=True)


def check_client(label, command, expected, env=None):
    result = json.loads(subprocess.check_output(command, text=True, timeout=15, env=env))
    if result != expected:
        raise ValueError(f"{label}: expected {expected}, got {result}")
    print(f"{label} -> {json.dumps(result)}", flush=True)


def check_absent_example():
    try:
        urllib.request.urlopen(f"http://{HTTP}/test/v1/labels/P01", timeout=2).close()
    except urllib.error.HTTPError as exc:
        if exc.code != 404:
            raise
    else:
        raise ValueError("Required-only binary exposed the example HTTP route")
    with grpc.insecure_channel(GRPC) as channel:
        try:
            channel.unary_unary("/things.test.v1.ExampleService/Lookup")(b"", timeout=3)
        except grpc.RpcError as exc:
            if exc.code() != grpc.StatusCode.UNIMPLEMENTED:
                raise
        else:
            raise ValueError("Required-only binary exposed the example gRPC service")
    print("Required-only binary: example HTTP 404, gRPC UNIMPLEMENTED.", flush=True)


def run(clients, extra, required_only):
    ts_client = clients / "web/examples/version.mts"
    subprocess.run(["tsc", "--noEmit", "--strict", "--skipLibCheck", "--target", "es2022",
                    "--module", "nodenext", "--allowImportingTsExtensions",
                    "--typeRoots", str(Path(os.environ["THINGS_JS_TOOLS"]) / "node_modules/@types"),
                    str(ts_client)], check=True)
    expected = cli_version()
    print(f"CLI -> {json.dumps(expected)}", flush=True)
    server = subprocess.Popen([BINARY, "server", "--http-addr", HTTP, "--grpc-addr", GRPC])
    try:
        check_openapi(server, {**expected, **extra})
        if required_only:
            check_absent_example()
        check_client("TypeScript HTTP", ["node", ts_client, f"http://{HTTP}"], expected)
        pythonpath = os.pathsep.join([str(clients / "api/gen/python"), os.environ["PYTHONPATH"]])
        check_client("Python gRPC", [sys.executable, clients / "runner/examples/version.py", GRPC],
                     expected, env={**os.environ, "PYTHONPATH": pythonpath})
    finally:
        server.terminate()
        try:
            server.wait(timeout=10)
        except subprocess.TimeoutExpired:
            server.kill()
            server.wait()
            raise
    if server.returncode != 0:
        raise SystemExit(f"Server did not stop cleanly: {server.returncode}")


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--clients", type=Path, default=Path.cwd(), help="checkout containing client code")
    parser.add_argument("--expect-extra", type=json.loads, default={}, help="additional expected JSON fields")
    parser.add_argument("--required-only", action="store_true", help="verify that example endpoints are absent")
    args = parser.parse_args()
    run(args.clients.resolve(), args.expect_extra, args.required_only)
