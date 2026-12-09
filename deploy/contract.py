"""Generate the API and check it against the receiving branch's contract."""

import argparse
import filecmp
import hashlib
import os
from pathlib import Path
import shutil
import subprocess
import sys
import tempfile

from google.api import annotations_pb2
from google.protobuf import descriptor_pb2
import grpc_tools


PROTO = Path("api/proto")
GENERATED = Path("api/gen")
SCHEMA = GENERATED / "schema.binpb"
FIRST_BASELINE = Path("api/baseline/v1.binpb")


def generate(out, fixture_out):
    for directory in ("go", "python", "typescript", "openapi"):
        (out / directory).mkdir(parents=True)
    sources = sorted(p.relative_to(PROTO).as_posix() for p in PROTO.rglob("*.proto"))
    if not sources:
        raise SystemExit(f"No proto files in {PROTO}")
    protoc = [
        sys.executable, "-m", "grpc_tools.protoc", f"-I{PROTO}",
        f"-I{Path(grpc_tools.__file__).parent / '_proto'}",
        f"-I{Path(annotations_pb2.__file__).parents[2]}",
    ]
    subprocess.run([
        *protoc, "--include_imports", f"--descriptor_set_out={out / SCHEMA.name}",
        f"--go_out=paths=source_relative:{out / 'go'}",
        f"--go-grpc_out=paths=source_relative:{out / 'go'}",
        f"--go-http_out=paths=source_relative:{out / 'go'}",
        f"--python_out={out / 'python'}", f"--typescript-http_out={out / 'typescript'}",
        *sources,
    ], check=True)
    schema = descriptor_pb2.FileDescriptorSet.FromString((out / SCHEMA.name).read_bytes())
    services = [f.name for f in schema.file if f.name in sources and f.service]
    if services:
        subprocess.run([
            *protoc, f"--grpc_python_out={out / 'python'}",
            "--openapi_opt=fq_schema_naming=true,default_response=false,title=Things API,version=1.0.0",
            f"--openapi_out={out / 'openapi'}",
            *services,
        ], check=True)
    fixture = Path("internal/modules/example")
    fixture_out.mkdir()
    go_module = "github.com/WenshuaiDev/things/internal/modules/example/testapi"
    subprocess.run([
        *protoc, f"-I{fixture / 'proto'}",
        *(f"--{tool}_out=module={go_module}:{fixture_out}" for tool in ("go", "go-grpc", "go-http")),
        "things/test/v1/example.proto",
    ], check=True)
    return sources


def resolve_baseline(tmp, candidate):
    requested = os.environ.get("THINGS_API_BASE_REF")
    if requested and requested.startswith("sha256:"):
        actual = "sha256:" + hashlib.sha256(FIRST_BASELINE.read_bytes()).hexdigest()
        if requested != actual:
            raise SystemExit(f"Initial contract digest mismatch: expected {requested}, found {actual}")
        return FIRST_BASELINE, f"{FIRST_BASELINE} ({actual})"
    ref = requested
    if not ref:
        head = subprocess.check_output(["git", "rev-parse", "HEAD"], text=True).strip()
        base = subprocess.run(["git", "merge-base", "HEAD", "origin/main"],
                              capture_output=True, text=True)
        ref = base.stdout.strip() or head
        if ref == head:
            committed = subprocess.run(["git", "show", f"HEAD:{SCHEMA}"], capture_output=True)
            if committed.returncode == 0 and committed.stdout == candidate:
                # Verify the change introduced by this commit even on a clean main checkout.
                ref = "HEAD^"
    result = subprocess.run(["git", "show", "--end-of-options", f"{ref}:{SCHEMA}"], capture_output=True)
    if result.returncode == 0:
        baseline = tmp / "previous.binpb"
        baseline.write_bytes(result.stdout)
        return baseline, f"{ref}:{SCHEMA}"
    if requested:
        raise SystemExit(f"Cannot read contract baseline {requested}:{SCHEMA}")
    return FIRST_BASELINE, str(FIRST_BASELINE)


def methods(schema, project_sources):
    return {
        f"{f.package}.{service.name}.{method.name}": method
        for f in schema.file if f.name in project_sources
        for service in f.service for method in service.method
    }


def check_contract(sources, out, tmp):
    sys.path.insert(0, str(out / "python"))
    from things.contract.v1.operation_pb2 import OperationCategory, operation_category

    # Parse after registering the method option so its value can be decoded.
    candidate = (out / SCHEMA.name).read_bytes()
    schema = descriptor_pb2.FileDescriptorSet.FromString(candidate)
    current = methods(schema, sources)
    for name, method in current.items():
        category = method.options.Extensions[operation_category]
        if not category or category not in OperationCategory.values():
            raise SystemExit(f"{name}: missing or invalid operation_category")

    baseline, label = resolve_baseline(tmp, candidate)
    print(f"Comparing contract against {label}", flush=True)
    subprocess.run(["buf", "breaking", str(out / SCHEMA.name), "--against", str(baseline),
                    "--config", '{"version":"v2","breaking":{"use":["FILE"]}}'],
                   env={**os.environ, "BUF_CACHE_DIR": str(tmp / "buf-cache")}, check=True)
    previous = descriptor_pb2.FileDescriptorSet.FromString(baseline.read_bytes())
    for name, method in methods(previous, sources).items():
        if name in current:
            for option in (annotations_pb2.http, operation_category):
                if method.options.Extensions[option] != current[name].options.Extensions[option]:
                    raise SystemExit(f"{name}: changed method option {option.full_name}")


def files(root):
    return {p.relative_to(root) for p in root.rglob("*") if p.is_file()}


def sync_products(out, check, destination=GENERATED):
    expected, stored = files(out), files(destination)
    changed = {p for p in expected & stored
               if not filecmp.cmp(out / p, destination / p, shallow=False)}
    if check:
        differences = sorted((expected ^ stored) | changed)
        if differences:
            raise SystemExit("Generated output differs:\n" + "\n".join(str(destination / p) for p in differences))
        print(f"All {len(expected)} generated files match.")
        return
    for p in sorted((expected - stored) | changed):
        dest = destination / p
        dest.parent.mkdir(parents=True, exist_ok=True)
        shutil.copyfile(out / p, dest)
    for p in sorted(stored - expected):
        (destination / p).unlink()
    print(f"Generated {len(expected)} files in {destination}.")


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("command", choices=("generate", "check"))
    check = parser.parse_args().command == "check"
    with tempfile.TemporaryDirectory(prefix="things-contract-") as scratch:
        tmp = Path(scratch)
        out = tmp / "gen"
        fixture_out = tmp / "fixture"
        sources = generate(out, fixture_out)
        if check:
            check_contract(sources, out, tmp)
        sync_products(out, check)
        sync_products(fixture_out, check, Path("internal/modules/example/testapi"))


if __name__ == "__main__":
    try:
        main()
    except subprocess.CalledProcessError as exc:
        sys.exit(exc.returncode)
