package provision

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/KingStoning/tjvf/adapter/internal/assist"
	"github.com/KingStoning/tjvf/adapter/internal/zabbix"
)

// Inventory 是升级前后用来比较的清单。只含编号、名称、摘要与数量，不含密钥与密码。
type Inventory struct {
	TakenAt time.Time              `json:"takenAt"`
	Zabbix  string                 `json:"zabbix"`
	Devices map[string]DeviceEntry `json:"devices"`
	Rules   map[string]string      `json:"rules"`   // 告警规则、通知动作与维护期 -> 内容摘要
	Rights  map[string][]string    `json:"rights"`  // 角色、用户组与账号 -> 权限
	Keys    map[string][]string    `json:"keys"`    // AI 接入密钥 -> 权限、分组与有效期
	Gateway map[string]string      `json:"gateway"` // 网关登记的设备 -> 密钥摘要
	History []Sample               `json:"history"`
}

// DeviceEntry 描述一台设备。
type DeviceEntry struct {
	HostID     string   `json:"hostId"` // 历史数据以它为键，改变即丢失历史
	Name       string   `json:"name"`
	Status     string   `json:"status"`
	Groups     []string `json:"groups"`
	Templates  []string `json:"templates"`
	Tags       []string `json:"tags"`
	LastReport int64    `json:"lastReport"`
	Interval   int64    `json:"interval"`
}

// Sample 是一个历史数据点。
type Sample struct {
	ItemID string `json:"itemId"`
	Type   int    `json:"type"`
	Clock  int64  `json:"clock"`
	Value  string `json:"value"`
}

const (
	sampleDevices = 100 // 抽取历史的设备数
	sampleEach    = 3   // 每个项目抽取的点数
	batchCalls    = 50
)

type named struct {
	Name string `json:"name"`
}

func names(rows []named) []string {
	out := []string{}
	for _, r := range rows {
		out = append(out, r.Name)
	}
	slices.Sort(out)
	return out
}

func digest(v any) string {
	raw, _ := json.Marshal(v)
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:8])
}

// Inventory 导出清单。before 非空时按其中的抽样点重新读取历史，用于确认历史没有丢失。
// dataDir 下须有 assist/assist.json、enrolled/registry.json 与 registry/registry.json。
func (r *Runner) Inventory(ctx context.Context, dataDir string, before *Inventory) (*Inventory, error) {
	inv := &Inventory{TakenAt: time.Now().UTC().Truncate(time.Second), Devices: map[string]DeviceEntry{}, Rules: map[string]string{},
		Rights: map[string][]string{}, Keys: map[string][]string{}, Gateway: map[string]string{}, History: []Sample{}}
	if err := r.api.Do(ctx, "", "apiinfo.version", []string{}, &inv.Zabbix); err != nil {
		return nil, err
	}
	beats, err := r.inventoryDevices(ctx, inv)
	if err != nil {
		return nil, err
	}
	if err := r.inventoryRules(ctx, inv); err != nil {
		return nil, err
	}
	if err := r.inventoryRights(ctx, inv); err != nil {
		return nil, err
	}
	if before == nil {
		err = r.sampleHistory(ctx, inv, beats)
	} else {
		err = r.rereadHistory(ctx, inv, before.History)
	}
	if err != nil {
		return nil, err
	}
	return inv, inventoryFiles(inv, dataDir)
}

type itemRef struct {
	ID        string `json:"itemid"`
	HostID    string `json:"hostid"`
	ValueType string `json:"value_type"`
	LastClock string `json:"lastclock"`
	Tags      []struct {
		Tag   string `json:"tag"`
		Value string `json:"value"`
	} `json:"tags"`
}

