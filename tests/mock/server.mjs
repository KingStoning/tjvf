// 本地开发用的模拟接口，不需要 Zabbix。
// 用法：node tests/mock/server.mjs [--port 8080] [--count 36] [--scenario default]
// 场景：default、healthy、waiting、degraded、down、names。用户名 admin 为管理员，其余为只读用户；密码 wrong 模拟登录失败。
import { createServer } from "node:http";
import { parseArgs } from "node:util";
import { createMockApi } from "../fixtures/api.mjs";

const { values } = parseArgs({
	options: {
		port: { type: "string", default: "8080" },
		count: { type: "string", default: "36" },
		scenario: { type: "string", default: "default" },
	},
});
const handle = createMockApi({
	count: Number(values.count),
	scenario: values.scenario,
});

createServer(async (request, response) => {
	let raw = "";
	for await (const chunk of request) raw += chunk;
	const { status, body } = handle(
		request.method,
		request.url,
		raw ? JSON.parse(raw) : {},
	);
	response.writeHead(status, { "Content-Type": "application/json" });
	response.end(JSON.stringify(body));
}).listen(Number(values.port), "127.0.0.1", () => {
	console.log(`模拟接口 http://127.0.0.1:${values.port}（${values.scenario}）`);
});
