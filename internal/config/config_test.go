package config

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/Arifzyn19/AR-CDN/internal/backup"
)

const testHash = "$2a$04$sCJQ9LHnQ6sZVMvHSRL9KOzaJ0eZLDW4M8y2BR9P0Wq8KyF/mYxcq"

// env menambahkan nilai yang wajib, kecuali sudah diisi.
func env(m map[string]string) func(string) string {
	return func(k string) string {
		if v, ok := m[k]; ok {
			return v
		}
		return map[string]string{
			"ARCDN_PANEL_PASSWORD_HASH": testHash,
			"ARCDN_IMAGE_BASE_URL":      "https://img.example.com", "ARCDN_VIDEO_BASE_URL": "https://vid.example.com",
		}[k]
	}
}

func TestLoadDefaults(t *testing.T) {
	cfg, err := Load(env(map[string]string{"ARCDN_DATA_DIR": t.TempDir()}))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.MaxFileSize != 50<<20 || cfg.RequestTimeout != 30*time.Second || cfg.Addr != "127.0.0.1:8080" {
		t.Fatalf("default salah: %+v", cfg)
	}
}

func TestLoadReportsAllProblems(t *testing.T) {
	_, err := Load(env(map[string]string{
		"ARCDN_ADDR": "8080", "ARCDN_MAX_FILE_SIZE_MB": "0", "ARCDN_UPLOAD_TIMEOUT": "-1s", "ARCDN_LOG_LEVEL": "berisik",
	}))
	if err == nil {
		t.Fatal("seharusnya gagal")
	}
	for _, name := range []string{"ARCDN_DATA_DIR wajib", "ARCDN_ADDR", "ARCDN_MAX_FILE_SIZE_MB", "ARCDN_UPLOAD_TIMEOUT", "ARCDN_LOG_LEVEL"} {
		if !strings.Contains(err.Error(), name) {
			t.Errorf("pesan tidak menyebut %q: %v", name, err)
		}
	}
}

func TestTelegramConfig(t *testing.T) {
	base := map[string]string{
		"ARCDN_DATA_DIR": t.TempDir(), "ARCDN_STORAGE_DRIVER": "telegram",
		"ARCDN_TELEGRAM_BOT_TOKEN": "123:rahasia-sekali", "ARCDN_TELEGRAM_CHANNEL_ID": "-1001",
	}
	cfg, err := Load(env(base))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Telegram.PartSize != 19<<20 || cfg.Telegram.SendInterval != time.Second || cfg.Telegram.Token.Reveal() != "123:rahasia-sekali" {
		t.Fatalf("default salah: %+v", cfg.Telegram)
	}
	asJSON, _ := json.Marshal(cfg)
	if all := fmt.Sprintf("%v %+v %#v %s", cfg, cfg, cfg, asJSON); strings.Contains(all, "sekali") || strings.Contains(all, testHash) {
		t.Errorf("token ikut tercetak: %s", all)
	}

	for name, bad := range map[string]string{
		"ARCDN_STORAGE_DRIVER": "s3", "ARCDN_TELEGRAM_BOT_TOKEN": "rahasia/salah", "ARCDN_TELEGRAM_CHANNEL_ID": "@nama",
		"ARCDN_TELEGRAM_PART_SIZE_MB": "20", "ARCDN_TELEGRAM_SEND_INTERVAL": "cepat",
	} {
		_, err := Load(func(k string) string {
			if k == name {
				return bad
			}
			return env(base)(k)
		})
		if err == nil || !strings.Contains(err.Error(), name) || strings.Contains(err.Error(), "rahasia") {
			t.Errorf("%s=%s: %v", name, bad, err)
		}
	}
}

func TestPublicURLConfig(t *testing.T) {
	load := func(k, v string) (Config, error) {
		return Load(env(map[string]string{"ARCDN_DATA_DIR": t.TempDir(), k: v}))
	}
	cfg, err := load("ARCDN_IMAGE_BASE_URL", "https://IMG.example.com:8443/")
	if err != nil || cfg.ImageBaseURL != "https://img.example.com:8443" || cfg.CacheMaxSize != 1<<30 {
		t.Fatalf("%+v, %v", cfg, err)
	}
	for raw, want := range map[string]string{
		"": "[*]", "none": "[]", "https://a.com, http://localhost:3000/": "[https://a.com http://localhost:3000]",
	} {
		if cfg, err := load("ARCDN_CORS_ORIGINS", raw); err != nil || fmt.Sprint(cfg.CORSOrigins) != want {
			t.Errorf("CORS %q = %v, %v", raw, cfg.CORSOrigins, err)
		}
	}
	for _, bad := range [][2]string{
		{"ARCDN_PANEL_PASSWORD_HASH", ""}, {"ARCDN_PANEL_PASSWORD_HASH", "a4/rusak"}, {"ARCDN_IMAGE_BASE_URL", ""}, {"ARCDN_VIDEO_BASE_URL", "vid.example.com"}, {"ARCDN_IMAGE_BASE_URL", "ftp://a.com"},
		{"ARCDN_IMAGE_BASE_URL", "https://a.com/path"}, {"ARCDN_IMAGE_BASE_URL", "https://a.com?x=1"},
		{"ARCDN_IMAGE_BASE_URL", "https://u:p@a.com"}, {"ARCDN_CORS_ORIGINS", "https://a.com,*"}, {"ARCDN_CACHE_MAX_SIZE_MB", "49"},
	} {
		if _, err := load(bad[0], bad[1]); err == nil || !strings.Contains(err.Error(), bad[0]) {
			t.Errorf("%s=%q: %v", bad[0], bad[1], err)
		}
	}
}

