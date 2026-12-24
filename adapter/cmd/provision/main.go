// provision 初始化监控中心，并按授权清单登记设备与访客。
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"strings"
	"time"

	"github.com/KingStoning/tjvf/adapter/internal/config"
	"github.com/KingStoning/tjvf/adapter/internal/onboard"
	"github.com/KingStoning/tjvf/adapter/internal/provision"
)

const usage = `用法：
  provision init                      初始化或校正监控中心，可重复执行
  provision device --id ... --name ...  登记一台设备，凭据只输出一次
  provision viewer --name ... --groups 旧固件,VPS  创建只读访客，密码从标准输入读取
  provision admin --name ...            创建另一个管理员，例如升级审批人，密码从标准输入读取
  provision inventory [--compare 文件]  导出升级核对清单，或与升级前的清单比较。只读，由 scripts/upgrade.sh 调用
`

func main() {
	slog.SetDefault(slog.New(slog.NewTextHandler(os.Stderr, nil)))
	if err := run(os.Args[1:]); err != nil {
		slog.Error("执行失败", "error", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	if len(args) == 0 {
		fmt.Fprint(os.Stderr, usage)
		return errors.New("缺少子命令")
	}
	var c config.Loader
	url := c.String("ZABBIX_API_URL", "")
	super := c.Secret("ZABBIX_ADMIN_PASSWORD")
	runner := provision.NewRunner(url, 60*time.Second)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()

	if args[0] == "init" {
		cfg := provision.Config{
			SuperPassword: super,
			PanelAdmin:    c.String("PANEL_ADMIN_USER", "panel-admin"),
			PanelPassword: c.Secret("PANEL_ADMIN_PASSWORD"),
			DisplayGroups: c.List("DISPLAY_GROUPS", "旧固件,新固件,VPS"),
			TemplateDir:   c.String("TEMPLATE_DIR", "/templates"),
			TokenOut:      c.String("ZABBIX_TOKEN_FILE", ""),
			AssistOut:     c.Optional("ZABBIX_ASSIST_TOKEN_FILE"),
			AuditKeyOut:   c.Optional("OPERATIONS_AUDIT_KEY_FILE"),
		}
		if c.Optional("AGENT_ENROLL_PSK_FILE") != "" {
			cfg.EnrollPSK = c.Secret("AGENT_ENROLL_PSK")
		}
		gateways, err := provision.ParseGateways(c.List("GATEWAYS", ""))
		if err := errors.Join(c.Err(), err); err != nil {
			return err
		}
		cfg.Gateways = gateways
		return runner.Init(ctx, cfg)
	}
	if err := c.Err(); err != nil {
		return err
	}

	fs := flag.NewFlagSet(args[0], flag.ContinueOnError)
	switch args[0] {
	case "device":
		var d onboard.Device
		fs.StringVar(&d.ID, "id", "", "稳定设备 ID")
		fs.StringVar(&d.Name, "name", "", "展示别名")
		fs.StringVar(&d.Group, "group", "", "展示分组")
		fs.StringVar(&d.Kind, "type", "collector", "collector、agent、snmpv3 或 ping")
		fs.StringVar(&d.Gateway, "gateway", "", "所属采集网关 ID")
		fs.StringVar(&d.GatewayAddr, "gateway-addr", "", "允许写入的网关地址，留空使用模板默认的内网范围")
		fs.IntVar(&d.Interval, "interval", 60, "采样周期（秒）")
		fs.StringVar(&d.Mount, "mount", "", "数据分区挂载点")
		fs.StringVar(&d.Interface, "iface", "", "业务网卡")
		fs.StringVar(&d.Address, "address", "", "SNMP 或可达性检查的地址")
		fs.BoolVar(&d.Verified, "verified", false, "已完成实机核验")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		if d.Name == "" {
			d.Name = d.ID
		}
		if err := runner.Login(ctx, super); err != nil {
			return err
		}
		defer runner.Logout(ctx)
		creds, err := runner.AddDevice(ctx, d)
		if err != nil {
			return err
		}
		enc := json.NewEncoder(os.Stdout)
		enc.SetEscapeHTML(false)
		return enc.Encode(creds)
	case "viewer", "admin":
		name := fs.String("name", "", "用户名")
		groups := fs.String("groups", "", "展示分组，逗号分隔，仅用于访客")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		var password string
		if _, err := fmt.Fscanln(os.Stdin, &password); err != nil {
			return errors.New("请从标准输入提供初始密码")
		}
		if err := runner.Login(ctx, super); err != nil {
			return err
		}
		defer runner.Logout(ctx)
		if args[0] == "admin" {
			return runner.AddAdmin(ctx, *name, password)
		}
		return runner.AddViewer(ctx, *name, password, strings.Split(*groups, ","))
	case "inventory":
		data := fs.String("data", "/data", "状态文件所在目录")
		compare := fs.String("compare", "", "升级前的清单，- 表示从标准输入读取")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		return inventory(ctx, runner, super, *data, *compare)
	default:
		fmt.Fprint(os.Stderr, usage)
		return fmt.Errorf("未知子命令 %q", args[0])
	}
}

// inventory 把清单写到标准输出，数量写到标准错误。比较时只输出不符之处。
func inventory(ctx context.Context, runner *provision.Runner, super, data, compare string) error {
	var before *provision.Inventory
	if compare != "" {
		in := os.Stdin
		if compare != "-" {
			f, err := os.Open(compare)
			if err != nil {
				return err
			}
			defer f.Close()
			in = f
		}
		if err := json.NewDecoder(in).Decode(&before); err != nil {
			return fmt.Errorf("无法读取升级前的清单: %w", err)
		}
	}
	if err := runner.Login(ctx, super); err != nil {
		return err
	}
	defer runner.Logout(ctx)
	now, err := runner.Inventory(ctx, data, before)
	if err != nil {
		return err
	}
	fmt.Fprintln(os.Stderr, now.Summary())
	if before == nil {
		return json.NewEncoder(os.Stdout).Encode(now)
	}
	problems := provision.Compare(before, now)
	for _, p := range problems {
		fmt.Println("不符  " + p)
	}
	if len(problems) > 0 {
		return fmt.Errorf("与升级前相比有 %d 处不符，请停止发布并核对", len(problems))
	}
	fmt.Println("一致  设备、分组、告警规则、权限、密钥、网关登记与历史抽样均与升级前相同")
	return nil
}
