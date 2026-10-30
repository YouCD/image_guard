# image_guard

用于监视容器镜像是否更新的工具，类似 `watchtower`，但支持从 `registry-mirrors` 地址获取镜像。

## 特性

- 监视指定容器的镜像更新
- 支持 Docker registry mirrors
- 自动拉取最新镜像并重启容器
- 更新后保持原镜像名不变（从 mirror 拉取后重打原 tag，如 emqx/emqx:latest 不会变成 mirror 前缀名）
- 使用 Go 语言开发，单二进制文件部署

## 构建

### 本地构建

```shell
git clone github.com/YouCD/image_guard
cd image_guard
go build -o image_guard ./...
```

### Docker 构建

```shell
docker build --network=host -t image_guard .
```

## 运行

```shell
docker run --rm --name image_guard -v /var/run/docker.sock:/var/run/docker.sock image_guard
```

## 部署

镜像构建后推送到 GitHub Container Registry：

```shell
docker buildx build --push --platform linux/amd64 -t ghcr.io/youcd/image_guard .
```

