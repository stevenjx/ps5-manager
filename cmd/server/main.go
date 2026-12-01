package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"ps5-manager/internal/beacon"
	"ps5-manager/internal/cover"
	"ps5-manager/internal/discovery"
	"ps5-manager/internal/installer"
	"ps5-manager/internal/meta"
	"ps5-manager/internal/presence"
	"ps5-manager/internal/scanner"
	"ps5-manager/internal/server"
	"ps5-manager/internal/store"
	"ps5-manager/internal/watcher"
)

// safeGo 启动一个后台任务，并兜住其中的 panic。
//
// 背景任务（预热索引、目录监测、刮削、缓存清理）都不在 HTTP 请求的调用栈上，
// 没有 recover 时一个 nil 解引用就会让整个进程退出——用户那边表现为
// 「服务莫名其妙没了」，而日志里只有一行 panic。这里统一兜底：
// 出错只影响该后台任务，HTTP 服务与其它任务继续跑。
func safeGo(what string, fn func()) {
	go func() {
		defer func() {
			if rec := recover(); rec != nil {
				log.Printf("[Panic] 后台任务 %s 异常已拦截: %v", what, rec)
			}
		}()
		fn()
	}()
}

func main() {
	defaultConfigDir := os.Getenv("CONFIG_DIR")
	if defaultConfigDir == "" {
		defaultConfigDir = "config"
	}
	defaultGamesDir := os.Getenv("PKG_DIR")
	if defaultGamesDir == "" {
		defaultGamesDir = "games"
	}

	port := flag.Int("port", defaultPort(), "Web server port")
	dbPath := flag.String("db", filepath.Join(defaultConfigDir, "data.db"), "Database file path")
	coverDir := flag.String("covers", filepath.Join(defaultConfigDir, "covers"), "Cover art storage directory")
	gamesDir := flag.String("games", defaultGamesDir, "Directory where PKG games are stored")
	externalIP := flag.String("ip", os.Getenv("EXTERNAL_IP"), "External/Host IP for PS5 to download PKGs from")
	subnet := flag.String("subnet", "", "Subnet CIDR for PS5 auto-discovery (e.g. 192.168.1.0/24)")
	watchInterval := flag.Duration("watch", defaultWatchInterval(), "游戏目录实时监测间隔（0 表示关闭，如 5s / 10s）")
	flag.Parse()

	// 1. 初始化数据库持久化
	st, err := store.NewStore(*dbPath, *coverDir)
	if err != nil {
		log.Fatalf("Failed to initialize store: %v", err)
	}
	defer st.Close()

	// 2. 初始化核心组件
	coverStore := cover.NewStore(*coverDir)
	sc := scanner.NewScanner(st, coverStore)
	disc := discovery.NewDiscoverer()
	inst := installer.NewClient()
	// 在线主机表：破解后的 PS5 不在局域网监听端口，只能靠它主动连过来的请求认出来。
	reg := presence.New(presence.DefaultTTL)

	cfg := server.Config{
		Port:       *port,
		ExternalIP: *externalIP,
		CoverDir:   *coverDir,
		GamesDir:   *gamesDir,
		ConfigDir:  defaultConfigDir,
		SubnetCIDR: *subnet,
		Name:       serverName(),
	}

	handler := server.NewServerHandler(cfg, st, sc, disc, inst, reg)

	// 预热 Overdrive 的离线介绍索引（config/overdrive_games）：不阻塞启动，
	// 但第一次清单请求通常已经就绪。
	safeGo("预热 Overdrive 离线索引", func() {
		started := time.Now()
		meta.WarmOverdriveGames(defaultConfigDir)
		log.Printf("[Overdrive] 离线介绍索引就绪（%s）", time.Since(started).Round(time.Millisecond))
	})

	// 2.2 元数据刮削流水线
	//     优先级：环境变量 > settings 表 > 默认值；
	//     凭证全部来自 .env / 界面配置，代码中无任何硬编码。
	pipeline := server.BuildPipeline(st, defaultConfigDir)
	sc.SetPipeline(pipeline)
	sc.SetRootsProvider(func() []string {
		return st.GetScanDirs(*gamesDir)
	})
	handler.SetPipeline(pipeline)
	{
		pc := pipeline.Config()
		log.Printf("[Meta] 元数据刮削: enabled=%v bangumi=%v steam=%v rawg=%v steamgriddb=%v",
			pc.Enabled, pc.BangumiEnabled, pc.SteamEnabled, pc.HasRAWG(), pc.HasSGDB())
		if !pc.HasRAWG() && !pc.HasSGDB() {
			log.Printf("[Meta] 未配置 RAWG / SteamGridDB 凭证；中文名与中文简介由免 Key 数据源提供（gamelist.xml / Bangumi / Steam）")
		} else if !pc.HasRAWG() {
			log.Printf("[Meta] 未配置 RAWG 凭证；中文名与中文简介由免 Key 数据源提供（gamelist.xml / Bangumi / Steam）")
		}
	}

	// 2.5 校正历史数据的 game/dlc 分类（修正早期版本将 DLC 误标为本体的问题）
	sc.ReclassifyCategories()

	// 3. 初始扫描游戏目录（扫描完成后会自动为缺失封面的游戏抓取官方竖版封面）
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	safeGo("启动扫描与刮削", func() {
		log.Println("Performing startup library scan...")
		scanDirs := st.GetScanDirs(*gamesDir)
		sc.ScanDirectories(ctx, scanDirs)

		// 扫描完成后，为尚未刮削过的游戏补齐元数据。
		// 即使关闭了在线刮削，本地 gamelist.xml 仍会被读取（离线可用）。
		log.Println("[Meta] 开始为缺失元数据的游戏执行刮削...")
		sc.EnrichAll(ctx, nil, false)
	})

	// 3.5 启动实时目录监测：新增/删除游戏文件后自动增量更新
	wt := watcher.New(sc, func() []string {
		return st.GetScanDirs(*gamesDir)
	}, *watchInterval)
	safeGo("目录监测", func() { wt.Run(ctx) })

	// 3.6 素材缓存定时清理（保留天数来自「常规」设置，0 表示不启用）
	safeGo("素材缓存清理", func() { handler.RunArtCacheAutoCleanup(ctx) })

	// 4. 配置 HTTP 服务与路由
	mux := http.NewServeMux()
	handler.RegisterRoutes(mux)

	srv := &http.Server{
		Addr: fmt.Sprintf(":%d", *port),
		// 全局 CORS：Overdrive 的网页端可直接 fetch 这些只读接口。
		// 外层再包一层在线主机记录：主机每发一个请求，我们就能知道它的 IP。
		Handler: server.CORS(server.ObservePresence(reg, mux)),
		// 超时保护：没有这几项时，一个连上就不说话的客户端（手机休眠、
		// 主机断网、NAT 半开连接）会永久占住一个连接槽；慢速发送大文件时
		// 还能把整个进程的文件句柄耗光。ReadHeaderTimeout 是最关键的一项，
		// 它挡住 Slowloris 式的「只发头部不发完」攻击。
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      0, // 由各下载处理器自行控制：大 PKG 需要长时间写
		IdleTimeout:       120 * time.Second,
	}

	log.Printf("[Dirs] 扫描目录: %v（环境变量 PS5_DIR/PS4_DIR 优先）",
		st.GetScanDirs(*gamesDir))

	go func() {
		log.Printf("PS5 Manager listening on http://0.0.0.0:%d", *port)
		if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			log.Fatalf("Server listen failed: %v", err)
		}
	}()

	// 4.5 局域网自动发现：Overdrive 靠这条 UDP 应答找到本机，无需手动填 IP。
	//     端口被占用只告警不退出——自动发现是增强项，不能拖垮整个服务。
	if dp := discoveryPort(); dp > 0 {
		hostName := serverName()
		bc, err := beacon.New(dp, *port, hostName)
		if err != nil {
			log.Printf("[Beacon] UDP 自动发现未启动: %v", err)
		} else {
			// 广播的源地址就是主机的 IP：这是唯一能白拿到它的时刻。
			bc.SetProbeHook(func(ip net.IP) { reg.Observe(ip.String(), "", "beacon") })
			log.Printf("[Beacon] UDP 自动发现监听 :%d，应答 HTTP :%d（%s）", bc.Port(), *port, hostName)
			go func() {
				if err := bc.Serve(ctx); err != nil {
					log.Printf("[Beacon] 已停止: %v", err)
				}
			}()
		}
	} else {
		log.Printf("[Beacon] UDP 自动发现已关闭（DISCOVERY_PORT=0）")
	}

	// 5. 优雅关机
	stopChan := make(chan os.Signal, 1)
	signal.Notify(stopChan, os.Interrupt, syscall.SIGTERM)
	<-stopChan

	log.Println("Shutting down PS5 Manager...")
	shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer shutdownCancel()

	_ = srv.Shutdown(shutdownCtx)
	log.Println("Server stopped cleanly.")
}

