// Package audit 写入仅追加、带消息认证链的审计日志。
//
// 每条记录的 mac 覆盖自身内容与上一条的 mac，修改、删除或调换中间记录都会使校验失败。
// 末尾截断需与异地备份比对发现。
package audit

import (
	"bufio"
	"bytes"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"
)

const (
	currentName = "audit.jsonl"
	rotateBytes = 32 << 20
	maxLine     = 64 << 10
)

// Record 是一条审计记录。不得写入密码、令牌、会话标识或设备地址。
type Record struct {
	Seq     int64     `json:"seq"`
	Time    time.Time `json:"time"`
	AuditID string    `json:"auditId"`
	Event   string    `json:"event"`
	Actor   string    `json:"actor"`
	Target  string    `json:"target,omitempty"`
	Ticket  string    `json:"ticket,omitempty"`
	Result  string    `json:"result"` // success、denied、failed
	Detail  string    `json:"detail,omitempty"`
	Prev    string    `json:"prev"`
	MAC     string    `json:"mac"`
}

// Log 可并发使用。
type Log struct {
	dir string
	key []byte

	mu   sync.Mutex
	file *os.File
	size int64
	seq  int64
	last string
}

// Open 打开目录中的日志并接续已有链条。
func Open(dir string, key []byte) (*Log, error) {
	l := &Log{dir: dir, key: key}
	if err := l.dropPartial(); err != nil {
		return nil, err
	}
	files, err := l.files()
	if err != nil {
		return nil, err
	}
	for i := len(files) - 1; i >= 0; i-- {
		rec, ok, err := lastRecord(files[i])
		if err != nil {
			return nil, err
		}
		if ok {
			if l.mac(rec) != rec.MAC {
				return nil, fmt.Errorf("审计日志末尾记录校验失败: seq=%d", rec.Seq)
			}
			l.seq, l.last = rec.Seq, rec.MAC
			break
		}
	}
	return l, l.open()
}

// dropPartial 处理断电留下的半行。记录写完才会执行对应操作，半行对应的操作没有发生。
// 内容另存一份备查，不让它阻止服务启动。完整但被改动的记录仍由后续校验拒绝。
func (l *Log) dropPartial() error {
	path := filepath.Join(l.dir, currentName)
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	end := bytes.LastIndexByte(raw, '\n') + 1
	if end == len(raw) {
		return nil
	}
	saved := filepath.Join(l.dir, fmt.Sprintf("partial-%d.txt", time.Now().UnixNano()))
	if err := os.WriteFile(saved, raw[end:], 0o600); err != nil {
		return err
	}
	slog.Error("审计日志末尾有一条没有写完的记录，已另存并移除", "bytes", len(raw)-end, "saved", filepath.Base(saved))
	return os.Truncate(path, int64(end))
}

