package operations

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/KingStoning/tjvf/adapter/internal/audit"
	"github.com/KingStoning/tjvf/adapter/internal/config"
	"github.com/KingStoning/tjvf/adapter/internal/httpx"
	"github.com/KingStoning/tjvf/adapter/internal/node"
	"github.com/KingStoning/tjvf/adapter/internal/updater"
)

const (
	updaterSecret  = "updater" // 凭据文件名
	updaterTimeout = 8 * time.Second
	fleetFor       = 30 * time.Second

	defaultWindow = 2 * time.Hour
	minWindow     = 10 * time.Minute
	maxWindow     = 24 * time.Hour
	maxAhead      = 7 * 24 * time.Hour
	defaultBatch  = 5
	maxBatch      = 20

	pollEvery     = 10 * time.Second // 执行中任务的查询间隔
	slowPollEvery = 5 * time.Minute  // 长时间待核验时的间隔
	settleFor     = 5 * time.Minute  // 安装完成后等待更新服务刷新版本的时间
	verifyFor     = 30 * time.Minute // 超过后标明核验超时，但仍不视为成功
	giveUpAfter   = 7 * 24 * time.Hour
	maxAttempts   = 3
	needSamples   = 2 // 升级后须看到的连续正常采样周期数
)

var errUpdatesOff = errors.New("升级功能未开启")

// service 缓存更新服务的连接与最近一次查询的结果。
type service struct {
	mu       sync.Mutex
	key      string
	client   *updater.Client
	at       time.Time
	info     *updater.Info
	devices  map[string]*updater.Device
	releases map[string]*updater.Release
	err      error
}

// updater 返回客户端。功能关闭后仍可用来核对已经提交的任务。
func (s *Server) updater(cfg *Config, cfgErr error) (*updater.Client, error) {
	if cfgErr != nil {
		return nil, cfgErr
	}
	if cfg.Updates.API == "" {
		return nil, errUpdatesOff
	}
	token, err := config.ReadSecret(filepath.Join(s.CredentialsDir, updaterSecret))
	if err != nil {
		return nil, fmt.Errorf("缺少更新服务凭据，请写入 secrets/operations/%s", updaterSecret)
	}
	var ca []byte
	if cfg.Updates.CA != "" {
		if ca, err = os.ReadFile(filepath.Join(s.ConfigDir, cfg.Updates.CA)); err != nil {
			return nil, fmt.Errorf("无法读取 CA 证书 %s", cfg.Updates.CA)
		}
	}
	u := &s.upd
	u.mu.Lock()
	defer u.mu.Unlock()
	if key := cfg.Updates.API + "\n" + token + "\n" + string(ca); key != u.key {
		client, err := updater.New(cfg.Updates.API, token, ca, updaterTimeout)
		if err != nil {
			return nil, err
		}
		u.key, u.client, u.at = key, client, time.Time{}
	}
	return u.client, nil
}

// fleet 返回更新服务的设备与版本快照。fresh 为真时立即重新读取。
func (s *Server) fleet(ctx context.Context, cfg *Config, cfgErr error, fresh bool) *fleet {
	f := &fleet{enabled: cfgErr == nil && cfg.Updates.Enabled}
	if !f.enabled {
		return f
	}
	client, err := s.updater(cfg, cfgErr)
	if err != nil {
		f.err = err
		return f
	}
	u := &s.upd
	u.mu.Lock()
	f.devices, f.releases, f.info, f.err = u.devices, u.releases, u.info, u.err
	recent := s.Now().Sub(u.at) < fleetFor
	u.mu.Unlock()
	if recent && !fresh {
		return f
	}
	f.info, f.err = client.Info(ctx)
	if f.err == nil {
		f.devices, f.err = client.Devices(ctx)
	}
	if f.err == nil {
		f.releases, f.err = client.Releases(ctx)
	}
	if f.err != nil {
		slog.Warn("更新服务不可用", "error", f.err)
		f.info, f.devices, f.releases = nil, nil, nil
	}
	u.mu.Lock()
	if u.client == client {
		u.info, u.devices, u.releases, u.err, u.at = f.info, f.devices, f.releases, f.err, s.Now()
	}
	u.mu.Unlock()
	return f
}

// plan 是一次升级申请的内容。
type plan struct {
	ReleaseID string    `json:"releaseId"`
	DeviceIDs []string  `json:"deviceIds"`
	StartsAt  time.Time `json:"startsAt"`
	EndsAt    time.Time `json:"endsAt"`
	BatchSize int       `json:"batchSize"`
	Reason    string    `json:"reason"`
	RequestID string    `json:"requestId"`
	Digest    string    `json:"digest"` // 预检返回的摘要，提交时须原样带回
}

