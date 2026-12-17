package main

import (
	"context"
	"errors"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"apiunit/internal/api"
	"apiunit/internal/config"
	"apiunit/internal/engine"
	"apiunit/internal/model"
	"apiunit/internal/modules/authenticity"
	"apiunit/internal/modules/cachehit"
	"apiunit/internal/modules/claudesignature"
	"apiunit/internal/modules/imagedetection"
	"apiunit/internal/modules/injection"
	"apiunit/internal/modules/stress"
	"apiunit/internal/modules/tokenaudit"
	"apiunit/internal/netguard"
	"apiunit/internal/protocol"
	"apiunit/internal/requestdiff"
	"apiunit/internal/scheduler"
	"apiunit/internal/secret"
	"apiunit/internal/seed"
	"apiunit/internal/store"
	"apiunit/internal/tokens"
)

// loopbackAddr 判断监听地址是否只绑定本机。
func loopbackAddr(addr string) bool {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		host = addr
	}
	if host == "localhost" {
		return true
	}
	if ip := net.ParseIP(host); ip != nil {
		return ip.IsLoopback()
	}
	return false
}

func main() {
	config.HardenProcess()
	cfg := config.Load()
	netguard.Configure(cfg.AllowInsecureUpstream)
	if cfg.EnvFile != "" {
		log.Printf("已加载配置 %s（ALLOW_INSECURE_UPSTREAM=%v）", cfg.EnvFile, cfg.AllowInsecureUpstream)
	}
	if cfg.AuthPasswordFileErr != nil {
		log.Fatalf("%v；拒绝在无鉴权状态启动", cfg.AuthPasswordFileErr)
	}
	if !cfg.AuthEnabled() {
		log.Printf("警告：未设置 AUTH_PASSWORD，登录校验已关闭；仅应在本机调试时使用")
	}
	if !cfg.TrustProxyHeaders && !loopbackAddr(cfg.Addr) {
		log.Printf("提示：未开启 TRUST_PROXY_HEADERS；若位于反向代理后，请开启以避免所有客户端共用同一登录限流桶")
	}
	if err := cfg.EnsureDirs(); err != nil {
		log.Fatalf("create data dir: %v", err)
	}
	box, err := secret.LoadOrCreateFrom(cfg.SecretPath(), cfg.MasterKey, cfg.MasterKeyFile)
	if err != nil {
		log.Fatalf("load secret: %v", err)
	}
	st, err := store.Open(cfg.DBPath(), box)
	if err != nil {
		log.Fatalf("open database: %v", err)
	}
	defer st.Close()
	if err := st.MarkInterrupted(); err != nil {
		log.Printf("mark interrupted runs: %v", err)
	}
	if err := st.EnsureBuiltinPrompts(seed.Prompts()); err != nil {
		log.Printf("seed prompts: %v", err)
	}
	if err := st.DeleteBuiltinPrompts(seed.RetiredPromptIDs()); err != nil {
		log.Printf("remove retired prompts: %v", err)
	}
	if err := st.EnsureBuiltinAttacks(seed.Attacks()); err != nil {
		log.Printf("seed attacks: %v", err)
	}

	client := protocol.NewClientWithOptions(protocol.ClientOptions{
		DialTimeout:           cfg.HTTPDialTimeout,
		TLSHandshakeTimeout:   cfg.HTTPTLSHandshakeTimeout,
		ResponseHeaderTimeout: cfg.HTTPResponseHeaderTimeout,
		DiscoverTimeout:       cfg.DiscoverTimeout,
		DiscoverTotalTimeout:  cfg.DiscoverTotalTimeout,
		DiscoverRetries:       cfg.DiscoverRetries,
	})
	counter := tokens.New(cfg.TokenizerDir, cfg.Offline)
	go func() {
		if err := counter.PreloadGemini(); err != nil {
			log.Printf("preload tokenizers: %v", err)
		}
	}()
	manager := engine.NewManager(st, client, counter, cfg.MaxConcurrentRuns)
	manager.Register(stress.New(st))
	manager.Register(cachehit.New(st))
	manager.Register(tokenaudit.New(st))
	manager.Register(requestdiff.New(st))
	manager.Register(injection.New(st, client))
	manager.Register(authenticity.New(st))
	manager.Register(imagedetection.New(st, imagedetection.ImageDir(cfg.DataDir)))
	manager.Register(claudesignature.New(st))

	schedCtx, schedCancel := context.WithCancel(context.Background())
	sched := scheduler.New(st, manager)
	sched.Start(schedCtx)
	apiSrv := api.New(cfg, st, manager, counter, client, box)
	apiSrv.SetScheduler(sched)

	srv := &http.Server{
		Addr:              cfg.Addr,
		Handler:           apiSrv.Router(),
		ReadHeaderTimeout: 15 * time.Second,
		IdleTimeout:       120 * time.Second,
	}

	go purgeLoop(st, cfg.DataDir, cfg.RetentionDays)

	stop := make(chan os.Signal, 1)
	signal.Notify(stop, syscall.SIGINT, syscall.SIGTERM)

	go func() {
		log.Printf("API Unit %s listening on http://%s (data: %s, auth: %v)", cfg.Version, displayAddr(cfg.Addr), cfg.DataDir, cfg.AuthEnabled())
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Fatalf("listen: %v", err)
		}
	}()

	<-stop
	log.Println("shutting down...")
	schedCancel()
	manager.Shutdown()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	_ = srv.Shutdown(ctx)
	log.Println("bye")
}

func purgeLoop(st *store.Store, dataDir string, days int) {
	if days <= 0 {
		return
	}
	imageRoot := filepath.Join(dataDir, "image-detection")
	purge := func() {
		cutoff := model.NowMs() - int64(days)*24*3600*1000
		if n, err := st.PurgeBefore(cutoff); err != nil {
			log.Printf("purge old runs: %v", err)
		} else if n > 0 {
			log.Printf("purged %d old runs", n)
		}
		if n, err := imagedetection.PurgeImages(imageRoot, cutoff); err != nil {
			log.Printf("purge old images: %v", err)
		} else if n > 0 {
			log.Printf("purged %d old image directories", n)
		}
	}
	purge()
	t := time.NewTicker(24 * time.Hour)
	defer t.Stop()
	for range t.C {
		purge()
	}
}

func displayAddr(addr string) string {
	switch {
	case len(addr) > 0 && addr[0] == ':':
		return "127.0.0.1" + addr
	case len(addr) >= 7 && addr[:7] == "0.0.0.0":
		return "127.0.0.1" + addr[7:]
	default:
		return addr
	}
}
