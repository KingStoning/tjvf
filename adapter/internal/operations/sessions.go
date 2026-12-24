package operations

import (
	"context"
	"log/slog"
	"slices"
	"time"

	"github.com/KingStoning/tjvf/adapter/internal/audit"
	"github.com/KingStoning/tjvf/adapter/internal/jumpserver"
)

// 会话状态。面板只登记申请，连接与结束以堡垒机的会话记录为准。
const (
	SessionRequested = "requested" // 已给出地址，堡垒机中还没有会话
	SessionConnected = "connected"
	SessionEnded     = "ended"
)

// 会话结束的原因。
const (
	EndByUser       = "closed"          // 用户退出，或堡垒机因空闲超时断开
	EndByPanel      = "ended_in_panel"  // 在面板上主动结束
	EndNever        = "never_connected" // 申请后没有连接
	EndGrantRevoked = "grant_revoked"
	EndGrantExpired = "grant_expired"
	EndFeatureOff   = "feature_off"
	EndDeviceGone   = "device_revoked"
	EndUnbound      = "binding_changed"
)

const (
	connectWindow  = 30 * time.Minute // 给出地址后等待连接的时间
	watchWindow    = 24 * time.Hour   // 会话结束后继续留意同一地址再次连接的时间
	clockSkew      = time.Minute      // 堡垒机与本机时钟的容许偏差
	keepSessions   = 1000
	keepSessionFor = 90 * 24 * time.Hour
)

// Session 是一次终端会话。编号与审计编号相同。
type Session struct {
	ID          string     `json:"id"`
	NodeID      string     `json:"nodeId"`
	User        string     `json:"user"`
	Grant       string     `json:"grant"`
	Ticket      string     `json:"ticket"`
	AssetID     string     `json:"assetId"`
	BastionUser string     `json:"bastionUser"` // 堡垒机中的用户编号
	State       string     `json:"state"`
	RequestedAt time.Time  `json:"requestedAt"`
	ConnectedAt *time.Time `json:"connectedAt"`
	EndedAt     *time.Time `json:"endedAt"`
	Reason      string     `json:"reason"`      // 结束原因；仍在连接时非空表示正在终止
	EndedBy     string     `json:"endedBy"`     // 在面板上主动结束的操作者
	Remote      []string   `json:"remote"`      // 堡垒机中的会话编号
	Unconfirmed bool       `json:"unconfirmed"` // 堡垒机不可用，以上状态没有得到确认
}

// Sessions 返回会话记录的副本，新的在前。
func (s *Store) Sessions() []Session {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := slices.Clone(s.sessions)
	slices.Reverse(out)
	return out
}

// updateSessions 修改会话列表并保存。保存失败时恢复原状。
func (s *Store) updateSessions(change func([]Session) []Session) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	before := s.sessions
	next := change(slices.Clone(before))
	limit := s.now().Add(-keepSessionFor)
	next = slices.DeleteFunc(next, func(x Session) bool { return x.State == SessionEnded && x.RequestedAt.Before(limit) })
	s.sessions = next[max(0, len(next)-keepSessions):]
	if err := s.save("sessions.json", s.sessions); err != nil {
		s.sessions = before
		return err
	}
	return nil
}

func (s *Store) addSession(x Session) error {
	return s.updateSessions(func(l []Session) []Session { return append(l, x) })
}

// changeSession 只在记录存在时修改。
func (s *Store) changeSession(id string, change func(*Session)) error {
	return s.updateSessions(func(l []Session) []Session {
		if i := slices.IndexFunc(l, func(x Session) bool { return x.ID == id }); i >= 0 {
			change(&l[i])
		}
		return l
	})
}

// withdrawn 判断会话的授权依据是否仍然成立，返回应当终止的原因。
// 配置文件暂时无法解析时不终止：误改配置不应中断正在进行的维护，此时已不能打开新会话。
func (s *Server) withdrawn(x *Session, v *view) string {
	if v.cfgErr != nil || v.status.APIDown {
		return ""
	}
	h, ok := v.snap.ByID[x.NodeID]
	rec := s.Store.Records()[x.NodeID]
	switch {
	case !v.cfg.Terminal.Enabled:
		return EndFeatureOff
	case !ok:
		return EndDeviceGone
	case rec.Terminal == nil || rec.Terminal.Asset == nil || rec.Terminal.Asset.ID != x.AssetID || rec.Terminal.Asset.VerifiedAt == nil:
		return EndUnbound
	}
	switch _, access := v.cfg.Grant(ActTerminal, x.User, h, v.now); access {
	case AccessNone:
		return EndGrantRevoked
	case AccessExpired:
		return EndGrantExpired
	}
	return ""
}

