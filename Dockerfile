# syntax=docker/dockerfile:1

FROM node:22-alpine AS web-builder
WORKDIR /src/web
COPY web/package.json web/package-lock.json ./
RUN npm ci
COPY web/ ./
RUN npm run build

FROM golang:1.26-alpine AS go-builder
ARG GATEWAY_VERSION=0.1.0
ARG GATEWAY_RELEASE_REPOSITORY=
ARG TARGETOS=linux
ARG TARGETARCH=amd64

WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . ./
COPY --from=web-builder /src/web/dist ./web/dist

RUN mkdir -p /out/agents && \
    CGO_ENABLED=0 GOOS="${TARGETOS}" GOARCH="${TARGETARCH}" \
      go build -trimpath \
      -ldflags "-s -w -X ssh-gateway/updater.Version=${GATEWAY_VERSION} -X ssh-gateway/updater.Repository=${GATEWAY_RELEASE_REPOSITORY}" \
      -o /out/ssh-gateway ./cmd/ssh-gateway && \
    for agent_arch in amd64 arm64; do \
      CGO_ENABLED=0 GOOS=linux GOARCH="${agent_arch}" \
        go build -trimpath \
        -ldflags "-s -w -X ssh-gateway/updater.Version=${GATEWAY_VERSION}" \
        -o "/out/agents/ssh-ai-agent-linux-${agent_arch}" ./cmd/ssh-gateway-tunnel; \
    done && \
    CGO_ENABLED=0 GOOS=windows GOARCH=amd64 \
      go build -trimpath \
      -ldflags "-s -w -X ssh-gateway/updater.Version=${GATEWAY_VERSION}" \
      -o /out/agents/ssh-ai-agent.exe ./cmd/ssh-gateway-tunnel

FROM alpine:3.21
RUN apk add --no-cache ca-certificates tzdata && \
    addgroup -g 10001 -S gateway && \
    adduser -u 10001 -S -G gateway -h /data gateway && \
    mkdir -p /data /usr/local/bin/agents && \
    chown -R gateway:gateway /data && \
    chmod 0700 /data

COPY --from=go-builder /out/ssh-gateway /usr/local/bin/ssh-gateway
COPY --from=go-builder /out/agents/ /usr/local/bin/agents/
COPY packaging/docker/docker-entrypoint.sh /usr/local/bin/docker-entrypoint.sh
RUN chmod 0755 /usr/local/bin/ssh-gateway /usr/local/bin/docker-entrypoint.sh

ENV GATEWAY_DATA_DIR=/data \
    GATEWAY_SSH_LISTEN=0.0.0.0:2222 \
    GATEWAY_WEB_LISTEN=0.0.0.0:8080

VOLUME ["/data"]
EXPOSE 8080 2222

USER gateway
WORKDIR /data

ENTRYPOINT ["/usr/local/bin/docker-entrypoint.sh"]
