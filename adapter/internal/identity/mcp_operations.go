package identity

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"time"

	"github.com/KingStoning/tjvf/adapter/internal/onboard"
)

// 诊断、升级与审计工具由运维服务提供。这里只整理参数与结果，并携带同一密钥转发，
// 权限、分组范围、预检与审计都由运维服务核验。

const maxOperationDevices = 100

// extraTimeout 限制读取附带状态的时间，运维服务没有响应时不拖慢监控工具。
var extraTimeout = 3 * time.Second

var taskPattern = regexp.MustCompile(`^t[0-9]{8}-[0-9a-f]{8}$`)

var taskStatuses = []string{"pending_check", "needs_migration", "blocked", "awaiting_approval", "approved", "accepted", "running", "verifying", "succeeded", "failed", "canceled", "rolled_back"}

var (
	confirm   = text("预览返回的 confirm，原样带回。只在用户同意后填写")
	requestID = text("自定义的请求编号，重试时使用相同的值可避免重复提交")
)

func deviceIDs(limit int, description string) obj {
	return obj{"type": "array", "description": description, "minItems": 1, "maxItems": limit, "items": obj{"type": "string"}}
}

func (s *Server) operations(r *http.Request, method, path string, in, out any) error {
	if s.Assist.OperationsURL == "" {
		return userError{http.StatusServiceUnavailable, "没有启用运维服务"}
	}
	return s.forward(r, method, s.Assist.OperationsURL+"/api/v1/operations"+path, in, out, userError{http.StatusServiceUnavailable, "运维服务暂时不可用，监控不受影响"})
}

type stateReason struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

// capability 是一台设备的终端与升级条件。
type capability struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	State string `json:"state"`
	Probe struct {
		Type     string  `json:"type"`
		Version  *string `json:"version"`
		Platform string  `json:"platform"`
	} `json:"probe"`
	Terminal struct {
		State   string `json:"state"`
		Service string `json:"service"`
	} `json:"terminal"`
	Update struct {
		State   string        `json:"state"`
		Reasons []stateReason `json:"reasons"`
		Version *string       `json:"version"`
		Task    string        `json:"task"`
	} `json:"update"`
	Groups []struct {
		Name string `json:"name"`
	} `json:"groups"`
}

// states 返回终端与升级状态。没有取得时为 unknown。
func (c *capability) states() (terminal, upgrade string) {
	if c == nil {
		return "unknown", "unknown"
	}
	return c.Terminal.State, c.Update.State
}

// capabilities 读取全部设备的终端与升级条件。运维服务不可用时返回空，监控工具照常使用。
func (s *Server) capabilities(r *http.Request) map[string]*capability {
	ctx, cancel := context.WithTimeout(r.Context(), extraTimeout)
	defer cancel()
	var page struct {
		Items []*capability `json:"items"`
	}
	out := map[string]*capability{}
	if err := s.operations(r.WithContext(ctx), http.MethodGet, "/devices", nil, &page); err == nil {
		for _, c := range page.Items {
			out[c.ID] = c
		}
	}
	return out
}

func (s *Server) toolDeviceStatus(r *http.Request, _ caller, args json.RawMessage) (obj, error) {
	var in struct {
		DeviceID string `json:"deviceId"`
	}
	if err := decodeArgs(args, &in); err != nil {
		return nil, err
	}
	if !onboard.IDPattern.MatchString(in.DeviceID) {
		return nil, userError{http.StatusBadRequest, "设备编号无效"}
	}
	var n nodeView
	if err := s.adapterGet(r, "/api/v1/nodes/"+in.DeviceID, &n); err != nil {
		return nil, err
	}
	out := n.summary()
	n.details(out)
	ctx, cancel := context.WithTimeout(r.Context(), extraTimeout)
	defer cancel()
	var page struct {
		Device capability `json:"device"`
	}
	if err := s.operations(r.WithContext(ctx), http.MethodGet, "/devices/"+in.DeviceID, nil, &page); err != nil {
		_, _, message := explain(err)
		out["terminal"], out["upgrade"] = obj{"state": "unknown"}, obj{"state": "unknown", "reasons": []obj{{"code": "service_unavailable", "message": message}}}
		return out, nil
	}
	d := page.Device
	out["platform"] = d.Probe.Platform
	out["terminal"] = obj{"state": d.Terminal.State, "service": d.Terminal.Service}
	out["upgrade"] = obj{"state": d.Update.State, "reasons": d.Update.Reasons, "confirmedVersion": d.Update.Version, "taskId": d.Update.Task}
	return out, nil
}

