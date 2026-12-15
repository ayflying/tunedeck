# 阶段 1：构建 Vue 3 前端静态资源
FROM node:22-alpine AS web-builder
ARG NPM_REGISTRY=https://registry.npmjs.org

WORKDIR /src/web
RUN corepack enable && corepack prepare pnpm@10.33.0 --activate
COPY web/package.json web/pnpm-lock.yaml ./
RUN pnpm config set registry "$NPM_REGISTRY" && pnpm install --frozen-lockfile
COPY web/ ./
RUN pnpm run build

# 阶段 2：编译 GoFrame v2 后端单一可执行文件（支持多架构交叉编译）
FROM --platform=$BUILDPLATFORM golang:1.26-alpine AS go-builder
ARG TARGETOS=linux
ARG TARGETARCH=amd64
ARG GOPROXY=https://proxy.golang.org,direct

WORKDIR /src/server
ENV CGO_ENABLED=0 \
    GOOS=$TARGETOS \
    GOARCH=$TARGETARCH \
    GOPROXY=$GOPROXY

COPY server/go.mod server/go.sum ./
RUN go mod download
COPY server/ ./
RUN go build -trimpath -ldflags="-s -w" -o /out/tunedeck-server .

# 阶段 3：最小化运行镜像（单端口同时提供 API + 前端面板）
FROM alpine:3.21
RUN apk add --no-cache ca-certificates git tzdata wget && rm -rf /var/cache/apk/*

ENV TZ=Asia/Shanghai \
    TUNEDECK_STATIC_DIR=/app/web

WORKDIR /app
COPY --from=go-builder /out/tunedeck-server /app/tunedeck-server
COPY --from=go-builder /src/server/manifest/config/config.yaml /app/manifest/config/config.yaml
COPY --from=web-builder /src/web/dist /app/web

EXPOSE 8080

HEALTHCHECK --interval=15s --timeout=5s --start-period=10s --retries=3 \
  CMD wget -qO- http://127.0.0.1:8080/api/v1/health >/dev/null 2>&1 || exit 1

ENTRYPOINT ["/app/tunedeck-server"]
