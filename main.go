package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"syscall"
	"time"

	qrcode "github.com/skip2/go-qrcode"

	"github.com/nanokaema0606-boop/lan-llm-bridge/internal/admin"
	"github.com/nanokaema0606-boop/lan-llm-bridge/internal/config"
	"github.com/nanokaema0606-boop/lan-llm-bridge/internal/models"
	"github.com/nanokaema0606-boop/lan-llm-bridge/internal/netutil"
	"github.com/nanokaema0606-boop/lan-llm-bridge/internal/proxy"
	"github.com/nanokaema0606-boop/lan-llm-bridge/internal/runner"
)

func main() {
	configPath := flag.String("config", "", "配置文件路径（默认保存在程序所在目录的 config.json）")
	gatewayPort := flag.Int("gateway-port", 0, "覆盖 API 网关端口（默认使用配置文件或 8787）")
	adminPort := flag.Int("admin-port", 0, "覆盖本机控制台端口（默认使用配置文件或 8788）")
	noBrowser := flag.Bool("no-browser", false, "启动时不自动打开浏览器控制台")
	flag.Parse()

	resolvedCfgPath := resolveConfigPath(*configPath)
	store, created, err := config.LoadOrCreate(resolvedCfgPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "启动失败（读取配置出错）：%v\n", err)
		os.Exit(1)
	}

	if *gatewayPort > 0 || *adminPort > 0 {
		_, err = store.Update(func(cfg *config.Config) error {
			if *gatewayPort > 0 {
				cfg.GatewayPort = *gatewayPort
			}
			if *adminPort > 0 {
				cfg.AdminPort = *adminPort
			}
			return nil
		})
		if err != nil {
			fmt.Fprintf(os.Stderr, "启动失败（更新端口失败）：%v\n", err)
			os.Exit(1)
		}
	}

	tokens := &proxy.PairTokenManager{}
	gateway, err := proxy.NewGateway(store, tokens)
	if err != nil {
		fmt.Fprintf(os.Stderr, "启动失败（初始化网关出错）：%v\n", err)
		os.Exit(1)
	}
	if err := gateway.Start(); err != nil {
		fmt.Fprintf(os.Stderr, "启动失败：%v\n", err)
		os.Exit(1)
	}

	cfgInit := store.Get()
	enginePath, engineFound := runner.FindEngine(cfgInit.EnginePath)
	modelRunner := runner.New(enginePath)

	adminSrv := admin.NewServer(store, gateway, tokens, modelRunner)
	if err := adminSrv.Start(); err != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		_ = gateway.Stop(ctx)
		cancel()
		fmt.Fprintf(os.Stderr, "启动失败：%v\n", err)
		os.Exit(1)
	}

	autoStartMsg := ""
	if cfgInit.AutoStartModel != "" && engineFound {
		if info, statErr := os.Stat(cfgInit.AutoStartModel); statErr == nil && !info.IsDir() {
			alias := cfgInit.AutoStartAlias
			if alias == "" {
				alias = models.SuggestAlias(filepath.Base(cfgInit.AutoStartModel))
			}
			port := cfgInit.RunnerPort
			if port <= 0 {
				port = config.DefaultRunnerPort
			}
			startErr := modelRunner.Start(runner.Options{
				ModelPath:       cfgInit.AutoStartModel,
				Alias:           alias,
				CtxSize:         cfgInit.AutoStartCtx,
				GPULayers:       cfgInit.AutoStartGPULayers,
				Port:            port,
				DisableThinking: cfgInit.AutoStartDisableThinking,
				SingleSlot:      cfgInit.AutoStartSingleSlot,
				MoECacheFit:     cfgInit.AutoStartMoECacheFit,
				EnableMTP:       cfgInit.AutoStartEnableMTP,
				KVQuant:         cfgInit.AutoStartKVQuant,
				PLEPath:         cfgInit.AutoStartPLEPath,
				ExtraArgs:       cfgInit.AutoStartExtraArgs,
			})
			if startErr != nil {
				autoStartMsg = "自动加载模型失败：" + startErr.Error()
			} else {
				autoStartMsg = fmt.Sprintf("正在后台自动加载模型：%s（端口 %d）", alias, port)
				_, _ = store.Update(func(c *config.Config) error {
					c.BackendType = "llamacpp"
					c.BackendURL = runner.BackendURL(port)
					return nil
				})
			}
		}
	}

	cfg := store.Get()
	ifaces := netutil.DetectLANIPs()
	lanIP := netutil.PickBestLANIP(ifaces, cfg.SelectedLANIP)
	consoleURL := fmt.Sprintf("http://127.0.0.1:%d", cfg.AdminPort)
	apiURL := fmt.Sprintf("http://%s:%d/v1", lanIP, cfg.GatewayPort)

	token, _, tokenErr := tokens.GetOrCreate(false)
	setupURL := fmt.Sprintf("http://%s:%d/setup?t=%s", lanIP, cfg.GatewayPort, token)

	fmt.Println("====================================================")
	fmt.Println("  LAN LLM Bridge 已启动（本地模型局域网 API 网关）")
	fmt.Println("====================================================")
	if created {
		fmt.Printf("  已自动生成配置文件：%s\n", store.Path())
	} else {
		fmt.Printf("  配置文件：%s\n", store.Path())
	}
	fmt.Printf("  电脑控制台（仅本机）：%s\n", consoleURL)
	fmt.Printf("  手机 API 地址：%s\n", apiURL)
	fmt.Printf("  API 密钥：%s\n", cfg.APIKey)
	fmt.Printf("  当前模型后端：%s\n", cfg.BackendURL)
	if engineFound {
		fmt.Printf("  内置推理引擎：已就绪（%s）\n", enginePath)
	}
	if autoStartMsg != "" {
		fmt.Printf("  %s\n", autoStartMsg)
	}
	if cfg.LANEnabled {
		fmt.Println("  访问模式：仅允许局域网 IP + API 密钥")
	} else {
		fmt.Println("  访问模式：仅本机（可在控制台开启局域网）")
	}
	fmt.Println("----------------------------------------------------")
	if tokenErr == nil {
		if q, qErr := qrcode.New(setupURL, qrcode.Medium); qErr == nil {
			fmt.Println("  用手机扫码打开一键配置页（10 分钟有效）：")
			fmt.Println(q.ToSmallString(false))
		}
	}
	fmt.Println("  提示：保持本窗口打开即可持续使用，按 Ctrl+C 退出。")
	fmt.Println("====================================================")

	if !*noBrowser {
		openBrowser(consoleURL)
	}

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, os.Interrupt, syscall.SIGTERM)
	<-sigCh

	fmt.Println("\n正在安全退出...")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = modelRunner.StopWithContext(ctx)
	_ = adminSrv.Stop(ctx)
	_ = gateway.Stop(ctx)
}

func resolveConfigPath(flagVal string) string {
	if flagVal != "" {
		return flagVal
	}
	if exe, err := os.Executable(); err == nil {
		return filepath.Join(filepath.Dir(exe), "config.json")
	}
	return "config.json"
}

func openBrowser(targetURL string) {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "windows":
		cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", targetURL)
	case "darwin":
		cmd = exec.Command("open", targetURL)
	default:
		cmd = exec.Command("xdg-open", targetURL)
	}
	_ = cmd.Start()
}