// digest 概括设备集合、版本与时间窗。提交的内容与预检看到的不同就不会受理。
func (p *plan) digest(rel *Release) string {
	ids := slices.Clone(p.DeviceIDs)
	slices.Sort(ids)
	raw, _ := json.Marshal([]any{rel.ID, rel.Version, rel.SHA256, p.StartsAt.Unix(), p.EndsAt.Unix(), p.BatchSize, ids})
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

func badRequest(message string) error {
	return userError{http.StatusBadRequest, "bad_request", message}
}

// prepare 核对申请的内容，补上默认值，返回所选版本与设备。
func (v *view) prepare(p *plan, releases []Release) (*Release, []*node.Host, error) {
	i := slices.IndexFunc(releases, func(r Release) bool { return r.ID == p.ReleaseID })
	if i < 0 {
		return nil, nil, badRequest("请选择已批准的版本")
	}
	hosts, err := v.pick(p.DeviceIDs)
	if err != nil {
		return nil, nil, err
	}
	if p.BatchSize == 0 {
		p.BatchSize = defaultBatch
	}
	if p.StartsAt.IsZero() {
		p.StartsAt = v.now
	}
	if p.EndsAt.IsZero() {
		p.EndsAt = p.StartsAt.Add(defaultWindow)
	}
	p.StartsAt, p.EndsAt = p.StartsAt.UTC().Truncate(time.Second), p.EndsAt.UTC().Truncate(time.Second)
	length := p.EndsAt.Sub(p.StartsAt)
	switch {
	case p.BatchSize < 1 || p.BatchSize > maxBatch:
		return nil, nil, badRequest(fmt.Sprintf("每批应为 1 到 %d 台", maxBatch))
	case length < minWindow || length > maxWindow:
		return nil, nil, badRequest("维护窗口应为 10 分钟到 24 小时")
	case !p.EndsAt.After(v.now) || p.EndsAt.After(v.now.Add(maxAhead)):
		return nil, nil, badRequest("维护窗口应在 7 天以内，且尚未结束")
	}
	return &releases[i], hosts, nil
}

// pick 取出指定的设备。有任何一台不可见时整体拒绝，不说明是哪一台。
func (v *view) pick(ids []string) ([]*node.Host, error) {
	if len(ids) == 0 || len(ids) > maxDevices {
		return nil, badRequest(fmt.Sprintf("请选择 1 到 %d 台设备", maxDevices))
	}
	var hosts []*node.Host
	seen := map[string]bool{}
	for _, id := range ids {
		h, ok := v.host(id)
		if !ok {
			return nil, userError{http.StatusNotFound, "not_found", "部分设备不存在或无权访问，没有提交任何操作"}
		}
		if !seen[id] {
			hosts = append(hosts, h)
		}
		seen[id] = true
	}
	slices.SortFunc(hosts, func(a, b *node.Host) int { return strings.Compare(a.ID, b.ID) })
	return hosts, nil
}

// examine 逐台预检。
func (v *view) examine(hosts []*node.Host, f *fleet, rel *Release) []Item {
	items := []Item{}
	for _, h := range hosts {
		status, reasons := v.preflight(h, f.devices[h.ID], f.err, rel, f.releases)
		it := Item{DeviceID: h.ID, DeviceName: h.Name, Status: status, Reasons: reasons}
		if d := f.devices[h.ID]; d != nil && d.Version != nil {
			it.PreviousVersion = d.Version
		} else if p := h.Probe(); p.Version != "" {
			it.PreviousVersion = &p.Version
		}
		if len(reasons) > 0 {
			it.ErrorCode, it.ErrorMessage = reasons[0].Code, reasons[0].Message
		}
		items = append(items, it)
	}
	return items
}

// arrange 给可以执行的设备分批。第一批只有一台，确认无误后再继续。
func arrange(items []Item, batch int) {
	ready := 0
	for n := range items {
		it := &items[n]
		it.Wave = 0
		if it.Status != StatusAwaiting && it.Status != StatusPending {
			continue
		}
		it.Wave = 1
		if ready > 0 {
			it.Wave = 2 + (ready-1)/batch
		}
		ready++
	}
}

func count(items []Item) map[Status]int {
	out := map[Status]int{}
	for _, i := range items {
		out[i.Status]++
	}
	return out
}

func decodePlan(w http.ResponseWriter, r *http.Request) (*plan, error) {
	var p plan
	if err := httpx.Decode(w, r, &p); err != nil {
		return nil, badRequest("请求格式错误")
	}
	return &p, nil
}

// previewUpgrade 只做预检，不产生任何任务。返回目标清单、数量、版本与原因。
func (s *Server) previewUpgrade(w http.ResponseWriter, r *http.Request, v *view) {
	p, err := decodePlan(w, r)
	if err != nil {
		fail(w, err)
		return
	}
	releases, err := s.approvedReleases(v)
	if err != nil {
		fail(w, err)
		return
	}
	rel, hosts, err := v.prepare(p, releases)
	if err != nil {
		fail(w, err)
		return
	}
	f := s.fleet(r.Context(), v.cfg, v.cfgErr, true)
	items := v.examine(hosts, f, rel)
	arrange(items, p.BatchSize)
	views := []resultView{}
	for _, i := range items {
		views = append(views, i.view(&Task{Operation: KindUpgrade, Release: rel}))
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"release": rel, "startsAt": p.StartsAt, "endsAt": p.EndsAt, "batchSize": p.BatchSize,
		"digest": p.digest(rel), "count": len(items), "summary": count(items), "items": views})
}

func (s *Server) approvedReleases(v *view) ([]Release, error) {
	if v.cfgErr != nil {
		return nil, userError{http.StatusServiceUnavailable, "updates_unavailable", v.cfgErr.Error()}
	}
	releases, err := LoadReleases(s.ConfigDir)
	if err != nil {
		return nil, userError{http.StatusServiceUnavailable, "updates_unavailable", err.Error()}
	}
	return releases, nil
}

