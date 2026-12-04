GO_PKGS := ./api/... ./cmd/... ./internal/... ./tools/...

.PHONY: init api require-svc run build dev test lint fmt clean

init: ## 下载 Go 与前端依赖
	go mod download
	go mod download -modfile=tools.mod
	cd web && if test -f package-lock.json; then npm ci; else npm install; fi

api: ## 生成 protobuf Go 代码
	go tool -modfile=tools.mod buf generate

require-svc:
	@test -n "$(SVC)" || (echo "SVC is required" >&2; exit 1)

run: require-svc config ## 运行指定进程：make run SVC=apiserver
	go run ./cmd/$(SVC) -conf .runtime/config/$(ENV)/$(SVC).yaml

build: ## 构建全部进程到 .runtime/bin
	@mkdir -p .runtime/bin
	@for dir in cmd/*; do name=$${dir##*/}; go build -o .runtime/bin/$$name ./$$dir || exit 1; done

dev: config build ## 同时运行 apiserver、worker 与前端
	ENV=$(ENV) sh scripts/dev.sh

test: ## 运行 Go 测试和前端 Vitest 测试
	go test $(GO_PKGS)
	cd web && npm test

lint: ## 运行 Go vet、架构测试和前端 oxlint
	go vet $(GO_PKGS)
	go test ./internal/archtest
	cd web && npm run lint

fmt: ## 格式化 Go 代码
	gofmt -w api cmd internal tools

clean: ## 清理运行产物和前端构建产物
	rm -rf .runtime web/dist
