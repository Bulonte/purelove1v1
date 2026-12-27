package server

import (
	"bytes"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// StaticHandler serves only files under distDir; it never exposes the project root.
func StaticHandler(distDir string) http.Handler {
	root, err := filepath.Abs(distDir)
	if err != nil {
		root = distDir
	}
	fs := http.Dir(root)

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		clean := path.Clean("/" + r.URL.Path)
		name := strings.TrimPrefix(clean, "/")
		if name == "" {
			name = "index.html"
		}
		if strings.Contains(name, "..") || strings.ContainsRune(name, '\\') {
			http.NotFound(w, r)
			return
		}
		f, err := fs.Open(name)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				// SPA fallback for non-asset routes only.
				if filepath.Ext(name) == "" {
					f, err = fs.Open("index.html")
				}
			}
			if err != nil {
				http.NotFound(w, r)
				return
			}
		}
		defer f.Close()
		stat, err := f.Stat()
		if err != nil || stat.IsDir() {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("X-Content-Type-Options", "nosniff")
		http.ServeContent(w, r, stat.Name(), stat.ModTime(), f)
	})
}

// NewHandler assembles the same-origin /api router and static file handler.
func NewHandler(cfg Config, m *Manager) http.Handler {
	static := StaticHandler(cfg.StaticDir)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		if !checkHostOrigin(w, r, cfg) {
			return
		}
		if r.URL.Path == "/admin" || r.URL.Path == "/admin/" {
			if r.Method != http.MethodGet {
				http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
				return
			}
			http.Redirect(w, r, "/admin.html", http.StatusTemporaryRedirect)
			return
		}
		if strings.HasPrefix(r.URL.Path, "/api/") {
			requestID, ok := requestIDFromHeader(r)
			if !ok && r.Method != http.MethodGet {
				writeJSON(w, http.StatusBadRequest, APIError{
					Code: "bad_request", Message: "X-Request-Id 必须为 32 位 hex",
				})
				return
			}
			serveAPI(w, r, requestID, m)
			return
		}
		static.ServeHTTP(w, r)
	})
}

