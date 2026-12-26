package identity

import (
	"cmp"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/KingStoning/tjvf/adapter/internal/assist"
	"github.com/KingStoning/tjvf/adapter/internal/audit"
	"github.com/KingStoning/tjvf/adapter/internal/httpx"
	"github.com/KingStoning/tjvf/adapter/internal/node"
	"github.com/KingStoning/tjvf/adapter/internal/onboard"
	"github.com/KingStoning/tjvf/adapter/internal/zabbix"
)

const (
	maxMaintenance = 7 * 24 * time.Hour
	auditPageSize  = 200
)

type tag struct {
	Tag   string `json:"tag"`
	Value string `json:"value"`
}

type hostRow struct {
	HostID string `json:"hostid"`
	Host   string `json:"host"`
	Name   string `json:"name"`
	Status string `json:"status"`
	Groups []struct {
		ID   string `json:"groupid"`
		Name string `json:"name"`
	} `json:"hostgroups"`
	Tags          []tag           `json:"tags"`
	InheritedTags []tag           `json:"inheritedTags"`
	Inventory     json.RawMessage `json:"inventory"`
}

func (h *hostRow) inventory() (oob, networks string) {
	var inv struct {
		OOBIP        string `json:"oob_ip"`
		HostNetworks string `json:"host_networks"`
	}
	_ = json.Unmarshal(h.Inventory, &inv) // inventory 关闭时返回空数组，忽略
	return inv.OOBIP, inv.HostNetworks
}

func (h *hostRow) inGroup(name string) bool {
	return slices.ContainsFunc(h.Groups, func(g struct {
		ID   string `json:"groupid"`
		Name string `json:"name"`
	}) bool {
		return g.Name == name
	})
}

func (h *hostRow) tag(name string) string {
	for _, list := range [][]tag{h.Tags, h.InheritedTags} {
		for _, t := range list {
			if t.Tag == name {
				return t.Value
			}
		}
	}
	return ""
}

func (h *hostRow) status() string {
	switch {
	case h.inGroup(onboard.GroupPending):
		return "pending"
	case h.Status == "1":
		return "revoked"
	default:
		return "active"
	}
}

var hostQuery = map[string]any{
	"output":              []string{"hostid", "host", "name", "status"},
	"selectHostGroups":    []string{"groupid", "name"},
	"selectTags":          []string{"tag", "value"},
	"selectInheritedTags": []string{"tag", "value"},
	"selectInventory":     []string{"oob_ip", "host_networks"},
}

func hostParams(extra map[string]any) map[string]any {
	p := map[string]any{}
	for k, v := range hostQuery {
		p[k] = v
	}
	for k, v := range extra {
		p[k] = v
	}
	return p
}

// Device 是管理页中的设备。
type Device struct {
	ID       string       `json:"id"`
	Name     string       `json:"name"`
	Status   string       `json:"status"` // pending、active、revoked
	Groups   []node.Group `json:"groups"`
	Source   string       `json:"source"`
	Gateway  string       `json:"gateway"`
	Verified bool         `json:"verified"`
	IP       string       `json:"ip"`       // 显示地址：手动优先，否则自动记录的地址
	IPManual bool         `json:"ipManual"` // 当前地址是手动填写的
}

func (s *Server) listDevices(w http.ResponseWriter, r *http.Request, c caller) {
	devices, gateways, err := s.devices(r.Context(), c)
	if err != nil {
		s.fail(w, err)
		return
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"items": devices, "gateways": gateways, "groups": c.principal.Groups})
}

func (s *Server) devices(ctx context.Context, c caller) ([]Device, []map[string]string, error) {
	var hosts []hostRow
	if err := s.Zabbix.Do(ctx, c.sess.ZabbixSession, "host.get", hostParams(nil), &hosts); err != nil {
		return nil, nil, err
	}
	devices, gateways := []Device{}, []map[string]string{}
	for _, h := range hosts {
		if h.tag("role") == "gateway" {
			gateways = append(gateways, map[string]string{"id": h.Host, "name": h.Name})
			continue
		}
		oob, manual := h.inventory()
		d := Device{ID: h.Host, Name: h.Name, Status: h.status(), Groups: []node.Group{}, Source: h.tag("source"),
			Gateway: h.tag("gateway"), Verified: h.tag("verified") == "yes", IP: cmp.Or(manual, oob), IPManual: manual != ""}
		for _, g := range h.Groups {
			if slices.Contains(s.DisplayGroups, g.Name) {
				d.Groups = append(d.Groups, node.Group{ID: g.ID, Name: g.Name})
			}
		}
		if d.Status == "pending" || len(d.Groups) > 0 {
			devices = append(devices, d)
		}
	}
	slices.SortFunc(devices, func(a, b Device) int { return strings.Compare(a.ID, b.ID) })
	return devices, gateways, nil
}