// may 判断调用者能否对全部设备执行操作。密钥按权限，人员按授权文件。
func (v *view) may(action string, hosts []*node.Host) bool {
	if v.KeyID != "" {
		return action == ActRequest // 路由已核对密钥权限；审批只接受人员
	}
	for _, h := range hosts {
		if _, access := v.cfg.Grant(action, v.Username, h, v.now); access != AccessAllowed {
			return false
		}
	}
	return true
}

// requestUpgrade 生成待审批的申请。此时没有向更新服务提交任何内容。
func (s *Server) requestUpgrade(w http.ResponseWriter, r *http.Request, v *view) {
	p, err := decodePlan(w, r)
	if err != nil {
		fail(w, err)
		return
	}
	t, repeated, err := s.newUpgrade(r.Context(), v, p)
	if err != nil {
		fail(w, err)
		return
	}
	code := http.StatusCreated
	if repeated {
		code = http.StatusOK
	}
	body := t.detail(v, "", 0, maxDevices)
	body["repeated"] = repeated
	httpx.JSON(w, code, body)
}

func (s *Server) newUpgrade(ctx context.Context, v *view, p *plan) (t *Task, repeated bool, err error) {
	if v.cfgErr == nil && !v.cfg.Updates.Enabled {
		return nil, false, userError{http.StatusServiceUnavailable, "updates_unavailable", errUpdatesOff.Error()}
	}
	releases, err := s.approvedReleases(v)
	if err != nil {
		return nil, false, err
	}
	rel, hosts, err := v.prepare(p, releases)
	if err != nil {
		return nil, false, err
	}
	p.Reason = clean(p.Reason, 200)
	switch {
	case !v.may(ActRequest, hosts):
		return nil, false, userError{http.StatusForbidden, "no_grant", "当前账号没有申请这些设备升级的授权"}
	case p.Digest != p.digest(rel):
		return nil, false, refuse("提交的内容与预检时不同，请重新预检后提交")
	case p.Reason == "":
		return nil, false, badRequest("请填写升级原因")
	case p.RequestID != "" && !idPattern.MatchString(p.RequestID):
		return nil, false, badRequest("requestId 只能使用字母、数字与 . _ -")
	}
	f := s.fleet(ctx, v.cfg, v.cfgErr, true)
	t = &Task{ID: newTaskID(v.now), Kind: KindUpgrade, Operation: KindUpgrade, Title: rel.Component + " " + rel.Version, Release: rel, Reason: p.Reason,
		CreatedBy: v.Username, KeyID: v.KeyID, CreatedAt: v.now.UTC(), StartsAt: p.StartsAt, EndsAt: p.EndsAt, RequestID: p.RequestID,
		Approvals: []Approval{}, Items: v.examine(hosts, f, rel)}
	for i := range t.Items {
		t.Items[i].Key = fmt.Sprintf("%s-%d", t.ID, i+1)
	}
	var same *Task
	err = s.record(audit.Record{Event: "update.request", Actor: v.Username, Target: t.ID, Detail: fmt.Sprintf("%s，%d 台：%s", t.Title, len(hosts), p.Reason)}, func() error {
		return s.Store.addTask(t, func(existing []*Task) error {
			busy := map[string]string{}
			for _, x := range existing {
				// 同一申请重复提交时返回原任务，不产生第二个。
				if x.CreatedBy == t.CreatedBy && x.KeyID == t.KeyID && x.Kind == KindUpgrade && (p.RequestID != "" && x.RequestID == p.RequestID || x.active() && x.sameTarget(t)) {
					same = x.clone()
					return errRepeated
				}
				for _, i := range x.Items {
					if x.Kind == KindUpgrade && !i.Status.final() {
						busy[i.DeviceID] = x.ID
					}
				}
			}
			for i := range t.Items {
				if other := busy[t.Items[i].DeviceID]; other != "" {
					t.Items[i].block(because(codeBusy, other))
				}
			}
			arrange(t.Items, p.BatchSize)
			t.Digest = t.digest()
			return nil
		})
	})
	if errors.Is(err, errRepeated) {
		return same, true, nil
	}
	if err != nil {
		return nil, false, err
	}
	return s.Store.Task(t.ID), false, nil
}

var errRepeated = errors.New("repeated")

func (t *Task) sameTarget(o *Task) bool {
	if t.Release.ID != o.Release.ID || t.Release.SHA256 != o.Release.SHA256 || len(t.Items) != len(o.Items) {
		return false
	}
	for i := range t.Items {
		if t.Items[i].DeviceID != o.Items[i].DeviceID {
			return false
		}
	}
	return true
}

func (i *Item) block(r reason) {
	i.Status, i.ErrorCode, i.ErrorMessage = StatusBlocked, r.Code, r.Message
	i.Reasons = append([]reason{r}, i.Reasons...)
}

// record 记录操作意图后执行。
func (s *Server) record(rec audit.Record, action func() error) error {
	_, err := s.Audit.Perform(rec, action)
	return err
}

// 以下为审批与控制。

// task 取出调用者能看到的任务，以及任务涉及的设备。
func (s *Server) task(r *http.Request, v *view) (*Task, []*node.Host, error) {
	t := s.Store.Task(r.PathValue("id"))
	if t == nil || len(t.visible(v)) == 0 {
		return nil, nil, userError{http.StatusNotFound, "not_found", "任务不存在或无权访问"}
	}
	var hosts []*node.Host
	for _, i := range t.Items {
		if h, ok := v.host(i.DeviceID); ok {
			hosts = append(hosts, h)
		} else if !i.Status.final() {
			return nil, nil, userError{http.StatusForbidden, "no_grant", "任务包含你无权管理的设备"}
		}
	}
	return t, hosts, nil
}

