# Things 交通基础设施健康监测平台

平台后端由 `cmd/platform` 生成一个可执行文件。`platform server` 启动接口、流水线或后台任务，`platform gateway` 启动接入前置。`platform version` 打印构建身份，`platform migrate` 管理 PostgreSQL 业务库、ClickHouse 时序库及 RabbitMQ 消息拓扑。

## 从干净检出构建

开发源码托管在 GitHub 的 `WenshuaiDev/things`，交付分支为 `main`。在用于存放副本的空目录运行下列命令。宿主只需 Docker 和系统自带的 POSIX shell 工具。已有检出的开发者可以直接在仓库根目录执行最后两条命令。

```sh
image=golang:1.27.4@sha256:6c84d962396dfb090cedb41e7ec9e9f979888641bb159a317a2bcb11c4f99bd5
docker run --rm --user "$(id -u):$(id -g)" \
    -v "$PWD:/out" -w /out "$image" \
    git clone --branch main https://github.com/WenshuaiDev/things.git things
cd things
./dev build
./dev version
```

检出时需要能访问 GitHub。Docker Desktop 如果需要借用本机的 HTTPS 代理，请在上面命令的 `"$image"` 前加入 `-e https_proxy=http://host.docker.internal:端口`，端口使用本机代理的监听端口。已有 Git 的开发者也可以直接运行 `git clone https://github.com/WenshuaiDev/things.git`。

核验本机提交时，在源仓库根目录设置 `source_repo=$PWD` 和 `ref=HEAD`，也可将 `ref` 设为待验提交的完整提交号。如果当前检出由 `git worktree add` 创建，在该检出执行下面两行，取得容器要挂载的共享 Git 目录和当前提交。

```sh
source_repo=$(git rev-parse --path-format=absolute --git-common-dir)
ref=$(git rev-parse HEAD)
```

在待验检出执行 `IFS= read -r image < deploy/go-image` 读取项目的镜像锁，然后进入用于存放副本的空目录运行以下克隆命令。进入 `things` 即可执行构建或开发环境命令。

```sh
docker run --rm --user "$(id -u):$(id -g)" \
    -v "${source_repo}:${source_repo}:ro" -v "$PWD:/out" -w /out "$image" \
    sh -ec 'git clone --no-local "$1" things && git -C things switch --detach "$2"' \
    sh "$source_repo" "$ref"
```

编译使用官方 Go 1.27.4 镜像，摘要固定在 `deploy/go-image`。契约命令在同一 Go 镜像上加入固定版本的生成器、Node.js 和 Python 工具。Docker 会缓存工具镜像和 Go 模块，首次取得依赖时需要联网。服务框架为 Kratos 3，Go 模块路径为 `github.com/WenshuaiDev/things`。

构建产物在 `.bin/platform`，目标是构建容器的 Linux 架构。Linux 同架构机器可以直接运行它。macOS 上的 `./dev version` 在容器中运行已构建的文件。输出第一行是 `platform <版本>`，第二行是 `commit <完整 Git 提交号>`。干净检出的提交号应与 `git rev-parse HEAD` 一致。已暂存、未暂存或未跟踪的源码改动会让提交号带上 `-dirty`。

| 命令 | 用途 |
|---|---|
| `./dev build` | 以 `CGO_ENABLED=0` 构建平台 |
| `./dev serve` | 运行上一次构建的程序，在本机回环地址提供 HTTP 8000、gRPC 9000 |
| `./dev generate` | 从 `api/proto` 重新生成 `api/gen` 中的全部产物 |
| `./dev check-api` | 在临时目录重新生成，核对入库产物、方法操作类别、上一版契约和 HTTP 绑定 |
| `./dev interop` | 构建并启动实际服务，核对 CLI、TypeScript HTTP 客户端、Python gRPC 客户端和 OpenAPI 响应 |
| `./dev test` | 运行所有 Go 包的测试，包括测试模块 |
| `./dev env up` | 启动当前检出的四个中间件，初始化并核验迁移，重复运行保留开发数据 |
| `./dev env reset` / `./dev env destroy` | 清空当前检出的开发数据并重新初始化，或销毁该环境 |
| `./dev test-integration [程序包]` | 在一次性项目中运行全套真实中间件和本地文件测试 |
| `./dev test-roles [程序包]` | 用同一份程序启动四个角色，复验就绪、故障恢复、受限账号、日志、指标及停机 |
| `./dev test-postgres` | 在隔离的 PostgreSQL 18 上实测迁移、并发、事务和时间区间，结束时清理测试环境 |
| `./dev test-clickhouse` | 在 ClickHouse 26.8 单节点和两副本三 Keeper 上复验发行迁移、每档十万条标量测值的批写、查询、聚合和重试 |
| `./dev test-rabbitmq` | 在隔离的 RabbitMQ 4.4 单节点复验流重发和进程接管、仲裁队列延时与死信、事件隔离和节点恢复 |
| `./dev test-valkey` | 在独立的 Valkey 9 与 PostgreSQL 上复验缓存、锁、订阅、文件登记、无主候选及清空缓存后的恢复 |
| `./dev fmt` | 格式化 Go 源码 |
| `./dev check-boundaries` | 核对模块声明、Go 依赖及 PostgreSQL 迁移，构建和启动必装组合，验证边界反例 |
| `./dev check` | 检查接口契约、Go 格式、`go vet` 并执行 `check-boundaries` |
| `./dev verify` | 检查、测试、构建，核验静态 ELF、命令行版本和两个客户端的实际响应 |
| `./dev acceptance` | 在临时克隆中复验当前提交，注入生成物差异、不兼容字段、缺少操作类别、格式、分层及 cgo 反例，并用旧客户端读取扩展后的服务 |

## 从干净检出启动开发环境

在仓库根目录执行下列命令。宿主需要支持 Linux 容器和 `volume-subpath` 挂载的 Docker、带 `--wait` 的 Compose 以及系统命令。Linux 使用 `flock`，macOS 使用 `lockf`。首次启动会按本机架构准备构建输入、拉取四个摘要锁定的镜像。预先载入这些镜像和构建输入后可以断网复跑。Go 编译在无网络的容器中执行。

