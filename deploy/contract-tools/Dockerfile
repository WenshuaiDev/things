ARG GO_IMAGE=golang:1.27.4@sha256:6c84d962396dfb090cedb41e7ec9e9f979888641bb159a317a2bcb11c4f99bd5
FROM node:26.13.1@sha256:f8e5d4bb28fa55c74f1345166a082a10b7c68f22304350c1ce0d18358ae94996 AS js
WORKDIR /prepare
COPY deploy/contract-tools/package.json deploy/contract-tools/pnpm-lock.yaml deploy/contract-tools/pnpm.sha512 ./
RUN set -eu; version=$(node -p 'require("./package.json").packageManager.slice(5)'); \
    curl -fsSL --retry 3 "https://registry.npmjs.org/pnpm/-/pnpm-$version.tgz" -o pnpm.tgz; \
    sha512sum -c pnpm.sha512; mkdir -p /inputs/pnpm /inputs/store; \
    tar xzf pnpm.tgz --strip-components=1 -C /inputs/pnpm; \
    node /inputs/pnpm/bin/pnpm.cjs fetch --frozen-lockfile --store-dir=/inputs/store

FROM python:3.13-slim-trixie@sha256:168d3a5d10f2152f8e8d77b6843ac82c22a846cfefeef7afdf9aa630404e82a7 AS wheels
COPY deploy/contract-tools/requirements.txt /requirements.txt
RUN python -m pip download --require-hashes --only-binary=:all: --dest=/wheels -r /requirements.txt

FROM ${GO_IMAGE} AS modules
ENV CGO_ENABLED=0 GOTOOLCHAIN=local
WORKDIR /prepare
COPY go.mod go.sum ./
COPY third_party/rabbitmq-stream-go-client/go.mod third_party/rabbitmq-stream-go-client/go.mod
COPY deploy/contract-tools/generators.txt ./
RUN set -eu; go mod download all; \
    while read -r generator; do go install "$generator"; done < generators.txt; \
    mkdir /proxy; cp -a /go/pkg/mod/cache/download/. /proxy/; \
    rm -rf /proxy/sumdb; find /proxy -type f -name '*.lock' -delete

# The portable input image contains no compiled project or Go generators.
FROM ${GO_IMAGE} AS inputs
ARG GO_IMAGE
LABEL org.opencontainers.image.source="https://github.com/WenshuaiDev/things"
RUN mkdir -p /inputs && printf '%s\n' "$GO_IMAGE" > /inputs/go-image
COPY deploy/contract-tools/Dockerfile /inputs/Dockerfile
COPY --from=modules /proxy /inputs/go
COPY --from=js /usr/local/bin/node /usr/local/bin/node
COPY --from=js /inputs /inputs
COPY --from=wheels /wheels /inputs/wheels
COPY --from=wheels /usr/local/lib/python3.13/site-packages/pip /inputs/python/pip

FROM inputs AS tools
COPY deploy/contract-tools /opt/spec
RUN --network=none bash /opt/spec/install.sh /opt/spec /opt/contract
ENV PATH="/opt/contract/bin:/opt/contract/js/node_modules/.bin:${PATH}" \
    PYTHONPATH=/opt/contract/python THINGS_JS_TOOLS=/opt/contract/js PYTHONDONTWRITEBYTECODE=1