// userError 是可直接展示给管理员的失败原因。
type userError struct {
	status  int
	message string
}

func (e userError) Error() string { return e.message }

func (s *Server) fail(w http.ResponseWriter, err error) {
	status, code, message := explain(err)
	httpx.Error(w, status, code, message)
}

// explain 把失败原因转成状态码与可展示的说明。
func explain(err error) (status int, code, message string) {
	var ue userError
	var apiErr *zabbix.APIError
	switch {
	case errors.As(err, &ue):
		return ue.status, "rejected", ue.message
	case errors.Is(err, audit.ErrUnavailable):
		return http.StatusServiceUnavailable, "audit_unavailable", "审计服务异常，操作未执行"
	case errors.Is(err, assist.ErrStorage):
		slog.Error("接入状态无法保存", "error", err)
		return http.StatusServiceUnavailable, "rejected", "接入状态无法保存，操作未执行"
	case errors.Is(err, onboard.ErrNoTemplate), errors.Is(err, onboard.ErrNoGateway), errors.Is(err, onboard.ErrInvalid),
		errors.Is(err, onboard.ErrExists), errors.Is(err, assist.ErrLimit):
		return http.StatusConflict, "rejected", err.Error()
	case errors.As(err, &apiErr):
		if nameTaken(err) {
			return http.StatusConflict, "rejected", "名称已被其他设备占用"
		}
		return http.StatusForbidden, "rejected", "监控中心拒绝了该操作，请检查账号对设备分组的权限"
	default:
		return http.StatusServiceUnavailable, "source_unavailable", "监控中心暂时不可用，请稍后再试"
	}
}

func nameTaken(err error) bool {
	var apiErr *zabbix.APIError
	return errors.As(err, &apiErr) && strings.Contains(apiErr.Data, "already exists")
}

func (s *Server) perform(rec audit.Record, action func() error) (string, error) {
	return s.Audit.Perform(rec, action)
}

func (s *Server) audited(w http.ResponseWriter, rec audit.Record, action func() error) {
	id, err := s.perform(rec, action)
	if err != nil {
		s.fail(w, err)
		return
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"ok": true, "auditId": id})
}

func (s *Server) findHost(ctx context.Context, c caller, id string) (*hostRow, error) {
	missing := userError{http.StatusNotFound, "设备不存在或无权访问"}
	if !onboard.IDPattern.MatchString(id) {
		return nil, missing
	}
	var hosts []hostRow
	err := s.Zabbix.Do(ctx, c.sess.ZabbixSession, "host.get", hostParams(map[string]any{"filter": map[string]any{"host": []string{id}}}), &hosts)
	if err != nil {
		return nil, err
	}
	if len(hosts) != 1 || !c.manages(&hosts[0]) {
		return nil, missing
	}
	return &hosts[0], nil
}

// manages 判断设备是否在调用者的分组内。接入助手账号能看到全部展示分组，须按密钥再次收窄。
func (c caller) manages(h *hostRow) bool {
	if c.key == nil || h.status() == "pending" {
		return true
	}
	for _, g := range h.Groups {
		if slices.ContainsFunc(c.principal.Groups, func(x node.Group) bool { return x.ID == g.ID }) {
			return true
		}
	}
	return false
}

// regroup 用目标分组替换全部展示分组与待审核类分组，保留其余分组。
func (s *Server) regroup(c caller, h *hostRow, groupID string) ([]map[string]string, error) {
	if !slices.ContainsFunc(c.principal.Groups, func(g node.Group) bool { return g.ID == groupID }) {
		return nil, userError{http.StatusBadRequest, "请选择有权限的设备分组"}
	}
	out := []map[string]string{{"groupid": groupID}}
	for _, g := range h.Groups {
		if g.ID == groupID || g.Name == onboard.GroupPending || g.Name == onboard.GroupDiscovered || slices.Contains(s.DisplayGroups, g.Name) {
			continue
		}
		out = append(out, map[string]string{"groupid": g.ID})
	}
	return out, nil
}

type approveRequest struct {
	Name     string `json:"name"`
	GroupID  string `json:"groupId"`
	Gateway  string `json:"gateway"`
	Verified bool   `json:"verified"`
}

