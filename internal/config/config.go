// Package config loads runtime settings from the environment.
package config

import (
	"fmt"
	"net"
	"os"
	"strconv"
	"strings"
	"time"
)

// Config holds every setting the server needs at startup.
type Config struct {
	Env                  string
	Host                 string
	Port                 int
	DatabasePath         string
	JWTSecret            string
	BingyanBaseURL       string
	BingyanEncryptionKey string
	// TrustedProxies 是可信反向代理的 IP 或 CIDR。为空时不信任任何代理，
	// 客户端 IP 只取 TCP 连接地址，X-Forwarded-For 一律忽略。
	TrustedProxies []string
	AI             AIConfig
	ReadTimeout          time.Duration
	WriteTimeout         time.Duration
	ShutdownPeriod       time.Duration
}

// Load reads the environment and returns a validated Config.
func Load() (Config, error) {
	port, err := envInt("PORT", 8080)
	if err != nil {
		return Config{}, err
	}
	if port < 1 || port > 65535 {
		return Config{}, fmt.Errorf("PORT must be 1-65535, got %d", port)
	}

	readTimeout, err := envDuration("READ_TIMEOUT", 5*time.Second)
	if err != nil {
		return Config{}, err
	}
	writeTimeout, err := envDuration("WRITE_TIMEOUT", 10*time.Second)
	if err != nil {
		return Config{}, err
	}
	shutdownPeriod, err := envDuration("SHUTDOWN_PERIOD", 10*time.Second)
	if err != nil {
		return Config{}, err
	}
	ai, err := loadAIConfig()
	if err != nil {
		return Config{}, err
	}

	return Config{
		Env:                  envString("APP_ENV", "development"),
		Host:                 envString("HOST", ""),
		Port:                 port,
		DatabasePath:         envString("DATABASE_PATH", "data/hustorbit.db"),
		JWTSecret:            os.Getenv("JWT_SECRET"),
		BingyanBaseURL:       envString("BINGYAN_BASE_URL", "https://open-api.bingyan.net"),
		BingyanEncryptionKey: os.Getenv("BINGYAN_ENCRYPTION_KEY"),
		TrustedProxies:       envList("TRUSTED_PROXIES"),
		AI:                   ai,
		ReadTimeout:          readTimeout,
		WriteTimeout:         writeTimeout,
		ShutdownPeriod:       shutdownPeriod,
	}, nil
}

// Addr is the listen address for net/http.
func (c Config) Addr() string {
	return net.JoinHostPort(c.Host, strconv.Itoa(c.Port))
}

func envString(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

// envList 读取逗号分隔的列表，忽略空项。
func envList(key string) []string {
	var items []string
	for _, item := range strings.Split(os.Getenv(key), ",") {
		if item = strings.TrimSpace(item); item != "" {
			items = append(items, item)
		}
	}
	return items
}

func envInt(key string, fallback int) (int, error) {
	raw := os.Getenv(key)
	if raw == "" {
		return fallback, nil
	}
	v, err := strconv.Atoi(raw)
	if err != nil {
		return 0, fmt.Errorf("%s must be an integer, got %q", key, raw)
	}
	return v, nil
}

func envDuration(key string, fallback time.Duration) (time.Duration, error) {
	raw := os.Getenv(key)
	if raw == "" {
		return fallback, nil
	}
	v, err := time.ParseDuration(raw)
	if err != nil {
		return 0, fmt.Errorf("%s must be a duration such as 5s, got %q", key, raw)
	}
	return v, nil
}