func (s *Server) approveTask(w http.ResponseWriter, r *http.Request, v *view) {
	var in struct {
		Digest string `json:"digest"`
		Wave   int    `json:"wave"`
	}
	if err := httpx.Decode(w, r, &in); err != nil {
		fail(w, badRequest("请求格式错误"))
		return
	}
	t, hosts, err := s.task(r, v)
	if err != nil {
		fail(w, err)
		return
	}
	rec := audit.Record{Event: "update.approve", Actor: v.Username, Target: t.ID, Detail: fmt.Sprintf("第 %d 批，内容摘要 %.16s", in.Wave, in.Digest)}
	s.perform(w, rec, func() error {
		switch {
		case v.cfgErr != nil || !v.cfg.Updates.Enabled:
			return errUpdatesOff
		case !v.may(ActApprove, hosts):
			return userError{http.StatusForbidden, "no_grant", "当前账号没有审批这些设备的授权"}
		case t.CreatedBy == v.Username && !v.cfg.Updates.SelfApproval:
			return userError{http.StatusForbidden, "no_grant", "申请人不能审批自己的申请"}
		}
		return s.Store.changeTask(t.ID, func(t *Task) error {
			if in.Digest != t.Digest || t.Digest != t.digest() {
				return refuse("任务内容与你看到的不同，请刷新后重新核对")
			}
			if !v.now.Before(t.EndsAt) {
				return refuse("维护窗口已过，请重新申请")
			}
			found := false
			for i := range t.Items {
				it := &t.Items[i]
				if it.Wave > 0 && it.Wave < in.Wave && it.Status == StatusAwaiting {
					return refuse("请先审批前面的批次")
				}
				if it.Wave == in.Wave && it.Status == StatusAwaiting {
					it.Status, found = StatusApproved, true
				}
			}
			if !found {
				return refuse("这一批没有等待审批的设备")
			}
			t.Approvals = append(t.Approvals, Approval{in.Wave, v.Username, v.now.UTC()})
			return nil
		})
	})
}

func (s *Server) rejectTask(w http.ResponseWriter, r *http.Request, v *view) {
	reason, t, hosts, err := s.control(w, r, v)
	if err != nil {
		fail(w, err)
		return
	}
	s.perform(w, audit.Record{Event: "update.reject", Actor: v.Username, Target: t.ID, Detail: reason}, func() error {
		if !v.may(ActApprove, hosts) {
			return userError{http.StatusForbidden, "no_grant", "当前账号没有审批这些设备的授权"}
		}
		return s.withdraw(t.ID, v, "rejected", "审批未通过："+reason)
	})
}

// withdraw 取消还没有提交的设备。
func (s *Server) withdraw(id string, v *view, code, message string) error {
	return s.Store.changeTask(id, func(t *Task) error {
		found := false
		for i := range t.Items {
			if st := t.Items[i].Status; st == StatusPending || st == StatusAwaiting || st == StatusApproved {
				t.Items[i].cancel(v.now, code, message)
				found = true
			}
		}
		if !found {
			return refuse("没有等待执行的设备")
		}
		return nil
	})
}

func (i *Item) cancel(now time.Time, code, message string) {
	at := now.UTC()
	i.Status, i.FinishedAt, i.ErrorCode, i.ErrorMessage = StatusCanceled, &at, code, message
}

func (s *Server) control(w http.ResponseWriter, r *http.Request, v *view) (string, *Task, []*node.Host, error) {
	var in struct {
		Reason string `json:"reason"`
	}
	if err := httpx.Decode(w, r, &in); err != nil || clean(in.Reason, 200) == "" {
		return "", nil, nil, badRequest("请填写原因")
	}
	t, hosts, err := s.task(r, v)
	return clean(in.Reason, 200), t, hosts, err
}

func (s *Server) pauseTask(w http.ResponseWriter, r *http.Request, v *view) {
	reason, t, hosts, err := s.control(w, r, v)
	if err != nil {
		fail(w, err)
		return
	}
	s.perform(w, audit.Record{Event: "update.pause", Actor: v.Username, Target: t.ID, Detail: reason}, func() error {
		if t.CreatedBy != v.Username && !v.may(ActApprove, hosts) {
			return userError{http.StatusForbidden, "no_grant", "只有申请人或审批人可以暂停"}
		}
		return s.Store.changeTask(t.ID, func(t *Task) error {
			if t.Paused != nil {
				return refuse("任务已经暂停")
			}
			t.Paused = &Pause{v.Username, reason, v.now.UTC()}
			return nil
		})
	})
}

func (s *Server) resumeTask(w http.ResponseWriter, r *http.Request, v *view) {
	reason, t, hosts, err := s.control(w, r, v)
	if err != nil {
		fail(w, err)
		return
	}
	s.perform(w, audit.Record{Event: "update.resume", Actor: v.Username, Target: t.ID, Detail: reason}, func() error {
		if !v.may(ActApprove, hosts) {
			return userError{http.StatusForbidden, "no_grant", "只有审批人可以恢复"}
		}
		return s.Store.changeTask(t.ID, func(t *Task) error {
			if t.Paused == nil {
				return refuse("任务没有暂停")
			}
			t.Paused = nil
			return nil
		})
	})
}

