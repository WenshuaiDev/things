.PHONY: config config-check

config: ## 生成指定环境配置：make config ENV=local [SVC=worker]
	@if test -n "$(SVC)"; then \
		go run ./tools/configgen -env $(ENV) -svc $(SVC) -configs configs -out .runtime/config; \
	else \
		go run ./tools/configgen -env $(ENV) -configs configs -out .runtime/config; \
	fi

config-check: ## 校验所有环境的所有服务配置
	@for dir in configs/*; do \
		if test -d "$$dir" && test "$${dir#configs/}" != base; then \
			env=$${dir#configs/}; \
			echo "checking $$env"; \
			go run ./tools/configgen -env $$env -check -configs configs -out .runtime/config || exit 1; \
		fi; \
	done