func serveAPI(w http.ResponseWriter, r *http.Request, requestID string, m *Manager) {
	if strings.HasPrefix(r.URL.Path, "/api/archive") && strings.EqualFold(strings.TrimSpace(r.URL.Query().Get("username")), "yeah14") {
		if _, ok := requireAdmin(w, r, requestID, m); !ok {
			return
		}
	}
	switch r.URL.Path {
	case "/api/health":
		if r.Method != http.MethodGet {
			writeAPIError(w, requestID, errBadRequest, "方法不允许", false, 0, LimitReason(""))
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"v":                 APIVersion,
			"mode":              m.cfg.Mode,
			"configured":        true,
			"max_image_bytes":   MaxImageBytes,
			"server_now_ms":     m.nowMS(),
			"time_zone":         "Asia/Shanghai",
			"request_id":        requestID,
			"walk":              walkConfig(),
			"companion_modes":   []string{companionQuiet, companionNatural},
			"companion_default": companionNatural,
		})
	case "/api/sessions":
		if r.Method != http.MethodPost {
			writeAPIError(w, requestID, errBadRequest, "方法不允许", false, 0, LimitReason(""))
			return
		}
		m.CreateSession(w, r, requestID)
	case "/api/admin/login":
		if r.Method != http.MethodPost {
			writeAPIError(w, requestID, errBadRequest, "方法不允许", false, 0, LimitReason(""))
			return
		}
		adminLogin(w, r, requestID, m)
	case "/api/admin/users":
		if r.Method != http.MethodGet {
			writeAPIError(w, requestID, errBadRequest, "方法不允许", false, 0, LimitReason(""))
			return
		}
		if m.cfg.Archive == nil {
			writeAPIError(w, requestID, errBadRequest, "归档未启用", false, 0, LimitReason(""))
			return
		}
		if _, ok := requireAdmin(w, r, requestID, m); !ok {
			return
		}
		users, err := m.cfg.Archive.users()
		if err == nil {
			users, err = m.cfg.Archive.appendMemoryUsers(users, m.nowMS())
		}
		if err != nil {
			writeAPIError(w, requestID, errModelFailure, "读取用户失败", true, 0, LimitReason(""))
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"users": users})
	case "/api/admin/memories":
		if _, ok := requireAdmin(w, r, requestID, m); !ok {
			return
		}
		name, err := normalizeUserName(r.URL.Query().Get("username"))
		if err != nil {
			writeAPIError(w, requestID, errBadRequest, "用户名无效", false, 0, LimitReason(""))
			return
		}
		serveMemories(w, r, requestID, m, name)
	case "/api/admin/conversations":
		if r.Method != http.MethodGet {
			writeAPIError(w, requestID, errBadRequest, "方法不允许", false, 0, LimitReason(""))
			return
		}
		if m.cfg.Archive == nil {
			writeAPIError(w, requestID, errBadRequest, "归档未启用", false, 0, LimitReason(""))
			return
		}
		if _, ok := requireAdmin(w, r, requestID, m); !ok {
			return
		}
		items, err := m.cfg.Archive.list(r.URL.Query().Get("username"))
		if err != nil {
			writeAPIError(w, requestID, errBadRequest, "用户名无效", false, 0, LimitReason(""))
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"conversations": items})
	case "/api/admin/history":
		if r.Method != http.MethodGet {
			writeAPIError(w, requestID, errBadRequest, "方法不允许", false, 0, LimitReason(""))
			return
		}
		if m.cfg.Archive == nil {
			writeAPIError(w, requestID, errBadRequest, "归档未启用", false, 0, LimitReason(""))
			return
		}
		if _, ok := requireAdmin(w, r, requestID, m); !ok {
			return
		}
		id, err := strconv.ParseInt(r.URL.Query().Get("conversation"), 10, 64)
		if err != nil || id <= 0 {
			writeAPIError(w, requestID, errBadRequest, "会话编号无效", false, 0, LimitReason(""))
			return
		}
		items, err := m.cfg.Archive.history(r.URL.Query().Get("username"), id)
		if err != nil {
			writeAPIError(w, requestID, errBadRequest, "归档读取失败", false, 0, LimitReason(""))
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"turns": items})
	case "/api/admin/delete-user":
		if r.Method != http.MethodPost {
			writeAPIError(w, requestID, errBadRequest, "方法不允许", false, 0, LimitReason(""))
			return
		}
		if m.cfg.Archive == nil {
			writeAPIError(w, requestID, errBadRequest, "归档未启用", false, 0, LimitReason(""))
			return
		}
		if _, ok := requireAdmin(w, r, requestID, m); !ok {
			return
		}
		var body struct {
			Username string `json:"username"`
		}
		if json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&body) != nil {
			writeAPIError(w, requestID, errBadRequest, "请求无效", false, 0, LimitReason(""))
			return
		}
		if strings.EqualFold(strings.TrimSpace(body.Username), "yeah14") {
			writeJSON(w, http.StatusForbidden, APIError{RequestID: requestID, Code: "forbidden", Message: "不能删除管理员账户"})
			return
		}
		if err := m.ClearUserMemories(strings.TrimSpace(body.Username)); err != nil {
			writeAPIError(w, requestID, errModelFailure, "清除用户记忆失败", true, 0, LimitReason(""))
			return
		}
		if err := m.cfg.Archive.deleteUser(body.Username); err != nil {
			writeAPIError(w, requestID, errModelFailure, "删除用户失败", true, 0, LimitReason(""))
			return
		}
		w.WriteHeader(http.StatusNoContent)
	case "/api/turns":
		if r.Method != http.MethodPost {
			writeAPIError(w, requestID, errBadRequest, "方法不允许", false, 0, LimitReason(""))
			return
		}
		m.HandleTurn(w, r, requestID)
	case "/api/session":
		switch r.Method {
		case http.MethodGet:
			m.GetSession(w, r, requestID)
		case http.MethodDelete:
			m.DeleteSession(w, r, requestID)
		default:
			writeAPIError(w, requestID, errBadRequest, "方法不允许", false, 0, LimitReason(""))
		}
	case "/api/session/dismiss":
		if r.Method != http.MethodPost {
			writeAPIError(w, requestID, errBadRequest, "方法不允许", false, 0, LimitReason(""))
			return
		}
		m.DismissWish(w, r, requestID)
	case "/api/session/memories":
		if m.cfg.Archive == nil {
			writeAPIError(w, requestID, errBadRequest, "归档未启用", false, 0, LimitReason(""))
			return
		}
		s, ok := m.authenticate(r)
		if !ok {
			writeAPIError(w, requestID, errUnauthorized, "会话凭证无效或已过期", false, 0, LimitReason(""))
			return
		}
		serveMemories(w, r, requestID, m, s.UserName)
	case "/api/session/end":
		if r.Method != http.MethodPost {
			writeAPIError(w, requestID, errBadRequest, "方法不允许", false, 0, LimitReason(""))
			return
		}
		m.EndSession(w, r, requestID)
	case "/api/archive":
		if r.Method != http.MethodGet || m.cfg.Archive == nil {
			writeAPIError(w, requestID, errBadRequest, "方法不允许", false, 0, LimitReason(""))
			return
		}
		name := r.URL.Query().Get("username")
		items, err := m.cfg.Archive.list(name)
		if err != nil {
			writeAPIError(w, requestID, errBadRequest, "用户名无效", false, 0, LimitReason(""))
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"username": name, "conversations": items})
	case "/api/archive/image":
		if r.Method != http.MethodGet || m.cfg.Archive == nil {
			writeAPIError(w, requestID, errBadRequest, "方法不允许", false, 0, LimitReason(""))
			return
		}
		id, err := strconv.ParseInt(r.URL.Query().Get("conversation"), 10, 64)
		if err != nil || id <= 0 {
			http.NotFound(w, r)
			return
		}
		m.cfg.Archive.serveImage(w, r, r.URL.Query().Get("username"), id, r.URL.Query().Get("file"))
	case "/api/archive/dialogue":
		if r.Method != http.MethodGet || m.cfg.Archive == nil {
			writeAPIError(w, requestID, errBadRequest, "方法不允许", false, 0, LimitReason(""))
			return
		}
		id, err := strconv.ParseInt(r.URL.Query().Get("conversation"), 10, 64)
		if err != nil || id <= 0 {
			writeAPIError(w, requestID, errBadRequest, "会话编号无效", false, 0, LimitReason(""))
			return
		}
		entries, err := m.cfg.Archive.dialogue(r.URL.Query().Get("username"), id)
		if err != nil {
			writeAPIError(w, requestID, errBadRequest, "归档读取失败", false, 0, LimitReason(""))
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"entries": entries})
	case "/api/archive/history":
		if r.Method != http.MethodGet || m.cfg.Archive == nil {
			writeAPIError(w, requestID, errBadRequest, "方法不允许", false, 0, LimitReason(""))
			return
		}
		name := r.URL.Query().Get("username")
		id, err := strconv.ParseInt(r.URL.Query().Get("conversation"), 10, 64)
		if err != nil || id <= 0 {
			writeAPIError(w, requestID, errBadRequest, "会话编号无效", false, 0, LimitReason(""))
			return
		}
		items, err := m.cfg.Archive.history(name, id)
		if err != nil {
			writeAPIError(w, requestID, errBadRequest, "归档读取失败", false, 0, LimitReason(""))
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"username": name, "turns": items})
	default:
		writeJSON(w, http.StatusNotFound, APIError{
			RequestID: requestID, Code: "not_found", Message: "接口不存在",
		})
	}
}