// reconcileSessions 用堡垒机的会话记录更新状态，并终止授权已失效的会话。
// 近期结束的会话每分钟查一次：同一地址可能被再次打开。
func (s *Server) reconcileSessions(ctx context.Context, all bool) {
	now := s.Now()
	type pair struct{ user, asset string }
	groups := map[pair][]Session{}
	for _, x := range slices.Backward(s.Store.Sessions()) { // 旧的在前
		if x.State != SessionEnded || all && now.Sub(x.RequestedAt) < watchWindow {
			k := pair{x.BastionUser, x.AssetID}
			groups[k] = append(groups[k], x)
		}
	}
	if len(groups) == 0 {
		return
	}
	v, err := s.look(ctx, nil)
	if err != nil {
		return // 监控中心不可用时无法判断授权，下一轮再试
	}
	client, err := s.bastion(v.cfg, v.cfgErr)
	for k, list := range groups {
		var remote []jumpserver.Session
		if err == nil {
			remote, err = client.Sessions(ctx, k.user, k.asset, list[0].RequestedAt.Add(-clockSkew))
		}
		if err != nil {
			slog.Warn("无法核对堡垒机会话", "error", err)
			for _, x := range list {
				if x.State != SessionEnded && !x.Unconfirmed {
					_ = s.Store.changeSession(x.ID, func(x *Session) { x.Unconfirmed = true })
				}
			}
			continue
		}
		own := make([][]jumpserver.Session, len(list))
		for _, r := range remote {
			if i := sessionOwner(list, r.Start); i >= 0 {
				own[i] = append(own[i], r)
			}
		}
		for i := range list {
			s.settleSession(ctx, client, v, list[i], own[i])
		}
	}
}

// sessionOwner 返回堡垒机会话所属的申请：开始之前最近的一次。list 按申请时间排列。
// 堡垒机的时钟稍慢时，会话会显得早于申请，此时归入第一次申请。
func sessionOwner(list []Session, start time.Time) int {
	owner := -1
	for i, x := range list {
		if !start.Before(x.RequestedAt.Truncate(time.Second)) {
			owner = i
		}
	}
	if owner < 0 && !start.Before(list[0].RequestedAt.Add(-clockSkew)) {
		return 0
	}
	return owner
}

func (s *Server) settleSession(ctx context.Context, client *jumpserver.Client, v *view, x Session, own []jumpserver.Session) {
	var open []string
	var ended time.Time
	next := x
	next.Unconfirmed = false
	for _, r := range own {
		if !slices.Contains(next.Remote, r.ID) {
			next.Remote = append(slices.Clone(next.Remote), r.ID)
		}
		if next.ConnectedAt == nil || r.Start.Before(*next.ConnectedAt) {
			next.ConnectedAt = &r.Start
		}
		if !r.Finished {
			open = append(open, r.ID)
		} else if r.End.After(ended) {
			ended = r.End
		}
	}
	if x.State == SessionEnded {
		if len(open) == 0 {
			return
		}
		next.Reason, next.EndedBy, next.EndedAt = "", "", nil // 结束后又从同一地址连接
	}
	if next.Reason == "" {
		next.Reason = s.withdrawn(&x, v)
	}
	if len(open) > 0 && next.Reason != "" {
		if err := client.Terminate(ctx, open...); err != nil {
			slog.Error("终止会话失败，将重试", "session", x.ID, "error", err)
		}
	}
	finish := func(at time.Time, reason string) {
		if at.IsZero() {
			at = v.now
		}
		next.State, next.EndedAt = SessionEnded, &at
		if next.Reason == "" {
			next.Reason = reason
		}
	}
	switch {
	case len(open) > 0:
		next.State = SessionConnected
	case next.ConnectedAt != nil:
		finish(ended, EndByUser)
	case v.now.Sub(x.RequestedAt) >= connectWindow:
		// 授权失效后仍等到时限再结束记录：地址已经给出，期间出现的会话须立即终止。
		finish(v.now, EndNever)
	}
	if x.State == next.State && x.Reason == next.Reason && x.Unconfirmed == next.Unconfirmed && len(x.Remote) == len(next.Remote) {
		return
	}
	if err := s.Store.changeSession(x.ID, func(cur *Session) {
		if cur.Reason != x.Reason {
			next.Reason, next.EndedBy = cur.Reason, cur.EndedBy // 核对期间用户在面板上结束了会话
		}
		*cur = next
	}); err == nil {
		s.auditSession(x, next)
	}
}

// auditSession 记录连接、终止与结束。操作者为发起会话的用户，由系统终止时另行说明。
func (s *Server) auditSession(x, next Session) {
	write := func(event, actor, result, detail string) {
		rec := audit.Record{AuditID: x.ID, Event: event, Actor: actor, Target: x.NodeID, Ticket: x.Ticket, Result: result, Detail: detail}
		if _, err := s.Audit.Append(rec); err != nil {
			slog.Error("审计写入失败", "event", event, "error", err)
		}
	}
	for _, id := range next.Remote[len(x.Remote):] {
		write("terminal.connect", x.User, "success", "授权 "+x.Grant+"，堡垒机会话 "+id)
	}
	if next.State == SessionConnected && next.Reason != "" && next.Reason != x.Reason && next.Reason != EndByPanel {
		write("terminal.terminate", "系统", "requested", next.Reason)
	}
	if next.State == SessionEnded && x.State != SessionEnded {
		actor := x.User
		switch next.Reason {
		case EndByPanel:
			actor = next.EndedBy
		case EndByUser, EndNever:
		default:
			actor = "系统"
		}
		write("terminal.end", actor, "success", next.Reason)
	}
}
