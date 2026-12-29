package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"strings"
	"testing"
	"time"
)

func TestTokenCommands(t *testing.T) {
	env := map[string]string{"ARCDN_DATA_DIR": t.TempDir()}
	cli := func(args ...string) (string, error) {
		var out bytes.Buffer
		err := run(context.Background(), args, func(k string) string { return env[k] }, &out, io.Discard)
		return out.String(), err
	}

	out, err := cli("token", "create", "-name", "laptop")
	secret := strings.TrimSpace(out)
	if err != nil || !strings.HasPrefix(secret, "arcdn_") {
		t.Fatalf("create: %q, %v", out, err)
	}
	out, err = cli("token", "list")
	if err != nil || !strings.Contains(out, "laptop") || !strings.Contains(out, "aktif") || strings.Contains(out, secret) {
		t.Fatalf("list: %q, %v", out, err)
	}
	if _, err := cli("token", "revoke", "1"); err != nil {
		t.Fatal(err)
	}
	if out, _ = cli("token", "list"); !strings.Contains(out, "dicabut") {
		t.Fatalf("list setelah revoke: %q", out)
	}
	if _, err := cli("token", "revoke", "1"); err == nil {
		t.Fatal("revoke kedua seharusnya gagal")
	}
	for _, args := range [][]string{{}, {"apa"}, {"token"}, {"token", "apa"}, {"serve", "x"}} {
		if _, err := cli(args...); !errors.Is(err, errUsage) {
			t.Errorf("%v: %v", args, err)
		}
	}
	delete(env, "ARCDN_DATA_DIR")
	if _, err := cli("serve"); err == nil || !strings.Contains(err.Error(), "ARCDN_DATA_DIR wajib") {
		t.Fatalf("tanpa ARCDN_DATA_DIR: %v", err)
	}
}

func TestServeStopsWhenContextEnds(t *testing.T) {
	env := map[string]string{"ARCDN_DATA_DIR": t.TempDir(), "ARCDN_ADDR": "127.0.0.1:0"}
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	if err := run(ctx, []string{"serve"}, func(k string) string { return env[k] }, io.Discard, io.Discard); err != nil {
		t.Fatal(err)
	}
}