func (r *Runner) inventoryDevices(ctx context.Context, inv *Inventory) ([]itemRef, error) {
	var hosts []struct {
		HostID    string  `json:"hostid"`
		Host      string  `json:"host"`
		Name      string  `json:"name"`
		Status    string  `json:"status"`
		Groups    []named `json:"hostgroups"`
		Templates []named `json:"parentTemplates"`
		Tags      []struct {
			Tag   string `json:"tag"`
			Value string `json:"value"`
		} `json:"tags"`
	}
	err := r.call(ctx, "host.get", map[string]any{"output": []string{"hostid", "host", "name", "status"}, "selectHostGroups": []string{"name"},
		"selectParentTemplates": []string{"name"}, "selectTags": []string{"tag", "value"}}, &hosts)
	if err != nil {
		return nil, err
	}
	var items []itemRef
	err = r.call(ctx, "item.get", map[string]any{"output": []string{"itemid", "hostid", "value_type", "lastclock"}, "selectTags": []string{"tag", "value"}, "evaltype": 2,
		"tags": []map[string]any{{"tag": "metric", "value": "heartbeat", "operator": 1}, {"tag": "metric", "value": "reachable", "operator": 1}, {"tag": "metric", "value": "cpu_pct", "operator": 1}}}, &items)
	if err != nil {
		return nil, err
	}
	last := map[string]int64{}
	for _, it := range items {
		if clock, _ := strconv.ParseInt(it.LastClock, 10, 64); it.metric() != "cpu_pct" {
			last[it.HostID] = max(last[it.HostID], clock)
		}
	}
	for _, h := range hosts {
		d := DeviceEntry{HostID: h.HostID, Name: h.Name, Status: h.Status, Groups: names(h.Groups), Templates: names(h.Templates), Tags: []string{}, LastReport: last[h.HostID], Interval: 60}
		for _, t := range h.Tags {
			d.Tags = append(d.Tags, t.Tag+"="+t.Value)
			if t.Tag == "interval" {
				d.Interval, _ = strconv.ParseInt(t.Value, 10, 64)
			}
		}
		slices.Sort(d.Tags)
		inv.Devices[h.Host] = d
	}
	// 最近上报的设备优先，最能说明历史是否仍可读取。
	slices.SortFunc(items, func(a, b itemRef) int { return strings.Compare(b.LastClock, a.LastClock) })
	return items, nil
}

func (it *itemRef) metric() string {
	for _, t := range it.Tags {
		if t.Tag == "metric" {
			return t.Value
		}
	}
	return ""
}

func (r *Runner) inventoryRules(ctx context.Context, inv *Inventory) error {
	for _, templated := range []bool{true, false} {
		var rows []struct {
			Description string `json:"description"`
			Expression  string `json:"expression"`
			Recovery    string `json:"recovery_expression"`
			Priority    string `json:"priority"`
			Status      string `json:"status"`
			Hosts       []struct {
				Host string `json:"host"`
			} `json:"hosts"`
			Dependencies []struct {
				Description string `json:"description"`
			} `json:"dependencies"`
			Tags any `json:"tags"`
		}
		err := r.call(ctx, "trigger.get", map[string]any{"output": []string{"description", "expression", "recovery_expression", "priority", "status"}, "templated": templated,
			"expandExpression": true, "selectHosts": []string{"host"}, "selectDependencies": []string{"description"}, "selectTags": []string{"tag", "value"}}, &rows)
		if err != nil {
			return err
		}
		for _, t := range rows {
			owner := "" // 用不变的编号，设备改名不影响规则的比较
			for _, h := range t.Hosts {
				owner += h.Host + " "
			}
			t.Hosts = nil
			inv.Rules["触发器 "+owner+"/ "+t.Description] = digest(t)
		}
	}
	for _, kind := range []struct{ method, label string }{{"action.get", "动作"}, {"maintenance.get", "维护期"}} {
		var rows []map[string]any
		params := map[string]any{"output": "extend"}
		if kind.method == "action.get" {
			params["selectFilter"], params["selectOperations"], params["selectRecoveryOperations"] = "extend", "extend", "extend"
		}
		if err := r.call(ctx, kind.method, params, &rows); err != nil {
			return err
		}
		for _, row := range rows {
			inv.Rules[fmt.Sprintf("%s %v", kind.label, row["name"])] = digest(row)
		}
	}
	return nil
}

