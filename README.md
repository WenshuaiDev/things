# Things 交通基础设施健康监测平台

平台后端由 `cmd/platform` 生成一个可执行文件。当前可用命令是 `platform version`，开发者和交付人员可以用它把制品追溯到源码提交。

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

核验本机尚未发布的提交时，在源仓库根目录执行 `source_repo=$PWD`，再进入用于存放副本的空目录运行下列命令。将 `ref` 设为待验提交的完整提交号，随后进入 `things` 执行相同的构建与版本命令。

```sh
ref=HEAD
IFS= read -r image < "$source_repo/deploy/go-image"
docker run --rm --user "$(id -u):$(id -g)" \
    -v "${source_repo}:${source_repo}:ro" -v "$PWD:/out" -w /out "$image" \
    sh -ec 'git clone --no-local "$1" things && git -C things switch --detach "$2"' \
    sh "$source_repo" "$ref"
```

编译、读取 Git 元数据、测试和检查都在官方 Go 1.27.4 镜像中执行。镜像摘要固定在 `deploy/go-image` 中，首次运行由 Docker 取得镜像，也可预先载入。Go 模块路径为 `github.com/WenshuaiDev/things`。首次加入服务接口时沿用架构确定的 Kratos 3。

构建产物在 `.bin/platform`，目标是构建容器的 Linux 架构。Linux 同架构机器可以直接运行它。macOS 上的 `./dev version` 在容器中运行已构建的文件。输出第一行是 `platform <版本>`，第二行是 `commit <完整 Git 提交号>`。干净检出的提交号应与 `git rev-parse HEAD` 一致。已暂存、未暂存或未跟踪的源码改动会让提交号带上 `-dirty`。

| 命令 | 用途 |
|---|---|
| `./dev build` | 以 `CGO_ENABLED=0` 构建平台 |
| `./dev test` | 运行所有 Go 包的测试，包括测试模块 |
| `./dev fmt` | 格式化 Go 源码 |
| `./dev check` | 检查格式、运行 `go vet`、检查模块分层与公开包引用 |
| `./dev verify` | 检查、测试、构建，核验 ELF 没有动态解释器和共享库依赖，并在源码目录外执行版本命令核对输出 |
| `./dev acceptance` | 在容器内重新克隆当前提交，核验完整提交号，分别引入格式错误、越层引用、只能由 cgo 编译的依赖，再恢复源码并复验。结果写到终端，临时克隆随命令清理 |

## 工程目录

| 目录 | 职责 |
|---|---|
| `cmd/platform` | 平台唯一的可执行入口，解析命令并输出结果 |
| `internal/kernel` | 必装模块。当前向模块公开的包是 `internal/kernel/buildinfo`，调用 `Current()` 可取得与命令行相同的版本和提交号 |
| `internal/modules` | 可选模块。当前的 `example` 是供开发者复制和测试的分层样板 |
| `internal/gateway` | 设备接入前置，其代码独立于内核和业务模块 |
| `internal/infra` | 基础设施接口和实现 |
| `api` | 接口契约、生成代码、清单 Schema 和插件契约版本 |
| `packs` | 类型包、全局库和预装扩展包的源文件 |
| `web` | 前端工作区 |
| `runner` | Python 算法运行器和插件 SDK |
| `deploy` | 容器内开发命令、构建检查和后续部署工具 |

## 用样板创建测试模块

样板按编码查找显示名。`service` 将调用交给用例，`biz` 定义用例、所需的查询接口和未知编码错误，`data` 用内存映射实现该接口。测试负责将实现传给服务，覆盖已知和未知编码。平台入口不装配测试模块。

1. 在独立检出里运行 `cp -R internal/modules/example internal/modules/trial`。
2. 打开新目录的 `service/service.go` 和 `service/service_test.go`，将导入路径中的 `/internal/modules/example/` 替换为 `/internal/modules/trial/`。把新测试中的一个编码和期望显示名改成自己的值。
3. 执行 `./dev fmt` 和 `./dev verify`。测试输出中应出现 `ok` 和新包路径 `github.com/WenshuaiDev/things/internal/modules/trial/service`。日常新增模块沿用同一入口。
4. 核验反例时，在新模块保留一处可编译的 Go 格式差异，执行 `./dev check`，应返回非零并列出文件。再执行 `./dev fmt` 和 `./dev check`，检查应通过。

各层可以使用标准库。本模块内部的生产代码允许 `service → biz` 和 `data → biz`，装配处选择具体数据实现。可选模块通过上表列明的内核公开包调用公共能力。业务错误应可用 `errors.Is` 或 `errors.As` 判定，需要补充上下文时用 `%w` 包装。命令正常结果写入标准输出，用法错误写入标准错误并返回非零。

后续角色使用结构化日志时，按已有上下文携带 `request_id`、`task_id`、`raw_record_id`。指标使用 Prometheus 命名，计数以 `_total` 结尾，时长以秒为单位。项目配置键使用小写下划线，项目环境变量使用 `THINGS_` 前缀和大写下划线。具体配置项、端点和指标在首次使用它们的任务中定义。

## 版本来源

| 标识 | 含义与来源 |
|---|---|
| 平台版本 | 根目录 `VERSION` 是单一来源，采用 `主.次.补丁` 和可选预发行标识。构建时写入程序 |
| Git 提交号 | 来自本次检出的 `HEAD`，构建时写入程序。交付人员可以脱离源码和 Git 查询 |
| 插件契约版本 | 表示内核与插件接口的兼容性，供清单的 `kernel_api` 声明范围。首份契约发布时单独定版 |
| 数据库结构版本 | 表示迁移脚本对应的结构状态，由后续迁移清单维护。首个迁移交付时建立基线 |

项目的业务设计、技术决策和任务验收依据分别见[系统设计方案](docs/design/00-system-solution.md)、[技术栈与系统架构](docs/design/01-system-architecture.md)、[工程底座计划](docs/plan/p1-foundation.md)。
