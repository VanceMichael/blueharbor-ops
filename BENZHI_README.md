# BENZHI_README

BlueHarbor 是一个面向沿海管理机构的蓝色经济海岸响应协同后端。系统以巡查上报、事件分级、响应计划、装备调度、现场任务、证据归档为主线，使用 SQLite 持久化身份、会话、业务状态、审计事件和可靠任务；服务包含角色授权、乐观并发控制、事务型 outbox 与可恢复后台 worker。

## 环境要求

- Go 1.23，模块名为 `github.com/VanceMichael/blueharbor-ops`
- 本地运行无需外部数据库服务，SQLite 数据文件默认为 `data/blueharbor.db`
- Docker 交付支持 `linux/amd64` 与 `linux/arm64`

## 标准构建、运行和测试命令

进入项目根目录或评测容器的 `/app` 后执行：

```bash
# 编译
GOTOOLCHAIN=local go build ./...

# 启动
GOTOOLCHAIN=local go run ./cmd/server

# 测试
GOTOOLCHAIN=local go test ./...
GOTOOLCHAIN=local go test -race ./...
GOTOOLCHAIN=local go vet ./...
```

服务默认监听 `:8080`，存活和就绪端点分别为 `/healthz`、`/readyz`。首次启动会按环境变量创建协调员账号；生产部署应覆盖 `.env.example` 中的默认口令。

## Docker 构建和进入容器

```bash
chmod +x build_benzhi_docker.sh
./build_benzhi_docker.sh blueharbor-ops-amd64 linux/amd64
./build_benzhi_docker.sh blueharbor-ops-arm64 linux/arm64
docker run -it blueharbor-ops-amd64:latest
docker run -it --platform linux/arm64 blueharbor-ops-arm64:latest
```

生产运行镜像由根目录 `Dockerfile` 构建，其默认入口会启动 `./cmd/server` 对应的服务二进制：

```bash
docker build --platform linux/amd64 -t blueharbor-ops:amd64 .
docker run --rm -p 8080:8080 -e BLUEHARBOR_BOOTSTRAP_PASSWORD='ReplaceThis123!' blueharbor-ops:amd64
```