// cancelTask 取消任务。还没有提交的立即取消；已经提交的能否取消，以更新服务的实际能力为准。
func (s *Server) cancelTask(w http.ResponseWriter, r *http.Request, v *view) {
	t, hosts, err := s.task(r, v)
	if err != nil {
		fail(w, err)
		return
	}
	if err := httpx.Decode(w, r, &struct{}{}); err != nil {
		fail(w, badRequest("请求格式错误"))
		return
	}
	mine := t.CreatedBy == v.Username && t.KeyID == v.KeyID
	if !mine && (v.KeyID != "" || !v.may(ActApprove, hosts)) {
		fail(w, userError{http.StatusForbidden, "no_grant", "只有申请人或审批人可以取消"})
		return
	}
	canceled, refused := 0, []map[string]string{}
	id, err := s.Audit.Perform(audit.Record{Event: "update.cancel", Actor: v.Username, Target: t.ID}, func() error {
		if !t.active() {
			return refuse("任务已经结束")
		}
		if err := s.withdraw(t.ID, v, "canceled", "由 "+v.Username+" 取消"); err != nil && !isRefusal(err) {
			return err
		}
		client, down := s.updater(v.cfg, v.cfgErr) // 没有应答后不再逐台等待
		for _, i := range s.Store.Task(t.ID).Items {
			if i.Status == StatusCanceled && i.ErrorCode == "canceled" {
				canceled++
			}
			if !i.Status.submitted() {
				continue
			}
			err := down
			var job *updater.Job
			if err == nil {
				if job, err = client.Cancel(r.Context(), i.Key); errors.Is(err, updater.ErrUnavailable) {
					down = err
				}
			}
			if err == nil {
				s.applyJob(t, i, job, v)
			}
			if err == nil && job.State == updater.Canceled {
				canceled++
				continue
			}
			message := "更新服务没有取消，任务继续执行"
			var no *updater.Rejected
			if errors.As(err, &no) {
				if no.Message != "" {
					message = clean(redact(no.Message), 200)
				}
				if now, err := client.Job(r.Context(), i.Key); err == nil {
					s.applyJob(t, i, now, v) // 显示拒绝取消时的实际状态
				}
			} else if err != nil {
				message = "更新服务暂时不可用，取消结果不明"
			}
			refused = append(refused, map[string]string{"device_id": i.DeviceID, "message": message})
		}
		return nil
	})
	if err != nil {
		fail(w, err)
		return
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"ok": true, "auditId": id, "canceled": canceled, "refused": refused})
}

func isRefusal(err error) bool {
	var ue userError
	return errors.As(err, &ue)
}

// 以下为后台执行与对账。

// reconcileTasks 推进全部未结束的任务。
func (s *Server) reconcileTasks(ctx context.Context) {
	var active []*Task
	for _, t := range s.Store.Tasks() {
		if t.active() {
			active = append(active, t)
		}
	}
	if len(active) == 0 {
		return
	}
	var down error                              // 更新服务没有应答时，本轮不再逐台等待，只处理过期
	for _, t := range slices.Backward(active) { // 先处理较早的任务
		for _, i := range t.Items {
			if i.Status.final() {
				continue
			}
			// 每台都重新读取时间、配置与监控数据：一轮可能持续较久，期间窗口会结束，功能也可能被关闭。
			v, err := s.look(ctx, nil)
			if err != nil || ctx.Err() != nil {
				return // 监控中心不可用时无法确认设备情况，下一轮再试
			}
			client, clientErr := s.updater(v.cfg, v.cfgErr)
			if err := s.step(ctx, v, t, i, client, cmp.Or(clientErr, down)); errors.Is(err, updater.ErrUnavailable) {
				down = err
			}
		}
	}
}

// step 推进一台设备。返回更新服务的错误，其余问题写入记录。
func (s *Server) step(ctx context.Context, v *view, t *Task, i Item, client *updater.Client, clientErr error) error {
	expired := !v.now.Before(t.EndsAt)
	switch {
	case expired && (i.Status == StatusPending || i.Status == StatusAwaiting || i.Status == StatusApproved):
		// 过期后设备恢复在线也不会补执行。
		code, message := "window_expired", "维护窗口已过，没有执行"
		if i.Status == StatusAwaiting {
			code, message = "approval_expired", "到期前没有完成审批，没有执行"
		}
		if ok, _ := s.Store.changeItem(t.ID, i.Key, i.Status, func(i *Item) { i.cancel(v.now, code, message) }); ok {
			s.note(audit.Record{Event: "update.expire", Actor: "系统", Target: i.DeviceID, Ticket: t.ID, Result: "success", Detail: code})
		}
	case clientErr != nil:
	case i.Status == StatusPending:
		if v.now.Sub(i.CheckedAt) >= fleetFor {
			s.recheck(ctx, v, t, i)
		}
	case i.Status == StatusApproved:
		if v.cfg.Updates.Enabled && !v.now.Before(t.StartsAt) && s.turn(t.ID, i.Wave) {
			return s.dispatch(ctx, v, t, i, client)
		}
	case i.Status.submitted():
		every := pollEvery
		if since := v.now.Sub(i.SubmittedAt); since > giveUpAfter {
			return nil
		} else if since > time.Hour && i.Status == StatusVerifying && i.Samples == 0 {
			every = slowPollEvery // 收到采样后恢复正常间隔，否则看不到连续的周期
		}
		if v.now.Sub(i.CheckedAt) >= every {
			return s.follow(ctx, v, t, i, client)
		}
	}
	return nil
}

