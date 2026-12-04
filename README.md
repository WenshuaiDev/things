# things

这是一个基于 **Go + Kratos v3** 的模块化单体项目骨架。后端由多个可拆分为微服务的进程组成，进程内部按六边形（整洁）架构组织；前端使用 React、TypeScript 与 Vite；所有常见开发操作由根目录的 `./dev` 命令驱动。名称 `things` 保留给未来的运维 CLI，因此开发 CLI 叫做 `dev`。

## 目录结构

```text
api/
  proto/                # API proto 契约
  gen/                  # 由 proto 生成并提交的 Go 代码，禁止手改
cmd/                    # 进程入口，只负责解析参数并调用 service
configs/                # 多环境、分层配置文件
internal/
  services/             # apiserver、worker 等进程的组装层
  modules/              # 业务模块，例如 greeter
  platform/             # 配置、日志、HTTP/gRPC server、job server 等共享能力
  archtest/             # 架构依赖规则测试
dev                     # 开发 CLI 入口（POSIX sh wrapper）
tools/dev/              # 开发 CLI
  command/              # cobra 命令树
  configgen/            # 配置合并、校验与输出库
  runner/               # 外部命令执行与多进程监督
web/                    # React + TypeScript + Vite 前端
tools.mod / tools.sum   # 代码生成工具专用 Go module
```

生成文件（如 `api/gen` 下的 `*.pb.go`）会提交到仓库，但禁止手工编辑；`.runtime/` 只保存本地生成的配置与二进制，不提交。

## 三层结构与依赖规则

### 1. `cmd`

`cmd/<进程名>` 是最薄的入口层：

- 解析 `-conf` 参数；
- 调用对应的 `internal/services/<进程名>.Run(confPath)`；
- 只能 import 自己对应的 service 包。

### 2. `internal/services`

service 是进程组装层，负责：

1. 读取本进程单一配置文件；
2. 创建日志器；
3. 创建业务模块；
4. 创建并注册 HTTP/gRPC/job server；
5. 启动 `kratos.App`。

service 可以 import：

- `internal/platform`；
- 模块根包，例如 `internal/modules/greeter`（同时通过它使用 `greeter.Config` 等公开类型）。

service 不允许 import 模块内部实现。

### 3. `internal/modules`

每个业务模块内部按六边形架构划分：

```text
domain/                 # 实体与领域错误；只允许标准库
application/port/in/    # 入站用例接口
application/port/out/   # 出站端口接口
application/service/    # 用例实现
adapter/inbound/        # gRPC/HTTP、job 等入站适配器
adapter/outbound/       # memory、数据库等出站适配器
config.go               # 模块拥有的 Go struct 配置定义
module.go               # 模块公开出口与手工依赖注入
```

规则：

- 模块不能 import 其他模块、`services` 或 `cmd`；
- `domain` 只能使用标准库；
- `application` 不能 import `adapter`、Kratos transport 或生成的 API 包；
- 模块不读取配置文件，只接收 service 传入的强类型配置对象；
- 模块对外只暴露 `module.go` 中的构造函数、服务能力与 job handler；
- 依赖注入使用手工构造，不使用 wire。

这些规则由 `internal/archtest/arch_test.go` 自动检查，并且对 `internal/modules` 下的所有模块通用。

## 配置系统

每个进程启动时只读取一个文件：

```text
.runtime/config/<env>/<svc>.yaml
```

该文件由 `tools/dev/configgen` 从 `configs/` 中的分层文件合并生成。`configs/services.yaml` 声明每个服务需要哪些公共片段：

```yaml
apiserver: [log, http, grpc, greeter]
worker: [log, job, greeter]
web: []
```

公共片段位于 `base/common/` 或 `<env>/common/`。片段文件名必须和它的唯一顶层 key 完全一致，例如 `log.yaml` 的顶层 key 必须是 `log`。

### 合并顺序

对于 `(env, svc)`，按以下顺序深合并，后面的值覆盖前面的值；map 深合并，标量和列表整体替换：

