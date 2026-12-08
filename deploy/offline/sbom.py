"""Inventory the linked Go binary and, for contract builds, the actual build tools."""
import argparse
import hashlib
import importlib.metadata
import json
import os
from pathlib import Path
import platform
import shutil
import subprocess


def component(kind, name, version):
    return {"type": kind, "name": name, "version": version}


def go_info(binary):
    return json.loads(subprocess.check_output(["go", "version", "-m", "-json", binary]))


def modules(info):
    for dependency in info.get("Deps", []):
        module = dependency.get("Replace") or dependency
        if dependency.get("Replace") and not module.get("Version"):
            item = component("library", dependency["Path"], dependency["Version"])
            item["properties"] = [{"name": "things:source-replacement", "value": module["Path"]}]
            yield item
        else:
            yield component("library", module["Path"], module.get("Version") or "(local)")


def build_tools(go_version):
    yield component("application", "Go", go_version)
    base = Path("deploy/go-image").read_text().strip()
    yield component("container", *base.rsplit("@", 1))
    if "THINGS_JS_TOOLS" not in os.environ:
        return
    for line in Path("/inputs/Dockerfile").read_text().splitlines():
        if line.startswith("FROM ") and "@sha256:" in line:
            yield component("container", *line.split()[1].rsplit("@", 1))
    yield component("application", "Node.js", subprocess.check_output(
        ["node", "-p", "process.versions.node"], text=True).strip())
    pnpm = json.loads(Path("/inputs/pnpm/package.json").read_text())
    yield component("application", "pnpm", pnpm["version"])
    yield component("application", "Python", platform.python_version())
    for dist in importlib.metadata.distributions(path=os.environ["PYTHONPATH"].split(os.pathsep)):
        yield component("library", dist.metadata["Name"], dist.version)
    packages = Path(os.environ["THINGS_JS_TOOLS"]) / "node_modules/.pnpm"
    for layout in ("*/node_modules/*/package.json", "*/node_modules/@*/*/package.json"):
        for path in packages.glob(layout):
            data = json.loads(path.read_text())
            yield component("library", data["name"], data["version"])
    generator_dir = Path(shutil.which("protoc-gen-go")).parent
    for binary in generator_dir.glob("protoc-gen-*"):
        info = go_info(binary)
        yield component("application", info["Path"], info["Main"]["Version"])
        yield from modules(info)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("binary", type=Path)
    parser.add_argument("version")
    parser.add_argument("revision")
    parser.add_argument("output", type=Path)
    args = parser.parse_args()
    info = go_info(args.binary)
    settings = {item["Key"]: item["Value"] for item in info["Settings"]}
    with args.binary.open("rb") as stream:
        digest = hashlib.file_digest(stream, "sha256").hexdigest()
    application = component("application", "platform", args.version)
    properties = {"commit": args.revision, "platform": settings["GOOS"] + "/" + settings["GOARCH"]}
    if os.environ.get("THINGS_INPUT_REF"):
        properties["input-image"] = os.environ["THINGS_INPUT_REF"]
    application["hashes"] = [{"alg": "SHA-256", "content": digest}]
    application["properties"] = [{"name": "things:" + k, "value": v} for k, v in properties.items()]
    tools = {(item["type"], item["name"], item["version"]): item for item in build_tools(info["GoVersion"])}
    bom = {
        "bomFormat": "CycloneDX", "specVersion": "1.6", "version": 1,
        "metadata": {"component": application, "tools": {"components": [tools[key] for key in sorted(tools)]}},
        "components": sorted(modules(info), key=lambda item: item["name"]),
    }
    args.output.write_text(json.dumps(bom, indent=2) + "\n")


if __name__ == "__main__":
    main()
