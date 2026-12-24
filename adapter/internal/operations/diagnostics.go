package operations

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"time"

	"github.com/KingStoning/tjvf/adapter/internal/audit"
	"github.com/KingStoning/tjvf/adapter/internal/httpx"
	"github.com/KingStoning/tjvf/adapter/internal/node"
)

const diagnosticWindow = 10 * time.Minute

// operation 是一项可以提交的只读诊断。没有参数，不接受命令。
type operation struct {
	ID     string `json:"id"`
	Title  string `json:"title"`
	Source string `json:"source"` // monitoring：取自最近一次采样；updater：由更新服务执行
	read   func(n node.Node) map[string]any
}

// builtin 取自监控数据，不在设备上执行任何内容。
var builtin = []operation{
	{"disk", "磁盘", "monitoring", func(n node.Node) map[string]any {
		return map[string]any{"disk_pct": n.DiskPct, "disk_available_bytes": n.DiskAvailBytes, "disk_state": n.DiskState, "disk_mount": n.DiskMount}
	}},
	{"memory", "内存", "monitoring", func(n node.Node) map[string]any {
		return map[string]any{"memory_pct": n.MemPct, "memory_estimated": n.MemEstimated}
	}},
	{"uptime", "运行时间", "monitoring", func(n node.Node) map[string]any { return map[string]any{"uptime_seconds": n.UptimeSec} }},
	{"load", "CPU 与网络", "monitoring", func(n node.Node) map[string]any {
		return map[string]any{"cpu_pct": n.CPUPct, "rx_bps": n.RxBps, "tx_bps": n.TxBps}
	}},
}

// operations 列出管理员批准的诊断。更新服务的诊断须写入配置，且更新服务仍然提供。
func (s *Server) operations(ctx context.Context, v *view) []operation {
	out := slices.Clone(builtin)
	if len(v.cfg.Diagnostics) == 0 || !v.cfg.Updates.Enabled {
		return out
	}
	if f := s.fleet(ctx, v.cfg, v.cfgErr, false); f.err == nil && f.info != nil {
		for _, d := range f.info.Diagnostics {
			if slices.Contains(v.cfg.Diagnostics, d.ID) && !slices.ContainsFunc(out, func(o operation) bool { return o.ID == d.ID }) {
				out = append(out, operation{ID: d.ID, Title: clean(d.Title, 64), Source: "updater"})
			}
		}
	}
	return out
}

func (s *Server) listOperations(w http.ResponseWriter, r *http.Request, v *view) {
	httpx.JSON(w, http.StatusOK, map[string]any{"items": s.operations(r.Context(), v)})
}

// target 是批量提交前展示的一台设备。
type target struct {
	DeviceID   string     `json:"device_id"`
	DeviceName string     `json:"device_name"`
	State      node.State `json:"state"`
	Version    *string    `json:"version"`
}

