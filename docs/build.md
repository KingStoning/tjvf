# 构建说明

## 工具链

| 部分 | 工具与版本 |
| --- | --- |
| 前端 | Node.js 22、pnpm 11.5.1 |
| 适配服务、网关 | Go 1.27.5，只用标准库 |
| 旧机采集器 | zig 0.17.1（交叉编译到静态 musl），摘要见 `collector/zig.txt` |
| 镜像 | Docker Compose v2，基础镜像摘要见 `deploy/images.lock` |

## 镜像

```bash
cd deploy && docker compose --profile gateway build
```

入口镜像会同时编译全部架构的旧机采集器，首次构建需要从 PyPI 下载约 100 MB 的编译器。网络较慢时可指定镜像站：`docker compose build --build-arg PIP_INDEX_URL=地址 edge`。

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

对接真实 JumpServer 的客户端测试默认跳过，需要环境变量，见 `adapter/internal/jumpserver/live_test.go`。

## 旧机采集器

```bash
cd collector && make test && make release audit ZIG=/path/to/zig
```

产物在 `collector/build/<架构>/`，校验和在 `SHA256SUMS`。每个架构都会单独构建并检查体积、静态链接和禁用的系统调用。

PS5 所用的采样代码用 `make bsd-check ZIG=…` 确认可以编译，在 FreeBSD 11 或更新的系统上执行 `sh tests/bsd.sh` 测试。构建 PS5 程序见[旧机采集器](collector.md#ps5)。

在 2.6.39 与 4.1.0 内核的仿真机中验证，需要 `qemu-system-arm`、`qemu-arm`、`mke2fs` 和 root 权限：

```bash
collector/tests/qemu/build-busybox.sh && python3 collector/tests/qemu/run.py
```

第一条命令按目标固件的版本构建 BusyBox 1.18.5 与 1.24.2，需要 `arm-linux-gnueabi-gcc`。没有构建时只使用官方的 1.18.4 程序，并提示未执行的组合。

## 其他检查

| 命令 | 内容 |
| --- | --- |
| `python3 templates/check.py` | 模板约定、可执行类型、默认凭据 |
| `python3 tests/compat/architectures.py` | 各处的采集器架构名单一致 |
| `python3 tests/compat/evidence.py` | 兼容性结论与测试记录相符 |
| `deploy/scripts/check-images.sh` | 镜像摘要与清单一致 |
| `deploy/scripts/check-shell.sh` | 脚本语法，以及设备端脚本不使用旧版 shell 有缺陷的写法 |
| `node tests/ui/interact.mjs` | 浏览器交互 |
| `node tests/visual/run.mjs` | 视觉回归，先运行 `tests/visual/build-upstream.sh` |
| `python3 tests/e2e/flow.py` | 主流程与越权，需要运行中的预发布环境 |
| `python3 tests/e2e/assist.py --image <镜像>` | AI 接入与一键安装 |
| `python3 tests/e2e/faults.py` | 故障注入，约 6 分钟 |
| `python3 tests/e2e/load.py` | 压力，30 分钟 |
| `python3 tests/e2e/contract.py` | 真实响应与接口定义一致 |
| `python3 tests/e2e/updates.py` | 版本中心与 AI 升级工具，使用模拟更新平台，约 4 分钟 |
| `python3 tests/e2e/terminal.py …` | 终端验收，需要运行中的 JumpServer，约 5 分钟 |
| `python3 tests/e2e/upgrade.py --old <提交号> --old-version 1.1.0` | 升级、重复升级、备份恢复与退回，约 14 分钟 |

`tests/e2e/` 会登记测试设备、短暂停止服务，只能在预发布环境运行。
