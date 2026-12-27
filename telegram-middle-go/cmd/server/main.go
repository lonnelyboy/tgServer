// opsbot-server 进程入口（对应 TS src/main.ts）：
//
//	opsbot-server migrate    执行 sql/001~006（内嵌，幂等）
//	opsbot-server api        中间 server：/v1/health + 旧 HTTP 路由 + 管理 API + 网关（WS /v1/gateway/ws + HTTP 兜底）
//	opsbot-server scheduler  超时巡检 + 租约回收
//	opsbot-server worker     L1/L2 图片流水线（OCR/VLM → 自动发令）
//	opsbot-server dev        同进程 api + scheduler + worker（小规模/演示）
//
// 配置来自环境变量（可选工作目录 .env）。未配置 DATABASE_URL 时使用内存仓储（仅演示）。
package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"telegram-cs-go/internal/ai"
	"telegram-cs-go/internal/api"
	"telegram-cs-go/internal/bus"
	"telegram-cs-go/internal/config"
	"telegram-cs-go/internal/gateway"
	"telegram-cs-go/internal/media"
	"telegram-cs-go/internal/migrate"
	"telegram-cs-go/internal/repo"
	"telegram-cs-go/internal/scenario"
	"telegram-cs-go/internal/service"
	"telegram-cs-go/internal/web"
	"telegram-cs-go/internal/worker"
	scenariopacks "telegram-cs-go/scenario-packs"
)

const usage = "用法: opsbot-server <migrate|api|scheduler|worker|dev>"

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

func run(args []string, stdout, stderr io.Writer) int {
	cmd := ""
	if len(args) > 0 {
		cmd = args[0]
	}
	switch cmd {
	case "migrate", "api", "scheduler", "worker", "dev":
	default:
		fmt.Fprintln(stdout, usage)
		return 0
	}

	cfg := config.Load()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	var err error
	switch cmd {
	case "migrate":
		err = cmdMigrate(ctx, cfg, stdout)
	case "api":
		err = cmdAPI(ctx, cfg, false, stdout, stderr)
	case "dev":
		err = cmdAPI(ctx, cfg, true, stdout, stderr)
	case "scheduler":
		err = cmdScheduler(ctx, cfg, stdout, stderr)
	case "worker":
		err = cmdWorker(ctx, cfg, stdout, stderr)
	}
	if err != nil {
		fmt.Fprintln(stderr, "[fatal]", err)
		return 1
	}
	return 0
}

// loadPack PACK_DIR 非空 → 读磁盘目录；否则读内嵌场景包 scenario-packs/<PACK>。
func loadPack(cfg config.Config) (*scenario.ScenarioPack, error) {
	if cfg.PackDir != "" {
		p, err := scenario.LoadDir(cfg.PackDir)
		if err != nil {
			return nil, fmt.Errorf("加载场景包失败: %w", err)
		}
		return p, nil
	}
	p, err := scenario.LoadFS(scenariopacks.FS, cfg.Pack)
	if err != nil {
		return nil, fmt.Errorf("加载内嵌场景包 %q 失败: %w", cfg.Pack, err)
	}
	return p, nil
}

func cmdMigrate(ctx context.Context, cfg config.Config, stdout io.Writer) error {
	if cfg.DatabaseURL == "" {
		return errors.New("缺少环境变量 DATABASE_URL")
	}
	pool, err := pgxpool.New(ctx, cfg.DatabaseURL)
	if err != nil {
		return err
	}
	defer pool.Close()
	if err := pool.Ping(ctx); err != nil {
		return err
	}
	return migrate.Run(ctx, migrate.PgExecer{Pool: pool}, func(format string, args ...any) {
		fmt.Fprintf(stdout, format+"\n", args...)
	})
}

// runtime 对应 TS createRuntime：场景包 + 仓储（PG/内存）+ 设置（可选 Redis 总线）+ 图片缓存（PG/内存）。
type runtime struct {
	pack     *scenario.ScenarioPack
	repo     repo.Repository
	repoKind string
	settings *service.SettingsService
	media    media.Store
	redis    *bus.Redis
	pg       *repo.PgRepository
}

// close 释放 PG 连接池与 Redis（与 TS shutdown 一致）。
func (rt *runtime) close() {
	if rt.redis != nil {
		_ = rt.redis.Close()
	}
	if rt.pg != nil {
		rt.pg.Close()
	}
}

