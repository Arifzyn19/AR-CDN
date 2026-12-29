// Package config memuat konfigurasi aplikasi dari environment.
package config

import (
	"errors"
	"fmt"
	"log/slog"
	"math"
	"net"
	"path/filepath"
	"strconv"
	"time"
)

const bytesPerMB = 1 << 20

// Config adalah seluruh konfigurasi yang sudah divalidasi.
type Config struct {
	Addr            string
	DataDir         string
	MaxFileSize     int64 // byte
	RequestTimeout  time.Duration
	UploadTimeout   time.Duration
	ShutdownTimeout time.Duration
	LogLevel        slog.Level
}

func (c Config) DatabasePath() string { return filepath.Join(c.DataDir, "arcdn.db") }
func (c Config) TempDir() string      { return filepath.Join(c.DataDir, "tmp") }
func (c Config) StorageDir() string   { return filepath.Join(c.DataDir, "storage") }

// Load membaca konfigurasi lewat getenv, biasanya os.Getenv. Semua masalah
// dikumpulkan supaya bisa diperbaiki sekaligus.
func Load(getenv func(string) string) (Config, error) {
	var errs []error

	value := func(name, fallback string) string {
		if v := getenv(name); v != "" {
			return v
		}
		return fallback
	}
	duration := func(name, fallback string) time.Duration {
		d, err := time.ParseDuration(value(name, fallback))
		if err != nil || d <= 0 {
			errs = append(errs, fmt.Errorf("%s harus berupa durasi positif, misalnya %s", name, fallback))
		}
		return d
	}

	cfg := Config{
		Addr:            value("ARCDN_ADDR", "127.0.0.1:8080"),
		RequestTimeout:  duration("ARCDN_REQUEST_TIMEOUT", "30s"),
		UploadTimeout:   duration("ARCDN_UPLOAD_TIMEOUT", "10m"),
		ShutdownTimeout: duration("ARCDN_SHUTDOWN_TIMEOUT", "30s"),
	}

	if _, _, err := net.SplitHostPort(cfg.Addr); err != nil {
		errs = append(errs, errors.New("ARCDN_ADDR harus berformat host:port, misalnya 127.0.0.1:8080"))
	}

	if dir := getenv("ARCDN_DATA_DIR"); dir == "" {
		errs = append(errs, errors.New("ARCDN_DATA_DIR wajib diisi"))
	} else if abs, err := filepath.Abs(dir); err != nil {
		errs = append(errs, fmt.Errorf("ARCDN_DATA_DIR tidak valid: %w", err))
	} else {
		cfg.DataDir = abs
	}

	mb, err := strconv.ParseInt(value("ARCDN_MAX_FILE_SIZE_MB", "50"), 10, 64)
	if err != nil || mb <= 0 || mb > math.MaxInt32 {
		errs = append(errs, errors.New("ARCDN_MAX_FILE_SIZE_MB harus berupa bilangan bulat positif"))
	}
	cfg.MaxFileSize = mb * bytesPerMB

	if err := cfg.LogLevel.UnmarshalText([]byte(value("ARCDN_LOG_LEVEL", "info"))); err != nil {
		errs = append(errs, errors.New("ARCDN_LOG_LEVEL harus debug, info, warn, atau error"))
	}

	if len(errs) > 0 {
		return Config{}, errors.Join(errs...)
	}
	return cfg, nil
}
