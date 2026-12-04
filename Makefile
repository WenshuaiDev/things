.DEFAULT_GOAL := help

ENV ?= local
SVC ?=

include make/go.mk
include make/config.mk
include make/web.mk

.PHONY: help
help: ## 显示可用命令
	@grep -hE '^[a-zA-Z0-9_-]+:.*## ' Makefile make/*.mk | awk 'BEGIN {FS = ":.*## "}; {printf "  %-16s %s\n", $$1, $$2}'