func TestProxyAndBackupConfig(t *testing.T) {
	_, recipient, err := backup.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	load := func(name, value string) (Config, error) {
		return Load(env(map[string]string{"ARCDN_DATA_DIR": dir, name: value}))
	}
	cfg, err := load("ARCDN_TRUSTED_PROXIES", "127.0.0.1, ::1,10.0.0.0/8")
	if err != nil || fmt.Sprint(cfg.TrustedProxies) != "[127.0.0.1/32 ::1/128 10.0.0.0/8]" || cfg.BackupKeep != 14 {
		t.Errorf("%v %d, %v", cfg.TrustedProxies, cfg.BackupKeep, err)
	}
	if cfg, err := load("ARCDN_BACKUP_RECIPIENT", recipient); err != nil || cfg.BackupRecipient != recipient {
		t.Errorf("kunci publik ditolak: %v", err)
	}
	for _, bad := range [][2]string{
		{"ARCDN_TRUSTED_PROXIES", "localhost"}, {"ARCDN_TRUSTED_PROXIES", "0.0.0.0/0"}, {"ARCDN_TRUSTED_PROXIES", "127.0.0.1,"},
		{"ARCDN_BACKUP_KEEP", "0"}, {"ARCDN_BACKUP_RECIPIENT", "AGE-SECRET-KEY-PQ-1SALAHTEMPEL"},
	} {
		_, err := load(bad[0], bad[1])
		if err == nil || !strings.Contains(err.Error(), bad[0]) || strings.Contains(err.Error(), "SALAHTEMPEL") {
			t.Errorf("%v: %v", bad, err)
		}
	}
}

func TestS3Config(t *testing.T) {
	base := map[string]string{
		"ARCDN_DATA_DIR": t.TempDir(), "ARCDN_S3_ENABLED": "true", "ARCDN_S3_ENDPOINT": "https://akun.r2.cloudflarestorage.com/",
		"ARCDN_S3_REGION": "auto", "ARCDN_S3_BUCKET": "cadangan", "ARCDN_S3_ACCESS_KEY_ID": "kunci-akses", "ARCDN_S3_SECRET_ACCESS_KEY": "kunci-rahasia",
	}
	load := func(name, value string) (Config, error) {
		return Load(func(k string) string {
			if k == name {
				return value
			}
			return env(base)(k)
		})
	}
	cfg, err := load("", "")
	if err != nil || !cfg.S3.Enabled || cfg.S3.Endpoint != "https://akun.r2.cloudflarestorage.com" || cfg.S3.SecretKey.Reveal() != "kunci-rahasia" {
		t.Fatalf("%+v, %v", cfg.S3, err)
	}
	asJSON, _ := json.Marshal(cfg)
	if all := fmt.Sprintf("%v %+v %#v %s", cfg, cfg, cfg, asJSON); strings.Contains(all, "kunci-") {
		t.Errorf("kredensial ikut tercetak: %s", all)
	}
	// Dimatikan, tapi salinan lama tetap bisa dibaca.
	if cfg, err := load("ARCDN_S3_ENABLED", ""); err != nil || cfg.S3.Enabled || cfg.S3.Bucket != "cadangan" {
		t.Errorf("%+v, %v", cfg.S3, err)
	}
	for _, bad := range [][2]string{
		{"ARCDN_S3_ENABLED", "ya"}, {"ARCDN_S3_ENDPOINT", ""}, {"ARCDN_S3_ENDPOINT", "http://s3.example.com"},
		{"ARCDN_S3_ENDPOINT", "https://akun.r2.cloudflarestorage.com/cadangan"}, {"ARCDN_S3_REGION", ""}, {"ARCDN_S3_BUCKET", "a/b"},
		{"ARCDN_S3_ACCESS_KEY_ID", ""}, {"ARCDN_S3_SECRET_ACCESS_KEY", "kunci-rahasia salah"},
	} {
		_, err := load(bad[0], bad[1])
		if err == nil || !strings.Contains(err.Error(), bad[0]) || strings.Contains(err.Error(), "kunci-") {
			t.Errorf("%v: %v", bad, err)
		}
	}
}