```sh
./dev env up
./dev env migrate --store postgres --check
./dev env migrate --store clickhouse --check
./dev env migrate --store rabbitmq --check
./dev env exec valkey valkey-cli ping
./dev test-integration
```

`up` 等待 PostgreSQL、ClickHouse、RabbitMQ、Valkey 就绪，使用实际平台程序初始化业务库、标量时序表和消息拓扑。看到三个 `matches` 核验结果及 `Ready` 行即可开始开发。Valkey 应返回 `PONG`。全套集成测试输出各组件的镜像、用例及结果，退出码为零表示全部通过。集成测试也可以从干净检出直接运行。

服务只在该检出的 Docker 内网上监听。容器中的 `/src` 是只读源码。`THINGS_FILE_ROOT` 指向 `/work/objects`，由当前检出独享的 Linux 数据卷承载。macOS 默认文件系统上的检出也可分别保存 `samples/A` 和 `samples/a`。`env run` 另提供 `THINGS_POSTGRES_DSN`、`THINGS_CLICKHOUSE_DSN`、`THINGS_RABBITMQ_CONFIG_FILE`、`THINGS_VALKEY_URL`。用下列命令查看本次 `up` 构建的版本、查询数据库或运行维护命令。

```sh
./dev env run /work/platform version
./dev env exec postgres sh -ec 'PGPASSWORD="$THINGS_OWNER_PASSWORD" psql -X -h 127.0.0.1 -U things_owner -d "$POSTGRES_DB" -c "SELECT current_user"'
./dev env exec clickhouse sh -ec 'clickhouse-client --user "$CLICKHOUSE_USER" --password "$CLICKHOUSE_PASSWORD" --database "$CLICKHOUSE_DB" --query "SELECT currentDatabase()"'
./dev env run /work/platform migrate --store postgres --check
```

同一检出重复执行 `./dev env up` 会复用凭据和数据卷，并以当前源码重建程序、复核迁移。开发和发行程序共用版本注入，干净检出显示 `VERSION` 和完整提交号，工作区有改动时提交号带 `-dirty`。PostgreSQL、ClickHouse、RabbitMQ 和文件对象各有专属卷。Valkey 的内容随容器重建而清空。私有凭据和消息角色配置保存在已被 Git 忽略的 `.bin/dev-env/`。

已有开发环境升级时，先结束该检出的长驻开发工具，再运行 `./dev env up`。首次启动将旧 `.bin/dev-env/objects/` 中的内容复制到新卷，完整复制后才启用。旧目录保留作升级前的备份。之后通过 `env run` 访问当前文件，例如 `./dev env run sh -c 'ls -la "$THINGS_FILE_ROOT"'`。重复启动会保留卷里的新增、修改和删除。清理前备份所需数据。`./dev env reset` 会清空该检出的卷和本地状态，再建好初始环境。`./dev env destroy` 会删除该项目的容器、网络、卷及上述本地目录。

`reset` 和 `destroy` 会终止这个检出通过 `env run` 或 `env migrate` 启动的程序。若仍有容器占用项目的网络或卷，命令会报出剩余资源，保留本地目录供处理。解除占用后可再次执行清理。

已有数据卷时，如果 `up` 报告凭据缺失，要保留数据就从备份恢复该检出原有的 `.bin/dev-env/credentials` 和 `.bin/dev-env/rabbit.json`，再执行 `./dev env up`。可以丢弃这些开发数据时，执行 `./dev env reset` 即可重新开始。

每次 `test-integration` 分配独立项目、库、消息虚拟主机、账号和文件目录。它在真实节点上执行空库迁移、消息节点中断、缓存替换，以及 ClickHouse 单节点和两副本三 Keeper 的验证。用例失败时命令保留首次诊断到标准错误，并清理本轮资源。并发执行两次可复验隔离。单项排查沿用上表四个 `test-*` 命令。CI 在两个原生架构上把本次发行程序包传给 `test-integration`，它在启动服务前核对包内 `middleware-images.lock`，在启动后核对实际运行镜像。该文件来自 `deploy/{postgres,clickhouse,rabbitmq,valkey}-image`，也是 T1.8.1 离线发行清单的中间件输入。[共用编排](deploy/compose.yml) · [生命周期与并发验收](deploy/test-dev-env.sh) · [T1.2.5 验收记录](docs/acceptance/2026-12-08-t1.2.5.md)

## 启动角色与检查状态

在运行容器内使用同一份 Linux `platform`。`server --roles` 接受逗号分隔的 `api`、`pipeline`、`worker`，可任选一个或多个。`gateway` 单独启动。以下是两个容器各自的命令，以及一次性管理查询。

```sh
platform server --config /etc/things/core.yaml --roles api,pipeline,worker
platform gateway --config /etc/things/gateway.yaml
THINGS_POSTGRES_DSN_FILE=/run/secrets/pg platform admin registry --slot ui.menu
```

Kratos 读取 YAML 或 JSON 启动配置。`THINGS_CONFIG` 可指定配置文件。显式命令参数优先于环境变量，环境变量优先于文件，未指定项使用默认值。文件键用小写下划线，如 `internal_addr` 对应 `THINGS_INTERNAL_ADDR` 和 `--internal-addr`。连接配置接受直接值或带 `_file` 的密钥文件路径，同一来源二选一。每个进程只需挂载自己使用的凭据。修改启动配置后重启进程。现有 `platform registry` 和 `migrate --check` 继续可用。

合并核心进程的 `core.yaml` 可以如下配置。密钥文件各含一个完整连接串。前缀分别为 `postgresql://`、`clickhouse://`、`rabbitmq-stream://`、`amqp://` 和 `valkey://`，消息连接使用安装时分配给核心的账号及虚拟主机。`rabbitmq_partitions` 须与已安装的超级流分区数一致。