func (s *Server) approve(w http.ResponseWriter, r *http.Request, c caller) {
	var in approveRequest
	if err := httpx.Decode(w, r, &in); err != nil {
		httpx.Error(w, http.StatusBadRequest, "bad_request", "请求格式错误")
		return
	}
	id := r.PathValue("id")
	s.audited(w, audit.Record{Event: "device.approve", Actor: c.principal.Username, Target: clean(id, 64), Detail: clean(in.Name, 128)}, func() error {
		return s.approveDevice(r.Context(), c, id, in)
	})
}

// deviceName 校验设备别名。
func deviceName(raw string) (string, error) {
	name := clean(raw, 256)
	if name == "" || utf8.RuneCountInString(name) > 64 {
		return "", userError{http.StatusBadRequest, "设备别名应为 1 到 64 个字符"}
	}
	return name, nil
}

func (s *Server) approveDevice(ctx context.Context, c caller, id string, in approveRequest) error {
	name, err := deviceName(in.Name)
	if err != nil {
		return err
	}
	if in.Gateway != "" && !onboard.IDPattern.MatchString(in.Gateway) {
		return userError{http.StatusBadRequest, "采集网关无效"}
	}
	token := c.sess.ZabbixSession
	h, err := s.findHost(ctx, c, id)
	if err != nil {
		return err
	}
	if h.status() == "active" {
		return userError{http.StatusConflict, "设备已接入，无需重复审核"}
	}
	groups, err := s.regroup(c, h, in.GroupID)
	if err != nil {
		return err
	}
	// 先建立网关依赖再启用，避免启用瞬间产生误报。
	if err := onboard.LinkGateway(ctx, s.Zabbix, token, h.HostID, in.Gateway); err != nil {
		return err
	}
	tags := slices.DeleteFunc(slices.Clone(h.Tags), func(t tag) bool { return t.Tag == "verified" || t.Tag == "gateway" })
	if in.Verified {
		tags = append(tags, tag{"verified", "yes"})
	}
	if in.Gateway != "" {
		tags = append(tags, tag{"gateway", in.Gateway})
	}
	if err := s.Zabbix.Do(ctx, token, "host.update", map[string]any{
		"hostid": h.HostID, "name": name, "status": 0, "groups": groups, "tags": tags}, nil); err != nil {
		return err
	}
	if s.Assist != nil && s.Assist.Registry != nil {
		// 撤销时网关停用了它的密钥，重新接入须一并恢复，否则网关继续拒收。
		return s.Assist.Registry.SetEnabled(h.Host, true)
	}
	return nil
}

type editRequest struct {
	Name    string  `json:"name"`    // 留空表示不改名
	GroupID string  `json:"groupId"` // 留空表示不调整分组
	IP      *string `json:"ip"`      // nil 表示不改，"" 表示清除手动地址
}

func (s *Server) changeGroup(w http.ResponseWriter, r *http.Request, c caller) {
	var in editRequest
	if err := httpx.Decode(w, r, &in); err != nil {
		httpx.Error(w, http.StatusBadRequest, "bad_request", "请求格式错误")
		return
	}
	id := r.PathValue("id")
	s.audited(w, editRecord(c, id, in), func() error { return s.editDevice(r.Context(), c, id, in) })
}

func editRecord(c caller, id string, in editRequest) audit.Record {
	detail := clean(in.GroupID, 32)
	for _, g := range c.principal.Groups {
		if g.ID == in.GroupID {
			detail = g.Name
		}
	}
	if in.Name != "" {
		detail = strings.TrimSpace(clean(in.Name, 128) + " " + detail)
	}
	if in.IP != nil {
		detail = strings.TrimSpace(detail + " 地址=" + clean(*in.IP, 64))
	}
	return audit.Record{Event: "device.group", Actor: c.principal.Username, Target: clean(id, 64), Detail: detail}
}

// editDevice 修改别名与分组。
func (s *Server) editDevice(ctx context.Context, c caller, id string, in editRequest) error {
	if in.Name == "" && in.GroupID == "" && in.IP == nil {
		return userError{http.StatusBadRequest, "请填写新的别名、分组或地址"}
	}
	h, err := s.findHost(ctx, c, id)
	if err != nil {
		return err
	}
	if h.status() == "pending" {
		return userError{http.StatusConflict, "设备尚未审核"}
	}
	params := map[string]any{"hostid": h.HostID}
	if in.Name != "" {
		if params["name"], err = deviceName(in.Name); err != nil {
			return err
		}
	}
	if in.GroupID != "" {
		if params["groups"], err = s.regroup(c, h, in.GroupID); err != nil {
			return err
		}
	}
	if in.IP != nil {
		ip, err := manualIP(*in.IP)
		if err != nil {
			return err
		}
		params["inventory_mode"], params["inventory"] = 0, map[string]any{"host_networks": ip}
	}
	return s.Zabbix.Do(ctx, c.sess.ZabbixSession, "host.update", params, nil)
}