// DefaultPort 默认监听端口。
//
// 选 8280 而不是 8080：8080 是最容易撞车的端口（各种开发服务器 / 反代默认值），
// 而 Overdrive 客户端需要稳定的固定端口来拼下载地址。
const DefaultPort = 8280

// serverName 对外展示的服务名。
//
// 容器里 hostname 通常是一串随机 ID，Overdrive 的服务器列表会很难认，
// 因此允许用 OVERDRIVE_NAME 覆盖（docker-compose 里默认写成 NAS）。
func serverName() string {
	if v := strings.TrimSpace(os.Getenv("OVERDRIVE_NAME")); v != "" {
		return v
	}
	if host, err := os.Hostname(); err == nil && strings.TrimSpace(host) != "" {
		return strings.TrimSpace(host)
	}
	return "NAS"
}

// defaultPort 默认监听端口，可用环境变量 PORT 覆盖（与 Dockerfile / docker-compose 一致）。
// 命令行 -port 优先级最高。
func defaultPort() int {
	if v := strings.TrimSpace(os.Getenv("PORT")); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 && n <= 65535 {
			return n
		}
	}
	return DefaultPort
}

// defaultWatchInterval 默认的实时目录监测间隔，可用环境变量 WATCH_INTERVAL 覆盖
// （例如 WATCH_INTERVAL=10s 或 0 关闭）。默认 5 秒。
func defaultWatchInterval() time.Duration {
	if v := os.Getenv("WATCH_INTERVAL"); v != "" {
		if d, err := time.ParseDuration(v); err == nil {
			return d
		}
	}
	return 5 * time.Second
}

// discoveryPort UDP 自动发现端口，DISCOVERY_PORT 覆盖；0 表示关闭。
//
// 与 HTTP 端口分开：8280 是给浏览器和 Overdrive 拉清单用的，
// 48620 只在局域网里回一条很小的应答。
func discoveryPort() int {
	v := strings.TrimSpace(os.Getenv("DISCOVERY_PORT"))
	if v == "" {
		return beacon.DefaultPort
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < 0 || n > 65535 {
		log.Printf("[Beacon] DISCOVERY_PORT=%q 无效，使用默认 %d", v, beacon.DefaultPort)
		return beacon.DefaultPort
	}
	return n
}