func serveMemories(w http.ResponseWriter, r *http.Request, requestID string, m *Manager, name string) {
	switch r.Method {
	case http.MethodGet:
		items, err := m.cfg.Archive.loadLongMemories(name, m.nowMS())
		if err != nil {
			writeAPIError(w, requestID, errModelFailure, "长期记忆读取失败", true, 0, LimitReason(""))
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"memories": items, "retention_days": memoryRetentionDays(name), "limit": longMemoryLimit(name)})
	case http.MethodDelete:
		if err := m.ClearUserMemories(name); err != nil {
			writeAPIError(w, requestID, errModelFailure, "长期记忆清除失败", true, 0, LimitReason(""))
			return
		}
		w.WriteHeader(http.StatusNoContent)
	default:
		writeAPIError(w, requestID, errBadRequest, "方法不允许", false, 0, LimitReason(""))
	}
}

func sameOrigin(r *http.Request, cfg Config) bool {
	origin := r.Header.Get("Origin")
	if origin == "" {
		return true
	}
	scheme := "http"
	if r.TLS != nil || cfg.TLSCert != "" {
		scheme = "https"
	}
	return origin == scheme+"://"+r.Host
}

func adminLogin(w http.ResponseWriter, r *http.Request, requestID string, m *Manager) {
	if m.cfg.AdminPassword == "" {
		writeAPIError(w, requestID, errModelFailure, "管理员密码未配置，请设置 EYES_ADMIN_PASSWORD", false, 0, LimitReason(""))
		return
	}
	if r.Header.Get("Origin") != "" && !sameOrigin(r, m.cfg) {
		writeAPIError(w, requestID, errBadRequest, "来源无效", false, 0, LimitReason(""))
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 4096))
	if err != nil {
		writeAPIError(w, requestID, errBadRequest, "请求无效", false, 0, LimitReason(""))
		return
	}
	var input struct {
		Password string `json:"password"`
	}
	if json.Unmarshal(body, &input) != nil || subtle.ConstantTimeCompare([]byte(input.Password), []byte(m.cfg.AdminPassword)) != 1 {
		writeAPIError(w, requestID, errUnauthorized, "密码无效", false, 0, LimitReason(""))
		return
	}
	// A superuser session is a normal session bound to the protected account.
	loginBody, _ := json.Marshal(map[string]any{"consent": true, "username": "yeah14", "password": input.Password})
	r.Body = io.NopCloser(bytes.NewReader(loginBody))
	m.CreateSession(w, r, requestID)
}

