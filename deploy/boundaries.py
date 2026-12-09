"""Check compiled package imports and PostgreSQL schema ownership, without a running platform."""

import argparse
from collections import deque
from dataclasses import dataclass
import json
from pathlib import Path
import re
import subprocess
import sys


class Violation(ValueError):
    pass


@dataclass
class Module:
    id: str
    schema: str
    required: bool
    dependencies: list[str]
    directory: Path


def declarations():
    modules = {}
    owners = {}
    for area in (Path("internal/kernel"), Path("internal/modules")):
        for directory in sorted(area.glob("*/")):
            file = directory / "module.json"
            if not (file.exists() or (directory / "descriptor.go").exists() or (directory / "migrations").exists()):
                continue  # Support packages and module scaffolds have no declaration.
            if not file.is_file():
                raise Violation(f"{directory}: module.json missing for module descriptor or migrations")
            try:
                spec = json.loads(file.read_text())
            except json.JSONDecodeError as exc:
                raise Violation(f"{file}:{exc.lineno}: {exc.msg}") from exc
            if not isinstance(spec, dict):
                raise Violation(f"{file}: expected a module declaration object")
            for key in ("id", "version", "schema"):
                if not isinstance(spec.get(key), str) or not spec[key]:
                    raise Violation(f"{file}: expected a non-empty string for {key}")
            if spec.get("required") is not (area.name == "kernel"):
                raise Violation(f"{file}: invalid required flag for {area}")
            deps = spec.get("dependencies", [])
            if not isinstance(deps, list) or not all(isinstance(d, str) and d for d in deps):
                raise Violation(f"{file}: expected a list of module IDs for dependencies")
            m = Module(spec["id"], spec["schema"], spec["required"], deps, directory)
            if m.id in modules or m.schema in owners:
                raise Violation(f"{file}: duplicate module ID {m.id} or schema {m.schema}")
            modules[m.id] = m
            owners[m.schema] = m.id
    for m in modules.values():
        for dep in m.dependencies:
            if dep not in modules or (m.required and not modules[dep].required):
                raise Violation(f"{m.directory}/module.json: invalid dependency {m.id} -> {dep}")
    return modules


def imports():
    module = subprocess.check_output(["go", "list", "-m"], text=True).strip()
    template = '{{.ImportPath}} {{join .Imports " "}}'
    output = subprocess.check_output(["go", "list", "-mod=readonly", "-deps", "-f", template, "./..."], text=True)
    graph = {}
    local = set()
    for line in output.splitlines():
        fields = line.split()
        package, *deps = [path.removeprefix(module + "/") for path in fields]
        graph[package] = sorted(deps)
        if fields[0].startswith(module + "/") or fields[0] == module:
            local.add(package)
    return graph, local


def within(path, root):
    return path == root or path.startswith(root + "/")


def optional_owner(path):
    if path.startswith("internal/modules/"):
        return "/".join(path.split("/")[:3])
    return None


PUBLIC_KERNEL = {"internal/kernel/module", "internal/kernel/buildinfo"}
DATABASE_PACKAGES = (
    "internal/infra/postgres", "internal/infra/clickhouse",
    "gorm.io/driver", "gorm.io/gorm", "github.com/jackc/pgx", "github.com/jackc/pgconn",
    "github.com/ClickHouse/clickhouse-go", "github.com/ClickHouse/ch-go",
)


def check_reachable(graph, root, forbidden, stop_at=None):
    parents = {root: None}
    queue = deque([root])
    while queue:
        parent = queue.popleft()
        for package in graph[parent]:
            reason = forbidden(parent, package)
            if reason:
                chain = [package, parent]
                while parents[chain[-1]] is not None:
                    chain.append(parents[chain[-1]])
                raise Violation(reason + ": " + " -> ".join(reversed(chain)))
            if package in parents:
                continue
            parents[package] = parent
            if package in graph and not (stop_at and stop_at(package)):
                queue.append(package)


def gateway_rule(parent, package, local):
    if within(package, "internal/kernel") or within(package, "internal/modules"):
        return "G3 gateway imports business code"
    # UUID and other value types implement driver.Valuer without opening a DB.
    if package == "database/sql" or (package == "database/sql/driver" and parent in local):
        return "G3 gateway imports a database package"
    if any(within(package, prefix) for prefix in DATABASE_PACKAGES):
        return "G3 gateway imports a database package"


def check_layers(source, imports):
    parts = source.split("/")
    if len(parts) < 4 or parts[:2] not in (["internal", "kernel"], ["internal", "modules"]):
        return
    if parts[3] not in ("biz", "service", "data"):
        return
    for dep in imports:
        target = dep.split("/")
        if len(target) >= 4 and target[:3] == parts[:3] and target[3] != parts[3] and target[3] in ("service", "data"):
            raise Violation(f"Invalid layer import: {source} -> {dep}")


