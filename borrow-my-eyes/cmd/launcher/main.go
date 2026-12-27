package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"github.com/yeah14/borrow-my-eyes/server"
)

func main() {
	if err := server.LoadDotEnv("."); err != nil {
		log.Fatalf("读取 .env.local 失败: %v", err)
	}
	cfg, err := server.ConfigFromEnv()
	if err != nil {
		log.Fatal(err)
	}
	if cfg.StaticDir == "" {
		cfg.StaticDir = filepath.Join("web", "dist")
	}
	abs, err := filepath.Abs(cfg.StaticDir)
	if err != nil {
		log.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(abs, "index.html")); err != nil {
		log.Fatalf("缺少 web 构建产物 %s；请先在 web 目录执行 npm run build", abs)
	}

	tunnel := len(os.Args) == 2 && (os.Args[1] == "--tunnel" || os.Args[1] == "--ngrok")
	ngrok := tunnel && os.Args[1] == "--ngrok"
	if tunnel {
		// The tunnel always uses a fresh loopback port, never the LAN listener.
		cfg.LAN, cfg.LANHTTP = false, false
		cfg.Addr, cfg.TLSCert, cfg.TLSKey = "127.0.0.1:0", "", ""
	}
	if cfg.LAN {
		if !server.IsPrivateLANAddr(cfg.Addr) {
			log.Fatal("EYES_LAN=1 时 EYES_ADDR 必须绑定具体私网 IPv4 地址")
		}
		if !cfg.LANHTTP && (cfg.TLSCert == "" || cfg.TLSKey == "") {
			log.Fatal("HTTPS 局域网模式必须配置 EYES_TLS_CERT 和 EYES_TLS_KEY")
		}
		if cfg.LANHTTP && (cfg.TLSCert != "" || cfg.TLSKey != "") {
			log.Fatal("EYES_LAN_HTTP=1 时请清空 TLS 证书配置")
		}
	} else if !server.IsLoopbackAddr(cfg.Addr) {
		log.Fatal("绑定非回环地址需要 EYES_LAN=1")
	}

	var provider server.Provider = server.DemoProvider{}
	if cfg.Mode == server.ModeLive {
		p, err := server.NewLiveProvider(cfg)
		if err != nil {
			log.Fatal(err)
		}
		provider = p
	}
	if tunnel {
		if err := runTunnel(cfg, provider, ngrok); err != nil {
			log.Fatal(err)
		}
		return
	}
	archive, err := server.OpenArchiveStore(cfg.UserDataDir)
	if err != nil {
		log.Fatalf("打开用户归档失败: %v", err)
	}
	defer archive.Close()
	cfg.Archive = archive
	manager := server.NewManager(cfg, provider)
	srv := server.NewServer(securityHeaders(server.NewHandler(cfg, manager)))
	srv.Addr = cfg.Addr

	scheme := "http"
	if cfg.TLSCert != "" {
		scheme = "https"
	}
	fmt.Printf("带上我的眼睛 · %s://%s\n模式：%s；管理员后台：%s://%s/admin\n", scheme, cfg.Addr, cfg.Mode, scheme, cfg.Addr)

	go func() {
		var listenErr error
		if cfg.TLSCert != "" {
			listenErr = srv.ListenAndServeTLS(cfg.TLSCert, cfg.TLSKey)
		} else {
			listenErr = srv.ListenAndServe()
		}
		if listenErr != nil && !errors.Is(listenErr, http.ErrServerClosed) {
			log.Fatal(listenErr)
		}
	}()

	stop := make(chan os.Signal, 1)
	signal.Notify(stop, os.Interrupt, syscall.SIGTERM)
	<-stop
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = srv.Shutdown(ctx)
}

func securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("Permissions-Policy", "camera=(self), microphone=()")
		w.Header().Set("X-Frame-Options", "DENY")
		next.ServeHTTP(w, r)
	})
}