// turn 判断是否轮到某一批：任务没有暂停，且前面各批都已结束。
func (s *Server) turn(id string, wave int) bool {
	t := s.Store.Task(id)
	return t != nil && t.Paused == nil && !slices.ContainsFunc(t.Items, func(i Item) bool { return i.Wave > 0 && i.Wave < wave && !i.Status.final() })
}

// recheck 更新服务恢复后补做预检。
func (s *Server) recheck(ctx context.Context, v *view, t *Task, i Item) {
	f := s.fleet(ctx, v.cfg, v.cfgErr, false)
	h := v.snap.ByID[i.DeviceID]
	status, reasons := StatusBlocked, []reason{{"device_revoked", "设备已撤销"}}
	var previous *string
	if h != nil {
		status, reasons = v.preflight(h, f.devices[h.ID], f.err, t.Release, f.releases)
		if d := f.devices[h.ID]; d != nil {
			previous = d.Version
		}
	}
	_, _ = s.Store.changeItem(t.ID, i.Key, StatusPending, func(i *Item) {
		i.Status, i.Reasons, i.CheckedAt, i.ErrorCode, i.ErrorMessage = status, reasons, v.now, "", ""
		if previous != nil {
			i.PreviousVersion = previous
		}
		if len(reasons) > 0 {
			i.ErrorCode, i.ErrorMessage = reasons[0].Code, reasons[0].Message
		}
	})
}

// dispatch 在执行前重新预检，全部条件仍满足时才提交给更新服务。
func (s *Server) dispatch(ctx context.Context, v *view, t *Task, i Item, client *updater.Client) error {
	block := func(rs ...reason) {
		if ok, _ := s.Store.changeItem(t.ID, i.Key, StatusApproved, func(i *Item) {
			i.Status, i.Reasons, i.ErrorCode, i.ErrorMessage, i.CheckedAt = StatusBlocked, rs, rs[0].Code, rs[0].Message, v.now
			if rs[0].Code == codeNoUpdater {
				i.Status = StatusNeedMigration
			}
		}); ok {
			s.note(audit.Record{Event: "update.hold", Actor: "系统", Target: i.DeviceID, Ticket: t.ID, Result: "denied", Detail: rs[0].Code})
		}
	}
	if v.now.Sub(i.CheckedAt) < pollEvery && !i.CheckedAt.IsZero() {
		return nil
	}
	h := v.snap.ByID[i.DeviceID]
	if h == nil {
		if !v.status.APIDown {
			block(reason{"device_revoked", "设备已撤销"})
		}
		return nil
	}
	d, err := client.Device(ctx, i.DeviceID)
	if err != nil && !errors.Is(err, updater.ErrNotFound) {
		slog.Warn("更新服务不可用，稍后重试", "error", err)
		_, _ = s.Store.changeItem(t.ID, i.Key, StatusApproved, func(i *Item) { i.CheckedAt = v.now })
		return err
	}
	if t.Kind == KindUpgrade {
		releases, lerr := LoadReleases(s.ConfigDir)
		if lerr != nil {
			return nil
		}
		at := slices.IndexFunc(releases, func(r Release) bool {
			return r.ID == t.Release.ID && r.SHA256 == t.Release.SHA256 && r.Version == t.Release.Version
		})
		if at < 0 {
			block(reason{"release_withdrawn", "版本已不在批准列表中"})
			return nil
		}
		offered, oerr := client.Releases(ctx)
		if oerr != nil {
			return oerr
		}
		if status, reasons := v.preflight(h, d, err, &releases[at], offered); status != StatusAwaiting {
			block(reasons...)
			return nil
		}
	} else if err != nil {
		block(because(codeNoUpdater, ""))
		return nil
	} else if !d.Online {
		block(because(codeUpdaterOffline, ""))
		return nil
	}
	auditID := audit.NewID()
	if _, err := s.Audit.Append(audit.Record{AuditID: auditID, Event: "update.dispatch", Actor: t.CreatedBy, Target: i.DeviceID, Ticket: t.ID, Result: "requested", Detail: t.Title}); err != nil {
		slog.Error("审计写入失败，暂不提交", "error", err)
		return nil
	}
	// 先记下“结果不明”再提交：即使此刻中断，恢复后也会先对账，不会重复执行。
	ok, err := s.Store.changeItem(t.ID, i.Key, StatusApproved, func(i *Item) {
		i.Status, i.AuditID, i.Attempts, i.SubmittedAt, i.CheckedAt = StatusVerifying, auditID, i.Attempts+1, v.now, v.now
		i.ErrorCode, i.ErrorMessage = "submit_unknown", "已提交，更新服务尚未确认是否收到"
		if d.Version != nil {
			i.PreviousVersion = d.Version
		}
	})
	if !ok || err != nil {
		return nil
	}
	i = *s.item(t.ID, i.Key)
	req := updater.Request{Key: i.Key, Kind: t.Kind, NodeID: i.DeviceID, NotAfter: &t.EndsAt}
	if t.Kind == KindUpgrade {
		req.ReleaseID = t.Release.ID
	} else {
		req.Operation = t.Operation
	}
	job, err := client.Submit(ctx, req)
	var no *updater.Rejected
	switch {
	case err == nil:
		s.applyJob(t, i, job, v)
	case errors.As(err, &no):
		s.finish(t, i, v, StatusFailed, func(i *Item) {
			i.ErrorCode, i.ErrorMessage = clean(no.Code, 64), "更新服务没有受理："+clean(redact(no.Message), 300)
		})
	case errors.Is(err, updater.ErrCredential):
		_, _ = s.Store.changeItem(t.ID, i.Key, StatusVerifying, func(i *Item) {
			i.Status, i.Attempts, i.ErrorCode, i.ErrorMessage = StatusApproved, i.Attempts-1, "", ""
		})
		s.pause(t.ID, v, err.Error())
	default:
		slog.Warn("提交结果不明，先对账", "task", t.ID, "error", err)
	}
	return err
}