def check_imports(graph, local, modules, required_only):
    by_directory = {m.directory.as_posix(): m for m in modules.values()}
    for root in sorted(local):
        check_layers(root, graph[root])
        if within(root, "internal/kernel"):
            check_reachable(graph, root, lambda _, p: "G1 kernel imports an optional module" if within(p, "internal/modules") else None)
        elif within(root, "internal/gateway"):
            check_reachable(graph, root, lambda parent, dep: gateway_rule(parent, dep, local))
        elif (owner := optional_owner(root)):
            source = by_directory.get(owner)

            def module_rule(_, package):
                if within(package, "internal/kernel") and package not in PUBLIC_KERNEL:
                    return "Module imports a private kernel package"
                target = optional_owner(package)
                if target and target != owner:
                    peer = by_directory.get(target)
                    if not source or not peer or peer.id not in source.dependencies:
                        return "Undeclared optional module dependency"

            # A declared peer or a public API owns its own outgoing edges.
            check_reachable(graph, root, module_rule, lambda p: p in PUBLIC_KERNEL or optional_owner(p) not in (None, owner))
    if required_only:
        check_reachable(graph, "cmd/platform", lambda _, p: "Required-only release links an optional module" if within(p, "internal/modules") else None)
    else:
        check_reachable(graph, "cmd/platform", lambda _, p: "Release links the test example" if optional_owner(p) == "internal/modules/example" else None)


# Keep PostgreSQL identifiers intact, including quoted names and whitespace around dots.
# Keep token offsets to locate violations in the original script.
SQL_TOKENS = re.compile(r"""--[^\n]*|/\*|'(?:''|[^'])*'|"(?:""|[^"])*"|\$(?:[^\W\d]\w*)?\$|[^\W\d][\w$]*|[^\s]""")
BLOCK_DELIMITERS = re.compile(r"/\*|\*/")


def sql_tokens(sql):
    pos = 0
    while match := SQL_TOKENS.search(sql, pos):
        token = match.group()
        pos = match.end()
        if token.startswith("--"):
            continue
        if token == "/*":
            depth = 1
            for mark in BLOCK_DELIMITERS.finditer(sql, pos):
                depth += 1 if mark.group() == "/*" else -1
                if depth == 0:
                    pos = mark.end()
                    break
            else:
                raise Violation("unterminated SQL comment")
            continue
        if token.startswith("$") and token.endswith("$") and len(token) > 1:
            end = sql.find(token, pos)
            if end < 0:
                raise Violation("unterminated SQL dollar quote")
            pos = end + len(token)
            token = sql[match.start():pos]
        yield token, match.start()


def sql_references(sql, schemas):
    tokens = list(sql_tokens(sql))
    words = [token.lower() for token, _ in tokens]
    schema_context = False
    statement = []
    for i, (token, offset) in enumerate(tokens):
        word = words[i]
        if token == ";":
            schema_context = False
            statement.clear()
            continue
        statement.append(word)
        if word in ("schema", "search_path") or word == "'search_path'":
            schema_context = True
        if token.startswith("'") or (token.startswith("$") and len(token) > 1):
            quoted = token.startswith("'")
            width = 1 if quoted else token.index("$", 1) + 1
            literal = token[width:-width]
            if quoted:
                literal = literal.replace("''", "'")
            previous = words[i - 1] if i else ""
            if statement[0] == "comment" and previous == "is":
                continue
            routine = previous == "as" and statement[0] == "create" and ("function" in statement or "procedure" in statement)
            if statement[0] == "do" or previous == "execute" or routine:
                for ident, inner in sql_references(literal, schemas):
                    yield ident, offset if quoted else offset + width + inner
                continue
            # PostgreSQL accepts strings for search paths and relation lookups.
            # Ordinary text values and comments do not identify a relation.
            cast = words[i + 1:i + 6]
            cast_type = cast[2:] if cast[:2] == [":", ":"] else []
            lookup = i >= 2 and words[i - 2] in ("to_regclass", "to_regnamespace", "nextval", "currval", "setval")
            if schema_context or lookup or any(t in ("regclass", "regnamespace") for t in cast_type):
                for match in re.finditer(r'"((?:""|[^"])*)"|([^\W\d][\w$]*)', literal):
                    ident = match[1].replace('""', '"') if match[1] is not None else match[2].lower()
                    if ident in schemas:
                        yield ident, offset
            continue
        ident = token[1:-1].replace('""', '"') if token.startswith('"') else word
        if ident in schemas and (schema_context or words[i + 1:i + 2] == ["."]):
            yield ident, offset


def check_sql(modules):
    optional = {m.schema: m.id for m in modules.values() if not m.required}
    for m in modules.values():
        if not m.required:
            continue
        for path in sorted((m.directory / "migrations").glob("*.sql")):
            sql = path.read_text()
            for schema, offset in sql_references(sql, optional):
                line = sql.count("\n", 0, offset) + 1
                raise Violation(f"{path}:{line}: kernel schema {m.schema} references optional schema {schema} ({optional[schema]})")


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--required-only", action="store_true", help="verify the source-pruned release")
    args = parser.parse_args()
    if args.required_only and Path("internal/modules").exists():
        raise Violation("Required-only check expects all optional module sources to be absent")
    modules = declarations()
    graph, local = imports()
    check_imports(graph, local, modules, args.required_only)
    check_sql(modules)
    print("G1, G3 and migration boundaries passed.")
    for m in modules.values():
        print(f"  {m.directory}  {m.id}  schema={m.schema}  dependencies={','.join(m.dependencies) or '-'}")


if __name__ == "__main__":
    try:
        main()
    except (Violation, KeyError, OSError, subprocess.CalledProcessError) as exc:
        sys.exit(str(exc))