```yaml
http_addr: 0.0.0.0:8000
grpc_addr: 0.0.0.0:9000
internal_addr: 0.0.0.0:9100
postgres_dsn_file: /run/secrets/pg
clickhouse_dsn_file: /run/secrets/clickhouse
rabbitmq_stream_url_file: /run/secrets/core-stream
rabbitmq_amqp_url_file: /run/secrets/core-amqp
rabbitmq_partitions: 2
valkey_url_file: /run/secrets/valkey
```

| 角色 | 进入就绪状态的条件 | 运行行为 |
|---|---|---|
| `api` | 本角色的 PostgreSQL 连接池可读，制品迁移历史、schema 及持久化注册声明匹配 | 开放已装配的 HTTP/gRPC 业务接口，逐次按注册表判断操作权限 |
| `pipeline` | 同样完成 PostgreSQL 核验，能用运行账号读取原始流、标准流的分区布局，ClickHouse 目标结构正确 | 提供流水线进程。具体解析器与入库消费者由阶段 2 装配 |
| `worker` | 同样完成 PostgreSQL 核验，Valkey 认证及 PING 成功，AMQP 可用，并成功注册每个已启用任务和订阅的实际消费者 | 处理成功才确认，退出时退回未确认的投递。部分队列缺消费权限时，worker 释放已预取的消息，让健康实例接手，并重试失败的绑定。诊断给出对应队列或绑定，修复后自动恢复。持久任务表、调度和发件箱由 M1.7 交付 |
| `gateway` | 本地规则有效，暂存目录能实际创建、写入、同步和删除探测文件 | 独立探测 Stream 连接和本地积压。目录枚举失败或超时时，`backlog` 报告原因，待转发段数显示为未知，就绪仍取决于规则和写入 |

三种核心角色的 PostgreSQL 默认连接池上限各为 8，可分别通过 `postgres_api_max_open`、`postgres_pipeline_max_open`、`postgres_worker_max_open` 设置。上表的结构核验使用只读操作。结构落后时，经 `platform migrate` 迁移后，原进程下一轮核验即可恢复。无有效授权时仍可就绪，注册表按操作类别保留降级能力。

前置的 `gateway.yaml` 只需指定内部地址、前置账号连接文件、本地规则文件和可写暂存目录。配置示例如下。

```yaml
internal_addr: 0.0.0.0:9100
rabbitmq_stream_url_file: /run/secrets/gateway-stream
gateway_rules_file: /etc/things/channels.json
gateway_spool_dir: /var/lib/things/spool
```

当前本地规则最小格式为 `{"version":1,"channels":[{"id":"inlet","protocol":"tcp"}]}`。版本为正整数，通道标识唯一，协议可选 `tcp`、`udp`、`http`、`mqtt`。前置会重新检查本地规则。暂存目录中每个常规 `*.pending` 文件计为一个待转发段，目录检查失败时计数未知。设备监听、切帧、应答与持久补发按 M2.1 联验。

内部端口默认绑定 `127.0.0.1:9100`。使用容器网络监听地址时，仅向运维内网开放该端口。`GET /livez` 返回存活状态。`GET /readyz` 就绪时返回 200，等待或停机时返回 503，响应列出角色、依赖状态和失败原因。`GET /metrics` 提供 Prometheus 文本指标。三条路径均可加 `/roles/<角色>` 前缀。合并进程的汇总就绪要求所有选中角色就绪，业务入口按各自角色放行。API 的标准 gRPC Health 随 API 就绪切换。

默认每轮检查完成后等待 `probe_interval: 2s`，每项检查限时 `probe_timeout: 3s`。`SIGTERM` 先撤销就绪、停止接新工作，再等待在途工作，超过 `shutdown_timeout: 8s` 取消其上下文。JSON 日志写入标准输出。请求传入 `X-Request-ID` 可贯穿 HTTP/gRPC，缺省自动生成。有对应上下文时携带 `task_id` 和 `raw_record_id`。指标 `things_role_ready`、`things_dependency_up`、`things_dependency_retries_total` 分别记录就绪、依赖可用和累计失败检查次数，`things_gateway_pending_segments` 记录待转发段数。

`platform server` 在未指定角色、启动文件和数据库时保留版本联调用法，仅挂载版本业务服务。显式启动核心角色需要本角色的有效连接配置。用 `./dev test-roles` 复验同制品启动与依赖故障，用 `./dev test-postgres` 复验带真实在途请求的停机。全套 `./dev test-integration <程序包>` 包含两者。[角色验收用例](deploy/test-roles.sh) · [在途停机用例](cmd/platform/drain_integration_test.go) · [T1.3.2 逐项验收记录](docs/acceptance/2026-12-09-t1.3.2.md)

## 初始化与核验业务库

运维先准备一个 PostgreSQL 18 空库，为迁移账号授予在该库创建 schema、管理所属对象的权限。在程序所在主机或容器中，将 PostgreSQL 连接串保存到仅运行账号可读的文件。连接串可使用 PostgreSQL URI 或键值格式，现场连接使用 `sslmode=verify-full` 并指定受信任的根证书。拿到 Linux 程序包后，在解压目录运行以下命令。

```sh
export THINGS_POSTGRES_DSN_FILE=/run/secrets/things-postgres-dsn
./platform migrate
./platform migrate --check
```

发行装配包含五个必装模块。空库首次执行 6 份脚本，原有 `platform-base=1` 的库执行 5 份，再次执行均输出 `applied=0`。只读核验输出五个模块的目标版本。核验账号需连接数据库、使用 `platform` schema 并读取其中的 `migration_history`、`registry_entries`、`registry_versions`。升级旧核验账号时为它补授后两张表的 SELECT 权限。开发环境也可用 `THINGS_POSTGRES_DSN` 提供连接串，两种来源择一。