func (s *Server) item(id, key string) *Item {
	if t := s.Store.Task(id); t != nil {
		for i := range t.Items {
			if t.Items[i].Key == key {
				return &t.Items[i]
			}
		}
	}
	return &Item{}
}

// follow 查询已提交任务的进展。
func (s *Server) follow(ctx context.Context, v *view, t *Task, i Item, client *updater.Client) error {
	touch := func(change func(*Item)) {
		_, _ = s.Store.changeItem(t.ID, i.Key, i.Status, func(i *Item) {
			i.CheckedAt = v.now
			if change != nil {
				change(i)
			}
		})
	}
	if !i.InstalledAt.IsZero() {
		return s.verify(ctx, v, t, i, client)
	}
	job, err := client.Job(ctx, i.Key)
	switch {
	case errors.Is(err, updater.ErrNotFound) && i.ErrorCode == "submit_unknown":
		// 更新服务确认没有收到。用同一幂等键重新提交，超过次数或时间则停止。
		if i.Attempts >= maxAttempts || !v.now.Before(t.EndsAt) {
			s.finish(t, i, v, StatusFailed, func(i *Item) {
				i.ErrorCode, i.ErrorMessage = "submit_failed", "更新服务没有收到任务，设备没有改动"
			})
			return nil
		}
		touch(func(i *Item) {
			i.Status, i.ErrorCode, i.ErrorMessage, i.CheckedAt = StatusApproved, "", "", time.Time{}
		})
	case errors.Is(err, updater.ErrNotFound):
		touch(func(i *Item) {
			i.Status, i.ErrorCode, i.ErrorMessage = StatusVerifying, "job_missing", "更新服务中找不到这项任务，请人工核对设备"
		})
	case err != nil:
		touch(nil)
	default:
		if job.State == updater.Queued && !v.now.Before(t.EndsAt) {
			// 更新服务应自行停止过期任务，这里再请求一次取消。
			if after, err := client.Cancel(ctx, i.Key); err == nil {
				job = after
			}
		}
		s.applyJob(t, i, job, v)
	}
	return err
}

// applyJob 把更新服务的任务状态写入记录。安装完成只进入待核验，不直接算作成功。
func (s *Server) applyJob(t *Task, i Item, job *updater.Job, v *view) {
	common := func(i *Item) {
		i.CheckedAt, i.ErrorCode, i.ErrorMessage = v.now, "", ""
		if job.StartedAt != nil {
			i.StartedAt = job.StartedAt
		}
		if job.Version != nil {
			i.ObservedVersion = job.Version
		}
		i.Stdout, i.Stderr, i.ExitCode = redactPtr(job.Stdout), redactPtr(job.Stderr), job.ExitCode
		if job.ErrorCode != "" || job.ErrorMessage != "" {
			i.ErrorCode, i.ErrorMessage = clean(job.ErrorCode, 64), clean(redact(job.ErrorMessage), 300)
		}
	}
	at := v.now.UTC()
	if job.FinishedAt != nil {
		at = job.FinishedAt.UTC()
	}
	set := func(to Status, more func(*Item)) {
		_, _ = s.Store.changeItem(t.ID, i.Key, i.Status, func(i *Item) {
			common(i)
			i.Status = to
			if more != nil {
				more(i)
			}
		})
	}
	end := func(to Status, more func(*Item)) {
		s.finish(t, i, v, to, func(i *Item) {
			common(i)
			i.FinishedAt = &at
			if more != nil {
				more(i)
			}
		})
	}
	switch job.State {
	case updater.Queued:
		set(StatusAccepted, nil)
	case updater.Running:
		set(StatusRunning, nil)
	case updater.Succeeded:
		if t.Kind == KindDiagnostic {
			end(StatusSucceeded, nil)
			return
		}
		set(StatusVerifying, func(i *Item) {
			i.InstalledAt, i.CheckedAt = at, time.Time{}
			i.ErrorCode, i.ErrorMessage = "verifying", "已安装，正在确认版本与上报"
		})
	case updater.Failed:
		end(StatusFailed, func(i *Item) {
			if i.ErrorCode == "" {
				i.ErrorCode, i.ErrorMessage = "failed", "更新服务报告失败"
			}
		})
	case updater.RolledBack:
		// 失败后的恢复由更新服务按既有流程完成，回退结果单独记录。
		end(StatusRolledBack, func(i *Item) {
			i.RolledBackAt = &at
			if i.ErrorCode == "" {
				i.ErrorCode, i.ErrorMessage = "rolled_back", "安装失败，已恢复到原版本"
			}
		})
	case updater.Canceled:
		end(StatusCanceled, func(i *Item) { i.ErrorCode, i.ErrorMessage = "canceled", "更新服务已取消" })
	case updater.Expired:
		end(StatusCanceled, func(i *Item) { i.ErrorCode, i.ErrorMessage = "window_expired", "维护窗口已过，没有执行" })
	default:
		set(StatusVerifying, func(i *Item) {
			i.ErrorCode, i.ErrorMessage = "state_unknown", "更新服务返回了无法识别的状态，请人工核对"
		})
	}
}

