# AGENTS

## 常用命令

- 安装依赖：`make init`
- 生成 proto：`make api`
- 生成配置：`make config ENV=local`
- 校验全部配置：`make config-check`
- 测试：`make test`（Go + Vitest）
- 只跑前端测试：`make web-test`
- 静态检查：`make lint`
- 本地联调：`make dev`
- 构建后端：`make build`
- 构建前端：`make web-build`

## 约定

- 后端使用 Go 与 Kratos v3；不要引入 Kratos v2。
- Go module 名称为 `things`。
- proto 生成工具放在 `tools.mod`，不要污染主 `go.mod`。
- 生成的 `*.pb.go` 需要提交；`.runtime/` 不提交。
- `cmd` 只 import 对应的 `internal/services/<svc>`。
- service 只通过模块根包使用模块及其 Go struct 配置类型。
- 模块之间禁止互相 import；`domain` 只用标准库。
- `application` 不 import adapter、Kratos transport 或生成的 API。
- 配置 schema 使用带 `yaml` tag 的普通 Go struct；proto 只用于 `api/` 中的 API 契约。
- 有约束的配置字段要在所属类型的 `Validate` 中校验；进程级 `Validate` 显式组合 section 校验。
- 代码中不写配置 fallback 默认值，默认值只放在 `configs/base/`。
- 模块不读取配置文件，配置由 service 加载后传入。
- 配置修改后必须运行 `make config-check`。
- 架构规则修改后必须运行 `make test` 或至少 `go test ./internal/archtest`。
- 前端静态检查使用 oxlint，测试使用 Vitest。
- 前端依赖在 `web/package.json` 中使用固定版本，不使用 `latest` 或浮动范围。
- Go 命令不要用 `./...`（会扫到 `web/node_modules` 里的 Go 文件），用 `make test` / `make lint`，或 `./api/... ./cmd/... ./internal/... ./tools/...`；新增顶层 Go 目录时同步更新 `make/go.mk` 的 `GO_PKGS`。
