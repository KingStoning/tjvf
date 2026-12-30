package ingest

import (
	"crypto/hmac"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/KingStoning/tjvf/collector/gateway/trapper"
)

// 附加指标由 1.3.0 起的采集器放在单独签名的请求头中，形如“run=0011… load1=0.20 procs=87”。
// 读不到的项不出现。不认识的名称忽略，以便新采集器搭配旧网关。
const maxExtra = 512

var (
	extraPattern = regexp.MustCompile(`^[a-z0-9]{1,16}=[0-9a-z.]{1,20}( [a-z0-9]{1,16}=[0-9a-z.]{1,20}){0,31}$`)
	runPattern   = regexp.MustCompile(`^[0-9a-f]{16}$`)
	fixedPattern = regexp.MustCompile(`^[0-9]{1,7}\.[0-9]{1,2}$`)
	countPattern = regexp.MustCompile(`^[0-9]{1,19}$`)
)

// extraItems 按写入顺序列出各项对应的监控项与允许的范围。
var extraItems = []struct {
	name, key string
	pattern   *regexp.Regexp
	min, max  float64
}{
	{"load1", "lm.load1", fixedPattern, 0, 100_001},
	{"load5", "lm.load5", fixedPattern, 0, 100_001},
	{"load15", "lm.load15", fixedPattern, 0, 100_001},
	{"swap", "lm.swap.pct", fixedPattern, 0, 100},
	{"temp", "lm.temp", fixedPattern, 0.1, 150},
	{"procs", "lm.procs", countPattern, 1, 1 << 31},
	{"tcp", "lm.tcp", countPattern, 0, 1 << 31},
	{"udp", "lm.udp", countPattern, 0, 1 << 31},
	{"cores", "lm.cpu.cores", countPattern, 1, 1 << 16},
	{"mem", "lm.mem.total", countPattern, 1, maxBytes},
	{"disk", "lm.disk.total", countPattern, 1, maxBytes},
}

// extra 是已核对签名的附加内容。为 nil 表示采集器没有提供，或签名、格式不符；此时不影响读数。
type extra map[string]string

func readExtra(key []byte, id, nonce string, h http.Header) extra {
	v := h.Get("X-Litemon-Extra")
	if len(v) > maxExtra || !extraPattern.MatchString(v) ||
		!hmac.Equal([]byte(sign(key, "litemon-extra-v1", id, nonce, v)), []byte(h.Get("X-Litemon-Extra-Signature"))) {
		return nil
	}
	out := extra{}
	for field := range strings.SplitSeq(v, " ") {
		name, value, _ := strings.Cut(field, "=")
		if _, dup := out[name]; dup {
			return nil
		}
		out[name] = value
	}
	return out
}

// run 是采集程序本次运行的随机标识，旧采集器没有。
func (x extra) run() string {
	if r := x["run"]; runPattern.MatchString(r) {
		return r
	}
	return ""
}

// values 把附加指标转为 trapper 取值。超出合理范围的单项丢弃，不影响其他项。
func (x extra) values(host string, sampled time.Time) []trapper.Value {
	var out []trapper.Value
	for _, item := range extraItems {
		raw := x[item.name]
		if !item.pattern.MatchString(raw) {
			continue
		}
		if v, err := strconv.ParseFloat(raw, 64); err != nil || v < item.min || v > item.max {
			continue
		}
		out = append(out, trapper.Value{Host: host, Key: item.key, Value: raw, Clock: sampled.Unix(), NS: sampled.Nanosecond()})
	}
	return out
}

// maxFormerRuns 限制每台设备记住的已被接替的运行标识数。
const maxFormerRuns = 8

// claim 判断本次运行是否可以代表这台设备上报。新启动的一份接替之前的一份；被接替的如果仍在运行，
// 说明同一台设备上有两份采集程序，拒绝它，直到新的一份停止上报。旧采集器没有标识，不作判断。
func (st *state) claim(run string, now time.Time, interval time.Duration) bool {
	if run == "" || run == st.run {
		return true
	}
	if _, former := st.former[run]; former && now.Sub(st.lastAt) <= 3*interval {
		st.former[run] = now
		return false
	}
	delete(st.former, run)
	if st.run != "" {
		if st.former == nil {
			st.former = map[string]time.Time{}
		}
		st.former[st.run] = now
		for len(st.former) > maxFormerRuns {
			oldest := ""
			for r, at := range st.former {
				if oldest == "" || at.Before(st.former[oldest]) {
					oldest = r
				}
			}
			delete(st.former, oldest)
		}
	}
	st.run = run
	return true
}
