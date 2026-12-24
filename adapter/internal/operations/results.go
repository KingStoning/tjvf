package operations

import (
	"bytes"
	"encoding/csv"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/KingStoning/tjvf/adapter/internal/httpx"
)

// resultView 是单台设备的结果。字段名称是对外约定，页面、导出与 MCP 共用。
type resultView struct {
	TaskID          string     `json:"task_id"`
	DeviceID        string     `json:"device_id"`
	DeviceName      string     `json:"device_name"`
	Operation       string     `json:"operation"`
	Status          Status     `json:"status"`
	PreviousVersion *string    `json:"previous_version"`
	TargetVersion   *string    `json:"target_version"`
	ObservedVersion *string    `json:"observed_version"`
	StartedAt       *time.Time `json:"started_at"`
	FinishedAt      *time.Time `json:"finished_at"`
	DurationMS      *int64     `json:"duration_ms"`
	ErrorCode       *string    `json:"error_code"`
	ErrorMessage    *string    `json:"error_message"`
	AuditID         *string    `json:"audit_id"`
	Stdout          *string    `json:"stdout"`
	Stderr          *string    `json:"stderr"`
	ExitCode        *int       `json:"exit_code"`
	Wave            int        `json:"wave"`
	Reasons         []reason   `json:"reasons"`
	Result          any        `json:"result"`
	RolledBackAt    *time.Time `json:"rolled_back_at"`
}

func filled(v string) *string {
	if v == "" {
		return nil
	}
	return &v
}

func (i *Item) view(t *Task) resultView {
	out := resultView{TaskID: t.ID, DeviceID: i.DeviceID, DeviceName: i.DeviceName, Operation: t.Operation, Status: i.Status,
		PreviousVersion: i.PreviousVersion, ObservedVersion: i.ObservedVersion, StartedAt: i.StartedAt, FinishedAt: i.FinishedAt,
		ErrorCode: filled(i.ErrorCode), ErrorMessage: filled(i.ErrorMessage), AuditID: filled(i.AuditID), Stdout: i.Stdout, Stderr: i.Stderr, ExitCode: i.ExitCode,
		Wave: i.Wave, Reasons: i.Reasons, Result: i.Result, RolledBackAt: i.RolledBackAt}
	if t.Release != nil {
		out.TargetVersion = &t.Release.Version
	}
	if out.Reasons == nil {
		out.Reasons = []reason{}
	}
	if i.StartedAt != nil && i.FinishedAt != nil {
		ms := max(0, i.FinishedAt.Sub(*i.StartedAt).Milliseconds())
		out.DurationMS = &ms
	}
	return out
}

// visible 返回任务中调用者有权查看的设备。已撤销的设备只有发起人能继续看到结果。
func (t *Task) visible(v *view) []Item {
	mine := t.CreatedBy == v.Username && t.KeyID == v.KeyID
	return slices.DeleteFunc(slices.Clone(t.Items), func(i Item) bool {
		if _, ok := v.host(i.DeviceID); ok {
			return false
		}
		_, exists := v.snap.ByID[i.DeviceID]
		return exists || !mine
	})
}

// summary 是任务列表中的一行。数量只统计有权查看的设备，受理不计为成功。
func (t *Task) summary(v *view) map[string]any {
	items := t.visible(v)
	waves := 0
	for _, i := range items {
		waves = max(waves, i.Wave)
	}
	out := map[string]any{"id": t.ID, "kind": t.Kind, "operation": t.Operation, "title": t.Title, "reason": t.Reason, "createdBy": t.CreatedBy, "createdAt": t.CreatedAt,
		"startsAt": t.StartsAt, "endsAt": t.EndsAt, "digest": t.Digest, "paused": t.Paused, "approvals": t.Approvals, "waves": waves,
		"total": len(items), "summary": count(items), "active": slices.ContainsFunc(items, func(i Item) bool { return !i.Status.final() }),
		"mine": t.CreatedBy == v.Username && t.KeyID == v.KeyID, "targetVersion": nil, "component": nil}
	if t.Release != nil {
		out["targetVersion"], out["component"] = t.Release.Version, t.Release.Component
	}
	return out
}

// detail 是任务及其逐台结果。筛选只影响 items，数量始终覆盖全部设备。
func (t *Task) detail(v *view, status Status, offset, limit int) map[string]any {
	out := t.summary(v)
	rows := []resultView{}
	matched := 0
	for _, i := range t.visible(v) {
		if status != "" && i.Status != status {
			continue
		}
		if matched >= offset && len(rows) < limit {
			rows = append(rows, i.view(t))
		}
		matched++
	}
	out["items"], out["matched"], out["offset"] = rows, matched, offset
	out["nextOffset"] = nil
	if offset+len(rows) < matched {
		out["nextOffset"] = offset + len(rows)
	}
	return out
}

func paging(r *http.Request, limit int) (status Status, offset, n int, err error) {
	q := r.URL.Query()
	n = limit
	number := func(name string, into *int, lo, hi int) {
		if raw := q.Get(name); raw != "" {
			v, e := strconv.Atoi(raw)
			if e != nil || v < lo || v > hi {
				err = badRequest(name + " 无效")
				return
			}
			*into = v
		}
	}
	number("offset", &offset, 0, 1_000_000)
	number("limit", &n, 1, maxDevices)
	if status = Status(q.Get("status")); status != "" && !slices.Contains(Statuses, status) {
		err = badRequest("status 不受支持")
	}
	return status, offset, n, err
}

