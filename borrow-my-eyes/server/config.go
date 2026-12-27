package server

import (
	"bufio"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

const (
	defaultModel             = "qwen4-max"
	defaultTemperature       = 0.4
	defaultMaxTokens         = 350
	defaultStoryMaxTokens    = 768
	maxConfiguredMaxTokens   = 4096
	defaultUpstreamTimeoutMS = 8000
	defaultUpstreamTimeout   = 8 * time.Second
)

// parseOptionalBool returns nil when unset so model-specific parameters are
// omitted unless explicitly configured. "false"/"0" and "true"/"1" are accepted.
func parseOptionalBool(v string) *bool {
	t := strings.TrimSpace(v)
	if t == "" {
		return nil
	}
	if strings.EqualFold(t, "true") || t == "1" {
		value := true
		return &value
	}
	if strings.EqualFold(t, "false") || t == "0" {
		value := false
		return &value
	}
	return nil
}

func envInt(v string, fallback, min, max int) int {
	n, err := strconv.Atoi(strings.TrimSpace(v))
	if err != nil || n < min || n > max {
		return fallback
	}
	return n
}

func envDuration(v string, fallback time.Duration) time.Duration {
	ms, err := strconv.Atoi(strings.TrimSpace(v))
	if err != nil || ms <= 0 {
		return fallback
	}
	d := time.Duration(ms) * time.Millisecond
	if d > 60*time.Second {
		return fallback
	}
	return d
}

func envModel(v string) string {
	if s := strings.TrimSpace(v); s != "" {
		return s
	}
	return defaultModel
}

func envTemperature(v string, fallback float64) float64 {
	f, err := strconv.ParseFloat(strings.TrimSpace(v), 64)
	if err != nil || f < 0 || f > 2 {
		return fallback
	}
	return f
}

var envKeyPattern = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// LoadDotEnv reads KEY=VALUE lines from the project root .env.local.
// Process environment always wins; no shell execution or interpolation.
func LoadDotEnv(root string) error {
	f, err := os.Open(filepath.Join(root, ".env.local"))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if strings.HasPrefix(line, "export ") {
			line = strings.TrimSpace(strings.TrimPrefix(line, "export "))
		}
		idx := strings.IndexByte(line, '=')
		if idx <= 0 {
			continue
		}
		key := strings.TrimSpace(line[:idx])
		if !envKeyPattern.MatchString(key) {
			continue
		}
		if _, exists := os.LookupEnv(key); exists {
			continue
		}
		val := strings.TrimSpace(line[idx+1:])
		if len(val) >= 2 && ((val[0] == '"' && val[len(val)-1] == '"') || (val[0] == '\'' && val[len(val)-1] == '\'')) {
			val = val[1 : len(val)-1]
		}
		_ = os.Setenv(key, val)
	}
	return sc.Err()
}

// ConfigFromEnv builds the server/launcher config from process environment.
func ConfigFromEnv() (Config, error) {
	cfg := Config{
		Mode:                  strings.ToLower(strings.TrimSpace(os.Getenv("EYES_MODE"))),
		Addr:                  strings.TrimSpace(os.Getenv("EYES_ADDR")),
		LAN:                   os.Getenv("EYES_LAN") == "1",
		LANHTTP:               os.Getenv("EYES_LAN_HTTP") == "1",
		TLSCert:               strings.TrimSpace(os.Getenv("EYES_TLS_CERT")),
		TLSKey:                strings.TrimSpace(os.Getenv("EYES_TLS_KEY")),
		ChatURL:               strings.TrimSpace(os.Getenv("EYES_CHAT_URL")),
		Model:                 envModel(os.Getenv("EYES_MODEL")),
		APIKey:                strings.TrimSpace(os.Getenv("EYES_API_KEY")),
		EnableThinking:        parseOptionalBool(os.Getenv("EYES_ENABLE_THINKING")),
		Temperature:           envTemperature(os.Getenv("EYES_TEMPERATURE"), defaultTemperature),
		MaxTokens:             envInt(os.Getenv("EYES_MAX_TOKENS"), defaultMaxTokens, 1, maxConfiguredMaxTokens),
		StoryMaxTokens:        envInt(os.Getenv("EYES_STORY_MAX_TOKENS"), defaultStoryMaxTokens, defaultMaxTokens, maxConfiguredMaxTokens),
		UpstreamTimeout:       envDuration(os.Getenv("EYES_UPSTREAM_TIMEOUT_MS"), defaultUpstreamTimeout),
		AdminPassword:         os.Getenv("EYES_ADMIN_PASSWORD"),
		StaticDir:             strings.TrimSpace(os.Getenv("EYES_STATIC_DIR")),
		UserDataDir:           strings.TrimSpace(os.Getenv("EYES_USER_DATA_DIR")),
		TopicsEnabled:         os.Getenv("EYES_TOPICS_ENABLED") == "1",
		TopicProactiveEnabled: os.Getenv("EYES_TOPIC_PROACTIVE_ENABLED") == "1",
		Clock:                 RealClock,
	}
	if cfg.Mode == "" {
		cfg.Mode = ModeDemo
	}
	if cfg.Addr == "" {
		cfg.Addr = "127.0.0.1:8787"
	}
	if cfg.Mode != ModeDemo && cfg.Mode != ModeLive {
		return cfg, fmt.Errorf("EYES_MODE must be demo or live")
	}
	if (cfg.TLSCert == "") != (cfg.TLSKey == "") {
		return cfg, fmt.Errorf("EYES_TLS_CERT and EYES_TLS_KEY must both be set")
	}
	if cfg.Mode == ModeLive {
		if _, err := NewLiveProvider(cfg); err != nil {
			return cfg, fmt.Errorf("live mode requires https EYES_CHAT_URL, EYES_MODEL and EYES_API_KEY: %w", err)
		}
	}
	return cfg, nil
}
