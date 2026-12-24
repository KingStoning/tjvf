package operations

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// Status 是任务中单台设备的状态。
type Status string

const (
	StatusPending       Status = "pending_check"     // 待预检：更新服务还没有给出结论
	StatusNeedMigration Status = "needs_migration"   // 需首次迁移
	StatusBlocked       Status = "blocked"           // 阻塞
	StatusAwaiting      Status = "awaiting_approval" // 待审批
	StatusApproved      Status = "approved"          // 已批准，等待维护窗口或前一批完成
	StatusAccepted      Status = "accepted"          // 更新服务已受理，不等于安装成功
	StatusRunning       Status = "running"
	StatusVerifying     Status = "verifying" // 待核验：结果或版本尚不明确
	StatusSucceeded     Status = "succeeded"
	StatusFailed        Status = "failed"
	StatusCanceled      Status = "canceled"
	StatusRolledBack    Status = "rolled_back"
)

// Statuses 列出全部状态，用于核对查询参数。
var Statuses = []Status{StatusPending, StatusNeedMigration, StatusBlocked, StatusAwaiting, StatusApproved, StatusAccepted, StatusRunning, StatusVerifying,
	StatusSucceeded, StatusFailed, StatusCanceled, StatusRolledBack}

// final 表示不会再变化。
func (s Status) final() bool {
	return slices.Contains([]Status{StatusNeedMigration, StatusBlocked, StatusSucceeded, StatusFailed, StatusCanceled, StatusRolledBack}, s)
}

// submitted 表示任务已交给更新服务，或可能已经交给它。
func (s Status) submitted() bool {
	return s == StatusAccepted || s == StatusRunning || s == StatusVerifying
}

// 任务类型。
const (
	KindUpgrade    = "upgrade"
	KindDiagnostic = "diagnostic"
)

const (
	maxDevices  = 100
	keepTasks   = 500
	keepTaskFor = 365 * 24 * time.Hour
)

// Task 是一次申请。创建后设备集合、版本与时间窗不再改变，变更范围须重新申请。
type Task struct {
	ID        string     `json:"id"`
	Kind      string     `json:"kind"`
	Operation string     `json:"operation"` // 诊断项目，或 upgrade
	Title     string     `json:"title"`
	Release   *Release   `json:"release"`
	Reason    string     `json:"reason"`
	CreatedBy string     `json:"createdBy"`
	KeyID     string     `json:"keyId"` // 由 AI 密钥创建时非空
	CreatedAt time.Time  `json:"createdAt"`
	StartsAt  time.Time  `json:"startsAt"` // 维护窗口
	EndsAt    time.Time  `json:"endsAt"`   // 到期后不再开始执行
	Digest    string     `json:"digest"`   // 设备集合、版本与时间窗的摘要，审批以它为准
	RequestID string     `json:"requestId"`
	Paused    *Pause     `json:"paused"`
	Approvals []Approval `json:"approvals"` // 按批次
	Items     []Item     `json:"items"`
}

// Pause 说明任务为何暂停。暂停期间不再提交后续批次。
type Pause struct {
	By     string    `json:"by"`
	Reason string    `json:"reason"`
	At     time.Time `json:"at"`
}

// Approval 是一批设备的审批。
type Approval struct {
	Wave int       `json:"wave"`
	By   string    `json:"by"`
	At   time.Time `json:"at"`
}

// Item 是任务中的一台设备。
type Item struct {
	Key             string     `json:"key"` // 提交给更新服务的幂等键
	DeviceID        string     `json:"deviceId"`
	DeviceName      string     `json:"deviceName"`
	Wave            int        `json:"wave"`
	Status          Status     `json:"status"`
	Reasons         []reason   `json:"reasons"` // 预检发现的全部原因
	PreviousVersion *string    `json:"previousVersion"`
	ObservedVersion *string    `json:"observedVersion"` // 更新服务确认的实际版本
	StartedAt       *time.Time `json:"startedAt"`
	FinishedAt      *time.Time `json:"finishedAt"`
	ErrorCode       string     `json:"errorCode"`
	ErrorMessage    string     `json:"errorMessage"`
	Stdout          *string    `json:"stdout"`
	Stderr          *string    `json:"stderr"`
	ExitCode        *int       `json:"exitCode"`
	Result          any        `json:"result"` // 诊断读数
	AuditID         string     `json:"auditId"`
	RolledBackAt    *time.Time `json:"rolledBackAt"`
	// 以下用于对账。
	Attempts    int       `json:"attempts"`
	SubmittedAt time.Time `json:"submittedAt"`
	InstalledAt time.Time `json:"installedAt"` // 更新服务报告安装完成的时间
	SampleAt    int64     `json:"sampleAt"`    // 安装完成后最近一次计入的上报
	Samples     int       `json:"samples"`     // 连续正常的采样周期数
	CheckedAt   time.Time `json:"checkedAt"`
}