func requireAdmin(w http.ResponseWriter, r *http.Request, requestID string, m *Manager) (*Session, bool) {
	s, ok := m.authenticate(r)
	if !ok {
		writeAPIError(w, requestID, errUnauthorized, "会话无效", false, 0, LimitReason(""))
		return nil, false
	}
	s.mu.Lock()
	admin := s.IsAdmin
	s.mu.Unlock()
	if !admin {
		writeAPIError(w, requestID, errUnauthorized, "需要管理员权限", false, 0, LimitReason(""))
		return nil, false
	}
	if m.cfg.Archive == nil {
		writeAPIError(w, requestID, errBadRequest, "归档未启用", false, 0, LimitReason(""))
		return nil, false
	}
	return s, true
}

func checkHostOrigin(w http.ResponseWriter, r *http.Request, cfg Config) bool {
	host := r.Host
	if host == "" {
		return false
	}
	if !cfg.LAN && !isLoopback(r) {
		writeJSON(w, http.StatusForbidden, APIError{Code: "forbidden", Message: "仅允许本机访问"})
		return false
	}
	if cfg.LAN {
		// Binding to a specific private IP already limits accepted destinations;
		// reject requests addressed to loopback when LAN mode is active.
		if isLoopback(r) {
			writeJSON(w, http.StatusForbidden, APIError{Code: "forbidden", Message: "LAN 模式请使用配置的私网地址"})
			return false
		}
	}
	origin := r.Header.Get("Origin")
	if origin != "" {
		scheme := "http"
		if r.TLS != nil || cfg.TLSCert != "" {
			scheme = "https"
		}
		if origin != scheme+"://"+host {
			writeJSON(w, http.StatusForbidden, APIError{Code: "forbidden", Message: "Origin 不受允许"})
			return false
		}
	}
	return true
}

// NewServer configures timeouts per §8.
func NewServer(handler http.Handler) *http.Server {
	return &http.Server{
		Handler:           handler,
		ReadTimeout:       10 * time.Second,
		WriteTimeout:      20 * time.Second,
		IdleTimeout:       60 * time.Second,
		ReadHeaderTimeout: 5 * time.Second,
	}
}

func IsLoopbackAddr(addr string) bool {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		host = addr
	}
	if h, _, e := net.SplitHostPort(host); e == nil {
		host = h
	}
	host = strings.Trim(host, "[]")
	return host == "localhost" || host == "127.0.0.1" || host == "::1"
}

func IsPrivateLANAddr(addr string) bool {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		host = addr
	}
	ip := net.ParseIP(host)
	if ip == nil || ip.IsLoopback() || ip.IsUnspecified() || ip.IsLinkLocalUnicast() {
		return false
	}
	return ip.IsPrivate()
}
