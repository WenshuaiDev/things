#!/usr/bin/env bash
set -euo pipefail

# Start with the actual working tree, including new modules not yet committed.
source_root=$PWD
module=$(go list -m)
python3 deploy/boundaries.py
go test -count=1 -run '^TestModuleManifests$' ./cmd/platform
work=$(mktemp -d)
trap 'rm -rf -- "$work"' EXIT
mkdir "$work/source"
git ls-files -z --cached --others --exclude-standard |
    while IFS= read -r -d '' file; do
        if [[ -e $file || -L $file ]]; then printf '%s\0' "$file"; fi
    done | tar -cf - --null -T - | tar -xf - -C "$work/source"
cd "$work/source"
export GOWORK=off

# Compile and exercise all remaining packages with the optional source, proto,
# generated clients and embedded SQL physically outside the Go module.
mv internal/modules "$work/optional"
(
    export GOFLAGS="-mod=readonly -tags=things_required"
    python3 deploy/boundaries.py --required-only
    mkdir -p .bin
    bash deploy/dev.sh build-binary .bin/platform "$source_root"
    go test -count=1 ./...
    go test -c -tags=things_required,postgres_integration -o "$work/postgres.test" ./cmd/platform
    python3 deploy/interop.py --required-only
)
mv "$work/optional" internal/modules

reject() {
    local diagnostic=$1
    if python3 deploy/boundaries.py >"$work/result" 2>&1; then
        echo "Expected rejection: $diagnostic" >&2
        exit 1
    fi
    if ! grep -F -- "$diagnostic" "$work/result"; then
        cat "$work/result" >&2
        echo "Expected diagnostic: $diagnostic" >&2
        exit 1
    fi
}

probe_import() {
    local dir=$1 package=$2 dependency=$3
    printf 'package %s\n\nimport _ "%s"\n' "$package" "$dependency" > "$dir/boundary_probe.go"
}

probe_import internal/kernel/buildinfo buildinfo "$module/internal/modules/example/biz"
reject 'G1 kernel imports an optional module: internal/kernel/buildinfo -> internal/modules/example/biz'
rm internal/kernel/buildinfo/boundary_probe.go

probe_import internal/gateway gateway "$module/internal/kernel/buildinfo"
reject 'G3 gateway imports business code: internal/gateway -> internal/kernel/buildinfo'
rm internal/gateway/boundary_probe.go

target=internal/modules/example/migrations/0002_boundary_probe.sql
cat > "$target" <<'SQL'
CREATE TABLE example.boundary_target (
    id integer PRIMARY KEY, kind text, entry_id text,
    FOREIGN KEY (kind, entry_id) REFERENCES platform.registry_entries(kind, id)
);
SQL
# An optional table may reference the kernel.
python3 deploy/boundaries.py
migration=internal/kernel/platform/migrations/0003_boundary_probe.sql
cat > "$migration" <<'SQL'
ALTER TABLE platform.registry_entries ADD COLUMN example_id integer,
    ADD FOREIGN KEY (example_id) REFERENCES
    "example" /* target */ .boundary_target(id);
SQL
reject "$migration:3: kernel schema platform references optional schema example"
echo "COMMENT ON SCHEMA example IS 'Optional catalog';" > "$migration"
reject "$migration:1: kernel schema platform references optional schema example"
cat > "$migration" <<'SQL'
CREATE TABLE platform.boundary_source (id integer REFERENCES EXAMPLE.boundary_target);
SQL
reject "$migration:1: kernel schema platform references optional schema example"
cat > "$migration" <<'SQL'
SET LOCAL search_path TO 'example, public';
SQL
reject "$migration:1: kernel schema platform references optional schema example"
cat > "$migration" <<'SQL'
DO $body$
BEGIN
    EXECUTE $ddl$CREATE TABLE platform.boundary_source (id integer REFERENCES example.boundary_target(id))$ddl$;
END;
$body$;
SQL
reject "$migration:3: kernel schema platform references optional schema example"
cat > "$migration" <<'SQL'
-- Mentioning example.boundary_target in commentary does not create a dependency.
/* nested /* example.fake */ comment */ SELECT 'example.boundary_target';
SELECT $description$example.boundary_target$description$;
SELECT kind FROM platform.registry_entries;
COMMENT ON SCHEMA platform IS 'Core catalog for example records';
SQL
python3 deploy/boundaries.py
rm "$migration" "$target"

# A peer's directory, module ID and schema need not have the same spelling.
peer=internal/modules/boundarypeer
mkdir -p "$peer/migrations" internal/boundaryprobe
cat > "$peer/module.json" <<'JSON'
{"id":"peer-probe","version":"1","required":false,"schema":"peer_owned","dependencies":["platform-base"]}
JSON
cat > "$peer/descriptor.go" <<GO
package boundarypeer
import (
    "embed"
    "$module/internal/kernel/module"
)
//go:embed module.json migrations/*.sql
var files embed.FS
func Descriptor() module.Descriptor { return module.MustLoad(files) }
GO
echo 'CREATE SCHEMA peer_owned; CREATE TABLE peer_owned.boundary_target (id integer PRIMARY KEY);' > "$peer/migrations/0001_schema.sql"
echo 'CREATE TABLE platform.boundary_source (id integer REFERENCES peer_owned.boundary_target(id));' > "$migration"
reject "$migration:1: kernel schema platform references optional schema peer_owned (peer-probe)"
rm "$migration"
probe_import internal/boundaryprobe boundaryprobe "$module/$peer"
probe_import internal/kernel/buildinfo buildinfo "$module/internal/boundaryprobe"
reject "internal/kernel/buildinfo -> internal/boundaryprobe -> $peer"
rm internal/kernel/buildinfo/boundary_probe.go

probe_import internal/gateway gateway "$module/internal/boundaryprobe"
for driver in github.com/jackc/pgx/v5 github.com/ClickHouse/clickhouse-go/v2 database/sql/driver; do
    probe_import internal/boundaryprobe boundaryprobe "$driver"
    reject "G3 gateway imports a database package: internal/gateway -> internal/boundaryprobe -> $driver"
done
probe_import internal/boundaryprobe boundaryprobe github.com/google/uuid
python3 deploy/boundaries.py
probe_import internal/boundaryprobe boundaryprobe "$module/internal/infra/rabbitmq"
python3 deploy/boundaries.py
rm internal/gateway/boundary_probe.go

probe_import internal/modules/example/biz biz "$module/internal/boundaryprobe"
probe_import internal/boundaryprobe boundaryprobe "$module/internal/kernel/registry"
reject 'internal/modules/example/biz -> internal/boundaryprobe -> internal/kernel/registry'
probe_import internal/boundaryprobe boundaryprobe "$module/$peer"
reject "internal/modules/example/biz -> internal/boundaryprobe -> $peer"
cp internal/modules/example/module.json "$work/example.json"
python3 - <<'PY'
import json
from pathlib import Path
path = Path("internal/modules/example/module.json")
spec = json.loads(path.read_text())
spec["dependencies"].append("peer-probe")
path.write_text(json.dumps(spec))
PY
python3 deploy/boundaries.py
go test -count=1 ./internal/modules/...
mv "$work/example.json" internal/modules/example/module.json
rm internal/modules/example/biz/boundary_probe.go
rm -r -- "$peer" internal/boundaryprobe
python3 deploy/boundaries.py
printf 'Required-only build, negative controls and permitted dependencies passed.\n'