// outboundBus 返回网关用的下行总线；未配置 Redis 时返回 nil 接口（不是 nil 指针）。
func (rt *runtime) outboundBus() gateway.OutboundBus {
	if rt.redis == nil {
		return nil
	}
	return rt.redis
}

func openRuntime(ctx context.Context, cfg config.Config, stderr io.Writer) (*runtime, error) {
	pack, err := loadPack(cfg)
	if err != nil {
		return nil, err
	}
	rt := &runtime{pack: pack}
	if cfg.DatabaseURL != "" {
		pg, err := repo.NewPg(ctx, cfg.DatabaseURL)
		if err != nil {
			return nil, fmt.Errorf("连接 PostgreSQL 失败: %w", err)
		}
		rt.pg = pg
		rt.repo = pg
		rt.repoKind = "postgres"
		rt.media = media.NewPgStore(pg.Pool())
	} else {
		fmt.Fprintln(stderr, "[runtime] 未配置 DATABASE_URL，使用内存仓储（仅演示，重启数据丢失）")
		rt.repo = repo.NewMemory(pack, nil)
		rt.repoKind = "memory"
		rt.media = media.NewMemoryStore()
	}

	if cfg.RedisURL != "" {
		rdb, err := bus.NewRedis(ctx, cfg.RedisURL)
		if err != nil {
			rt.close()
			return nil, fmt.Errorf("连接 Redis 失败: %w", err)
		}
		rt.redis = rdb
	}

	settingsOpts := &service.SettingsOptions{TenantID: cfg.TenantID}
	if rt.redis != nil {
		settingsOpts.Bus = rt.redis
	}
	rt.settings = service.NewSettingsService(rt.repo, settingsOpts)
	if rt.redis != nil {
		// 多实例配置广播：其它实例写配置后本实例缓存失效（失败不致命）。
		if err := rt.redis.SubscribeSettingsChanged(ctx, cfg.TenantID, rt.settings.Invalidate); err != nil {
			fmt.Fprintln(stderr, "[runtime] 订阅配置变更失败（仅本实例生效）:", err)
		}
	}
	return rt, nil
}

// wireServices 对应 TS wireServices：intake / outbound / scheduler（settings 来自 runtime）。
func wireServices(r repo.Repository, settings *service.SettingsService, pack *scenario.ScenarioPack, liveFeed *service.LiveFeed, stats *service.RuntimeStats) (*service.IntakeService, *service.OutboundService, *service.SchedulerService, error) {
	intake, err := service.NewIntakeService(service.IntakeOptions{Repo: r, Settings: settings, Pack: pack, LiveFeed: liveFeed, Stats: stats})
	if err != nil {
		return nil, nil, nil, fmt.Errorf("初始化 intake 失败: %w", err)
	}
	outbound := service.NewOutboundService(r, &service.OutboundOptions{Pack: pack})
	scheduler := service.NewSchedulerService(service.SchedulerOptions{Repo: r, Settings: settings, Pack: pack, LiveFeed: liveFeed})
	return intake, outbound, scheduler, nil
}

// buildImageWorker 对应 TS makeImageWorker：本地 VLM 网关（Ollama / OpenAI 兼容）+ L1 OCR（默认 CPU PP-OCR）。
func buildImageWorker(cfg config.Config, rt *runtime, liveFeed *service.LiveFeed) (*worker.ImageWorker, error) {
	aiGateway, err := ai.NewFromConfig(cfg, rt.pack)
	if err != nil {
		return nil, fmt.Errorf("初始化 AI 网关失败: %w", err)
	}
	w, err := worker.New(worker.Options{
		Repo:     rt.repo,
		Settings: rt.settings,
		Pack:     rt.pack,
		Media:    rt.media,
		Gateway:  aiGateway,
		Ocr:      buildOcrEngine(cfg),
		LiveFeed: liveFeed,
	})
	if err != nil {
		return nil, fmt.Errorf("初始化 worker 失败: %w", err)
	}
	return w, nil
}

