package source

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/KingStoning/tjvf/adapter/internal/node"
	"github.com/KingStoning/tjvf/adapter/internal/zabbix"
)

// historyAPI 按监控项返回最后一条历史。
type historyAPI struct {
	rows  map[string]string
	calls int
}

func (h *historyAPI) Batch(_ context.Context, _ string, calls ...zabbix.Call) error {
	h.calls++
	for _, c := range calls {
		raw := h.rows[c.Params.(map[string]any)["itemids"].(string)]
		if raw == "" {
			raw = "[]"
		}
		if err := json.Unmarshal([]byte(raw), c.Out); err != nil {
			return err
		}
	}
	return nil
}

// 失联超过 Zabbix 最新值窗口后，仍显示最后一次的来源地址，而不是接入时的地址。
func TestLongLostHostKeepsLastAddress(t *testing.T) {
	api := &historyAPI{rows: map[string]string{
		"1": `[]`, "2": `[{"clock":"1700000000","value":"1"}]`, "3": `[{"clock":"1699999000","value":"203.0.113.77"}]`}}
	s := New(api, func() (string, error) { return "t", nil }, []string{"VPS"}, time.Second)
	for range 2 { // 第二次来自缓存
		h := &node.Host{HostID: "10", ObservedIP: "198.51.100.7", Items: map[node.Metric]node.Item{
			node.Heartbeat: {ID: "1", ValueType: 3}, node.LastReport: {ID: "2", ValueType: 3}, node.SrcIP: {ID: "3", ValueType: 1, Supported: true}}}
		if err := s.resolveArchived(context.Background(), "t", map[string]*node.Host{"10": h}); err != nil {
			t.Fatal(err)
		}
		if ip, manual := h.Address(); ip != "203.0.113.77" || manual || h.ArchivedReport != 1700000000 {
			t.Errorf("%q %v %d", ip, manual, h.ArchivedReport)
		}
	}
	if api.calls != 1 {
		t.Errorf("calls = %d", api.calls)
	}
}
