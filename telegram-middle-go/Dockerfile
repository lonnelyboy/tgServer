# 多阶段构建：前端（Vue 3）→ Go 单二进制（内嵌前端 / sql / 场景包）→ 运行镜像
# 用法：docker build -t opsbot-server .   （或 docker compose up -d --build）

# ---- 1) 管理后台前端 ----
FROM node:24-alpine AS web
WORKDIR /web
COPY web/package.json web/package-lock.json ./
RUN npm ci
COPY web/ ./
# vite.config.ts：build.outDir = '../internal/web/dist'（相对 /web → /internal/web/dist）
RUN npm run build

# ---- 2) Go 单二进制 ----
FROM golang:1.26-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
# 用第 1 阶段构建出的前端产物覆盖仓库里可能自带的 dist
COPY --from=web /internal/web/dist ./internal/web/dist
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/opsbot-server ./cmd/server

# ---- 3) 运行镜像 ----
# tesseract-ocr 为可选 OCR（未安装时 worker 的 OCR 结果为空，等价于 TS 未装 tesseract.js）；不需要可删掉 apk add 里的 tesseract-*
FROM alpine:3.22
RUN apk add --no-cache ca-certificates tzdata tesseract-ocr tesseract-ocr-data-eng
COPY --from=build /out/opsbot-server /usr/local/bin/opsbot-server
ENV HOST=0.0.0.0 \
    PORT=8080
EXPOSE 8080
ENTRYPOINT ["opsbot-server"]
CMD ["api"]