| 现场情况 | 命令行为与处理方式 |
|---|---|
| 空库或版本落后 | `--check` 退出 1，报告模块、当前版本、目标版本和缺少的文件。执行 `migrate` 后再次核验 |
| 两个命令同时执行 | 后到者在同一个数据库的会话锁上等待，取得锁后重新读取历史 |
| 已发布的注册声明有冲突 | 安装器在执行新 SQL 前检查条目归属、同版内容和订阅身份。冲突时退出并报告 `applied=0`。会话锁覆盖检查、脚本执行和注册发布 |
| SQL 执行失败或进程中断 | 每份脚本及其历史记录一起提交。命令报告本次已提交数量或由进程退出，修复失败原因后用同一制品重跑 |
| 摘要、文件名、模块 schema 或版本顺序有差异 | 停止执行，按报出的模块和文件核对制品与数据库。已发布脚本保留原文，修正结构时追加更高版本。数据库超出制品版本时选用匹配的制品 |

**模块开发。** 在模块自己的 `migrations/` 中追加 `数字版本_描述.sql`，同一模块的版本唯一并递增。用 `go:embed` 嵌入，模块声明提供标识、schema 和脚本。程序按依赖顺序传入已装配模块，平台基础居首。每个模块的第一份脚本创建自己的 schema，SQL 使用带 schema 的对象名。执行器负责事务，脚本使用能够在 PostgreSQL 事务内执行的 SQL。清单中的每个模块都参与迁移。[平台基础迁移](internal/kernel/platform/migrations/0001_migration_history.sql) · [模块声明](internal/kernel/platform/descriptor.go)

**业务事务。** 用例通过 `infra.Transactor.WithinTx(ctx, fn)` 传递事务，所有参与的数据访问均用回调收到的上下文调用同一池的 `db.Session(ctx)`。回调成功则提交，返回错误则回滚。GORM 普通写入、原生批量 SQL 和按生效时刻的查询共用这个入口。实体主键使用 PostgreSQL `uuid DEFAULT uuidv7()`，Go 可用 `pgtype.UUID` 读回。JSONB 使用 `json.RawMessage`，时间使用 `time.Time` 对应 `timestamptz`，数据库会话和读回值均为 UTC。区间用两个端点构造 `tstzrange(起点, 终点, '[)')`，开放上界传空值。查历史使用区间包含运算符，按对象排除重叠由数据库约束实施。[真实调用用例](cmd/platform/periods_integration_test.go)

连接池上限按角色读取 `THINGS_POSTGRES_API_MAX_OPEN`、`THINGS_POSTGRES_PIPELINE_MAX_OPEN`、`THINGS_POSTGRES_WORKER_MAX_OPEN`，初始默认值各为 8，可分别设为正整数。维护命令使用 `THINGS_POSTGRES_MIGRATE_MAX_OPEN`，默认为 1。

**集成验收。** 从仓库根目录运行 `./dev test-postgres`。首次运行会取得固定摘要的构建归档和 PostgreSQL 镜像。测试程序在断网容器编译，在独立 Docker 内网中连接临时数据库。测试用两份模块清单验证真实命令，数据库会报告两个迁移进程之间的等待关系。CI 将本提交的发行归档路径传给同一入口，实测包中的可执行文件。[PostgreSQL 镜像锁](deploy/postgres-image) · [T1.2.1 验收记录](docs/acceptance/2026-12-08-t1.2.1.md)

## 查询模块注册表

从已构建的开发环境查询当前装配和菜单贡献。

```sh
./dev env up
./dev env run /work/platform registry --slot ui.menu
```

`modules` 给出标识、声明版本、是否必装、授权、依赖、运行环境及缺项。`active` 表示三项均满足。`missing` 中的 `dependency:<id>` 可按同一结果中的模块标识继续查看原因。`contributions` 按顺序和标识列出有效贡献，省略 `--slot` 可查询全部插槽。授权清单与扩展包的 `module` 字段引用这里的稳定标识。

当前发行程序在没有有效授权时返回 `degraded: true`，五个必装模块仍提供降级规则允许的操作。版本查询可以通过 CLI、HTTP 和 gRPC 调用。配置 PostgreSQL 时，服务启动会比对数据库中的声明并重建索引，缺少记录或同版内容冲突会报告具体条目。未配置连接串时，独立联调入口只装配平台版本服务。允许、拒绝和运行条件的变化由测试装配注入。正式授权源在 M1.6 接入。

模块在自己的目录中返回 `module.Descriptor`，由组合入口选入制品。RPC 绑定使用生成的服务定义，从 proto 读取每个方法的操作类别。服务含 HTTP 映射时传入生成的 HTTP 注册函数，纯 gRPC 服务可以传 `nil`。装配会核对生成的 HTTP 注册函数与 proto 声明。对于同一 HTTP 方法，只要两个路径模板能匹配同一个实际请求，就会报告涉及的两个模块、方法和路径。任务声明处理器和类别，贡献声明插槽、标识、版本、顺序和权限点。声明发生变化时提高声明版本，SQL 脚本版本独立递增。[正式清单](cmd/platform/assembly.go) · [公开声明](internal/kernel/module/module.go) · [测试模块](internal/modules/example/descriptor.go)

任务 ID、订阅 ID 和事件键最长 96 个 ASCII 字节。订阅 ID 对应持久队列，发布后固定所属模块和事件键。升级时若要改订其他事件，使用新的订阅 ID 建立绑定，让原消费者处理完旧队列中的消息，再退役原订阅。worker 核对投递的实际事件键，发现错配会报告订阅并退回未确认的投递。

用 `./dev verify` 检查装配和实际调用，用 `./dev test-postgres` 复验空库、升级、版本冲突和可选模块裁剪。[T1.3.1 验收记录](docs/acceptance/2026-12-09-t1.3.1.md)

## 初始化与核验时序库

先在 ClickHouse 建一个专用数据库。单节点的原生连接串形如 `clickhouse://user:password@node-a:9000/things`。同一分片的两副本使用 `clickhouse://user:password@node-a:9000,node-b:9000/things`，两端数据库名相同，Keeper 连接、相同的 `shard` 和各自唯一的 `replica` 宏须已配置。连接串放在运行账号可读的文件中。使用 TLS 的现场将端口换为安全原生端口，并设置 `secure=true` 及受信的服务端证书链。