func (s *Server) listTasks(w http.ResponseWriter, r *http.Request, v *view) {
	status, offset, limit, err := paging(r, 20)
	if err != nil {
		fail(w, err)
		return
	}
	kind := r.URL.Query().Get("kind")
	items, matched := []map[string]any{}, 0
	for _, t := range s.Store.Tasks() {
		seen := t.visible(v)
		if len(seen) == 0 || kind != "" && t.Kind != kind || status != "" && !slices.ContainsFunc(seen, func(i Item) bool { return i.Status == status }) {
			continue
		}
		if matched >= offset && len(items) < limit {
			items = append(items, t.summary(v))
		}
		matched++
	}
	out := map[string]any{"items": items, "matched": matched, "nextOffset": nil}
	if offset+len(items) < matched {
		out["nextOffset"] = offset + len(items)
	}
	httpx.JSON(w, http.StatusOK, out)
}

func (s *Server) getTask(w http.ResponseWriter, r *http.Request, v *view) {
	status, offset, limit, err := paging(r, maxDevices)
	if err != nil {
		fail(w, err)
		return
	}
	t := s.Store.Task(r.PathValue("id"))
	if t == nil || len(t.visible(v)) == 0 {
		httpx.Error(w, http.StatusNotFound, "not_found", "任务不存在或无权访问")
		return
	}
	httpx.JSON(w, http.StatusOK, t.detail(v, status, offset, limit))
}

var statusText = map[Status]string{StatusPending: "待预检", StatusNeedMigration: "需首次迁移", StatusBlocked: "阻塞", StatusAwaiting: "待审批", StatusApproved: "已批准",
	StatusAccepted: "已受理", StatusRunning: "执行中", StatusVerifying: "待核验", StatusSucceeded: "成功", StatusFailed: "失败", StatusCanceled: "已取消", StatusRolledBack: "已回退"}

// exportTask 导出脱敏报告。覆盖全部有权查看的设备，可按状态筛选。
func (s *Server) exportTask(w http.ResponseWriter, r *http.Request, v *view) {
	status, _, _, err := paging(r, maxDevices)
	if err != nil {
		fail(w, err)
		return
	}
	t := s.Store.Task(r.PathValue("id"))
	if t == nil || len(t.visible(v)) == 0 {
		httpx.Error(w, http.StatusNotFound, "not_found", "任务不存在或无权访问")
		return
	}
	rows := [][]string{{"task_id", "device_id", "device_name", "operation", "status", "状态", "previous_version", "target_version", "observed_version",
		"started_at", "finished_at", "duration_ms", "error_code", "error_message", "audit_id"}}
	text := func(v *string) string {
		if v == nil {
			return ""
		}
		return *v
	}
	at := func(v *time.Time) string {
		if v == nil {
			return ""
		}
		return v.UTC().Format(time.RFC3339)
	}
	for _, i := range t.visible(v) {
		if status != "" && i.Status != status {
			continue
		}
		x := i.view(t)
		ms := ""
		if x.DurationMS != nil {
			ms = strconv.FormatInt(*x.DurationMS, 10)
		}
		rows = append(rows, []string{x.TaskID, x.DeviceID, x.DeviceName, x.Operation, string(x.Status), statusText[x.Status], text(x.PreviousVersion), text(x.TargetVersion),
			text(x.ObservedVersion), at(x.StartedAt), at(x.FinishedAt), ms, text(x.ErrorCode), text(x.ErrorMessage), text(x.AuditID)})
	}
	download(w, t.ID, rows)
}

var updateText = map[string]string{UpdateReady: "可申请升级", UpdateNeedMigration: "需首次迁移", UpdateBlocked: "暂缓", UpdateNotApplicable: "不适用", UpdateUnknown: "无法判断"}

// exportReadiness 导出全部设备的升级条件，作为首次迁移与现场核对的清单。
func (s *Server) exportReadiness(w http.ResponseWriter, r *http.Request, v *view) {
	c, rows := s.catalog(r.Context(), v), [][]string{{"device_id", "device_name", "groups", "status", "状态", "probe", "version", "platform", "原因", "task_id"}}
	for _, h := range v.visible() {
		d := v.device(h, c)
		var groups, reasons []string
		for _, g := range d.Groups {
			groups = append(groups, g.Name)
		}
		for _, x := range d.Update.Reasons {
			reasons = append(reasons, x.Message)
		}
		version := d.Update.Version
		if version == nil {
			version = d.Probe.Version
		}
		if version == nil {
			version = filled("未知")
		}
		rows = append(rows, []string{d.ID, d.Name, strings.Join(groups, "、"), d.Update.State, updateText[d.Update.State], d.Probe.Type, *version, d.Probe.Platform, strings.Join(reasons, "；"), d.Update.Task})
	}
	download(w, "upgrade-readiness", rows)
}

func download(w http.ResponseWriter, name string, rows [][]string) {
	var out bytes.Buffer
	out.WriteString("\ufeff") // 让表格软件按 UTF-8 打开
	c := csv.NewWriter(&out)
	for _, row := range rows {
		for i := range row {
			row[i] = cell(row[i])
		}
		_ = c.Write(row)
	}
	c.Flush()
	h := w.Header()
	h.Set("Content-Type", "text/csv; charset=utf-8")
	h.Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s.csv"`, name))
	h.Set("Cache-Control", "no-store")
	h.Set("X-Content-Type-Options", "nosniff")
	_, _ = w.Write(out.Bytes())
}

// cell 防止内容被表格软件当作公式执行。
func cell(v string) string {
	if v != "" && strings.ContainsRune("=+-@\t\r", rune(v[0])) {
		return "'" + v
	}
	return v
}