func buildOcrEngine(cfg config.Config) ai.OcrEngine {
	switch strings.ToLower(strings.TrimSpace(cfg.OcrEngine)) {
	case "none", "off", "disable", "disabled":
		return nil
	case "tesseract":
		return ai.NewTesseract(cfg.OcrLang)
	default: // ppocr
		python := cfg.OcrPython
		if python == "" {
			python = filepath.Join("tools", "py312", "python.exe")
		}
		script := cfg.OcrScript
		if script == "" {
			script = filepath.Join("tools", "ppocr_cpu.py")
		}
		return ai.NewPpocrCPU(python, script)
	}
}

// presenceAdapter 把网关在线状态表适配为 api.PresenceSource（管理后台 accounts / overview 用）。
type presenceAdapter struct{ gw *gateway.Gateway }

func (p presenceAdapter) AccountPresence(accountID string) api.AccountPresence {
	info := p.gw.Presence().Get(accountID)
	ap := api.AccountPresence{
		Online:        info.Status == gateway.PresenceOnline,
		Connected:     info.Connected,
		Transport:     info.Transport,
		ClientVersion: info.ClientVersion,
		LastError:     info.LastError,
	}
	if info.LastHeartbeatAt != nil {
		if t, err := time.Parse(time.RFC3339Nano, *info.LastHeartbeatAt); err == nil {
			ap.LastHeartbeatAt = &t
		}
	}
	return ap
}

func cmdAPI(ctx context.Context, cfg config.Config, withWorkers bool, stdout, stderr io.Writer) error {
	rt, err := openRuntime(ctx, cfg, stderr)
	if err != nil {
		return err
	}
	defer rt.close()

	liveFeed := service.NewLiveFeed(500)
	stats := service.NewRuntimeStats(nil)
	intake, outbound, scheduler, err := wireServices(rt.repo, rt.settings, rt.pack, liveFeed, stats)
	if err != nil {
		return err
	}
	killSwitch := &api.KillSwitch{}

	// 网关：WS /v1/gateway/ws + HTTP 兜底 /v1/gateway/{accountId}/* + /v1/admin/gateway/*。
	poll := cfg.GatewayPollInterval
	if poll <= 0 {
		poll = -1 // 配置 0 = 关闭兜底回查（网关约定 <0 关闭）
	}
	gw, err := gateway.New(gateway.Options{
		Repo:         rt.repo,
		Intake:       intake,
		Outbound:     outbound,
		Media:        rt.media,
		TenantID:     cfg.TenantID,
		KillSwitch:   killSwitch,
		Stats:        stats,
		APIToken:     cfg.APIToken,
		Bus:          rt.outboundBus(),
		PollInterval: poll,
		PingInterval: cfg.GatewayPingInterval,
		Logger:       slog.New(slog.NewTextHandler(stderr, &slog.HandlerOptions{Level: slog.LevelWarn})),
	})
	if err != nil {
		return err
	}
	if err := gw.Start(ctx); err != nil {
		fmt.Fprintln(stderr, "[gateway] start error:", err)
	}

	if withWorkers {
		go runSchedulerLoop(ctx, scheduler, cfg.SchedulerInterval, stderr, false)
		w, err := buildImageWorker(cfg, rt, liveFeed)
		if err != nil {
			gw.Close()
			return err
		}
		go runWorkerLoop(ctx, w, cfg.WorkerInterval, stderr, false)
	}

	handler := api.New(api.Deps{
		Pack:          rt.pack,
		AdminToken:    cfg.AdminToken,
		APIToken:      cfg.APIToken,
		KillSwitch:    killSwitch,
		SessionSecret: cfg.AdminSessionSecret,
		CookieSecure:  cfg.AdminCookieSecure,
		Presence:      presenceAdapter{gw: gw},
		Web:           web.Handler(cfg.WebDir),
		Mount:         []func(*http.ServeMux){gw.Register},
		Repo:          rt.repo,
		Settings:      rt.settings,
		Intake:        intake,
		Outbound:      outbound,
		Scheduler:     scheduler,
		Media:         rt.media,
		LiveFeed:      liveFeed,
		Stats:         stats,
	})
	srv := &http.Server{
		Addr:              cfg.Addr(),
		Handler:           handler,
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       120 * time.Second,
	}

	ln, err := net.Listen("tcp", cfg.Addr())
	if err != nil {
		gw.Close()
		return err
	}
	fmt.Fprintf(stdout, "[api] listening on http://%s pack=%s@%s repo=%s\n", cfg.Addr(), rt.pack.ID, rt.pack.Version, rt.repoKind)

	errCh := make(chan error, 1)
	go func() { errCh <- srv.Serve(ln) }()

	select {
	case err := <-errCh:
		gw.Close()
		if err != nil && !errors.Is(err, http.ErrServerClosed) {
			return err
		}
		return nil
	case <-ctx.Done():
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := srv.Shutdown(shutdownCtx); err != nil {
			_ = srv.Close()
		}
		gw.Close()
		return nil
	}
}