// verify 确认升级结果：更新服务确认的实际版本、同一设备编号，以及连续两个正常的采样周期。
func (s *Server) verify(ctx context.Context, v *view, t *Task, i Item, client *updater.Client) error {
	since := v.now.Sub(i.InstalledAt)
	wait := func(code, message string, more func(*Item)) {
		if since > verifyFor {
			code, message = "verify_timeout", "长时间没有得到确认，请人工核对。最近情况："+message
		}
		_, _ = s.Store.changeItem(t.ID, i.Key, StatusVerifying, func(i *Item) {
			i.CheckedAt, i.ErrorCode, i.ErrorMessage = v.now, code, message
			if more != nil {
				more(i)
			}
		})
	}
	d, err := client.Device(ctx, i.DeviceID)
	switch {
	case err != nil:
		wait("version_unknown", "更新服务没有给出实际版本", nil)
		return err
	case d.Version == nil || *d.Version == "":
		wait("version_unknown", "更新服务没有给出实际版本", nil)
		return nil
	case *d.Version != t.Release.Version && since < settleFor:
		wait("version_pending", "等待更新服务刷新版本", nil)
		return nil
	case *d.Version != t.Release.Version || d.Component != t.Release.Component:
		s.finish(t, i, v, StatusFailed, func(i *Item) {
			i.ObservedVersion, i.ErrorCode, i.ErrorMessage = d.Version, "version_mismatch", "更新服务报告完成，但实际版本不是目标版本"
		})
		return nil
	}
	h := v.snap.ByID[i.DeviceID]
	if h == nil || v.monitored(h).State != node.Online {
		wait("no_samples", "版本已更新，等待设备恢复正常上报", func(i *Item) { i.ObservedVersion, i.Samples, i.SampleAt = d.Version, 0, 0 })
		return nil
	}
	samples, last := i.Samples, i.SampleAt
	if seen := h.LastSeen(); seen > i.InstalledAt.Unix() && seen > last {
		if last > 0 && seen-last > int64(h.Period()/time.Second)*3/2+5 {
			samples = 0 // 中间缺了一个周期，重新计数
		}
		samples, last = samples+1, seen
	}
	if samples < needSamples {
		wait("no_samples", fmt.Sprintf("版本已更新，已收到 %d 个正常采样，需要连续 %d 个", samples, needSamples), func(i *Item) {
			i.ObservedVersion, i.Samples, i.SampleAt = d.Version, samples, last
		})
		return nil
	}
	s.finish(t, i, v, StatusSucceeded, func(i *Item) {
		i.ObservedVersion, i.Samples, i.SampleAt, i.ErrorCode, i.ErrorMessage = d.Version, samples, last, "", ""
	})
	return nil
}

// finish 写入最终结果与审计。有设备失败或回退时，暂停还没有提交的后续批次。
func (s *Server) finish(t *Task, i Item, v *view, to Status, change func(*Item)) {
	ok, err := s.Store.changeItem(t.ID, i.Key, i.Status, func(i *Item) {
		at := v.now.UTC()
		if i.FinishedAt == nil {
			i.FinishedAt = &at
		}
		change(i)
		i.Status, i.CheckedAt = to, v.now
	})
	if !ok || err != nil {
		return
	}
	done := s.item(t.ID, i.Key)
	result := "failed"
	if to == StatusSucceeded {
		result = "success"
	}
	detail := string(to)
	if done.ErrorCode != "" {
		detail += " " + done.ErrorCode
	}
	if done.ObservedVersion != nil {
		detail += "，实际版本 " + clean(*done.ObservedVersion, 64)
	}
	event := "update.result"
	if t.Kind == KindDiagnostic {
		event = "diagnostic.result"
	}
	s.note(audit.Record{AuditID: done.AuditID, Event: event, Actor: "系统", Target: i.DeviceID, Ticket: t.ID, Result: result, Detail: detail})
	if t.Kind == KindUpgrade && (to == StatusFailed || to == StatusRolledBack) {
		s.pause(t.ID, v, "设备 "+i.DeviceID+" 升级"+map[Status]string{StatusFailed: "失败", StatusRolledBack: "后回退"}[to])
	}
}

// pause 由系统暂停任务。没有待执行的设备时不需要暂停。
func (s *Server) pause(id string, v *view, why string) {
	paused := false
	err := s.Store.changeTask(id, func(t *Task) error {
		if t.Paused == nil && slices.ContainsFunc(t.Items, func(i Item) bool {
			return i.Status == StatusPending || i.Status == StatusAwaiting || i.Status == StatusApproved
		}) {
			t.Paused, paused = &Pause{"系统", clean(why, 200), v.now.UTC()}, true
		}
		return nil
	})
	if err == nil && paused {
		s.note(audit.Record{Event: "update.pause", Actor: "系统", Target: id, Result: "success", Detail: clean(why, 200)})
	}
}
