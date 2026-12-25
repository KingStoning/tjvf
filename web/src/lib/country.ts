// 国家代码相关的纯前端工具：代码取自后端离线库，这里只做展示，不发起任何网络请求。

const CC = /^[A-Za-z]{2}$/;

/** ISO 3166-1 alpha-2 → emoji 国旗（区域指示符号）；非法代码返回空串。 */
export function countryFlag(cc: string | null | undefined): string {
	if (!cc || !CC.test(cc)) return "";
	const base = 0x1f1e6; // 🇦
	const up = cc.toUpperCase();
	return String.fromCodePoint(
		base + (up.charCodeAt(0) - 65),
		base + (up.charCodeAt(1) - 65),
	);
}

const names = new Map<string, Intl.DisplayNames | null>();

/** 本地化国家名；浏览器不支持或代码非法时回退到大写代码。 */
export function countryName(
	cc: string | null | undefined,
	lang: string,
): string {
	if (!cc || !CC.test(cc)) return "";
	const up = cc.toUpperCase();
	let dn = names.get(lang);
	if (dn === undefined) {
		try {
			dn = new Intl.DisplayNames([lang], { type: "region" });
		} catch {
			dn = null;
		}
		names.set(lang, dn);
	}
	try {
		return dn?.of(up) ?? up;
	} catch {
		return up;
	}
}
