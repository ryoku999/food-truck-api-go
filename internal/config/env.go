package config

import (
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/joho/godotenv"
)

func Get(name, fallback string) string {
	if v := os.Getenv(name); v != "" {
		return v
	}
	return fallback
}

func Duration(s string) time.Duration {
	if strings.HasSuffix(s, "d") || strings.HasSuffix(s, "w") {
		v, err := strconv.Atoi(s[:len(s)-1])
		if err != nil || v < 1 || v > 3650 {
			return 0
		}
		n := 24 * time.Hour
		if strings.HasSuffix(s, "w") {
			n *= 7
		}
		return time.Duration(v) * n
	}
	d, _ := time.ParseDuration(s)
	return d
}

func Origins() []string {
	var origins []string
	for _, origin := range strings.Split(Get("CORS_ORIGINS", "http://localhost:5173,http://localhost:7000"), ",") {
		if origin = strings.TrimSpace(origin); origin != "" {
			origins = append(origins, origin)
		}
	}
	return origins
}

func AccessCookie() string { return Get("AUTH_ACCESS_COOKIE_NAME", "food-truck-access") }

func Load() error {
	if err := godotenv.Load(); err != nil && !errors.Is(err, os.ErrNotExist) {
		return errors.New("configuración .env inválida")
	}
	return nil
}

func ValidateServer() error {
	if len(os.Getenv("JWT_SECRET")) < 32 {
		return errors.New("JWT_SECRET debe contener al menos 32 bytes")
	}
	if (Get("NODE_ENV", "development") == "production" || Get("AUTH_COOKIE_SAME_SITE", "lax") == "none") && Get("AUTH_COOKIE_SECURE", "false") != "true" {
		return errors.New("AUTH_COOKIE_SECURE debe ser true en producción o con SameSite=None")
	}
	for _, name := range []string{"JWT_EXPIRES_IN", "JWT_REFRESH_EXPIRES_IN"} {
		if Duration(Get(name, "15m")) <= 0 {
			return fmt.Errorf("%s tiene una duración inválida", name)
		}
	}
	return nil
}