1. `base/common/<fragment>.yaml`（只处理 `services.yaml` 中声明的片段）
2. `base/<svc>.yaml`
3. `<env>/common/<fragment>.yaml`（同样只处理已声明片段）
4. `<env>/<svc>.yaml`

未声明的片段即使存在于 `<env>/common/`，也不会进入输出。

### 示例

假设：

```yaml
# base/common/log.yaml
log:
  level: info
  format: console

# local/common/log.yaml
log:
  level: debug
```

那么 `local/apiserver` 最终得到：

```yaml
log:
  level: debug
  format: console
```

生成文件头部会列出环境、服务以及实际参与合并的源文件，便于追踪来源；输出不包含时间戳，因此内容确定、可重复。

### 强类型配置与校验

配置 schema 是普通 Go struct，不使用 proto 定义：

- platform 包拥有自己的配置类型，例如 `log.Config`、`server.HTTPConfig`、`job.Config`；
- 模块在根包 `config.go` 中定义自己的配置类型，例如 `greeter.Config`；
- 进程在 `internal/services/<svc>/config.go` 中组合平台与模块配置类型；
- 字段通过 `yaml` tag 对应配置文件 key，时间间隔使用 `time.Duration`，可写 `10s`、`30s` 等字符串。

运行时的 `internal/platform/config.Load` 与生成时的 configgen 使用同一个 `Decode`：底层是 `yaml.v3` Decoder，并启用 `KnownFields(true)`。因此：

- 拼错的未知字段会失败；
- 类型错误的字段会失败；
- 非法时间间隔会失败；
- `services.yaml` 中除 `web` 外的服务必须在 configgen 注册 Go struct schema。

### 值校验与默认值

配置 struct 可以实现 `Validate() error`。`config.Decode` 只会自动调用顶层对象的 `Validate`；嵌套 section 的校验由进程级 `Config.Validate` 显式组合，并用 `errors.Join` 一次报告所有问题。错误信息会带上对应 YAML key，例如 `log: level "verbose" is invalid ...`。

约定：

- platform、module、process 的配置类型各自校验自己拥有的字段；
- 新增配置字段时，如果它有取值约束，应在所属类型的 `Validate` 中检查；
- 构造函数可以假设输入已通过校验；
- 代码中不写静默 fallback 默认值；
- 默认值只放在 `configs/base/`，环境文件只写差异；
- 非法值会在 `./dev config`、`./dev config check` 或进程启动时失败。

`web` 使用 dotenv 输出。它的配置必须是扁平 map，key 必须以 `VITE_` 开头，value 必须是标量。输出同时写入：

- `.runtime/config/<env>/web.env`
- `web/.env.local`（已 gitignore）

本地开发时，`VITE_API_BASE_URL=/api`，Vite 会把 `/api` 代理到 `VITE_DEV_PROXY_TARGET`，并去掉 `/api` 前缀。

## 常用命令

```bash
./dev                         # 查看命令
./dev init                    # 检查 Go/Node 版本并安装依赖
./dev api                     # 重新生成 api/gen 中的 proto Go 代码
./dev api check               # 重新生成并检查 api/gen 无未提交差异
./dev config                  # 生成 local 环境全部配置
./dev config --env prod --svc worker
./dev config check            # 校验所有环境、所有服务
./dev run apiserver           # 使用 local 配置运行 apiserver
./dev build                   # 构建所有后端二进制到 .runtime/bin
./dev up                      # 同时运行 apiserver、worker 和 Vite
./dev web dev                 # 只运行前端
./dev test web                # 只运行前端 Vitest 测试
./dev web build               # 构建前端
./dev test                    # 运行 Go 测试和前端 Vitest 测试
./dev test go                 # 只运行 Go 测试
./dev lint                    # go vet、架构测试、前端 oxlint
./dev lint go                 # 只运行 Go 静态检查和架构测试
./dev fmt                     # 格式化 Go 代码
./dev clean                   # 删除 .runtime 与 web/dist
```

`--env` 默认为 `local`；`config` 命令可用 `--svc` 只生成单个服务。也可以不使用 wrapper，在仓库根目录直接运行 `go run ./tools/dev <cmd>`。

