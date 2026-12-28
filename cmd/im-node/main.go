package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"im-xiaoming/internal/config"
	"im-xiaoming/internal/remote"
)

var defaultServer string // optional build-time default via -ldflags "-X main.defaultServer=https://..."

func main() {
	var cfg remote.AgentConfig
	serverDefault := strings.TrimSpace(defaultServer)
	if serverDefault == "" {
		serverDefault = strings.TrimSpace(os.Getenv("IM_XIAOMING_SERVER"))
	}
	flag.StringVar(&cfg.Server, "server", serverDefault, "小明服务地址（可通过 --server 或 IM_XIAOMING_SERVER 指定）")
	flag.StringVar(&cfg.Code, "code", "", "一次性配对码（留空则交互输入）")
	flag.StringVar(&cfg.Name, "name", "", "设备显示名称")
	flag.BoolVar(&cfg.ApproveAll, "approve-all", false, "预先授权本次会话的全部运维请求")
	showVersion := flag.Bool("version", false, "显示版本")
	flag.Parse()
	if *showVersion {
		fmt.Println(config.Version)
		return
	}
	if flag.NArg() != 0 {
		fmt.Fprintln(os.Stderr, "不接受位置参数，请使用 --code 输入配对码")
		os.Exit(2)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := remote.RunAgent(ctx, cfg); err != nil {
		fmt.Fprintln(os.Stderr, "im-node:", err)
		os.Exit(1)
	}
}