```sh
export THINGS_CLICKHOUSE_DSN_FILE=/run/secrets/things-clickhouse-dsn
./platform migrate --store clickhouse
./platform migrate --store clickhouse --check
```

首次安装输出的 `applied` 是各节点新记入的迁移数之和，再次执行为零。`--check` 只读核对每个节点的迁移历史、脚本 SHA-256 和真实建表定义，两副本另核对 Keeper 路径和成员名称。建表成功、历史登记失败时，用同一制品重跑，已存在的表须与内嵌定义相符才能补记。测试环境也可通过 `THINGS_CLICKHOUSE_DSN` 提供连接串，两种来源择一。[迁移模板](internal/infra/clickhouse/migrations/0001_scalar_samples.sql)

**数据链路开发。** 入库方调用 `timeseries.Store.WriteBatch`，同批重试沿用原标记、样本及顺序。配置取自 `clickhouse.Options()`，用 `clickhouse.Open(ctx, opts)` 装配真实实现，单元测试用 `memory.New()`。批内为有限浮点标量，每条带测点 UUID、UTC 观测时刻、正版本号。观测时刻精确到微秒，支持范围从 1900-01-01 UTC 至 2262-04-11 23:47:16.854775 UTC（含）。同键同版本对应不可变内容，更正值由调用方分配更高版本。标准流入库器可用流分区和位置范围生成批次标记。[Go 存储契约](internal/infra/timeseries/store.go)

客户端采用同步列式批写。成功表示接收节点已确认，双副本异步复制。调用方需要立即读到刚写入的值时，可以将写入和随后的读取固定到同一节点。发送后的应答丢失会返回可用 `errors.Is` 判断的 `timeseries.ErrUnconfirmed`，调用方保留原批重试，收到成功后再推进消费位置。单节点的批次日志保留最近 1,024 个块，复制表配置同样的数量上限，并受复制日志保留时间限制。即使批次标记已过期，`ReadPoint` 和 `Aggregate` 仍通过 `FINAL` 取所选副本上同键的最高版本。

`ReadPoint` 返回单个测点的观测时间升序明细，时间范围左闭右开。`Aggregate` 对指定测点集合在该窗口内的所有当前值返回计数、最小值、最大值、和及平均值，重复的测点 ID 只计一次。空集合参数被拒绝，有效查询零命中时计数和统计字段均为零。阶段 2 的统一数据服务在这层之上实施身份、范围及披露规则。[共用读写用例](internal/infra/timeseries/store_test.go)

**实测入口。** 运行 `./dev test-clickhouse`。也可传入本机架构的发行包路径，以包内程序执行迁移。本地和 CI 使用同一 Compose 编排，在独立内网中依次测试单节点和两副本三 Keeper，完成后清理。合并前后的查询结果、两副本写入确认边界和资源数据见 [T1.2.2 验收记录](docs/acceptance/2026-12-08-t1.2.2.md)。[锁定镜像](deploy/clickhouse-image) · [开发与测试编排](deploy/compose.yml)

## 初始化与核验消息系统

安装器通过管理接口建立虚拟主机、原始流 `things.raw`、标准流 `things.standard`、每个物理分区及其路由，并配置运行账号。把下面的结构保存到仅安装账号可读的 JSON 文件。填入现场地址、口令和运行器类别。现场管理端点使用 HTTPS，并在执行端信任签发证书的 CA。

```json
{
  "management_url": "https://rabbit.example:15671",
  "vhost": "things",
  "partitions": 4,
  "retention_days": 3,
  "installer": {"user": "installer", "password": "<安装口令>"},
  "gateway": {"user": "things-gateway", "password": "<前置口令>"},
  "core": {"user": "things-core", "password": "<核心口令>"},
  "runners": [
    {"user": "things-runner-calc", "password": "<运行器口令>", "kind": "calc"}
  ]
}
```

```sh
export THINGS_RABBITMQ_CONFIG_FILE=/run/secrets/things-rabbitmq-install.json
./platform migrate --store rabbitmq
./platform migrate --store rabbitmq --check
```

首次安装创建缺少的资源。已有流的分区数、保留期、绑定或账号授权发生冲突时，命令报告差异并退出。中断后可以重入，补全缺少的分区与绑定。再次执行完整安装返回 `applied=0`。`--check` 只读取定义。运行账号的口令在创建账号时设置。各运行进程单独取得本角色凭据，安装配置仅供维护命令使用。

| 运行方 | 在目标虚拟主机的权限 |
|---|---|
| 前置 | 向原始流及其物理分区发布，消费 `things.mqtt.in` |
| 核心 | 在平台收件、任务、死信和事件资源上声明队列与绑定，发布和消费平台消息 |
| 运行器 | 领取、确认或退回自身类别的 `things.task.<kind>` 任务 |

调用方依赖 `messaging.Streams`、`TaskQueue` 或 `EventExchange`。装配层用 `rabbitmq.Open` 传入同一虚拟主机的 Stream 端点、AMQP 端点、角色凭据和已安装的分区数。TLS 部署使用 `rabbitmq-stream+tls` 与 `amqps`，通过 `Config.TLS` 提供现场证书配置。内存测试用 `memory.New(分区数)` 装配相同接口。[接口定义](internal/infra/messaging/messaging.go) · [共用契约](internal/infra/rabbitmq/contract_test.go)