## 如何增加或修改一个 API

1. 在 `api/proto/<service>/<version>/` 中新增或修改 `.proto`；这里只放契约文件。
2. 将 `go_package` 指向 `things/api/gen/...`，并保持 proto `package` 命名稳定，避免路由和 operation 名称无意变化。
3. 运行 `./dev api`，生成代码会写入 `api/gen`。
4. 在模块的 inbound adapter 或 service 中引用 `things/api/gen/...`。
5. 提交前运行 `./dev api check`；`api/gen` 是生成产物，禁止手工编辑。

## 如何增加一个业务模块

1. 按 `domain / application / adapter` 结构实现模块。
2. 如模块需要配置，在 `internal/modules/<name>/config.go` 中定义带 `yaml` tag 的 Go struct，并为有约束的字段实现 `Validate`。
3. 在 `internal/modules/<name>/module.go` 手工组装依赖，并只暴露需要的能力。
4. 在需要使用它的 service 的 `Config` struct 中增加该模块配置字段。
5. 在 `configs/base/common/` 或环境目录中增加配置内容。
6. 如果新增公共片段，在 `configs/services.yaml` 中给对应服务声明该片段。
7. 运行 `./dev test` 与 `./dev config check`；配置变更不需要运行 `./dev api`。

## 如何增加一个进程

1. 新建 `cmd/<svc>/main.go`。
2. 新建 `internal/services/<svc>/config.go`，用 Go struct 组合该进程需要的配置，并实现进程级 `Validate` 来组合各 section 的校验。
3. 新建 `internal/services/<svc>/service.go`，在 `Run` 中加载配置、组装模块并启动 transport。
4. 在 `configs/services.yaml` 增加服务及片段声明。
5. 添加 `configs/base/<svc>.yaml` 和必要的环境覆盖文件。
6. 在 `tools/dev/configgen` 的 schema registry 中注册该服务的 `Config` 构造函数。
7. 运行 `./dev config check` 和 `./dev test`；不需要运行 `./dev api`。

## 如何增加一个环境

1. 新建 `configs/<env>/`。
2. 按需添加 `configs/<env>/common/<fragment>.yaml` 与 `configs/<env>/<svc>.yaml`。
3. 文件可以只写差异，不需要复制完整配置。
4. 运行 `./dev config --env <env>` 或 `./dev config check`。

## 如何增加一个配置项

1. 在拥有该项的 platform 包、模块根包或 service `Config` struct 中增加字段和 `yaml` tag。
2. 如果字段有取值约束，在该类型的 `Validate` 中增加检查；进程级 `Config.Validate` 要显式组合新增 section 的校验。
3. 在 `configs/base/` 中加入默认值，或在环境覆盖文件中加入差异值；不要在代码里写 fallback 默认值。
4. 如果新增了顶层公共片段，还要在 `configs/services.yaml` 中声明它。
5. 运行 `./dev config check`；未知字段、类型错误、非法 `time.Duration` 和非法值都会被严格校验。

## 如何增加一个公共配置片段

1. 在 `configs/base/common/<fragment>.yaml` 创建文件。
2. 确保唯一顶层 key 就是 `<fragment>`。
3. 在对应的 platform、模块或 service 的 Go struct 中定义字段、`yaml` tag 与必要的 `Validate` 规则。
4. 在 `configs/services.yaml` 中把它加入需要它的服务。
5. 可选地在 `<env>/common/<fragment>.yaml` 写环境差异。
6. 运行 `./dev config check`；配置变更不需要运行 `./dev api`。

## 前端

前端使用 oxlint 做静态检查，使用 Vitest、Testing Library 与 jsdom 做组件测试。页面提供一个名字输入框和请求按钮，请求：

```text
${VITE_API_BASE_URL}/v1/greeter/<name>
```

页面展示 `message`、`count` 或错误信息。本地推荐直接使用：

```bash
./dev up
```

然后访问 Vite 输出的地址（默认 `http://127.0.0.1:5173`）。
