# 中文前端

基于 nezha-dash v2.7.1（Apache-2.0），改动见 [MODIFICATIONS.md](MODIFICATIONS.md)。

```bash
pnpm install --frozen-lockfile
pnpm mock              # 终端一：模拟接口，监听 8080
pnpm dev               # 终端二：开发服务器
```

模拟接口的用户名 `admin` 为管理员，其他名称为只读用户，密码任意。`pnpm mock --scenario degraded --count 100` 可切换场景与设备数，全部场景见 `tests/mock/server.mjs`。

连接真实服务时设置 `ADAPTER_URL` 与 `IDENTITY_URL`。

`pnpm verify` 依次执行静态检查、测试（含覆盖率门槛）、类型检查和构建。