// readiness 是升级条件的一行。
type readiness struct {
	DeviceID   string        `json:"device_id"`
	DeviceName string        `json:"device_name"`
	Status     string        `json:"status"`
	Version    *string       `json:"current_version"`
	Reasons    []stateReason `json:"reasons"`
}

func (s *Server) toolReadiness(r *http.Request, _ caller, args json.RawMessage) (obj, error) {
	var in struct {
		ReleaseID string   `json:"releaseId"`
		DeviceIDs []string `json:"deviceIds"`
		Group     string   `json:"group"`
		Status    string   `json:"status"`
		Offset    int      `json:"offset"`
		Limit     int      `json:"limit"`
	}
	if err := decodeArgs(args, &in); err != nil {
		return nil, err
	}
	if in.Limit == 0 {
		in.Limit = 20
	}
	if in.Offset < 0 || in.Limit < 1 || in.Limit > maxOperationDevices || len(in.DeviceIDs) > maxOperationDevices {
		return nil, userError{http.StatusBadRequest, "分页或设备数量无效"}
	}
	var page struct {
		Items []*capability `json:"items"`
	}
	if err := s.operations(r, http.MethodGet, "/devices", nil, &page); err != nil {
		return nil, err
	}
	var catalogue struct {
		Items []struct {
			ID        string `json:"id"`
			Component string `json:"component"`
			Version   string `json:"version"`
			Note      string `json:"note"`
			Issue     string `json:"issue"`
		} `json:"items"`
	}
	if err := s.operations(r, http.MethodGet, "/releases", nil, &catalogue); err != nil {
		return nil, err
	}
	rows, ids := []readiness{}, []string{}
	for _, d := range page.Items {
		if len(in.DeviceIDs) > 0 && !slices.Contains(in.DeviceIDs, d.ID) || in.Group != "" && (len(d.Groups) == 0 || d.Groups[0].Name != in.Group) {
			continue
		}
		version := d.Update.Version
		if version == nil {
			version = d.Probe.Version
		}
		rows, ids = append(rows, readiness{d.ID, d.Name, d.Update.State, version, d.Update.Reasons}), append(ids, d.ID)
	}
	if missing := len(slices.Compact(slices.Sorted(slices.Values(in.DeviceIDs)))); missing > len(rows) && in.Group == "" {
		return nil, userError{http.StatusNotFound, "部分设备不存在或无权访问"}
	}
	if in.ReleaseID != "" {
		rows = rows[:0]
		for part := range slices.Chunk(ids, maxOperationDevices) {
			var p preview
			if err := s.operations(r, http.MethodPost, "/preflight", obj{"releaseId": in.ReleaseID, "deviceIds": part}, &p); err != nil {
				return nil, err
			}
			for _, x := range p.Items {
				status := map[string]string{"awaiting_approval": "ready", "pending_check": "unknown"}[x.Status]
				if status == "" {
					status = x.Status
				}
				rows = append(rows, readiness{x.DeviceID, x.DeviceName, status, x.PreviousVersion, x.Reasons})
			}
		}
	}
	summary, listed, matched := map[string]int{}, []readiness{}, 0
	for _, x := range rows {
		summary[x.Status]++
		if in.Status != "" && x.Status != in.Status {
			continue
		}
		if matched >= in.Offset && len(listed) < in.Limit {
			listed = append(listed, x)
		}
		matched++
	}
	releases := []obj{}
	for _, x := range catalogue.Items {
		releases = append(releases, obj{"releaseId": x.ID, "component": x.Component, "version": x.Version, "note": x.Note, "usable": x.Issue == "", "issue": x.Issue})
	}
	return obj{"total": len(rows), "summary": summary, "devices": listed, "matched": matched, "nextOffset": following(in.Offset, len(listed), matched), "releases": releases}, nil
}

