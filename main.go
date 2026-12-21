package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"time"
	_ "time/tzdata"

	"gopkg.in/yaml.v3"
	"gorm.io/gorm"
)

func readConfig() (Config, error) {
	var cfg Config
	raw, err := os.ReadFile("config.yaml")
	if err != nil {
		return cfg, err
	}
	decoder := yaml.NewDecoder(strings.NewReader(string(raw)))
	decoder.KnownFields(true)
	if err = decoder.Decode(&cfg); err != nil {
		return cfg, err
	}
	if cfg.Port < 1024 || cfg.Port > 65535 || cfg.Concurrency < 1 || cfg.Concurrency > 512 || cfg.Timeout < 5 || cfg.Timeout > 3600 || cfg.Timezone != "Asia/Shanghai" {
		return cfg, errors.New("请检查 config.yaml（端口 1024-65535，并发 1-512，超时 5-3600 秒，时区 Asia/Shanghai）")
	}
	if cfg.LAN != "" {
		ip := net.ParseIP(cfg.LAN)
		if ip.To4() == nil || !ip.IsPrivate() {
			return cfg, errors.New("lan_ip 仅支持私有 IPv4，或留空")
		}
	}
	if cfg.UsagePort != 0 && (cfg.UsagePort < 1024 || cfg.UsagePort > 65535 || cfg.UsagePort == cfg.Port) {
		return cfg, errors.New("usage_port 应为独立端口 1024-65535，禁用时填 0")
	}
	return cfg, nil
}

func run() error {
	cfg, err := readConfig()
	if err != nil {
		return err
	}
	port := strconv.Itoa(cfg.Port)
	local, err := net.Listen("tcp4", "127.0.0.1:"+port)
	if err != nil {
		return err
	}
	defer local.Close()
	if _, err = dist.ReadFile("frontend/dist/index.html"); err != nil {
		return errors.New("管理端尚未构建，请先执行 build.cmd")
	}
	loc, err := time.LoadLocation(cfg.Timezone)
	if err != nil {
		return err
	}
	db, err := openDatabase(loc, &gorm.Config{}, ".private/mysql.json")
	if err != nil {
		return err
	}
	pool, err := db.DB()
	if err != nil {
		return err
	}
	defer pool.Close()
	// Keep a dedicated MySQL lock across the entire lifetime. A second process
	// running with a different HTTP port must not settle the first one's holds.
	conn, err := pool.Conn(context.Background())
	if err != nil {
		return err
	}
	defer conn.Close()
	var lock int
	if err = conn.QueryRowContext(context.Background(), "SELECT GET_LOCK(CONCAT(DATABASE(),'.yw.instance'),0)").Scan(&lock); err != nil || lock != 1 {
		return errors.New("已有实例在使用此库，或无法取得数据库锁")
	}
	defer conn.ExecContext(context.Background(), "SELECT RELEASE_LOCK(CONCAT(DATABASE(),'.yw.instance'))")
	if err = migrate(db); err != nil {
		return fmt.Errorf("数据库迁移失败 %w", err)
	}
	box, err := loadBox(db)
	if err != nil {
		return err
	}
	if err = recoverHolds(db); err != nil {
		return err
	}
	a := newApp(db, cfg, loc, box)
	if err := a.loadTranscriptSetting(); err != nil {
		return errors.New("无法读取对话记录开关，请检查数据库")
	}
	defer a.oauth.cancelAll("")
	defer a.employeeOAuth.cancelAll("")
	listeners := []net.Listener{local}
	if cfg.LAN != "" {
		l, err := a.listenLAN(".private", net.Listen)
		if err != nil {
			log.Printf("局域网 API 未启动，继续本机模式。%v", err)
		} else {
			defer l.Close()
			listeners = append(listeners, l)
			log.Printf("内网 API %s", a.lanBase)
			if !cfg.LANTLS && cfg.UsagePort != 0 {
				if usage, err := a.listenUsage(".private"); err != nil {
					log.Printf("Codex 余量查询未启动，其他接口不受影响。%v", err)
				} else {
					defer usage.Close()
					listeners = append(listeners, usage)
					log.Printf("Codex 月度余量 %s", a.usageURL)
				}
			}
		}
	}
	server := &http.Server{Handler: a.router(), ReadHeaderTimeout: 8 * time.Second, ReadTimeout: 60 * time.Second, IdleTimeout: 60 * time.Second, MaxHeaderBytes: 32768}
	errs := make(chan error, len(listeners))
	for _, l := range listeners {
		go func(l net.Listener) { errs <- server.Serve(l) }(l)
	}
	log.Printf("管理后台 http://%s", local.Addr())
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt)
	defer cancel()
	go a.cleanTranscripts(ctx)
	pid := strconv.Itoa(os.Getpid())
	const pidPath = ".private/gateway.pid"
	if err = os.WriteFile(pidPath, []byte(pid), 0600); err != nil {
		return err
	}
	defer os.Remove(pidPath)
	stopPath := ".private/stop-" + pid
	stopTicker := time.NewTicker(400 * time.Millisecond)
	defer stopTicker.Stop()
	dbTicker := time.NewTicker(20 * time.Second)
	defer dbTicker.Stop()
running:
	for {
		select {
		case <-ctx.Done():
			break running
		case err = <-errs:
			break running
		case <-stopTicker.C:
			if _, e := os.Stat(stopPath); e == nil {
				os.Remove(stopPath)
				break running
			}
		case <-dbTicker.C:
			if e := conn.PingContext(ctx); e != nil {
				err = errors.New("数据库实例锁连接中断，请确认 MySQL 后重启网关")
				break running
			}
		}
	}
	log.Print("正在等待进行中的请求完成")
	graceful, done := context.WithTimeout(context.Background(), time.Duration(cfg.Timeout+10)*time.Second)
	defer done()
	if e := server.Shutdown(graceful); e != nil {
		return e
	}
	return err
}
func main() {
	if err := run(); err != nil {
		log.Fatal(err)
	}
}
