ARG GO_IMAGE=golang:1.27.4@sha256:6c84d962396dfb090cedb41e7ec9e9f979888641bb159a317a2bcb11c4f99bd5
FROM node:26.13.1@sha256:f8e5d4bb28fa55c74f1345166a082a10b7c68f22304350c1ce0d18358ae94996 AS node
COPY package.json package-lock.json /opt/js-tools/
RUN npm ci --prefix /opt/js-tools --no-audit --no-fund

FROM python:3.13-slim-trixie@sha256:168d3a5d10f2152f8e8d77b6843ac82c22a846cfefeef7afdf9aa630404e82a7 AS python
COPY requirements.txt /opt/requirements.txt
RUN pip install --disable-pip-version-check --no-cache-dir --only-binary=:all: --target=/opt/contract-python -r /opt/requirements.txt

FROM ${GO_IMAGE}
ENV GOBIN=/opt/go-tools CGO_ENABLED=0 GOTOOLCHAIN=local
RUN --mount=type=cache,target=/go/pkg/mod --mount=type=cache,target=/root/.cache/go-build \
    go install google.golang.org/protobuf/cmd/protoc-gen-go@v1.36.11 && \
    go install google.golang.org/grpc/cmd/protoc-gen-go-grpc@v1.6.2 && \
    go install github.com/go-kratos/kratos/cmd/protoc-gen-go-http/v3@v3.0.0-20260526000039-30da04b769dc && \
    go install github.com/go-kratos/protoc-gen-typescript-http@v0.0.0-20260526061946-7cb5d90103c2 && \
    go install github.com/google/gnostic/cmd/protoc-gen-openapi@v0.7.1
COPY --from=node /usr/local/bin/node /usr/local/bin/node
COPY --from=node /opt/js-tools /opt/js-tools
COPY --from=python /opt/contract-python /opt/contract-python
ENV PATH="/opt/go-tools:/opt/js-tools/node_modules/.bin:${PATH}" \
    PYTHONPATH=/opt/contract-python PYTHONDONTWRITEBYTECODE=1