- **流的发送。** `Partition` 对设备标识原始 UTF-8 字节计算 FNV-1a 32 位哈希，对安装分区数取余。同一物理分区内，每个稳定的发布者名称同一时刻只有一个写入实例。调用方持久保留递增编号、原始字节及次序。`Append` 等待整批确认，`ErrUnconfirmed` 表示结果未知。重发先补齐原批，再发送更大的编号。RabbitMQ 只记住每个具名发布者在该分区的最高编号，更小的编号会直接得到确认，即使先前曾跳过该条。写入前置使用自己暂存里的序号。官方 Go 客户端的本地差异与升级核对点随源码记录。[客户端版本与适配](third_party/rabbitmq-stream-go-client/ORIGIN.md)
- **流的消费。** `Subscribe` 的组名在每个分区独立生效，一组保持一个活跃消费者。新组从指定原生位置开始，已有进度的组从最后提交位置之后恢复。原生位置可能因流内部记录而跳号。调用方持久完成处理后调用 `Entry.Commit`，这会确认该位置及之前的记录。换主前取得的旧回调失效，未提交记录可以再次投递。新建组名可独立回放保留期内的数据。关闭订阅和 `Broker` 会释放连接及后台重连。
- **任务。** 核心调用 `DeclareTask` 建立类别对应的持久仲裁队列、死信队列和绑定。`Enqueue` 支持立即或指定 UTC 时刻后首次投递。`Ack` 完成当前投递，`Retry` 将失败计入预算。允许重试 `N` 次即最多执行 `1+N` 次，重试等待为失败次数乘最小延时，上限为配置的最大延时。预算用尽后可从 `DeadLetters` 读取原任务及原因。执行者在确认前断开，队列会重新派发。调用方按至少一次投递处理业务副作用。
- **事件。** 核心先通过 `Bind` 按确切事件键绑定订阅者。每个逻辑订阅者有自己的持久仲裁队列，可独立积压和追平。`Publish` 等待代理确认，并检查同次必达派发的退回。`ErrUnroutable` 表示没有匹配队列。`ErrUnconfirmed` 表示派发结果未知。任务和事件携带稳定的消息标识供后续业务去重。事务发件箱和订阅者副作用登记由 M1.7 使用此接口实现。

运行 `./dev test-rabbitmq` 会创建独立凭据、隔离网络和临时持久卷，使用真实节点完成重发、进程接管、路由、权限和节点中断验收，结束后清理本次测试环境。传入发行包路径可直接验证包内的 `platform` 程序。单节点恢复测试输出已确认编号、恢复后的实际流尾、逐条读回结果、接管时间与批量吞吐。[镜像锁](deploy/rabbitmq-image) · [复跑入口](deploy/test-rabbitmq.sh) · [T1.2.3 验收记录](docs/acceptance/2026-12-08-t1.2.3.md)

## 模块缓存与文件存储

**缓存的保存边界。** 业务数据写 PostgreSQL，监测序列写 ClickHouse，文件内容写文件存储。缓存保存这些数据的可重建副本和允许失效的临时状态。缓存丢失后从相应的持久来源重建，丢失的会话要求重新登录。需要严格互斥的业务规则使用数据库约束。可靠投递使用消息接口。

**缓存调用。** 装配时用 `valkey.Open(endpoint, namespace)` 连接单节点，调用方依赖 `cache.Store`，单元测试可注入 `memory.New()`。地址支持 `valkey://` 和 TLS 的 `valkeys://`。同一实例的副本共享命名空间，值、租约和频道分别隔离。客户端由装配方关闭。[缓存接口](internal/infra/cache/cache.go) · [Valkey 适配器](internal/infra/cache/valkey/store.go)

| 操作 | 调用约定 |
|---|---|
| 取值、写入和过期 | `Get` 以 `found` 表示命中，后端故障返回错误。空字节值也能命中。`Put` 替换旧值及其有效期，TTL 为零时持续到主动失效或缓存丢失。`Expire` 为已有值设置新的正有效期，精度为毫秒。`Delete` 可重复调用。 |
| 租约 | `TryLock` 一次写入唯一令牌和正租期。竞争失败返回 `acquired=false`。`Release` 原子比较令牌再删除，租期结束或已换主时返回 `released=false`。拿锁的工作要能承受重复执行。 |
| 通知 | `Subscribe` 收到订阅确认后返回。用 `Next` 读取该频道的新通知，结束时调用 `Close`。订阅上下文取消或连接中断会唤醒读者。缓冲耗尽返回 `ErrLagged`。调用方重新订阅后从权威来源读取当前状态。 |

**文件调用。** 为平台准备独占、区分大小写的本地目录，通过 `local.Open(directory)` 装配 `filestore.Store`。键使用相对的 UTF-8 路径，最长 1,024 字节，每段最长 255 字节，`.partial`、`.sealed` 为保留名称。`Put` 流式接收原始字节，回读校验后刷盘、改名、同步目录，返回键、大小和 SHA-256。同键重试时流式核对输入和已封存的文件，相同内容可直接复用，内容冲突返回 `ErrConflict`。中断的临时写入仅在适配器内部可见，重试在取得目录锁后处理残留。[文件对象接口](internal/infra/filestore/store.go) · [本地实现](internal/infra/filestore/local/store.go)

`ReadRange` 按字节偏移和长度读取，允许在末尾读零字节，负数和越界返回 `ErrRange`，缺失对象可用 `errors.Is(err, fs.ErrNotExist)` 判定。使用完关闭读取器。`List` 按字面前缀逐项返回已封存对象，顺序由后端决定。`Delete` 可重入，由调用方核对引用和保留条件。

**登记与候选。** 模块调用 `filestore.SealAndRegister`，并提供按业务键幂等的 `Register` 和查询该笔引用的 `Registered`。文件封存成功才执行登记。提交应答丢失时，查询要核对业务键、对象键、大小与摘要。登记结果仍未确认时，返回已封存对象和错误，供调用方重查或补登记。对于原始归档，这个查询将由信封登记方提供。[封存与登记接口](internal/infra/filestore/register.go)

运行 `filestore.Candidates` 时传入所属前缀、宽限期截止时刻和权威状态查询。查询确认该次尝试已放弃且没有有效引用时才返回放弃时刻。在写、有引用、待补登记或提交结果不明时返回零值。封存和放弃均早于截止时刻的对象才进入候选，早于本次封存的旧放弃记录失效。查询失败时整次扫描返回错误。T1.7.3 的调度器负责取得清理权、复核引用和执行删除。

