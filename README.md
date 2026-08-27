# BlueHarbor Ops

BlueHarbor 是面向沿海管理机构的蓝色经济海岸响应协同后端，主题取自人民网关于非洲挖掘蓝色经济增长潜能的国际观察。它把海岸巡查、事件响应、计划审批、装备与人员调度、证据留存和审计串成可恢复的业务流程。

## 核心能力

- 密码登录、随机 Bearer Token、服务端仅存 Token 哈希、过期与主动撤销
- `coordinator`、`inspector`、`operator` 三角色权限模型
- 巡查产生事件，事件、响应计划和现场任务各自具有受约束的状态机
- SQLite 真实关系数据库、三版 migration、外键、唯一约束和 12 张业务表
- 跨实体事务、乐观版本控制、装备时间窗冲突检测和请求幂等记录
- 持久化 outbox worker，支持抢占、重试、永久失败和重启后的陈旧任务恢复
- 结构化审计、统一 HTTP 错误、请求 ID、context 取消传播和优雅停机

## 架构

```text
cmd/server          进程装配、信号处理、HTTP 与 worker 生命周期
internal/httpapi    路由、JSON 边界、认证接入与错误响应
internal/auth       用户、登录、会话过期和撤销
internal/service    巡查、事件、计划、任务和证据用例
internal/store      SQLite repository、事务与并发控制
internal/migration  版本化数据库结构
internal/worker     持久化 outbox 消费、重试和恢复
internal/domain     角色、实体和状态机
```

数据库表为 `users`、`sessions`、`zones`、`surveys`、`incidents`、`response_plans`、`assets`、`missions`、`evidence`、`idempotency_keys`、`outbox_jobs` 和 `audit_events`，另有 migration 账本。

## 本地启动

要求 Go 1.23。复制并按部署环境调整 `.env.example`，然后执行：

```bash
go mod download
go run ./cmd/server
```

默认监听 `:8080`，数据库写入 `data/blueharbor.db`。首次启动创建协调员 `coordinator@example.test`，本地默认口令为 `ChangeMeNow123!`；任何共享或生产环境都必须通过 `BLUEHARBOR_BOOTSTRAP_PASSWORD` 覆盖它。

```bash
curl http://localhost:8080/healthz
curl http://localhost:8080/readyz
curl -X POST http://localhost:8080/api/v1/login \
  -H 'Content-Type: application/json' \
  -d '{"email":"coordinator@example.test","password":"ChangeMeNow123!"}'
```

认证后的 API 包括：

- `POST /api/v1/logout`
- `POST /api/v1/surveys`
- `GET /api/v1/incidents`
- `PATCH /api/v1/incidents/{id}/status`
- `POST /api/v1/plans` 与 `POST /api/v1/plans/{id}/approve`
- `GET /api/v1/missions`
- `PATCH /api/v1/missions/{id}/status` 与 `POST /api/v1/missions/{id}/complete`

## 质量检查

```bash
gofmt -w $(find . -name '*.go')
go test ./... -count=1
go test -race ./... -count=1
go vet ./...
go build ./...
```

## Docker

生产镜像使用多阶段构建、非 root 用户、持久化数据卷、默认服务入口以及就绪健康检查：

```bash
docker build --platform linux/amd64 -t blueharbor-ops:amd64 .
docker run --rm -p 8080:8080 \
  -e BLUEHARBOR_BOOTSTRAP_PASSWORD='ReplaceThis123!' \
  -v blueharbor-data:/app/data \
  blueharbor-ops:amd64
```

`benzhi.Dockerfile` 和 `build_benzhi_docker.sh` 保留完整 Go 工具链，用于一致的容器内构建与测试。
