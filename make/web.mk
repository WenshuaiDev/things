.PHONY: web-dev web-build web-test

web-dev: ## 启动前端开发服务器
	cd web && npm run dev

web-build: ## 构建前端
	cd web && npm run build

web-test: ## 运行前端 Vitest 测试
	cd web && npm test