// following 是下一页的起点，没有时为 null。
func following(offset, shown, matched int) any {
	if next := offset + shown; shown > 0 && next < matched {
		return next
	}
	return nil
}

func (s *Server) toolOperations(r *http.Request, _ caller, args json.RawMessage) (obj, error) {
	if err := decodeArgs(args, &struct{}{}); err != nil {
		return nil, err
	}
	var page struct {
		Items []obj `json:"items"`
	}
	err := s.operations(r, http.MethodGet, "/diagnostics", nil, &page)
	return obj{"operations": page.Items}, err
}

func (s *Server) toolDiagnose(r *http.Request, _ caller, args json.RawMessage) (obj, error) {
	var in struct {
		Operation string `json:"operation"`
		DeviceID  string `json:"deviceId"`
		RequestID string `json:"requestId"`
	}
	if err := decodeArgs(args, &in); err != nil {
		return nil, err
	}
	return s.submitDiagnostic(r, obj{"operation": in.Operation, "deviceIds": []string{in.DeviceID}, "requestId": in.RequestID})
}

func (s *Server) toolDiagnoseBatch(r *http.Request, _ caller, args json.RawMessage) (obj, error) {
	var in struct {
		Operation string   `json:"operation"`
		DeviceIDs []string `json:"deviceIds"`
		Confirm   string   `json:"confirm"`
		RequestID string   `json:"requestId"`
	}
	if err := decodeArgs(args, &in); err != nil {
		return nil, err
	}
	body := obj{"operation": in.Operation, "deviceIds": in.DeviceIDs}
	if in.Confirm == "" {
		body["preview"] = true
		var seen obj
		if err := s.operations(r, http.MethodPost, "/diagnostics", body, &seen); err != nil {
			return nil, err
		}
		return obj{"submitted": false, "operation": seen["operation"], "title": seen["title"], "impact": seen["effect"], "count": seen["count"], "devices": seen["items"],
			"confirm": seen["digest"], "next": "把清单给用户确认，同意后带上 confirm 再次调用"}, nil
	}
	body["digest"], body["requestId"] = in.Confirm, in.RequestID
	return s.submitDiagnostic(r, body)
}

func (s *Server) submitDiagnostic(r *http.Request, body obj) (obj, error) {
	var t task
	if err := s.operations(r, http.MethodPost, "/diagnostics", body, &t); err != nil {
		return nil, err
	}
	out := t.progress()
	out["submitted"], out["repeated"], out["results"] = true, t.Repeated, t.Items
	return out, nil
}

// preview 是升级预检的结果。
type preview struct {
	Release struct {
		ID        string `json:"id"`
		Component string `json:"component"`
		Version   string `json:"version"`
	} `json:"release"`
	plan
	Count   int            `json:"count"`
	Summary map[string]int `json:"summary"`
	Items   []struct {
		DeviceID        string        `json:"device_id"`
		DeviceName      string        `json:"device_name"`
		Status          string        `json:"status"`
		PreviousVersion *string       `json:"previous_version"`
		Wave            int           `json:"wave"`
		Reasons         []stateReason `json:"reasons"`
	} `json:"items"`
}

// plan 是预检确定下来的时间与摘要，编码为 confirm 交给调用方原样带回。
type plan struct {
	StartsAt  time.Time `json:"startsAt"`
	EndsAt    time.Time `json:"endsAt"`
	BatchSize int       `json:"batchSize"`
	Digest    string    `json:"digest"`
}

