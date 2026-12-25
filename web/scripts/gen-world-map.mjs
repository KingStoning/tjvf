// 从自然地球（Natural Earth，公共领域）110m 国家边界 GeoJSON 生成世界地图路径模块。
// 数据不随仓库分发；需要重新生成时下载源文件后运行：
//   curl -L -o /tmp/ne.geojson \
//     https://raw.githubusercontent.com/nvkelso/natural-earth-vector/master/geojson/ne_110m_admin_0_countries.geojson
//   node web/scripts/gen-world-map.mjs /tmp/ne.geojson web/src/components/world-map-paths.ts
// 采用等距圆柱投影，纬度裁剪到 [83, -56]（去掉南极），坐标保留一位小数以控制体积。
import { readFileSync, writeFileSync } from "node:fs";

const [, , src, dst] = process.argv;
if (!src || !dst) {
	console.error("用法: node gen-world-map.mjs <geojson> <out.ts>");
	process.exit(1);
}
const W = 1000;
const LAT_TOP = 83;
const LAT_BOTTOM = -56;
const S = W / 360; // 每度像素
const H = Math.round((LAT_TOP - LAT_BOTTOM) * S);
const px = (lon) => +((lon + 180) * S).toFixed(1);
const py = (lat) => +((LAT_TOP - lat) * S).toFixed(1);

const geo = JSON.parse(readFileSync(src, "utf8"));

function ring(points) {
	// 丢弃过小的环（小岛），降低体积；保留主要陆块。
	let d = "";
	let prevX = null;
	let prevY = null;
	for (let i = 0; i < points.length; i++) {
		const x = px(points[i][0]);
		const y = py(points[i][1]);
		if (i > 0 && x === prevX && y === prevY) continue; // 去重连续同点
		d += `${i === 0 ? "M" : "L"}${x} ${y}`;
		prevX = x;
		prevY = y;
	}
	return d ? `${d}Z` : "";
}

function area(points) {
	let a = 0;
	for (let i = 0, n = points.length; i < n; i++) {
		const [x1, y1] = points[i];
		const [x2, y2] = points[(i + 1) % n];
		a += x1 * y2 - x2 * y1;
	}
	return Math.abs(a) / 2;
}

const paths = {};
for (const f of geo.features) {
	const p = f.properties || {};
	let cc = p.ISO_A2_EH || p.ISO_A2 || p.iso_a2 || "";
	cc = String(cc).toUpperCase();
	if (!/^[A-Z]{2}$/.test(cc) || cc === "AQ") continue; // 跳过无效与南极
	const geom = f.geometry;
	if (!geom) continue;
	const polys =
		geom.type === "Polygon"
			? [geom.coordinates]
			: geom.type === "MultiPolygon"
				? geom.coordinates
				: [];
	let d = "";
	for (const poly of polys) {
		// poly[0] 是外环，其余是洞；小岛（面积很小）跳过。
		for (let r = 0; r < poly.length; r++) {
			if (r === 0 && area(poly[0]) < 0.25) break; // 整块太小则整体跳过
			d += ring(poly[r]);
		}
	}
	if (d) paths[cc] = (paths[cc] || "") + d;
}

const codes = Object.keys(paths).sort();
let out = "// 世界地图各国边界路径，按 ISO 3166-1 alpha-2 索引。\n";
out +=
	"// 由 web/scripts/gen-world-map.mjs 从自然地球（公共领域）数据生成，请勿手改。\n";
out += `export const WORLD_VIEWBOX = "0 0 ${W} ${H}";\n`;
out += "export const WORLD_PATHS: Record<string, string> = {\n";
for (const cc of codes) out += `\t${cc}: ${JSON.stringify(paths[cc])},\n`;
out += "};\n";
writeFileSync(dst, out);
console.error(
	`生成 ${codes.length} 个国家，viewBox 0 0 ${W} ${H}，文件 ${(out.length / 1024).toFixed(0)} KB`,
);
