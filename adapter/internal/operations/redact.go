package operations

import (
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

const maxOutput = 4 << 10

const hidden = "[已隐藏]"

// 诊断输出来自设备，可能带有凭据。按形状隐藏，宁可多隐藏。
var secrets = []struct {
	pattern *regexp.Regexp
	replace string
}{
	{regexp.MustCompile(`(?s)-----BEGIN [A-Z ]*PRIVATE KEY-----.*?(-----END [A-Z ]*PRIVATE KEY-----|$)`), hidden},
	{regexp.MustCompile(`(?i)\b(authorization|cookie|set-cookie)(\s*[:=]\s*).*`), "$1$2" + hidden},
	{regexp.MustCompile(`(?i)("?[\w.-]*(?:passw(?:or)?d|passwd|pwd|passphrase|secret|token|psk|api[_-]?key|access[_-]?key|private[_-]?key|credential|community|\bkey)"?)(\s*[:=]\s*)("[^"]*"|'[^']*'|\S+)`), "$1$2" + hidden},
	{regexp.MustCompile(`(?i)(\s--(?:password|token)[= ])\S+`), "$1" + hidden},
	{regexp.MustCompile(`(\s-p ?)\S+`), "$1" + hidden}, // mysql -p密码 等写法
	{regexp.MustCompile(`://[^/\s:@]+:[^/\s@]+@`), "://" + hidden + "@"},
	{regexp.MustCompile(`\blm[ki]_\w+`), hidden},
	{regexp.MustCompile(`\beyJ[\w-]+\.[\w-]+\.[\w-]*`), hidden},
	{regexp.MustCompile(`\b(?:AKIA|ASIA)[A-Z0-9]{16}\b|\bgh[pousr]_\w{20,}|\bAGE-SECRET-KEY-1\w+`), hidden},
	{regexp.MustCompile(`\$(?:1|2[aby]|5|6|y)\$[^\s:]+`), hidden},
	{regexp.MustCompile(`\b[0-9a-fA-F]{32,}\b`), hidden},
}

// redact 去掉凭据、控制字符与终端转义序列，并限制长度。
func redact(v string) string {
	v = regexp.MustCompile(`\x1b(?:\[[0-9;?]*[ -/]*[@-~]|\][^\x07\x1b]*(?:\x07|\x1b\\)?|.)`).ReplaceAllString(v, "")
	v = strings.Map(func(r rune) rune {
		if r == '\n' || r == '\t' {
			return r
		}
		if unicode.IsControl(r) || r == unicode.ReplacementChar || unicode.Is(unicode.Cf, r) {
			return -1
		}
		return r
	}, v)
	for _, s := range secrets {
		v = s.pattern.ReplaceAllString(v, s.replace)
	}
	if len(v) > maxOutput {
		cut := maxOutput
		for cut > 0 && !utf8.RuneStart(v[cut]) {
			cut--
		}
		v = v[:cut] + "\n[内容过长，已截断]"
	}
	return v
}

func redactPtr(v *string) *string {
	if v == nil {
		return nil
	}
	out := redact(*v)
	return &out
}