func (s *Server) toolUpgrade(r *http.Request, _ caller, args json.RawMessage) (obj, error) {
	var in struct {
		ReleaseID string   `json:"releaseId"`
		DeviceIDs []string `json:"deviceIds"`
		Reason    string   `json:"reason"`
		StartsAt  string   `json:"startsAt"`
		Hours     int      `json:"hours"`
		BatchSize int      `json:"batchSize"`
		Confirm   string   `json:"confirm"`
		RequestID string   `json:"requestId"`
	}
	if err := decodeArgs(args, &in); err != nil {
		return nil, err
	}
	body := obj{"releaseId": in.ReleaseID, "deviceIds": in.DeviceIDs}
	if in.Confirm != "" {
		var p plan
		raw, err := base64.RawURLEncoding.DecodeString(in.Confirm)
		if err != nil || json.Unmarshal(raw, &p) != nil {
			return nil, userError{http.StatusBadRequest, "confirm 无效，请重新预检"}
		}
		if in.StartsAt != "" || in.Hours != 0 || in.BatchSize != 0 {
			return nil, userError{http.StatusBadRequest, "提交时不要再传 startsAt、hours 与 batchSize，需要修改时请重新预检"}
		}
		body["startsAt"], body["endsAt"], body["batchSize"], body["digest"], body["reason"], body["requestId"] = p.StartsAt, p.EndsAt, p.BatchSize, p.Digest, in.Reason, in.RequestID
		var t task
		if err := s.operations(r, http.MethodPost, "/upgrades", body, &t); err != nil {
			return nil, err
		}
		out := t.progress()
		out["submitted"], out["repeated"], out["next"] = true, t.Repeated, "申请已提交，尚未执行。请管理员在面板的“管理 › 版本”中审批"
		return out, nil
	}
	start := s.Now()
	if in.StartsAt != "" {
		at, err := time.Parse(time.RFC3339, in.StartsAt)
		if err != nil {
			return nil, userError{http.StatusBadRequest, "startsAt 应为 RFC 3339 格式，并带有时区"}
		}
		start = at
	}
	if in.Hours == 0 {
		in.Hours = 2
	}
	body["startsAt"], body["endsAt"], body["batchSize"] = start, start.Add(time.Duration(in.Hours)*time.Hour), in.BatchSize
	var p preview
	if err := s.operations(r, http.MethodPost, "/preflight", body, &p); err != nil {
		return nil, err
	}
	devices := []obj{}
	for _, x := range p.Items {
		devices = append(devices, obj{"device_id": x.DeviceID, "device_name": x.DeviceName, "status": x.Status, "previous_version": x.PreviousVersion, "wave": x.Wave, "reasons": x.Reasons})
	}
	out := obj{"submitted": false, "release": p.Release, "startsAt": p.StartsAt, "endsAt": p.EndsAt, "batchSize": p.BatchSize, "count": p.Count, "summary": p.Summary, "devices": devices,
		"impact": "审批通过后，由更新服务在维护窗口内替换设备上的采集程序，期间可能短暂中断上报。其他状态的设备不会执行"}
	if p.Summary["awaiting_approval"]+p.Summary["pending_check"] == 0 {
		out["next"] = "没有可以升级的设备，请向用户说明原因，不要提交"
		return out, nil
	}
	raw, err := json.Marshal(p.plan)
	if err != nil {
		return nil, err
	}
	out["confirm"], out["next"] = base64.RawURLEncoding.EncodeToString(raw), "把清单、数量、版本与影响给用户确认，同意后带上 confirm 与 reason 再次调用"
	return out, nil
}

// task 是运维服务返回的任务。
type task struct {
	ID            string           `json:"id"`
	Kind          string           `json:"kind"`
	Operation     string           `json:"operation"`
	Title         string           `json:"title"`
	TargetVersion *string          `json:"targetVersion"`
	CreatedBy     string           `json:"createdBy"`
	CreatedAt     time.Time        `json:"createdAt"`
	StartsAt      time.Time        `json:"startsAt"`
	EndsAt        time.Time        `json:"endsAt"`
	Paused        *obj             `json:"paused"`
	Total         int              `json:"total"`
	Summary       map[string]int   `json:"summary"`
	Active        bool             `json:"active"`
	Mine          bool             `json:"mine"`
	Items         []map[string]any `json:"items"`
	Matched       int              `json:"matched"`
	Next          *int             `json:"nextOffset"`
	Repeated      bool             `json:"repeated"`
}

