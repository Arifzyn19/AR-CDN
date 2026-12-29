package httpapi

import (
	"context"
	"log/slog"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"github.com/Arifzyn19/AR-CDN/internal/repository"
	"github.com/Arifzyn19/AR-CDN/internal/service"
	"github.com/Arifzyn19/AR-CDN/internal/storage/telegram"
	"github.com/Arifzyn19/AR-CDN/internal/storage/telegram/telegramtest"
)

func TestStorageFailuresAreReportedToClient(t *testing.T) {
	tg := telegramtest.New()
	defer tg.Close()
	ctx := context.Background()
	dir := t.TempDir()
	log := slog.New(slog.DiscardHandler)
	repo, err := repository.Open(ctx, filepath.Join(dir, "db"))
	if err != nil {
		t.Fatal(err)
	}
	defer repo.Close()
	driver, err := telegram.New(telegram.Options{APIURL: tg.URL, Token: telegramtest.Token,
		ChannelID: telegramtest.ChannelID, PartSize: 1 << 20, SendInterval: time.Nanosecond, Log: log})
	if err != nil {
		t.Fatal(err)
	}
	files, err := service.NewFiles(repo, filepath.Join(dir, "tmp"), maxSize, log, driver)
	if err != nil {
		t.Fatal(err)
	}
	tokens := service.NewTokens(repo)
	_, token, err := tokens.Create(ctx, "test")
	if err != nil {
		t.Fatal(err)
	}
	e := &env{t: t, token: token, srv: httptest.NewServer(New(Options{Files: files, Tokens: tokens, Log: log,
		MaxFileSize: maxSize, RequestTimeout: 5 * time.Second, UploadTimeout: 5 * time.Second}))}
	defer e.srv.Close()

	busy := func(string, int) *telegramtest.Failure { return &telegramtest.Failure{Code: 429, RetryAfter: 60} }
	path := "/api/v1/files/" + e.upload("a.png", png).File.ID

	tg.FailWhen(busy)
	e.wantError(e.do("DELETE", path, "", nil), 503, "storage_unavailable")
	e.wantError(e.upload("b.png", png+"b"), 503, "storage_unavailable")

	tg.FailWhen(func(string, int) *telegramtest.Failure {
		return &telegramtest.Failure{Code: 400, Description: "Bad Request: message can't be deleted"}
	})
	if got := e.do("DELETE", path, "", nil); got.status != 200 || got.NeedsReview != 1 {
		t.Errorf("hapus ditolak permanen: %+v", got)
	}
	e.wantError(e.do("GET", path, "", nil), 404, "file_not_found")
}
