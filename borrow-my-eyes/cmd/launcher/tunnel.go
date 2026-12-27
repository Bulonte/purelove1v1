package main

import (
	"bufio"
	"context"
	"crypto/rand"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/skip2/go-qrcode"
	"github.com/yeah14/borrow-my-eyes/server"
)

// Only the current Quick Tunnel can reach this dedicated loopback listener.
func tunnelGate(host, key string, open bool, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "private, no-store")
		w.Header().Set("Referrer-Policy", "no-referrer")
		origin := r.Header.Get("Origin")
		if r.Host != host || r.Header.Get("X-Forwarded-Proto") != "https" || (origin != "" && origin != "https://"+host) {
			http.Error(w, "HTTPS origin required", http.StatusForbidden)
			return
		}
		if !open {
			const name = "__Host-eyes"
			if r.Method == "GET" && r.URL.Path == "/join/"+key {
				http.SetCookie(w, &http.Cookie{Name: name, Value: key, Path: "/", Secure: true, HttpOnly: true, SameSite: http.SameSiteLaxMode})
				http.Redirect(w, r, "/", http.StatusSeeOther)
				return
			}
			cookie, err := r.Cookie(name)
			if err != nil || cookie.Value != key {
				http.Error(w, "请使用本次演示的完整链接或重新扫码", http.StatusForbidden)
				return
			}
		}
		// Adapt only authenticated same-origin requests to the local app.
		r.Host = "127.0.0.1"
		if origin != "" {
			r.Header.Set("Origin", "http://127.0.0.1")
		}
		next.ServeHTTP(w, r)
	})
}

func runTunnel(cfg server.Config, provider server.Provider, ngrok bool) error {
	if cfg.LAN || cfg.TLSCert != "" {
		return fmt.Errorf("公网演示请关闭 LAN 和本地 TLS 配置")
	}
	tool := "cloudflared"
	if ngrok {
		tool = "ngrok"
	}
	bin, err := exec.LookPath(tool)
	if err != nil {
		if ngrok {
			return fmt.Errorf("没有找到 ngrok，请从 https://ngrok.com/download 安装并重新打开终端")
		}
		bin = filepath.Join(os.Getenv("ProgramFiles(x86)"), "cloudflared", "cloudflared.exe")
		if _, err := os.Stat(bin); err != nil {
			return fmt.Errorf("请先安装 cloudflared: %w", err)
		}
	}
	dir, err := os.MkdirTemp("", "eyes-demo-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	archive, err := server.OpenDemoArchiveStore(dir, cfg.UserDataDir)
	if err != nil {
		return err
	}
	defer archive.Close()
	cfg.Archive = archive
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return err
	}
	defer ln.Close()
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt)
	defer cancel()
	args := []string{"tunnel", "--no-autoupdate", "--protocol", "http2", "--url", "http://" + ln.Addr().String()}
	if ngrok {
		// Let ngrok locate its own config, including MSIX virtualized paths.
		args = []string{"http", "http://" + ln.Addr().String(), "--log=stdout", "--log-format=logfmt", "--inspect=false", "--url", "https://"}
	}
	cmd := exec.CommandContext(ctx, bin, args...)
	for _, entry := range os.Environ() {
		if !strings.HasPrefix(strings.ToUpper(entry), "EYES_") {
			cmd.Env = append(cmd.Env, entry)
		}
	}
	logs, err := cmd.StderrPipe()
	if err != nil {
		return err
	}
	cmd.Stdout = cmd.Stderr
	if err := cmd.Start(); err != nil {
		return err
	}
	defer func() { cancel(); _ = cmd.Wait() }()
	ready := make(chan string, 1)
	var limited bool
	done := make(chan struct{})
	go func() {
		defer close(done)
		re := regexp.MustCompile(`https://([a-z0-9-]+\.trycloudflare\.com)\b`)
		ngrokURL := regexp.MustCompile(`url=(https://\S+)`)
		scanner := bufio.NewScanner(logs)
		var host string
		for scanner.Scan() {
			line := scanner.Text()
			if strings.Contains(line, "status 429") {
				limited = true
			}
			if ngrok {
				if m := ngrokURL.FindStringSubmatch(line); m != nil {
					if parsed, err := url.Parse(strings.TrimRight(m[1], `",`)); err == nil {
						host = parsed.Host
					}
				}
				if host == "" {
					if m := regexp.MustCompile(`https://([a-z0-9-]+\\.ngrok-free\\.(?:app|dev))`).FindStringSubmatch(line); m != nil {
						host = m[1]
					}
				}
			} else if m := re.FindStringSubmatch(line); m != nil {
				host = m[1]
			}
			connected := strings.Contains(line, "Registered tunnel connection")
			if ngrok {
				connected = true
			}
			if host != "" && connected {
				select {
				case ready <- host:
				default:
				}
			}
			if strings.Contains(line, " ERR ") || strings.Contains(line, "lvl=eror") || (!ngrok && !strings.Contains(line, " INF ")) {
				fmt.Println(line)
			}
		}
	}()
	if ngrok {
		fmt.Println("正在连接 ngrok…")
	} else {
		fmt.Println("正在连接 Cloudflare…")
	}
	var host string
	select {
	case host = <-ready:
	case <-done:
		if ngrok {
			return fmt.Errorf("ngrok 未能启动，请检查 authtoken 配置")
		}
		if limited {
			return fmt.Errorf("Cloudflare 临时网址申请被限流 (429)，请稍后再试，不要连续重启")
		}
		return fmt.Errorf("Cloudflare 启动失败，请检查网络和 cloudflared 配置")
	case <-time.After(90 * time.Second):
		if ngrok {
			return fmt.Errorf("连接 ngrok 超时，请检查网络")
		}
		return fmt.Errorf("连接超时，请检查网络是否允许 TCP 7844")
	case <-ctx.Done():
		return nil
	}
	key := rand.Text()
	open := ngrok
	link := "https://" + host
	if !open {
		link += "/join/" + key
	}
	qr := filepath.Join(dir, "invite.png")
	if err := qrcode.WriteFile(link, qrcode.Medium, 512, qr); err != nil {
		return err
	}
	handler := server.NewHandler(cfg, server.NewManager(cfg, provider))
	srv := server.NewServer(securityHeaders(tunnelGate(host, key, open, handler)))
	defer srv.Close()
	failure := make(chan error, 1)
	go func() { failure <- srv.Serve(ln) }()
	if open {
		fmt.Printf("带上我的眼睛 · %s\n固定公网网址：%s\n二维码：%s\n此网址无需访问凭证；任何拿到网址的人都可以使用本场 AI 和会话。按 Ctrl+C 退出并清理临时对话和图片，已授权的长期记忆保留。\n", cfg.Mode, link, qr)
	} else {
		fmt.Printf("带上我的眼睛 · %s\n完整邀请链接：%s\n二维码：%s\n仅分享给可信参与者，本场归档按用户名共享。按 Ctrl+C 退出并清理临时对话和图片，已授权的长期记忆保留。\n", cfg.Mode, link, qr)
	}
	select {
	case <-ctx.Done():
		return nil
	case <-done:
		return fmt.Errorf("Cloudflare 已退出，请重新启动")
	case err := <-failure:
		return err
	}
}