func (t *task) progress() obj {
	return obj{"task_id": t.ID, "kind": t.Kind, "operation": t.Operation, "title": t.Title, "target_version": t.TargetVersion, "requested_by": t.CreatedBy, "requested_by_me": t.Mine,
		"created_at": t.CreatedAt, "starts_at": t.StartsAt, "expires_at": t.EndsAt, "finished": !t.Active, "paused": t.Paused, "total": t.Total, "summary": t.Summary}
}

// task 读取一项任务。
func (s *Server) task(r *http.Request, id, query string) (*task, error) {
	if !taskPattern.MatchString(id) {
		return nil, userError{http.StatusBadRequest, "任务编号无效"}
	}
	var t task
	err := s.operations(r, http.MethodGet, "/tasks/"+id+"?"+query, nil, &t)
	return &t, err
}

// pageQuery 整理分页参数。
func pageQuery(status string, offset, limit int) string {
	if limit == 0 {
		limit = 20
	}
	return url.Values{"status": {status}, "offset": {strconv.Itoa(offset)}, "limit": {strconv.Itoa(limit)}}.Encode()
}

func (s *Server) toolTaskStatus(r *http.Request, _ caller, args json.RawMessage) (obj, error) {
	var in struct {
		TaskID string `json:"taskId"`
		Status string `json:"status"`
		Offset int    `json:"offset"`
		Limit  int    `json:"limit"`
	}
	if err := decodeArgs(args, &in); err != nil {
		return nil, err
	}
	if in.TaskID != "" {
		t, err := s.task(r, in.TaskID, "limit=1")
		if err != nil {
			return nil, err
		}
		return t.progress(), nil
	}
	var page struct {
		Items   []task `json:"items"`
		Matched int    `json:"matched"`
		Next    *int   `json:"nextOffset"`
	}
	if err := s.operations(r, http.MethodGet, "/tasks?"+pageQuery(in.Status, in.Offset, in.Limit), nil, &page); err != nil {
		return nil, err
	}
	tasks := []obj{}
	for _, t := range page.Items {
		tasks = append(tasks, t.progress())
	}
	return obj{"tasks": tasks, "matched": page.Matched, "nextOffset": page.Next}, nil
}

func (s *Server) toolTaskResult(r *http.Request, _ caller, args json.RawMessage) (obj, error) {
	var in struct {
		TaskID string `json:"taskId"`
		Status string `json:"status"`
		Offset int    `json:"offset"`
		Limit  int    `json:"limit"`
	}
	if err := decodeArgs(args, &in); err != nil {
		return nil, err
	}
	t, err := s.task(r, in.TaskID, pageQuery(in.Status, in.Offset, in.Limit))
	if err != nil {
		return nil, err
	}
	out := t.progress()
	out["matched"], out["nextOffset"], out["results"] = t.Matched, t.Next, t.Items
	return out, nil
}

func (s *Server) toolCancelTask(r *http.Request, _ caller, args json.RawMessage) (obj, error) {
	var in struct {
		TaskID string `json:"taskId"`
	}
	if err := decodeArgs(args, &in); err != nil {
		return nil, err
	}
	if !taskPattern.MatchString(in.TaskID) {
		return nil, userError{http.StatusBadRequest, "任务编号无效"}
	}
	var out obj
	err := s.operations(r, http.MethodPost, "/tasks/"+in.TaskID+"/cancel", obj{}, &out)
	return out, err
}

func (s *Server) toolAuditLogs(r *http.Request, _ caller, args json.RawMessage) (obj, error) {
	var in struct {
		Offset int `json:"offset"`
		Limit  int `json:"limit"`
	}
	if err := decodeArgs(args, &in); err != nil {
		return nil, err
	}
	var out obj
	err := s.operations(r, http.MethodGet, "/audit?"+pageQuery("", in.Offset, in.Limit), nil, &out)
	return out, err
}
