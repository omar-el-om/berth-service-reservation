// Package config lit et vérifie les variables d'environnement au démarrage.
package config

import (
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"
)

type Config struct {
	GRPCAddr        string
	HTTPAddr        string
	DatabaseURL     string
	DatabaseConns   int
	RedisAddr       string
	RedisPassword   string
	CacheEnabled    bool
	RatePerSecond   int
	RateBurst       int
	Tokens          map[string]string // jeton -> nom du client
	Reflection      bool
	ShutdownTimeout time.Duration
}

func Load() (Config, error) {
	var errs []error
	number := func(name string, fallback int) int {
		raw := os.Getenv(name)
		if raw == "" {
			return fallback
		}
		n, err := strconv.Atoi(raw)
		if err != nil || n < 0 {
			errs = append(errs, fmt.Errorf("%s doit être un nombre positif", name))
		}
		return n
	}
	tokens, err := parseTokens(os.Getenv("API_TOKENS"))
	if err != nil {
		errs = append(errs, err)
	}
	c := Config{
		GRPCAddr:        text("GRPC_ADDR", ":50051"),
		HTTPAddr:        text("HTTP_ADDR", ":9090"),
		DatabaseURL:     os.Getenv("DATABASE_URL"),
		DatabaseConns:   number("DATABASE_CONNS", 20),
		RedisAddr:       text("REDIS_ADDR", "localhost:6379"),
		RedisPassword:   os.Getenv("REDIS_PASSWORD"),
		CacheEnabled:    text("CACHE_ENABLED", "true") == "true",
		RatePerSecond:   number("RATE_PER_SECOND", 200),
		RateBurst:       number("RATE_BURST", 400),
		Tokens:          tokens,
		Reflection:      text("GRPC_REFLECTION", "false") == "true",
		ShutdownTimeout: time.Duration(number("SHUTDOWN_SECONDS", 20)) * time.Second,
	}
	if c.DatabaseURL == "" {
		errs = append(errs, errors.New("DATABASE_URL est obligatoire"))
	}
	if c.DatabaseConns == 0 || (c.RatePerSecond > 0 && c.RateBurst == 0) {
		errs = append(errs, errors.New("DATABASE_CONNS et RATE_BURST doivent être supérieurs à 0"))
	}
	return c, errors.Join(errs...)
}

func text(name, fallback string) string {
	if v := os.Getenv(name); v != "" {
		return v
	}
	return fallback
}

// parseTokens lit « capitainerie:jeton1,agent:jeton2 ».
func parseTokens(raw string) (map[string]string, error) {
	tokens := map[string]string{}
	for _, pair := range strings.Split(raw, ",") {
		if strings.TrimSpace(pair) == "" {
			continue
		}
		name, token, ok := strings.Cut(strings.TrimSpace(pair), ":")
		if !ok || name == "" || len(token) < 16 {
			return nil, errors.New("API_TOKENS : format nom:jeton, 16 caractères minimum par jeton")
		}
		tokens[token] = name
	}
	if len(tokens) == 0 {
		return nil, errors.New("API_TOKENS est obligatoire")
	}
	return tokens, nil
}
