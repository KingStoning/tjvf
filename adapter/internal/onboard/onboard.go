// Package onboard 提供初始化工具与身份服务共用的设备接入操作。
package onboard

import (
	"context"
	"errors"
	"regexp"

	"github.com/KingStoning/tjvf/adapter/internal/zabbix"
)

// 平台使用的主机组。
const (
	GroupPending    = "待审核"
	GroupGateway    = "采集网关"
	GroupCenter     = "中心端"
	GroupDiscovered = "Discovered hosts" // Zabbix 自动注册的默认分组
)

// IDPattern 限定稳定设备 ID 的字符，保证可安全用于地址与日志。
var IDPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)

// ErrNoTemplate 表示设备或网关没有关联采集模板。
var ErrNoTemplate = errors.New("设备尚未关联采集模板")

// ErrNoGateway 表示网关主机不存在或没有关联网关模板。
var ErrNoGateway = errors.New("采集网关不存在")

// API 是本包需要的 Zabbix 调用能力。
type API interface {
	Do(ctx context.Context, token, method string, params, out any) error
}

// LinkGateway 让设备的失联触发器依赖网关的失联触发器，网关故障时不再批量告警。
// gatewayID 为空时清除依赖。
func LinkGateway(ctx context.Context, api API, token, hostID, gatewayID string) error {
	device, err := eventTrigger(ctx, api, token, map[string]any{"hostids": hostID}, "device_lost")
	if err != nil {
		return err
	}
	if device == "" {
		return ErrNoTemplate
	}
	deps := []map[string]string{}
	if gatewayID != "" {
		gw, err := eventTrigger(ctx, api, token, map[string]any{"host": gatewayID}, "gateway_lost")
		if err != nil {
			return err
		}
		if gw == "" {
			return ErrNoGateway
		}
		deps = append(deps, map[string]string{"triggerid": gw})
	}
	return api.Do(ctx, token, "trigger.update", map[string]any{"triggerid": device, "dependencies": deps}, nil)
}

func eventTrigger(ctx context.Context, api API, token string, params map[string]any, event string) (string, error) {
	params["output"] = []string{"triggerid"}
	params["tags"] = []map[string]any{{"tag": "event", "value": event, "operator": 1}}
	var rows []struct {
		ID string `json:"triggerid"`
	}
	if err := api.Do(ctx, token, "trigger.get", params, &rows); err != nil || len(rows) == 0 {
		return "", err
	}
	return rows[0].ID, nil
}

var _ API = (*zabbix.Client)(nil)