func newTaskID(now time.Time) string {
	b := make([]byte, 4)
	_, _ = rand.Read(b)
	return "t" + now.UTC().Format("20060102") + "-" + hex.EncodeToString(b)
}

// digest 计算审批所依据的内容摘要。
func (t *Task) digest() string {
	ids := []string{}
	for _, i := range t.Items {
		ids = append(ids, fmt.Sprintf("%d:%s", i.Wave, i.DeviceID))
	}
	slices.Sort(ids)
	raw, _ := json.Marshal([]any{t.Kind, t.Operation, t.Release.ID, t.Release.Version, t.Release.SHA256, t.StartsAt.Unix(), t.EndsAt.Unix(), ids})
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

func (t *Task) active() bool {
	return slices.ContainsFunc(t.Items, func(i Item) bool { return !i.Status.final() })
}

func (t *Task) approved(wave int) bool {
	return slices.ContainsFunc(t.Approvals, func(a Approval) bool { return a.Wave == wave })
}

// clone 深拷贝，供锁外使用。
func (t *Task) clone() *Task {
	raw, _ := json.Marshal(t)
	var out Task
	_ = json.Unmarshal(raw, &out)
	return &out
}

func (s *Store) loadTasks() error {
	s.tasks = map[string]*Task{}
	if err := os.Mkdir(s.path("tasks"), 0o700); err != nil && !os.IsExist(err) {
		return err
	}
	files, err := filepath.Glob(s.path("tasks/t*.json"))
	if err != nil {
		return err
	}
	for _, f := range files {
		var t Task
		if err := s.load("tasks/"+filepath.Base(f), &t); err != nil {
			return err
		}
		s.tasks[t.ID] = &t
	}
	return nil
}

// Tasks 返回全部任务的副本，新的在前。
func (s *Store) Tasks() []*Task {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]*Task, 0, len(s.tasks))
	for _, t := range s.tasks {
		out = append(out, t.clone())
	}
	slices.SortFunc(out, func(a, b *Task) int {
		if c := b.CreatedAt.Compare(a.CreatedAt); c != 0 {
			return c
		}
		return strings.Compare(b.ID, a.ID)
	})
	return out
}

// Task 返回一个任务的副本。
func (s *Store) Task(id string) *Task {
	s.mu.Lock()
	defer s.mu.Unlock()
	if t := s.tasks[id]; t != nil {
		return t.clone()
	}
	return nil
}

// addTask 保存新任务。check 在持有锁时执行，用来防止两个请求同时占用同一台设备。
func (s *Store) addTask(t *Task, check func(existing []*Task) error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	existing := make([]*Task, 0, len(s.tasks))
	for _, x := range s.tasks {
		existing = append(existing, x)
	}
	if err := check(existing); err != nil {
		return err
	}
	if err := s.save("tasks/"+t.ID+".json", t); err != nil {
		return err
	}
	s.tasks[t.ID] = t.clone()
	s.pruneTasks()
	return nil
}

// changeTask 修改任务并保存。change 返回错误或保存失败时保持原样。
func (s *Store) changeTask(id string, change func(*Task) error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	t := s.tasks[id]
	if t == nil {
		return refuse("任务不存在")
	}
	next := t.clone()
	if err := change(next); err != nil {
		return err
	}
	if err := s.save("tasks/"+id+".json", next); err != nil {
		return err
	}
	s.tasks[id] = next
	return nil
}

// changeItem 只在状态仍为 from 时修改一台设备，避免覆盖同时发生的取消等操作。
func (s *Store) changeItem(id, key string, from Status, change func(*Item)) (bool, error) {
	changed := false
	err := s.changeTask(id, func(t *Task) error {
		for i := range t.Items {
			if t.Items[i].Key == key && t.Items[i].Status == from {
				change(&t.Items[i])
				changed = true
			}
		}
		return nil
	})
	return changed && err == nil, err
}

// pruneTasks 删除过旧的已结束任务。审计日志另行保留。
func (s *Store) pruneTasks() {
	var done []*Task
	for _, t := range s.tasks {
		if !t.active() {
			done = append(done, t)
		}
	}
	slices.SortFunc(done, func(a, b *Task) int { return b.CreatedAt.Compare(a.CreatedAt) })
	for i, t := range done {
		if i >= keepTasks || s.now().Sub(t.CreatedAt) > keepTaskFor {
			if err := os.Remove(s.path("tasks/" + t.ID + ".json")); err != nil {
				slog.Error("过期任务清理失败", "error", err)
				continue
			}
			delete(s.tasks, t.ID)
		}
	}
}
