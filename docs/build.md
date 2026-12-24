# 构建说明

## 工具链

| 部分 | 工具与版本 |
| --- | --- |
| 前端 | Node.js 22、pnpm 11.5.1 |
| 适配服务、网关 | Go 1.27.5，只用标准库 |
| 旧机采集器 | zig 0.17.1（交叉编译到静态 musl） |
| 镜像 | Docker Compose v2，基础镜像摘要见 `deploy/images.lock` |

## 镜像

```bash
cd deploy && docker compose --profile gateway build
```

## 前端

```bash
cd web && pnpm install --frozen-lockfile && pnpm verify
```

`pnpm verify` 依次执行静态检查、测试（含覆盖率门槛）、类型检查和构建。本地预览使用 `pnpm mock` 与 `pnpm dev`。

## 适配服务与网关

```bash
(cd adapter && go vet ./... && go test -race ./...)
(cd collector/gateway && go vet ./... && go test -race ./...)
```

## 旧机采集器

```bash
cd collector && make test && make release audit ZIG=/path/to/zig
```

产物在 `collector/build/<架构>/`，校验和在 `SHA256SUMS`。每个架构都会单独构建并检查体积、静态链接和禁用的系统调用。

在 2.6.39 与 4.1.0 内核的仿真机中验证，需要 `qemu-system-arm`：

```bash
python3 collector/tests/qemu/run.py
```

## 其他检查

| 命令 | 内容 |
| --- | --- |
| `python3 templates/check.py` | 模板约定、可执行类型、默认凭据 |
| `deploy/scripts/check-images.sh` | 镜像摘要与清单一致 |
| `node tests/ui/interact.mjs` | 浏览器交互 |
| `node tests/visual/run.mjs` | 视觉回归，先运行 `tests/visual/build-upstream.sh` |
| `python3 tests/e2e/flow.py` | 主流程与越权，需要运行中的预发布环境 |
| `python3 tests/e2e/assist.py --image <镜像>` | AI 接入与一键安装 |
| `python3 tests/e2e/faults.py` | 故障注入，约 6 分钟 |
| `python3 tests/e2e/load.py` | 压力，30 分钟 |

`tests/e2e/` 会登记测试设备、短暂停止服务，只能在预发布环境运行。