func (r *Runner) inventoryRights(ctx context.Context, inv *Inventory) error {
	type right struct {
		ID         string `json:"id"`
		Permission string `json:"permission"`
	}
	var roles []struct {
		Name  string `json:"name"`
		Type  string `json:"type"`
		Rules struct {
			Access string   `json:"api.access"`
			Mode   string   `json:"api.mode"`
			API    []string `json:"api"`
		} `json:"rules"`
	}
	var usergroups []struct {
		Name      string  `json:"name"`
		GUI       string  `json:"gui_access"`
		Status    string  `json:"users_status"`
		Hosts     []right `json:"hostgroup_rights"`
		Templates []right `json:"templategroup_rights"`
	}
	var users []struct {
		Username string  `json:"username"`
		Role     named   `json:"role"`
		Groups   []named `json:"usrgrps"`
	}
	for _, c := range []struct {
		method string
		params map[string]any
		out    any
	}{
		{"role.get", map[string]any{"output": []string{"name", "type"}, "selectRules": "extend"}, &roles},
		{"usergroup.get", map[string]any{"output": []string{"name", "gui_access", "users_status"}, "selectHostGroupRights": "extend", "selectTemplateGroupRights": "extend"}, &usergroups},
		{"user.get", map[string]any{"output": []string{"username"}, "selectRole": []string{"name"}, "selectUsrgrps": []string{"name"}}, &users},
	} {
		if err := r.call(ctx, c.method, c.params, c.out); err != nil {
			return err
		}
	}
	for _, v := range roles {
		out := []string{"类型 " + v.Type, "接口 " + v.Rules.Access + "/" + v.Rules.Mode}
		for _, m := range v.Rules.API {
			out = append(out, "允许 "+m)
		}
		inv.Rights["角色 "+v.Name] = sorted(out)
	}
	for _, v := range usergroups {
		out := []string{"界面 " + v.GUI, "状态 " + v.Status}
		for _, x := range v.Hosts {
			out = append(out, "主机组 "+x.ID+"="+x.Permission)
		}
		for _, x := range v.Templates {
			out = append(out, "模板组 "+x.ID+"="+x.Permission)
		}
		inv.Rights["用户组 "+v.Name] = sorted(out)
	}
	for _, v := range users {
		out := []string{"角色 " + v.Role.Name}
		for _, g := range v.Groups {
			out = append(out, "用户组 "+g.Name)
		}
		inv.Rights["账号 "+v.Username] = sorted(out)
	}
	return nil
}

func sorted(v []string) []string { slices.Sort(v); return v }

type historyRow struct {
	Clock string `json:"clock"`
	Value string `json:"value"`
}

// history 批量读取历史。params 逐项给出条件，返回值与之对应。
func (r *Runner) history(ctx context.Context, params []map[string]any) ([][]historyRow, error) {
	out := make([][]historyRow, len(params))
	for from := 0; from < len(params); from += batchCalls {
		var calls []zabbix.Call
		for i := from; i < min(from+batchCalls, len(params)); i++ {
			calls = append(calls, zabbix.Call{Method: "history.get", Params: params[i], Out: &out[i]})
		}
		if err := r.api.Batch(ctx, r.token, calls...); err != nil {
			return nil, err
		}
	}
	return out, nil
}

func (r *Runner) sampleHistory(ctx context.Context, inv *Inventory, items []itemRef) error {
	items = slices.DeleteFunc(items, func(it itemRef) bool { return it.LastClock == "0" })
	items = items[:min(len(items), sampleDevices)]
	var params []map[string]any
	for _, it := range items {
		// 避开最近一分钟，这段时间的数据可能还没有写完。
		params = append(params, map[string]any{"output": []string{"clock", "value"}, "history": it.ValueType, "itemids": it.ID,
			"time_till": inv.TakenAt.Add(-time.Minute).Unix(), "sortfield": "clock", "sortorder": "DESC", "limit": sampleEach})
	}
	rows, err := r.history(ctx, params)
	if err != nil {
		return err
	}
	for i, it := range items {
		kind, _ := strconv.Atoi(it.ValueType)
		for _, row := range rows[i] {
			clock, _ := strconv.ParseInt(row.Clock, 10, 64)
			inv.History = append(inv.History, Sample{it.ID, kind, clock, row.Value})
		}
	}
	return nil
}

func (r *Runner) rereadHistory(ctx context.Context, inv *Inventory, want []Sample) error {
	var params []map[string]any
	for _, s := range want {
		params = append(params, map[string]any{"output": []string{"clock", "value"}, "history": s.Type, "itemids": s.ItemID, "time_from": s.Clock, "time_till": s.Clock})
	}
	rows, err := r.history(ctx, params)
	if err != nil {
		return err
	}
	for i, s := range want {
		for _, row := range rows[i] {
			inv.History = append(inv.History, Sample{s.ItemID, s.Type, s.Clock, row.Value})
		}
	}
	return nil
}

func inventoryFiles(inv *Inventory, dir string) error {
	// 文件缺失必须报错：当作“没有内容”会让前后比较失去意义。
	read := func(name string, out any) error {
		raw, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			return err
		}
		return json.Unmarshal(raw, out)
	}
	var state struct {
		Keys []assist.Key `json:"keys"`
	}
	if err := read("assist/assist.json", &state); err != nil {
		return fmt.Errorf("读取 AI 接入信息: %w", err)
	}
	for _, k := range state.Keys {
		out := []string{"到期 " + k.ExpiresAt.Format(time.RFC3339), "摘要 " + digest(k.Hash)}
		for _, s := range k.Scopes {
			out = append(out, "权限 "+s)
		}
		for _, g := range k.Groups {
			out = append(out, "分组 "+g)
		}
		if k.RevokedAt != nil {
			out = append(out, "已撤销")
		}
		inv.Keys["密钥 "+k.ID] = sorted(out)
	}
	for _, name := range []string{"enrolled/registry.json", "registry/registry.json"} {
		var reg struct {
			Devices []struct {
				ID  string `json:"id"`
				Key string `json:"key"`
			} `json:"devices"`
		}
		if err := read(name, &reg); err != nil {
			return fmt.Errorf("读取网关登记表: %w", err)
		}
		for _, d := range reg.Devices {
			inv.Gateway[d.ID] = digest(d.Key)
		}
	}
	return nil
}