// revoke 停用主机：Zabbix 立即拒收其数据，面板不再展示，历史保留。
func (s *Server) revoke(w http.ResponseWriter, r *http.Request, c caller) {
	var in struct {
		Reason string `json:"reason"`
	}
	if err := httpx.Decode(w, r, &in); err != nil || clean(in.Reason, 200) == "" {
		httpx.Error(w, http.StatusBadRequest, "bad_request", "请填写撤销原因")
		return
	}
	id := r.PathValue("id")
	s.audited(w, audit.Record{Event: "device.revoke", Actor: c.principal.Username, Target: clean(id, 64), Detail: clean(in.Reason, 200)}, func() error {
		h, err := s.findHost(r.Context(), c, id)
		if err != nil {
			return err
		}
		if err := s.Zabbix.Do(r.Context(), c.sess.ZabbixSession, "host.update", map[string]any{"hostid": h.HostID, "status": 1}, nil); err != nil {
			return err
		}
		if s.Assist != nil && s.Assist.Registry != nil {
			// 中心已拒收数据，登记表清理失败不影响撤销结果。
			if err := s.Assist.Registry.SetEnabled(h.Host, false); err != nil {
				slog.Error("网关登记表清理失败", "error", err)
			}
		}
		return nil
	})
}

// Maintenance 是一个维护期。
type Maintenance struct {
	ID       string    `json:"id"`
	Reason   string    `json:"reason"`
	StartsAt time.Time `json:"startsAt"`
	EndsAt   time.Time `json:"endsAt"`
	Nodes    []string  `json:"nodes"`
}

func (s *Server) listMaintenance(w http.ResponseWriter, r *http.Request, c caller) {
	var rows []struct {
		ID          string    `json:"maintenanceid"`
		Name        string    `json:"name"`
		Description string    `json:"description"`
		Since       string    `json:"active_since"`
		Till        string    `json:"active_till"`
		Hosts       []hostRow `json:"hosts"`
	}
	err := s.Zabbix.Do(r.Context(), c.sess.ZabbixSession, "maintenance.get", map[string]any{
		"output": []string{"maintenanceid", "name", "description", "active_since", "active_till"}, "selectHosts": []string{"name"}}, &rows)
	if err != nil {
		s.fail(w, err)
		return
	}
	items := []Maintenance{}
	for _, m := range rows {
		since, _ := strconv.ParseInt(m.Since, 10, 64)
		till, _ := strconv.ParseInt(m.Till, 10, 64)
		if till <= s.Now().Unix() {
			continue
		}
		reason := m.Description
		if reason == "" {
			reason = m.Name
		}
		item := Maintenance{ID: m.ID, Reason: reason, StartsAt: time.Unix(since, 0).UTC(), EndsAt: time.Unix(till, 0).UTC(), Nodes: []string{}}
		for _, h := range m.Hosts {
			item.Nodes = append(item.Nodes, h.Name)
		}
		items = append(items, item)
	}
	slices.SortFunc(items, func(a, b Maintenance) int { return a.EndsAt.Compare(b.EndsAt) })
	httpx.JSON(w, http.StatusOK, map[string]any{"items": items})
}

func (s *Server) createMaintenance(w http.ResponseWriter, r *http.Request, c caller) {
	var in struct {
		NodeIDs     []string `json:"nodeIds"`
		DurationMin int      `json:"durationMin"`
		Reason      string   `json:"reason"`
	}
	if err := httpx.Decode(w, r, &in); err != nil || len(in.NodeIDs) == 0 || len(in.NodeIDs) > 100 || clean(in.Reason, 200) == "" {
		httpx.Error(w, http.StatusBadRequest, "bad_request", "请选择 1 到 100 台设备并填写原因")
		return
	}
	d := time.Duration(in.DurationMin) * time.Minute
	if d < 5*time.Minute || d > maxMaintenance {
		httpx.Error(w, http.StatusBadRequest, "bad_request", "维护时长应为 5 分钟到 7 天")
		return
	}
	ctx, token := r.Context(), c.sess.ZabbixSession
	s.audited(w, audit.Record{Event: "maintenance.create", Actor: c.principal.Username, Target: clean(strings.Join(in.NodeIDs, ","), 1000), Detail: clean(in.Reason, 200)}, func() error {
		var hosts []hostRow
		if err := s.Zabbix.Do(ctx, token, "host.get", map[string]any{"output": []string{"hostid", "host"}, "filter": map[string]any{"host": in.NodeIDs}}, &hosts); err != nil {
			return err
		}
		if len(hosts) != len(in.NodeIDs) {
			return userError{http.StatusNotFound, "部分设备不存在或无权访问"}
		}
		ids := make([]map[string]string, len(hosts))
		for i, h := range hosts {
			ids[i] = map[string]string{"hostid": h.HostID}
		}
		now := s.Now().Truncate(time.Minute)
		return s.Zabbix.Do(ctx, token, "maintenance.create", map[string]any{
			"name": "面板维护 " + now.UTC().Format("20060102-1504") + "-" + rand.Text()[:6], "description": clean(in.Reason, 200),
			"active_since": now.Unix(), "active_till": now.Add(d).Unix(), "maintenance_type": 0, "hosts": ids,
			"timeperiods": []map[string]any{{"timeperiod_type": 0, "start_date": now.Unix(), "period": int(d / time.Second)}},
		}, nil)
	})
}