本地目录及内存替身的 G9 共用用例和写进程中断用例运行 `./dev test`。真实缓存、数据库登记及缓存重建运行 `./dev test-valkey`。后者在隔离内网启动固定镜像，断网编译测试程序，用真实引用重读原件，最后销毁测试环境。[共用文件用例](internal/infra/filestore/store_test.go) · [缓存与持久引用联验](internal/infra/cache/storage_integration_test.go) · [T1.2.4 验收记录](docs/acceptance/2026-12-08-t1.2.4.md)

## 从归档断网构建

在可联网的 Docker 主机上准备一份完整 Git 检出和目标架构的依赖归档。每个提交通过 [images.lock](deploy/offline/images.lock) 固定 Linux/amd64 和 Linux/arm64 各自的 OCI 清单及镜像配置摘要。默认选择 Docker 服务端的架构。为另一台机器备料时可指定 `THINGS_PLATFORM=linux/amd64` 或 `linux/arm64`。

```sh
./dev fetch-inputs /path/to/inputs.tar
```

将归档与干净的源码检出移到同架构的断网主机，在仓库根目录运行下面的命令。检出需要带待构建提交、接收分支的 Git 历史和 `origin/main` 引用。也可以用 `THINGS_API_BASE_REF` 明确指定含契约描述的已验收提交。

```sh
./dev offline /path/to/inputs.tar
```

同机复跑只需 `./dev offline`。容器固定使用本地镜像 ID，禁止拉取镜像，只有回环网络。源码以只读方式挂载，Go 模块、编译缓存、契约工具安装目录均从空目录开始。程序包写入 `.bin/dist/platform-<完整提交号>-linux-<架构>.tar.gz`。普通的 `./dev build` 也会在可执行文件旁生成 `.bin/sbom.cdx.json`。

归档包含 Go 基础镜像、Node 与 Python 工具所需文件、Go 模块代理目录、pnpm 离线包库和校验过的 Python wheels。更新依赖时，修改 [工具锁定文件](deploy/contract-tools/) 或 `go.mod`、`go.sum`。维护者为该提交推送 `build-inputs-*` 标签或手动运行 [输入归档工作流](.github/workflows/build-inputs.yml)。从两个成功任务的摘要取回各自的锁定行，核对后更新 `images.lock` 并复跑同一条断网构建。新归档按摘要保存，已有提交继续引用原归档。

## 按提交号取回程序

每次推送和 PR 更新都会运行 [平台 CI](.github/workflows/ci.yml)。先重新生成并比较接口产物，再检查、测试、运行三端联调，从全新的缓存重新编译，验证静态链接、分层和契约兼容性。两个目标架构通过后，各有一台同架构的独立执行机用只读权限下载产物、核验摘要并运行程序。每次推送和 PR 都会验证模块边界反例。每夜流水线还会运行契约、格式、cgo 等工程反例和旧客户端联调。G12 的离线安装冒烟在 M1.8 接入，G13 的性能基线在 M2.6 接入。

在装有 GitHub CLI 的 Linux 机器上，使用有仓库读取权限的账号登录，设置实际提交号和架构后执行下列命令。也可在仓库 Actions 页打开该提交的成功运行，下载同名制品并查看日志。

```sh
commit='替换为完整提交号'
arch=amd64
repo=WenshuaiDev/things
run=$(gh api --method GET "repos/$repo/actions/runs" -f head_sha="$commit" -f status=success \
    --jq '[.workflow_runs[] | select(.name == "Platform CI")][0].id // empty')
test -n "$run"
name="platform-$commit-linux-$arch"
gh run download "$run" --repo "$repo" --name "$name" --dir "$name"
cd "$name"
tar xzf "$name.tar.gz"
sha256sum -c SHA256SUMS
./platform version
gh run view "$run" --repo "$repo" --log
```

`build.txt` 记录提交、目标平台、输入镜像摘要、契约比较提交和运行日志地址。`sbom.cdx.json` 是 CycloneDX 1.6 物料清单，包含可执行文件摘要、实际链接的 Go 模块和参与离线构建的工具。

## 开发和联调接口

接口按职责和主版本分包。首个服务定义在 [version.proto](api/proto/things/platform/v1/version.proto)，使用 `things.platform.v1.VersionService/GetVersion`。HTTP 映射为 `GET /api/ui/v1/platform/version`，响应中的 `version`、`commit` 分别来自同一二进制的构建版本和完整提交号。方法使用 [operation.proto](api/proto/things/contract/v1/operation.proto) 中的只读类别。新增 RPC 必须显式选用七种有效类别之一。

修改 proto 后运行以下命令，把生成物与源定义一起提交。公开接口的 Go 服务绑定、TypeScript 类型与客户端、Python 消息与客户端、OpenAPI 和二进制契约描述保存在 `api/gen` 下。可选测试模块的 Go 绑定单独生成到 `internal/modules/example/testapi`。HTTP 的 JSON 字段遵循 protobuf JSON 命名。

```sh
./dev generate
./dev check-api
./dev interop
```

联调使用[前端示例](web/examples/version.mts)和[运行器示例](runner/examples/version.py)。手动查看时先运行 `./dev build`、`./dev serve`，再从另一终端执行 `curl http://127.0.0.1:8000/api/ui/v1/platform/version`。直接运行二进制时可用 `platform server --http-addr 地址 --grpc-addr 地址` 指定监听地址。

本地 `./dev check-api` 默认从与 `origin/main` 的共同祖先读取已提交的公开接口描述，干净主干提交也会和其父提交比较。历史里取不到描述时，本地命令使用 `api/baseline/v1.binpb`。断网 CI 使用 PR 目标提交或本次推送前的主干提交。首次向 T1.1.1 主干引入接口时，CI 按已验收首版的 SHA-256 核验入库基线，即使合并时压缩了功能分支历史也可复验。后续提交必须能从目标历史读取描述。可用 `THINGS_API_BASE_REF=<已验收提交> ./dev check-api` 明确指定比较对象。

## 工程目录

