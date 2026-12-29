package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"strconv"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/bcrypt"

	"github.com/Arifzyn19/AR-CDN/internal/cache"
	"github.com/Arifzyn19/AR-CDN/internal/config"
	"github.com/Arifzyn19/AR-CDN/internal/repository"
	"github.com/Arifzyn19/AR-CDN/internal/service"
	"github.com/Arifzyn19/AR-CDN/internal/storage/s3/s3test"
	"github.com/Arifzyn19/AR-CDN/internal/storage/telegram/telegramtest"
)

const testHash = "$2a$04$sCJQ9LHnQ6sZVMvHSRL9KOzaJ0eZLDW4M8y2BR9P0Wq8KyF/mYxcq"

func TestTokenCommands(t *testing.T) {
	env := map[string]string{"ARCDN_PANEL_PASSWORD_HASH": testHash, "ARCDN_IMAGE_BASE_URL": "http://img.test", "ARCDN_VIDEO_BASE_URL": "http://vid.test", "ARCDN_DATA_DIR": t.TempDir()}
	cli := func(args ...string) (string, error) {
		var out bytes.Buffer
		err := run(context.Background(), args, func(k string) string { return env[k] }, nil, &out, io.Discard)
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
	env := map[string]string{"ARCDN_PANEL_PASSWORD_HASH": testHash, "ARCDN_IMAGE_BASE_URL": "http://img.test", "ARCDN_VIDEO_BASE_URL": "http://vid.test", "ARCDN_DATA_DIR": t.TempDir(), "ARCDN_ADDR": "127.0.0.1:0"}
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	if err := run(ctx, []string{"serve"}, func(k string) string { return env[k] }, nil, io.Discard, io.Discard); err != nil {
		t.Fatal(err)
	}
}

func TestVerifyAndReviewWithTelegram(t *testing.T) {
	srv := telegramtest.New()
	defer srv.Close()
	original := telegramAPIURL
	telegramAPIURL = srv.URL
	defer func() { telegramAPIURL = original }()

	env := map[string]string{
		"ARCDN_PANEL_PASSWORD_HASH": testHash, "ARCDN_IMAGE_BASE_URL": "http://img.test", "ARCDN_VIDEO_BASE_URL": "http://vid.test",
		"ARCDN_DATA_DIR": t.TempDir(), "ARCDN_STORAGE_DRIVER": "telegram",
		"ARCDN_TELEGRAM_BOT_TOKEN": telegramtest.Token, "ARCDN_TELEGRAM_CHANNEL_ID": strconv.Itoa(telegramtest.ChannelID),
		"ARCDN_TELEGRAM_SEND_INTERVAL": "1ms",
	}
	getenv := func(k string) string { return env[k] }
	ctx := context.Background()
	cli := func(args ...string) (string, error) {
		var out bytes.Buffer
		err := run(ctx, args, getenv, nil, &out, &out)
		if strings.Contains(out.String()+fmt.Sprint(err), telegramtest.Token) {
			t.Error("token bocor")
		}
		return out.String(), err
	}

	// Siapkan file lewat service yang sama dengan yang dipakai server.
	cfg, err := config.Load(getenv)
	if err != nil {
		t.Fatal(err)
	}
	repo, err := repository.Open(ctx, cfg.DatabasePath())
	if err != nil {
		t.Fatal(err)
	}
	defer repo.Close()
	files, closeStorage, err := openFiles(cfg, repo, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	defer closeStorage()
	upload := func(head string, size int) string {
		body := append([]byte(head), bytes.Repeat([]byte("0123456789abcdefg"), size/17)...)
		f, _, err := files.Upload(ctx, "a", 0, bytes.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		return f.PublicID
	}
	image := upload("\x89PNG\r\n\x1a\n", 2<<20)
	video := upload("\x00\x00\x00\x14ftypisom\x00\x00\x02\x00mp41", 40<<20)
	if n := srv.Messages(); n != 4 { // 1 part gambar dan 3 part video
		t.Errorf("%d pesan di channel", n)
	}

	if out, err := cli("verify", image, video); err != nil || strings.Count(out, "OK ") != 2 {
		t.Fatalf("verify: %q, %v", out, err)
	}
	srv.Corrupt()
	if out, err := cli("verify", image); err == nil || !strings.Contains(out, "GAGAL") {
		t.Fatalf("verify file rusak: %q, %v", out, err)
	}

	srv.FailWhen(func(m string, _ int) *telegramtest.Failure {
		if m == "deleteMessage" {
			return &telegramtest.Failure{Code: 400, Description: "Bad Request: message can't be deleted"}
		}
		return nil
	})
	if n, err := files.Delete(ctx, image); err != nil || n != 1 {
		t.Fatalf("Delete: %d, %v", n, err)
	}
	if out, err := cli("review", "list"); err != nil || !strings.Contains(out, "can't be deleted") {
		t.Fatalf("review list: %q, %v", out, err)
	}
	if _, err := cli("review", "retry"); err == nil {
		t.Fatal("review retry seharusnya melaporkan kegagalan")
	}
	srv.FailWhen(nil)
	if out, err := cli("review", "retry"); err != nil || !strings.Contains(out, "1 sisa") {
		t.Fatalf("review retry: %q, %v", out, err)
	}
	if _, err := cli("review", "done", "1"); err == nil {
		t.Fatal("catatan seharusnya sudah hilang")
	}
	if srv.Messages() != 3 {
		t.Errorf("%d pesan tersisa", srv.Messages())
	}
}

func TestFilesSurviveTelegramOutage(t *testing.T) {
	tg, second := telegramtest.New(), s3test.New()
	defer tg.Close()
	defer second.Close()
	original := telegramAPIURL
	telegramAPIURL = tg.URL
	defer func() { telegramAPIURL = original }()

	env := map[string]string{
		"ARCDN_PANEL_PASSWORD_HASH": testHash, "ARCDN_IMAGE_BASE_URL": "http://img.test", "ARCDN_VIDEO_BASE_URL": "http://vid.test",
		"ARCDN_DATA_DIR": t.TempDir(), "ARCDN_STORAGE_DRIVER": "telegram",
		"ARCDN_TELEGRAM_BOT_TOKEN": telegramtest.Token, "ARCDN_TELEGRAM_CHANNEL_ID": strconv.Itoa(telegramtest.ChannelID),
		"ARCDN_TELEGRAM_SEND_INTERVAL": "1ms",
		"ARCDN_S3_ENDPOINT":            second.URL, "ARCDN_S3_REGION": s3test.Region, "ARCDN_S3_BUCKET": s3test.Bucket,
		"ARCDN_S3_ACCESS_KEY_ID": s3test.AccessKey, "ARCDN_S3_SECRET_ACCESS_KEY": s3test.SecretKey,
	}
	getenv := func(k string) string { return env[k] }
	var log bytes.Buffer
	openAll := func() *service.Files {
		t.Helper()
		cfg, err := config.Load(getenv)
		if err != nil {
			t.Fatal(err)
		}
		repo, err := repository.Open(t.Context(), cfg.DatabasePath())
		if err != nil {
			t.Fatal(err)
		}
		files, closeStorage, err := openFiles(cfg, repo, slog.New(slog.NewJSONHandler(&log, nil)))
		if err != nil {
			t.Fatal(err)
		}
		c, err := cache.Open(t.TempDir(), 100<<20, slog.New(slog.DiscardHandler)) // selalu kosong
		if err != nil {
			t.Fatal(err)
		}
		files.UseCache(c)
		t.Cleanup(func() { closeStorage(); repo.Close() })
		return files
	}
	cli := func(args ...string) (string, error) {
		var out bytes.Buffer
		err := run(t.Context(), args, getenv, nil, &out, &out)
		return out.String(), err
	}

	// File ini diunggah sebelum salinan kedua dinyalakan. Ukurannya 3 part di Telegram.
	content := append([]byte("\x00\x00\x00\x14ftypisom\x00\x00\x02\x00mp41"), bytes.Repeat([]byte("0123456789abcdefg"), (40<<20)/17)...)
	f, _, err := openAll().Upload(t.Context(), "lama.mp4", 0, bytes.NewReader(content))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := cli("copy", "status"); err == nil {
		t.Error("salinan kedua seharusnya mati secara default")
	}
	env["ARCDN_S3_ENABLED"] = "true"
	if out, err := cli("copy", "add", "-limit", "5"); err != nil || !strings.Contains(out, "1 file diantrekan") {
		t.Fatalf("copy add: %q, %v", out, err)
	}

	files := openAll()
	ctx, stop := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { defer close(done); files.RunCopies(ctx) }()
	for deadline := time.Now().Add(20 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		if s, err := files.CopyStats(t.Context()); err != nil || time.Now().After(deadline) {
			t.Fatalf("%+v, %v", s, err)
		} else if s.Copied == 1 {
			break
		}
	}
	stop()
	<-done
	if out, err := cli("copy", "status"); err != nil || !strings.Contains(out, "Sudah disalin   1\n") {
		t.Errorf("copy status: %q, %v", out, err)
	}
	if out, err := cli("verify", f.PublicID); err != nil {
		t.Errorf("verify: %q, %v", out, err)
	}

	tg.FailWhen(func(string, int) *telegramtest.Failure {
		return &telegramtest.Failure{Code: 401, Description: "Unauthorized"}
	})
	files = openAll()
	body, err := files.Content(t.Context(), f)
	if err != nil {
		t.Fatalf("file tidak bisa dibuka tanpa Telegram: %v", err)
	}
	defer body.Close()
	if got, err := io.ReadAll(body); err != nil || !bytes.Equal(got, content) {
		t.Errorf("isi berbeda: %d byte, %v", len(got), err)
	}
	for _, secret := range []string{telegramtest.Token, s3test.SecretKey, s3test.AccessKey} {
		if strings.Contains(log.String(), secret) {
			t.Error("kredensial bocor ke log")
		}
	}
}

func TestPasswordCommand(t *testing.T) {
	hash := func(input string) (string, error) {
		var out bytes.Buffer
		err := run(context.Background(), []string{"password"}, func(string) string { return "" }, strings.NewReader(input), &out, io.Discard)
		return strings.TrimSpace(out.String()), err
	}
	line, err := hash("kuda baterai staples\r\n")
	value, ok := strings.CutPrefix(line, "ARCDN_PANEL_PASSWORD_HASH='")
	if err != nil || !ok || bcrypt.CompareHashAndPassword([]byte(strings.TrimSuffix(value, "'")), []byte("kuda baterai staples")) != nil {
		t.Fatalf("%q, %v", line, err)
	}
	for _, bad := range []string{"", "pendek\n", strings.Repeat("x", 73)} {
		if out, err := hash(bad); err == nil || out != "" {
			t.Errorf("password %q diterima", bad)
		}
	}
}

func TestRestoredDatabaseOpensOldFiles(t *testing.T) {
	srv := telegramtest.New()
	defer srv.Close()
	original := telegramAPIURL
	telegramAPIURL = srv.URL
	defer func() { telegramAPIURL = original }()

	env := map[string]string{
		"ARCDN_PANEL_PASSWORD_HASH": testHash, "ARCDN_IMAGE_BASE_URL": "http://img.test", "ARCDN_VIDEO_BASE_URL": "http://vid.test",
		"ARCDN_DATA_DIR": t.TempDir(), "ARCDN_STORAGE_DRIVER": "telegram",
		"ARCDN_TELEGRAM_BOT_TOKEN": telegramtest.Token, "ARCDN_TELEGRAM_CHANNEL_ID": strconv.Itoa(telegramtest.ChannelID),
		"ARCDN_TELEGRAM_SEND_INTERVAL": "1ms",
	}
	getenv := func(k string) string { return env[k] }
	ctx := t.Context()
	cli := func(stdin string, args ...string) (string, error) {
		var out bytes.Buffer
		err := run(ctx, args, getenv, strings.NewReader(stdin), &out, io.Discard)
		return strings.TrimSpace(out.String()), err
	}

	if out, err := cli("", "config"); err != nil || !strings.Contains(out, "ARCDN_ADDR=127.0.0.1:8080\nARCDN_DATA_DIR=/") {
		t.Fatalf("config: %q, %v", out, err)
	}
	if _, err := cli("", "backup"); err == nil || !strings.Contains(err.Error(), "ARCDN_BACKUP_RECIPIENT") {
		t.Fatalf("backup tanpa kunci: %v", err)
	}
	keys, err := cli("", "backup", "key")
	identity, public, ok := strings.Cut(keys, "\nARCDN_BACKUP_RECIPIENT=")
	if err != nil || !ok {
		t.Fatalf("backup key: %v", err)
	}
	env["ARCDN_BACKUP_RECIPIENT"] = public

	cfg, err := config.Load(getenv)
	if err != nil {
		t.Fatal(err)
	}
	repo, err := repository.Open(ctx, cfg.DatabasePath())
	if err != nil {
		t.Fatal(err)
	}
	defer repo.Close()
	files, closeStorage, err := openFiles(cfg, repo, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	defer closeStorage()
	f, _, err := files.Upload(ctx, "lama.png", 0, strings.NewReader("\x89PNG\r\n\x1a\nisi file lama"))
	if err != nil {
		t.Fatal(err)
	}

	path, err := cli("", "backup")
	if err != nil {
		t.Fatal(err)
	}
	env["ARCDN_DATA_DIR"] = t.TempDir()
	if out, err := cli(identity, "restore", path); err != nil {
		t.Fatalf("restore: %q, %v", out, err)
	}
	if out, err := cli("", "verify", f.PublicID); err != nil || !strings.Contains(out, "OK ") {
		t.Fatalf("file lama tidak bisa dibuka: %q, %v", out, err)
	}
}
