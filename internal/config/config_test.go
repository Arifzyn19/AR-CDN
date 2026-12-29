package config

import (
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