func (s *Server) endMaintenance(w http.ResponseWriter, r *http.Request, c caller) {
	id := r.PathValue("id")
	if _, err := strconv.ParseUint(id, 10, 63); err != nil {
		notFound(w)
		return
	}
	ctx, token := r.Context(), c.sess.ZabbixSession
	s.audited(w, audit.Record{Event: "maintenance.end", Actor: c.principal.Username, Target: id}, func() error {
		var rows []struct {
			Since string `json:"active_since"`
		}
		if err := s.Zabbix.Do(ctx, token, "maintenance.get", map[string]any{"output": []string{"active_since"}, "maintenanceids": id}, &rows); err != nil {
			return err
		}
		if len(rows) != 1 {
			return userError{http.StatusNotFound, "维护期不存在"}
		}
		since, _ := strconv.ParseInt(rows[0].Since, 10, 64)
		// Zabbix 要求结束时间晚于开始时间，且按分钟生效。
		till := max(s.Now().Truncate(time.Minute).Unix(), since+60)
		return s.Zabbix.Do(ctx, token, "maintenance.update", map[string]any{"maintenanceid": id, "active_till": till}, nil)
	})
}

func (s *Server) listAudit(w http.ResponseWriter, _ *http.Request, _ caller) {
	records, err := s.Audit.Recent(2 * auditPageSize)
	if err != nil {
		httpx.Error(w, http.StatusServiceUnavailable, "audit_unavailable", "审计服务异常")
		return
	}
	if s.OperationsAudit != "" {
		// 两个服务各自维护审计链，互不影响。运维服务的记录读取失败时仍展示本服务的记录。
		more, err := audit.ReadRecent(s.OperationsAudit, 2*auditPageSize)
		if err != nil {
			slog.Error("运维服务的审计记录无法读取", "error", err)
		}
		records = append(records, more...)
		slices.SortStableFunc(records, func(a, b audit.Record) int { return b.Time.Compare(a.Time) })
	}
	type entry struct {
		Time    time.Time `json:"time"`
		AuditID string    `json:"auditId"`
		Event   string    `json:"event"`
		Actor   string    `json:"actor"`
		Target  string    `json:"target"`
		Ticket  string    `json:"ticket"`
		Result  string    `json:"result"`
		Detail  string    `json:"detail"`
	}
	items, seen := []entry{}, map[string]bool{}
	for _, rec := range records {
		// 意图与结果共用编号，只展示较新的结果。终端会话的打开、连接与结束也共用编号，分别展示。
		key := rec.AuditID + rec.Event
		if seen[key] || len(items) >= auditPageSize {
			continue
		}
		seen[key] = true
		items = append(items, entry{rec.Time, rec.AuditID, rec.Event, rec.Actor, rec.Target, rec.Ticket, rec.Result, rec.Detail})
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"items": items})
}

// manualIP 规范化管理员填写的地址：允许一到多个 IPv4/IPv6，用逗号或空格分隔。空串表示清除。
func manualIP(v string) (string, error) {
	v = strings.TrimSpace(v)
	if v == "" {
		return "", nil
	}
	fields := strings.FieldsFunc(v, func(r rune) bool { return r == ',' || r == ' ' || r == '\t' })
	if len(fields) > 8 {
		return "", userError{http.StatusBadRequest, "地址过多，最多 8 个"}
	}
	out := make([]string, 0, len(fields))
	for _, f := range fields {
		a, err := netip.ParseAddr(f)
		if err != nil {
			return "", userError{http.StatusBadRequest, "地址无效，请填写 IPv4 或 IPv6，如 203.0.113.9"}
		}
		out = append(out, a.Unmap().String())
	}
	return strings.Join(out, ", "), nil
}