// Summary 返回可以显示在屏幕上的数量，不含设备编号与名称。
func (inv *Inventory) Summary() string {
	kinds := map[string]int{}
	active := 0
	for _, d := range inv.Devices {
		if d.Status == "0" {
			active++
			kinds[strings.Join(d.Templates, "+")]++
		}
	}
	var parts []string
	for _, k := range slices.Sorted(maps.Keys(kinds)) {
		parts = append(parts, fmt.Sprintf("%s %d", k, kinds[k]))
	}
	return fmt.Sprintf("Zabbix %s；主机 %d 台，启用 %d 台（%s）；告警规则 %d 条；权限 %d 项；AI 密钥 %d 个；网关登记 %d 台；历史抽样 %d 点",
		inv.Zabbix, len(inv.Devices), active, strings.Join(parts, "、"), len(inv.Rules), len(inv.Rights), len(inv.Keys), len(inv.Gateway), len(inv.History))
}

// Compare 逐项比较升级前后的清单，返回全部不符之处。为空表示通过。
func Compare(before, after *Inventory) []string {
	problems := []string{}
	bad := func(format string, a ...any) { problems = append(problems, fmt.Sprintf(format, a...)) }
	silent := 0
	for _, id := range slices.Sorted(maps.Keys(before.Devices)) {
		b := before.Devices[id]
		a, ok := after.Devices[id]
		switch {
		case !ok:
			bad("设备丢失：%s", id)
			continue
		case a.HostID != b.HostID:
			bad("设备被重建，历史已断开：%s", id)
		case a.Name != b.Name || a.Status != b.Status || !slices.Equal(a.Groups, b.Groups) || !slices.Equal(a.Templates, b.Templates) || !slices.Equal(a.Tags, b.Tags):
			bad("设备信息变化：%s", id)
		}
		if a.LastReport < b.LastReport {
			bad("最近上报时间倒退：%s", id)
		}
		// 升级前仍在按时上报的设备，升级后应继续上报。
		if b.LastReport > 0 && b.Status == "0" && before.TakenAt.Unix()-b.LastReport <= 3*b.Interval && a.LastReport <= b.LastReport {
			silent++
		}
	}
	if silent > 0 {
		bad("升级后还没有收到新上报的设备：%d 台。刚升级完时请等待几分钟再比较", silent)
	}
	for _, id := range slices.Sorted(maps.Keys(before.Rules)) {
		if got, ok := after.Rules[id]; !ok {
			bad("告警规则丢失：%s", id)
		} else if got != before.Rules[id] {
			bad("告警规则变化：%s", id)
		}
	}
	for _, set := range []struct {
		what   string
		before map[string][]string
		after  map[string][]string
	}{{"权限", before.Rights, after.Rights}, {"密钥", before.Keys, after.Keys}} {
		for _, id := range slices.Sorted(maps.Keys(set.after)) {
			old, ok := set.before[id]
			if !ok {
				bad("%s扩大：新增了 %s", set.what, id)
				continue
			}
			for _, x := range set.after[id] {
				if !slices.Contains(old, x) {
					bad("%s扩大或变化：%s，新增 %s", set.what, id, x)
				}
			}
		}
		for _, id := range slices.Sorted(maps.Keys(set.before)) {
			got, ok := set.after[id]
			if !ok {
				bad("%s丢失：%s", set.what, id)
				continue
			}
			for _, x := range set.before[id] {
				if !slices.Contains(got, x) {
					bad("%s减少：%s，缺少 %s", set.what, id, x)
				}
			}
		}
	}
	for _, id := range slices.Sorted(maps.Keys(before.Gateway)) {
		if after.Gateway[id] != before.Gateway[id] {
			bad("网关登记丢失或密钥变化：%s", id)
		}
	}
	lost := 0
	for _, s := range before.History {
		if !slices.Contains(after.History, s) {
			lost++
		}
	}
	if lost > 0 {
		bad("历史抽样有 %d 点丢失或数值不同", lost)
	}
	return problems
}
