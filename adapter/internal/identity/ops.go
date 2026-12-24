package identity

import (
	"log/slog"
	"net/http"
	"regexp"

	"github.com/KingStoning/tjvf/adapter/internal/audit"
	"github.com/KingStoning/tjvf/adapter/internal/authz"
	"github.com/KingStoning/tjvf/adapter/internal/httpx"
	"github.com/KingStoning/tjvf/adapter/internal/ops"
)

var ticketPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._/#-]{1,63}$`)

// opsCheck 用调用者自己的会话读取设备：Zabbix 按其设备组权限决定能否看到该主机。
func (s *Server) opsCheck(r *http.Request, c caller) (*ops.Policy, ops.Denial, bool, error) {
	h, err := s.findHost(r.Context(), c, r.PathValue("id"))
	if err != nil {
		return nil, "", false, err
	}
	target := ops.Target{NodeID: h.Host, Verified: h.tag("verified") == "yes"}
	for _, g := range h.Groups {
		for _, own := range c.principal.Groups {
			if g.ID == own.ID {
				target.Groups = append(target.Groups, g.Name)
			}
		}
	}
	if len(target.Groups) == 0 || h.status() != "active" {
		return nil, "", false, nil
	}
	policy, err := ops.Load(s.OpsPolicyPath)
	if err != nil {
		slog.Error("运维入口策略无法读取，入口已禁用", "error", err)
		policy = &ops.Policy{}
	}
	return policy, policy.Check(c.principal.Username, c.principal.Role != authz.Admin, target, s.Now()), true, nil
}

func (s *Server) opsStatus(w http.ResponseWriter, r *http.Request, c caller) {
	_, denial, visible, err := s.opsCheck(r, c)
	switch {
	case err != nil:
		s.fail(w, err)
	case !visible:
		notFound(w)
	default:
		// 只告诉前端是否显示入口。拒绝原因写入审计，不返回给用户。
		httpx.JSON(w, http.StatusOK, map[string]bool{"available": denial == ops.Allowed && !c.principal.Unverified})
	}
}

func (s *Server) opsOpen(w http.ResponseWriter, r *http.Request, c caller) {
	var in struct {
		Ticket string `json:"ticket"`
	}
	if err := httpx.Decode(w, r, &in); err != nil || !ticketPattern.MatchString(in.Ticket) {
		httpx.Error(w, http.StatusBadRequest, "bad_request", "请填写有效的工单编号")
		return
	}
	policy, denial, visible, err := s.opsCheck(r, c)
	rec := audit.Record{AuditID: audit.NewID(), Event: "ops.open", Actor: c.principal.Username, Target: clean(r.PathValue("id"), 64), Ticket: in.Ticket}
	if err != nil || !visible {
		rec.Result, rec.Detail = "denied", "not_visible"
		s.record(rec)
		if err != nil {
			s.fail(w, err)
			return
		}
		notFound(w)
		return
	}
	if denial != ops.Allowed {
		rec.Result, rec.Detail = "denied", string(denial)
		s.record(rec)
		httpx.Error(w, http.StatusForbidden, "ops_denied", "当前没有该设备的运维授权")
		return
	}
	target, err := policy.URL(rec.Target, rec.AuditID)
	if err != nil {
		httpx.Error(w, http.StatusServiceUnavailable, "ops_unavailable", "运维入口配置无效")
		return
	}
	rec.Result = "success"
	if _, err := s.Audit.Append(rec); err != nil {
		slog.Error("审计写入失败，拒绝打开运维入口", "error", err)
		httpx.Error(w, http.StatusServiceUnavailable, "audit_unavailable", "审计服务异常，暂不能打开运维入口")
		return
	}
	httpx.JSON(w, http.StatusCreated, map[string]string{"url": target, "auditId": rec.AuditID})
}