// batchDigest 概括诊断项目与设备集合。
func batchDigest(op string, hosts []*node.Host) string {
	ids := []string{op}
	for _, h := range hosts {
		ids = append(ids, h.ID)
	}
	raw, _ := json.Marshal(ids)
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

// previewDiagnostic 列出目标清单、数量、版本与影响，不产生任务。
func (v *view) previewDiagnostic(op operation, hosts []*node.Host) map[string]any {
	items := []target{}
	for _, h := range hosts {
		items = append(items, target{h.ID, h.Name, v.monitored(h).State, filled(h.Probe().Version)})
	}
	effect := "只读取最近一次采样，不在设备上执行任何内容"
	if op.read == nil {
		effect = "由更新服务在设备上执行一次只读诊断，不改动设备"
	}
	return map[string]any{"operation": op.ID, "title": op.Title, "source": op.Source, "effect": effect, "count": len(items), "items": items, "digest": batchDigest(op.ID, hosts)}
}

// runDiagnostic 提交诊断。多台设备须先预览，并带回预览返回的摘要。
func (s *Server) runDiagnostic(w http.ResponseWriter, r *http.Request, v *view) {
	var in struct {
		Operation string   `json:"operation"`
		DeviceIDs []string `json:"deviceIds"`
		RequestID string   `json:"requestId"`
		Preview   bool     `json:"preview"`
		Digest    string   `json:"digest"`
	}
	if err := httpx.Decode(w, r, &in); err != nil {
		fail(w, badRequest("请求格式错误"))
		return
	}
	list := s.operations(r.Context(), v)
	i := slices.IndexFunc(list, func(o operation) bool { return o.ID == in.Operation })
	if i < 0 {
		fail(w, badRequest("没有这项诊断，请从列表中选择"))
		return
	}
	hosts, err := v.pick(in.DeviceIDs)
	if err != nil {
		fail(w, err)
		return
	}
	if in.RequestID != "" && !idPattern.MatchString(in.RequestID) {
		fail(w, badRequest("requestId 只能使用字母、数字与 . _ -"))
		return
	}
	op, now := list[i], v.now.UTC()
	if in.Preview {
		httpx.JSON(w, http.StatusOK, v.previewDiagnostic(op, hosts))
		return
	}
	if len(hosts) > 1 && in.Digest != batchDigest(op.ID, hosts) {
		fail(w, refuse("多台设备须先预览，并原样带回预览返回的摘要"))
		return
	}
	t := &Task{ID: newTaskID(v.now), Kind: KindDiagnostic, Operation: op.ID, Title: op.Title, CreatedBy: v.Username, KeyID: v.KeyID, CreatedAt: now,
		StartsAt: now, EndsAt: now.Add(diagnosticWindow), RequestID: in.RequestID, Approvals: []Approval{}}
	rec := audit.Record{AuditID: audit.NewID(), Event: "diagnostic.run", Actor: v.Username, Target: t.ID, Detail: fmt.Sprintf("%s，%d 台", op.Title, len(hosts))}
	for n, h := range hosts {
		it := Item{Key: fmt.Sprintf("%s-%d", t.ID, n+1), DeviceID: h.ID, DeviceName: h.Name, AuditID: rec.AuditID, Reasons: []reason{}}
		if op.read == nil {
			it.Status = StatusApproved // 只读诊断已由管理员统一批准，由后台提交
		} else {
			v.readNow(&it, h, op)
		}
		t.Items = append(t.Items, it)
	}
	var same *Task
	err = s.record(rec, func() error {
		return s.Store.addTask(t, func(existing []*Task) error {
			for _, x := range existing {
				if in.RequestID != "" && x.RequestID == in.RequestID && x.CreatedBy == t.CreatedBy && x.KeyID == t.KeyID {
					same = x.clone()
					return errRepeated
				}
			}
			return nil
		})
	})
	code := http.StatusCreated
	if same != nil {
		t, code = same, http.StatusOK
	} else if err != nil {
		fail(w, err)
		return
	}
	body := t.detail(v, "", 0, maxDevices)
	body["repeated"] = same != nil
	httpx.JSON(w, code, body)
}

// readNow 用最近一次采样作答。设备离线时不拿旧读数充当当前结果。
func (v *view) readNow(it *Item, h *node.Host, op operation) {
	n, at := v.monitored(h), v.now.UTC()
	it.StartedAt, it.FinishedAt = &at, &at
	switch n.State {
	case node.Online, node.Delayed:
	case node.SourceError:
		it.block(because(codeMonitoring, ""))
		return
	case node.Reachable:
		it.block(reason{"no_data", "只检查网络，没有这项数据"})
		return
	default:
		it.block(because(codeOffline, ""))
		return
	}
	result := op.read(n)
	result["sampled_at"] = n.AsOf
	it.Status, it.Result = StatusSucceeded, result
	for _, x := range result {
		if x != nil && !isNilPointer(x) {
			continue
		}
		it.ErrorCode, it.ErrorMessage = "partial", "部分数据没有采集到，显示为空"
	}
}

func isNilPointer(v any) bool {
	switch p := v.(type) {
	case *float64:
		return p == nil
	case *int64:
		return p == nil
	case *time.Time:
		return p == nil
	}
	return false
}