| 目录 | 职责 |
|---|---|
| `cmd/platform` | 平台唯一的可执行入口，解析命令并输出结果 |
| `internal/kernel` | 五个必装模块和注册表。向模块公开 `internal/kernel/module` 声明契约和 `internal/kernel/buildinfo` 构建身份 |
| `internal/modules` | 可选模块。当前的 `example` 是供开发者复制和测试的分层样板 |
| `internal/gateway` | 设备接入前置，其代码独立于内核和业务模块 |
| `internal/infra` | 基础设施接口和实现 |
| `api` | 接口契约、生成代码、清单 Schema 和插件契约版本 |
| `packs` | 类型包、全局库和预装扩展包的源文件 |
| `web` | 前端工作区 |
| `runner` | Python 算法运行器和插件 SDK |
| `deploy` | 容器内开发命令、构建检查和后续部署工具 |

## 核验模块边界

在仓库根目录运行 `./dev check-boundaries`。命令读取当前检出的源码，包括尚未提交的新包。开头列出模块目录、正式标识、所属 PostgreSQL schema 及声明依赖。错误会指出完整 Go 引用路径，或迁移文件、行号和目标 schema。`./dev check`、`./dev verify` 和每次推送、PR 的双架构断网构建执行同一检查。[检查实现](deploy/boundaries.py) · [裁剪构建和反例](deploy/test-boundaries.sh)

| 来源 | 允许的依赖 |
|---|---|
| 五个必装模块与内核公共代码 | 公共接口、其他内核包与所需基础设施。完整导入图必须独立于 `internal/modules` |
| 可选模块 | 自己的包、内核公开的 `module` 和 `buildinfo`、公共契约与基础设施。引用另一可选模块时，在自己的 `dependencies` 中填对方的模块 ID。经公共辅助包引用也要核对 |
| 接入前置 | 本地规则、暂存、消息转发及所需技术库。禁止从 `internal/gateway` 直接或间接引入内核、可选模块和数据库访问包。四角色的组合入口位于 `cmd/platform` |
| PostgreSQL 迁移 | 必装模块的 SQL 使用内核 schema。可选表可引用内核表。静态检查按实际 schema 名核对 SQL，`./dev test-postgres` 从已安装的 PostgreSQL 约束目录核验外键方向 |

正式模块在自己的目录中保存 `module.json`，登记 `id`、`version`、`required`、`schema` 和 `dependencies`。模块把这份文件与 `migrations/*.sql` 一起嵌入程序，通过 `module.MustLoad` 得到声明，再绑定服务、任务和贡献。加入装配时把模块接入完整声明测试，核对编译后的字段及实际嵌入的 SQL。[项目与台账声明](internal/kernel/projectregistry/module.json) · [可选模块装配](internal/modules/example/descriptor.go) · [声明一致性测试](cmd/platform/source_manifest_test.go)

裁剪构建在临时副本中拿掉整个 `internal/modules/`，使用 `things_required` 标签编译同一个入口，并测试其余全部 Go 包。启动后从 TypeScript HTTP 和 Python gRPC 客户端读取版本，并核验示例接口缺席。默认的 `./dev test` 运行含示例模块的完整装配。客户现场按授权启用同一发行制品中的业务模块。[T1.3.3 验收记录](docs/acceptance/2026-12-09-t1.3.3.md)

## 用样板创建测试模块

样板按编码查找显示名。`service` 将调用交给用例，`biz` 定义用例、所需的查询接口和未知编码错误，`data` 用内存映射实现该接口。测试负责将实现传给服务，覆盖已知和未知编码。平台入口不装配测试模块。

1. 在独立检出里运行 `mkdir -p internal/modules/trial`，然后执行 `cp -R internal/modules/example/biz internal/modules/example/data internal/modules/example/service internal/modules/trial/`，得到独立的分层样板。示例协议和生成物由原测试装配管理。
2. 打开新目录的 `service/service.go` 和 `service/service_test.go`，将导入路径中的 `/internal/modules/example/` 替换为 `/internal/modules/trial/`。把新测试中的一个编码和期望显示名改成自己的值。
3. 执行 `./dev fmt` 和 `./dev verify`。测试输出中应出现 `ok` 和新包路径 `github.com/WenshuaiDev/things/internal/modules/trial/service`。日常新增模块沿用同一入口。
4. 核验反例时，在新模块保留一处可编译的 Go 格式差异，执行 `./dev check`，应返回非零并列出文件。再执行 `./dev fmt` 和 `./dev check`，检查应通过。

各层可以使用标准库。本模块内部的生产代码允许 `service → biz` 和 `data → biz`，装配处选择具体数据实现。可选模块通过上表列明的内核公开包调用公共能力。业务错误应可用 `errors.Is` 或 `errors.As` 判定，需要补充上下文时用 `%w` 包装。命令正常结果写入标准输出，用法错误写入标准错误并返回非零。

角色日志按已有上下文携带 `request_id`、`task_id`、`raw_record_id`。指标使用 Prometheus 命名，计数以 `_total` 结尾，时长以秒为单位。配置键使用小写下划线，项目环境变量使用 `THINGS_` 前缀和大写下划线。[进程启动与诊断](#启动角色与检查状态)

## 版本来源

| 标识 | 含义与来源 |
|---|---|
| 平台版本 | 根目录 `VERSION` 是单一来源，采用 `主.次.补丁` 和可选预发行标识。构建时写入程序 |
| Git 提交号 | 来自本次检出的 `HEAD`，构建时写入程序。交付人员可以脱离源码和 Git 查询 |
| 插件契约版本 | 表示内核与插件接口的兼容性，供清单的 `kernel_api` 声明范围。首份契约发布时单独定版 |
| 数据库结构版本 | PostgreSQL 当前为 `platform-base=2`，其余四个必装模块为 1。进度和脚本摘要记录在 `platform.migration_history`。ClickHouse 首版为 `timeseries=1`，每个节点在专用库的 `timeseries_migrations` 记录本节点的脚本、摘要及完成时间 |

项目的业务设计、技术决策和任务验收依据分别见[系统设计方案](docs/design/00-system-solution.md)、[技术栈与系统架构](docs/design/01-system-architecture.md)、[工程底座计划](docs/plan/p1-foundation.md)。
