package config

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"
)

func env(m map[string]string) func(string) string { return func(k string) string { return m[k] } }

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
	if all := fmt.Sprintf("%v %+v %#v %s", cfg, cfg, cfg, asJSON); strings.Contains(all, "sekali") {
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
			return base[k]
		})
		if err == nil || !strings.Contains(err.Error(), name) || strings.Contains(err.Error(), "rahasia") {
			t.Errorf("%s=%s: %v", name, bad, err)
		}
	}
}
