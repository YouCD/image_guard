## 构建阶段
FROM golang:1.27.1-alpine AS builder

# 设置代理和构建参数
ENV GOPROXY=https://goproxy.cn,direct
ENV GOPATH=/go
ARG BUILD_DATE
ARG GIT_COMMIT
ARG GIT_TAG

# 安装构建依赖
RUN apk add --no-cache ca-certificates

# 设置工作目录
WORKDIR /src

# 先复制依赖文件，利用 Docker 层缓存
COPY go.mod go.sum ./
RUN go mod download

# 复制源码并构建
COPY . .
RUN CGO_ENABLED=0 GOOS=linux GOARCH=amd64 \
    go build -ldflags="-w -s -X main.BuildDate=${BUILD_DATE}" -o /usr/local/bin/image_guard \
    ./

# 使用 upx 压缩二进制文件
FROM hairyhenderson/upx:latest AS upx
COPY --from=builder /usr/local/bin/image_guard /tmp/image_guard
RUN upx --best /tmp/image_guard -o /usr/local/bin/image_guard 2>/dev/null || \
    cp /tmp/image_guard /usr/local/bin/image_guard

# 最终运行阶段
FROM alpine:latest AS final

LABEL maintainer="youcd <youcd@example.com>"
LABEL description="image_guard - container image guard monitor"
ARG BUILD_DATE
ARG GIT_COMMIT
ARG GIT_TAG

ENV TZ=Asia/Shanghai

# 复制二进制文件
COPY --from=upx /usr/local/bin/image_guard /app/image_guard

# 设置时区
RUN ln -snf /usr/share/zoneinfo/$TZ /etc/localtime && echo $TZ > /etc/timezone

WORKDIR /app

# 使用 exec 形式 ENTRYPOINT
ENTRYPOINT ["/app/image_guard"]
