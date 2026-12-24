package operations

import (
	"net/http"
	"slices"
	"time"

	"github.com/KingStoning/tjvf/adapter/internal/audit"
	"github.com/KingStoning/tjvf/adapter/internal/httpx"
)

// auditView 是审计摘要，不含签名与内部字段。
type auditView struct {
	Time    time.Time `json:"time"`
	AuditID string    `json:"auditId"`
	Event   string    `json:"event"`
	Actor   string    `json:"actor"`
	Target  string    `json:"target"`
	Ticket  string    `json:"ticket"`
	Result  string    `json:"result"`
	Detail  string    `json:"detail"`
}

// listAudit 返回与调用者可见设备或自己操作有关的记录。终端会话的细节不提供给 AI。
func (s *Server) listAudit(w http.ResponseWriter, r *http.Request, v *view) {
	_, offset, limit, err := paging(r, 50)
	if err != nil {
		fail(w, err)
		return
	}
	records, err := s.Audit.Recent(2000)
	if err != nil {
		httpx.Error(w, http.StatusServiceUnavailable, "audit_unavailable", "审计服务异常")
		return
	}
	seen, items, matched := map[string]bool{}, []auditView{}, 0
	for _, x := range records {
		key := x.AuditID + x.Event + x.Target
		if seen[key] || !s.mayRead(v, x) {
			continue
		}
		seen[key] = true
		if matched >= offset && len(items) < limit {
			items = append(items, auditView{x.Time, x.AuditID, x.Event, x.Actor, x.Target, x.Ticket, x.Result, x.Detail})
		}
		matched++
	}
	out := map[string]any{"items": items, "matched": matched, "nextOffset": nil}
	if offset+len(items) < matched {
		out["nextOffset"] = offset + len(items)
	}
	httpx.JSON(w, http.StatusOK, out)
}

func (s *Server) mayRead(v *view, x audit.Record) bool {
	if v.KeyID != "" && slices.Contains([]string{"terminal.open", "terminal.connect", "terminal.close", "terminal.terminate", "terminal.end"}, x.Event) {
		return false
	}
	if x.Actor == v.Username {
		return true
	}
	if _, ok := v.host(x.Target); ok {
		return true
	}
	t := s.Store.Task(x.Target)
	return t != nil && len(t.visible(v)) == len(t.Items)
}