func (l *Log) open() error {
	f, err := os.OpenFile(filepath.Join(l.dir, currentName), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	info, err := f.Stat()
	if err != nil {
		f.Close()
		return err
	}
	l.file, l.size = f, info.Size()
	return nil
}

// NewID 生成审计编号。
func NewID() string {
	b := make([]byte, 12)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// Append 写入并落盘一条记录。返回错误时调用方必须拒绝对应操作。
func (l *Log) Append(rec Record) (Record, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.file == nil {
		if err := l.open(); err != nil {
			return rec, err
		}
	}
	if l.size >= rotateBytes {
		if err := l.rotate(); err != nil {
			return rec, err
		}
	}
	rec.Seq, rec.Prev = l.seq+1, l.last
	rec.Time = time.Now().UTC().Truncate(time.Millisecond)
	if rec.AuditID == "" {
		rec.AuditID = NewID()
	}
	rec.MAC = l.mac(rec)
	line, err := json.Marshal(rec)
	if err != nil {
		return rec, err
	}
	n, err := l.file.Write(append(line, '\n'))
	if err == nil {
		err = l.file.Sync()
	}
	if err != nil {
		// 可能写入了半行。撤回后关闭，下次写入重新打开。
		if n > 0 {
			_ = os.Truncate(l.file.Name(), l.size)
		}
		l.file.Close()
		l.file = nil
		return rec, fmt.Errorf("写入审计日志失败: %w", err)
	}
	l.size += int64(n)
	l.seq, l.last = rec.Seq, rec.MAC
	return rec, nil
}

// ErrUnavailable 表示审计无法写入，操作没有执行。
var ErrUnavailable = errors.New("audit unavailable")

// Perform 先写入操作意图再执行，最后写入结果。审计不可用时操作不会发生。返回审计编号。
func (l *Log) Perform(rec Record, action func() error) (string, error) {
	if rec.AuditID == "" {
		rec.AuditID = NewID()
	}
	rec.Result = "requested"
	if _, err := l.Append(rec); err != nil {
		return "", ErrUnavailable
	}
	err := action()
	rec.Result = "success"
	if err != nil {
		rec.Result = "failed"
	}
	if _, err := l.Append(rec); err != nil {
		slog.Error("审计写入失败", "event", rec.Event, "error", err)
	}
	return rec.AuditID, err
}

func (l *Log) rotate() error {
	name := fmt.Sprintf("audit-%012d.jsonl", l.seq)
	l.file.Close()
	l.file = nil
	if err := os.Rename(filepath.Join(l.dir, currentName), filepath.Join(l.dir, name)); err != nil {
		return err
	}
	return l.open()
}

func (l *Log) mac(rec Record) string {
	rec.MAC = ""
	raw, _ := json.Marshal(rec)
	m := hmac.New(sha256.New, l.key)
	m.Write(raw)
	return hex.EncodeToString(m.Sum(nil))
}

// files 按时间顺序列出全部日志文件，当前文件在最后。
func (l *Log) files() ([]string, error) {
	rotated, err := filepath.Glob(filepath.Join(l.dir, "audit-*.jsonl"))
	if err != nil {
		return nil, err
	}
	slices.Sort(rotated)
	current := filepath.Join(l.dir, currentName)
	if _, err := os.Stat(current); err == nil {
		rotated = append(rotated, current)
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	return rotated, nil
}

// Recent 返回最近的记录，新的在前。
func (l *Log) Recent(limit int) ([]Record, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.recent(limit)
}

// ReadRecent 读取其他服务写入的日志，只读，不核验签名。目录不存在时返回空。
// 对方可能正在写入最后一行，读到半行时稍后再读一次。
func ReadRecent(dir string, limit int) ([]Record, error) {
	l := &Log{dir: dir}
	out, err := l.recent(limit)
	if err != nil {
		time.Sleep(20 * time.Millisecond)
		out, err = l.recent(limit)
	}
	return out, err
}

func (l *Log) recent(limit int) ([]Record, error) {
	files, err := l.files()
	if err != nil {
		return nil, err
	}
	out := []Record{}
	for i := len(files) - 1; i >= 0 && len(out) < limit; i-- {
		var all []Record
		if err := scan(files[i], func(rec Record) error { all = append(all, rec); return nil }); err != nil {
			return nil, err
		}
		slices.Reverse(all)
		out = append(out, all[:min(len(all), limit-len(out))]...)
	}
	return out, nil
}

// Verify 从头校验整条链，返回记录数。
func (l *Log) Verify() (int64, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	files, err := l.files()
	if err != nil {
		return 0, err
	}
	var count int64
	prev := ""
	for _, f := range files {
		err := scan(f, func(rec Record) error {
			count++
			if rec.Seq != count || rec.Prev != prev || !hmac.Equal([]byte(l.mac(rec)), []byte(rec.MAC)) {
				return fmt.Errorf("第 %d 条记录校验失败（seq=%d）", count, rec.Seq)
			}
			prev = rec.MAC
			return nil
		})
		if err != nil {
			return count, err
		}
	}
	return count, nil
}

// Close 关闭日志。
func (l *Log) Close() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.file == nil {
		return nil
	}
	err := l.file.Close()
	l.file = nil
	return err
}

func scan(path string, fn func(Record) error) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 4096), maxLine)
	for sc.Scan() {
		var rec Record
		if err := json.Unmarshal(sc.Bytes(), &rec); err != nil {
			return fmt.Errorf("审计日志包含无法解析的行: %w", err)
		}
		if err := fn(rec); err != nil {
			return err
		}
	}
	return sc.Err()
}

func lastRecord(path string) (Record, bool, error) {
	var rec Record
	f, err := os.Open(path)
	if err != nil {
		return rec, false, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return rec, false, err
	}
	from := max(0, info.Size()-maxLine)
	tail, err := io.ReadAll(io.NewSectionReader(f, from, info.Size()-from))
	if err != nil {
		return rec, false, err
	}
	tail = bytes.TrimRight(tail, "\n")
	if len(tail) == 0 {
		return rec, false, nil
	}
	if err := json.Unmarshal(tail[bytes.LastIndexByte(tail, '\n')+1:], &rec); err != nil {
		return rec, false, fmt.Errorf("审计日志末尾不完整: %w", err)
	}
	return rec, true, nil
}
