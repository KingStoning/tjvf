// Command simulator 以 HTTPS 提供模拟的更新平台，供端到端测试与本地演示使用。它不改动任何设备。
//
// 平台内容由 -state 指定的 JSON 文件给出。/control 只供测试脚本调整行为与查看任务，不属于更新服务接口。
package main

import (
	"encoding/json"
	"flag"
	"log"
	"net/http"
	"os"
	"time"

	"github.com/KingStoning/tjvf/adapter/internal/updater"
	"github.com/KingStoning/tjvf/adapter/internal/updater/updatertest"
)

type control struct {
	Devices  []*updater.Device  `json:"devices"`
	Releases []*updater.Release `json:"releases"`
	Behavior map[string]string  `json:"behavior"`
	Down     *bool              `json:"down"`
	Lose     *int               `json:"lose"`
	Mute     *int               `json:"mute"`
	QueueSec *int               `json:"queueSec"`
	RunSec   *int               `json:"runSec"`
	Finish   []struct {
		Key     string `json:"key"`
		Version string `json:"version"`
	} `json:"finish"`
}

func apply(p *updatertest.Platform, c *control) {
	p.Change(func(p *updatertest.Platform) {
		for _, d := range c.Devices {
			p.Devices[d.NodeID] = d
		}
		for _, r := range c.Releases {
			p.Releases[r.ID] = r
		}
		for id, b := range c.Behavior {
			p.Behavior[id] = b
		}
		if c.Down != nil {
			p.Down = *c.Down
		}
		if c.Lose != nil {
			p.Lose = *c.Lose
		}
		if c.Mute != nil {
			p.Mute = *c.Mute
		}
		if c.QueueSec != nil {
			p.QueueFor = time.Duration(*c.QueueSec) * time.Second
		}
		if c.RunSec != nil {
			p.RunFor = time.Duration(*c.RunSec) * time.Second
		}
	})
	for _, f := range c.Finish {
		p.Finish(f.Key, f.Version)
	}
}

func main() {
	listen := flag.String("listen", ":8443", "监听地址")
	ctl := flag.String("control", "127.0.0.1:8444", "测试控制接口的监听地址，不要对外开放")
	cert, key := flag.String("cert", "", "证书"), flag.String("key", "", "私钥")
	flag.Parse()
	p := updatertest.New(time.Now)
	go func() {
		log.Fatal(http.ListenAndServe(*ctl, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method == http.MethodPost {
				var c control
				dec := json.NewDecoder(r.Body)
				dec.DisallowUnknownFields()
				if err := dec.Decode(&c); err != nil {
					http.Error(w, err.Error(), http.StatusBadRequest)
					return
				}
				apply(p, &c)
			}
			var raw []byte
			p.Change(func(p *updatertest.Platform) {
				raw, _ = json.Marshal(map[string]any{"jobs": p.Jobs, "executed": p.Executed, "devices": p.Devices})
			})
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write(raw)
		})))
	}()
	log.Println("模拟更新平台已启动，只用于测试")
	if *cert == "" {
		log.Println("缺少证书")
		os.Exit(1)
	}
	log.Fatal(http.ListenAndServeTLS(*listen, *cert, *key, p))
}