// runSchedulerLoop 定时巡检循环（对应 TS setInterval / cmdScheduler 的 run + timer）。
// verbose=true 时打印非零统计（scheduler 子命令）；dev 模式只打印错误。
func runSchedulerLoop(ctx context.Context, scheduler *service.SchedulerService, interval time.Duration, stderr io.Writer, verbose bool) {
	if interval <= 0 {
		interval = 3 * time.Second
	}
	runOnce := func() {
		res, err := scheduler.Tick(ctx)
		if err != nil {
			fmt.Fprintln(stderr, "[scheduler] tick error:", err)
			return
		}
		if verbose && (res.Humanized > 0 || res.RepliedAbnormal > 0 || res.RequeuedOutbound > 0) {
			fmt.Fprintf(stderr, "[scheduler] humanized=%d abnormal=%d requeued=%d\n", res.Humanized, res.RepliedAbnormal, res.RequeuedOutbound)
		}
	}
	if verbose {
		runOnce()
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			runOnce()
		}
	}
}

// runWorkerLoop 图片流水线定时循环（对应 TS cmdWorker 的 run + setInterval / cmdApi(true) 的 worker 定时器）。
// verbose=true（worker 子命令）时首次立即执行并打印 shadow 统计；dev 模式只打印错误。
func runWorkerLoop(ctx context.Context, w *worker.ImageWorker, interval time.Duration, stderr io.Writer, verbose bool) {
	if interval <= 0 {
		interval = time.Second
	}
	runOnce := func() {
		res, err := w.Tick(ctx)
		if err != nil {
			fmt.Fprintln(stderr, "[worker] tick error:", err)
			return
		}
		if res.Claimed > 0 {
			if verbose {
				fmt.Fprintf(stderr, "[worker] claimed=%d cmd=%d ask=%d human=%d skip=%d shadow=%d\n",
					res.Claimed, res.CmdsQueued, res.AsksSent, res.Humanized, res.Skipped, res.Shadowed)
			} else {
				fmt.Fprintf(stderr, "[worker] claimed=%d cmd=%d ask=%d human=%d skip=%d\n",
					res.Claimed, res.CmdsQueued, res.AsksSent, res.Humanized, res.Skipped)
			}
		}
	}
	if verbose {
		runOnce()
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			runOnce()
		}
	}
}

func cmdScheduler(ctx context.Context, cfg config.Config, stdout, stderr io.Writer) error {
	rt, err := openRuntime(ctx, cfg, stderr)
	if err != nil {
		return err
	}
	defer rt.close()

	_, _, scheduler, err := wireServices(rt.repo, rt.settings, rt.pack, nil, nil)
	if err != nil {
		return err
	}
	interval := cfg.SchedulerInterval
	if interval <= 0 {
		interval = 3 * time.Second
	}
	fmt.Fprintf(stdout, "[scheduler] started interval=%dms repo=%s\n", interval.Milliseconds(), rt.repoKind)
	runSchedulerLoop(ctx, scheduler, interval, stdout, true)
	return nil
}

func cmdWorker(ctx context.Context, cfg config.Config, stdout, stderr io.Writer) error {
	rt, err := openRuntime(ctx, cfg, stderr)
	if err != nil {
		return err
	}
	defer rt.close()

	w, err := buildImageWorker(cfg, rt, nil)
	if err != nil {
		return err
	}
	interval := cfg.WorkerInterval
	if interval <= 0 {
		interval = time.Second
	}
	model := cfg.OllamaModel
	if aiGateway, err := ai.NewFromConfig(cfg, rt.pack); err == nil {
		model = aiGateway.Model()
	}
	fmt.Fprintf(stdout, "[worker] started interval=%dms model=%s repo=%s\n", interval.Milliseconds(), model, rt.repoKind)
	runWorkerLoop(ctx, w, interval, stdout, true)
	return nil
}
