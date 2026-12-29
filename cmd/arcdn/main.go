// Perintah arcdn menjalankan server CDN dan mengelola API token.
package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"text/tabwriter"
	"time"

	"github.com/Arifzyn19/AR-CDN/internal/backup"
	"github.com/Arifzyn19/AR-CDN/internal/cache"
	"github.com/Arifzyn19/AR-CDN/internal/config"
	"github.com/Arifzyn19/AR-CDN/internal/domain"
	"github.com/Arifzyn19/AR-CDN/internal/httpapi"
	"github.com/Arifzyn19/AR-CDN/internal/panel"
	"github.com/Arifzyn19/AR-CDN/internal/repository"
	"github.com/Arifzyn19/AR-CDN/internal/service"
	"github.com/Arifzyn19/AR-CDN/internal/storage"
	"github.com/Arifzyn19/AR-CDN/internal/storage/local"
	"github.com/Arifzyn19/AR-CDN/internal/storage/s3"
	"github.com/Arifzyn19/AR-CDN/internal/storage/telegram"
)

const usage = `Pemakaian:
  arcdn serve                      Menjalankan server
  arcdn token create -name NAMA    Membuat API token
  arcdn token list                 Menampilkan daftar API token
  arcdn token revoke ID            Mencabut API token
  arcdn password                   Membuat hash password panel dari stdin
  arcdn config                     Memeriksa konfigurasi tanpa menyentuh data
  arcdn backup                     Membuat backup database terenkripsi
  arcdn backup key                 Membuat pasangan kunci backup
  arcdn restore FILE               Memulihkan database, kunci rahasia dibaca dari stdin
  arcdn verify ID...               Mengunduh file dari storage dan mencocokkan hash
  arcdn copy status                Menampilkan keadaan salinan kedua
  arcdn copy add [-limit N]        Mengantrekan N file lama untuk disalin oleh server
  arcdn copy add -all              Mengantrekan ulang semua file, setelah pindah bucket
  arcdn review list                Menampilkan sisa file di storage yang gagal dihapus
  arcdn review retry               Mencoba menghapus lagi semua sisa itu
  arcdn review done ID             Menandai sisa yang sudah dihapus manual
`

// telegramAPIURL hanya diganti saat pengujian dengan server tiruan.
var telegramAPIURL = telegram.APIURL

var errUsage = errors.New("perintah tidak dikenal")

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	err := run(ctx, os.Args[1:], os.Getenv, os.Stdin, os.Stdout, os.Stderr)
	switch {
	case err == nil, errors.Is(err, flag.ErrHelp):
	case errors.Is(err, errUsage):
		fmt.Fprint(os.Stderr, usage)
		os.Exit(2)
	default:
		fmt.Fprintf(os.Stderr, "arcdn: %v\n", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string, getenv func(string) string, stdin io.Reader, stdout, stderr io.Writer) error {
	if len(args) == 1 && args[0] == "password" {
		return runPassword(stdin, stdout, stderr)
	}
	if slices.Equal(args, []string{"backup", "key"}) {
		return runBackupKey(stdout, stderr)
	}
	if len(args) == 0 || !slices.Contains([]string{"serve", "config", "backup", "restore", "token", "verify", "review", "copy"}, args[0]) {
		return errUsage
	}
	cfg, err := config.Load(getenv)
	if err != nil {
		return fmt.Errorf("konfigurasi tidak valid:\n%w", err)
	}
	switch args[0] {
	case "config":
		if len(args) > 1 {
			return errUsage
		}
		fmt.Fprintf(stdout, "ARCDN_ADDR=%s\nARCDN_DATA_DIR=%s\n", cfg.Addr, cfg.DataDir)
		return nil
	case "backup":
		if len(args) > 1 {
			return errUsage
		}
		if cfg.BackupRecipient == "" {
			return errors.New("ARCDN_BACKUP_RECIPIENT belum diisi. Buat kuncinya dengan \"arcdn backup key\"")
		}
		path, err := backup.Create(ctx, cfg.DatabasePath(), cfg.BackupDir(), cfg.BackupRecipient, cfg.BackupKeep, time.Now())
		if err != nil {
			return err
		}
		fmt.Fprintln(stdout, path)
		return nil
	case "restore":
		if len(args) != 2 {
			return errUsage
		}
		fmt.Fprintln(stderr, "Menunggu kunci rahasia dari stdin. Kalau ditempel, akhiri dengan Enter lalu Ctrl-D.")
		if err := backup.Restore(ctx, args[1], cfg.DatabasePath(), io.LimitReader(stdin, 64<<10)); err != nil {
			return err
		}
		fmt.Fprintln(stdout, "Database dipulihkan ke", cfg.DatabasePath())
		return nil
	}
	if err := os.MkdirAll(cfg.DataDir, 0o700); err != nil {
		return fmt.Errorf("membuat folder data: %w", err)
	}
	repo, err := repository.Open(ctx, cfg.DatabasePath())
	if err != nil {
		return err
	}
	defer repo.Close()

	tokens := service.NewTokens(repo)
	if args[0] == "token" {
		return runToken(ctx, args[1:], tokens, stdout, stderr)
	}

	log := slog.New(slog.NewJSONHandler(stderr, &slog.HandlerOptions{Level: cfg.LogLevel}))
	files, closeStorage, err := openFiles(cfg, repo, log)
	if err != nil {
		return err
	}
	defer closeStorage()

	switch args[0] {
	case "verify":
		return runVerify(ctx, args[1:], files, stdout)
	case "review":
		return runReview(ctx, args[1:], files, stdout)
	case "copy":
		return runCopy(ctx, args[1:], files, stdout, stderr)
	}
	if len(args) > 1 {
		return errUsage
	}
	return serve(ctx, cfg, files, tokens, service.NewSessions(repo, cfg.PasswordHash.Reveal()), log)
}

// openFiles menyiapkan semua driver yang dikonfigurasi. Driver yang bukan utama
// tetap aktif supaya file lama di sana masih bisa diambil dan dihapus.
func openFiles(cfg config.Config, repo *repository.Repository, log *slog.Logger) (*service.Files, func(), error) {
	disk, err := local.New(cfg.StorageDir())
	if err != nil {
		return nil, nil, err
	}
	closeStorage := func() { disk.Close() }

	drivers := []storage.Driver{disk}
	if cfg.Telegram.Token != "" {
		tg, err := telegram.New(telegram.Options{
			APIURL:       telegramAPIURL,
			Token:        cfg.Telegram.Token.Reveal(),
			ChannelID:    cfg.Telegram.ChannelID,
			PartSize:     cfg.Telegram.PartSize,
			SendInterval: cfg.Telegram.SendInterval,
			Log:          log,
		})
		if err != nil {
			closeStorage()
			return nil, nil, err
		}
		drivers = append(drivers, tg)
		if cfg.StorageDriver == config.DriverTelegram {
			slices.Reverse(drivers)
		}
	}
	if cfg.S3.Bucket != "" {
		second, err := s3.New(s3.Options{
			Endpoint:  cfg.S3.Endpoint,
			Region:    cfg.S3.Region,
			Bucket:    cfg.S3.Bucket,
			AccessKey: cfg.S3.AccessKey.Reveal(),
			SecretKey: cfg.S3.SecretKey.Reveal(),
			PartSize:  s3.DefaultPartSize,
			Log:       log,
		})
		if err != nil {
			closeStorage()
			return nil, nil, err
		}
		drivers = append(drivers, second)
	}
	files, err := service.NewFiles(repo, cfg.TempDir(), cfg.MaxFileSize, log, drivers[0], drivers[1:]...)
	if err != nil {
		closeStorage()
		return nil, nil, err
	}
	if cfg.S3.Enabled {
		if err := files.EnableCopies("s3"); err != nil {
			closeStorage()
			return nil, nil, err
		}
	}
	return files, closeStorage, nil
}

func serve(ctx context.Context, cfg config.Config, files *service.Files, tokens *service.Tokens, sessions *service.Sessions, log *slog.Logger) error {
	// Port diambil dulu, supaya proses kedua gagal di sini dan tidak sempat
	// menghapus file sementara milik server yang sedang berjalan.
	listener, err := net.Listen("tcp", cfg.Addr)
	if err != nil {
		return err
	}
	if err := files.CleanTemp(); err != nil {
		listener.Close()
		return fmt.Errorf("membersihkan file sementara: %w", err)
	}

	fileCache, err := cache.Open(cfg.CacheDir(), cfg.CacheMaxSize, log)
	if err != nil {
		listener.Close()
		return err
	}
	files.UseCache(fileCache)

	srv := &http.Server{
		Handler: httpapi.New(httpapi.Options{
			Files:          files,
			Tokens:         tokens,
			Sessions:       sessions,
			Panel:          panel.Handler(cfg.ImageBaseURL, cfg.VideoBaseURL),
			Log:            log,
			MaxFileSize:    cfg.MaxFileSize,
			RequestTimeout: cfg.RequestTimeout,
			UploadTimeout:  cfg.UploadTimeout,
			ImageBaseURL:   cfg.ImageBaseURL,
			VideoBaseURL:   cfg.VideoBaseURL,
			CORSOrigins:    cfg.CORSOrigins,
			TrustedProxies: cfg.TrustedProxies,
		}),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       cfg.RequestTimeout,
		// Sedikit lebih lama, supaya respons timeout masih sempat terkirim.
		WriteTimeout: cfg.RequestTimeout + 5*time.Second,
		IdleTimeout:  2 * time.Minute,
		ErrorLog:     slog.NewLogLogger(log.Handler(), slog.LevelWarn),
	}

	copyCtx, stopCopies := context.WithCancel(ctx)
	copiesDone := make(chan struct{})
	go func() {
		defer close(copiesDone)
		files.RunCopies(copyCtx)
	}()
	defer stopCopies()

	failed := make(chan error, 1)
	go func() { failed <- srv.Serve(listener) }()
	log.Info("server berjalan", "addr", listener.Addr().String(), "storage", cfg.StorageDriver)

	// Salah konfigurasi storage sebaiknya ketahuan sejak awal. Server tetap jalan,
	// karena penyebabnya bisa saja gangguan sementara.
	go func() {
		if err := files.Check(ctx); err != nil && ctx.Err() == nil {
			log.Error("storage belum siap", "error", err)
		}
	}()

	select {
	case err := <-failed:
		return err
	case <-ctx.Done():
	}

	log.Info("server berhenti, menunggu request selesai")
	shutdownCtx, cancel := context.WithTimeout(context.Background(), cfg.ShutdownTimeout)
	defer cancel()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		srv.Close()
		return fmt.Errorf("masih ada request saat batas waktu berhenti habis: %w", err)
	}
	// Salinan yang terputus membersihkan sisanya dulu sebelum database ditutup.
	select {
	case <-copiesDone:
	case <-shutdownCtx.Done():
		return errors.New("penyalinan masih berjalan saat batas waktu berhenti habis")
	}
	return nil
}

// runPassword membaca password dari stdin, supaya tidak tercatat di riwayat shell
// atau daftar proses.
func runPassword(stdin io.Reader, stdout, stderr io.Writer) error {
	fmt.Fprintln(stderr, "Ketik password panel, lalu tekan Enter. Password akan terlihat di layar.")
	line, err := bufio.NewReader(io.LimitReader(stdin, 1024)).ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return fmt.Errorf("membaca password: %w", err)
	}
	hash, err := service.HashPassword(strings.TrimRight(line, "\r\n"))
	if err != nil {
		return err
	}
	fmt.Fprintln(stderr, "Salin baris berikut ke .env, termasuk kutip tunggalnya:")
	fmt.Fprintf(stdout, "ARCDN_PANEL_PASSWORD_HASH='%s'\n", hash)
	return nil
}

// runBackupKey hanya menampilkan kunci. Tidak ada yang disimpan ke disk.
func runBackupKey(stdout, stderr io.Writer) error {
	identity, recipient, err := backup.GenerateKey()
	if err != nil {
		return err
	}
	fmt.Fprintln(stderr, "KUNCI RAHASIA. Simpan di luar VPS, misalnya di password manager. Tanpa ini backup tidak bisa dibuka:")
	fmt.Fprintln(stdout, identity)
	fmt.Fprintln(stderr, "\nKunci publik. Taruh baris ini di konfigurasi server:")
	fmt.Fprintf(stdout, "ARCDN_BACKUP_RECIPIENT=%s\n", recipient)
	return nil
}

func runVerify(ctx context.Context, ids []string, files *service.Files, stdout io.Writer) error {
	if len(ids) == 0 {
		return errUsage
	}
	failed := 0
	for _, id := range ids {
		file, err := files.Verify(ctx, id)
		if err != nil {
			failed++
			fmt.Fprintf(stdout, "GAGAL  %s  %v\n", id, err)
			continue
		}
		fmt.Fprintf(stdout, "OK     %s  %d byte  %s\n", id, file.Size, file.SHA256)
	}
	if failed > 0 {
		return fmt.Errorf("%d dari %d file gagal diverifikasi", failed, len(ids))
	}
	return nil
}

func runReview(ctx context.Context, args []string, files *service.Files, stdout io.Writer) error {
	switch {
	case len(args) == 1 && args[0] == "list":
		list, err := files.ListLeftovers(ctx)
		if err != nil {
			return err
		}
		tw := tabwriter.NewWriter(stdout, 0, 0, 2, ' ', 0)
		fmt.Fprintln(tw, "ID\tDRIVER\tUKURAN\tDICATAT\tMETADATA\tALASAN")
		for _, l := range list {
			fmt.Fprintf(tw, "%d\t%s\t%d\t%s\t%s\t%s\n", l.ID, l.Driver, l.Part.Size,
				l.CreatedAt.Format(time.DateTime), l.Part.Metadata, strings.ReplaceAll(l.Reason, "\n", "; "))
		}
		return tw.Flush()

	case len(args) == 1 && args[0] == "retry":
		cleared, err := files.RetryLeftovers(ctx)
		fmt.Fprintf(stdout, "%d sisa berhasil dihapus.\n", cleared)
		return err

	case len(args) == 2 && args[0] == "done":
		id, err := strconv.ParseInt(args[1], 10, 64)
		if err != nil {
			return errors.New("ID harus berupa angka")
		}
		if err := files.ResolveLeftover(ctx, id); errors.Is(err, domain.ErrNotFound) {
			return fmt.Errorf("sisa dengan ID %d tidak ditemukan", id)
		} else if err != nil {
			return err
		}
		fmt.Fprintf(stdout, "Sisa %d ditandai beres.\n", id)
		return nil
	}
	return errUsage
}

func runCopy(ctx context.Context, args []string, files *service.Files, stdout, stderr io.Writer) error {
	if len(args) == 0 {
		return errUsage
	}
	switch args[0] {
	case "status":
		if len(args) > 1 {
			return errUsage
		}
		s, err := files.CopyStats(ctx)
		if err != nil {
			return err
		}
		fmt.Fprintf(stdout, "Sudah disalin   %d\nMenunggu        %d\nGagal, diulang  %d\nBelum diantre   %d\n",
			s.Copied, s.Waiting, s.Failing, s.Missing)
		if s.LastError != "" {
			fmt.Fprintln(stdout, "Kegagalan terakhir:", strings.ReplaceAll(s.LastError, "\n", "; "))
		}
		return nil

	case "add":
		flags := flag.NewFlagSet("copy add", flag.ContinueOnError)
		flags.SetOutput(stderr)
		limit := flags.Int("limit", 100, "jumlah file terbanyak yang diantrekan")
		all := flags.Bool("all", false, "salin ulang semua file, termasuk yang sudah punya salinan")
		if err := flags.Parse(args[1:]); err != nil {
			return err
		}
		if flags.NArg() > 0 {
			return errUsage
		}
		if *limit < 1 {
			return errors.New("-limit harus positif")
		}
		var n int64
		var err error
		if *all {
			n, err = files.CopyAll(ctx)
		} else {
			n, err = files.CopyMissing(ctx, *limit)
		}
		if err != nil {
			return err
		}
		fmt.Fprintf(stdout, "%d file diantrekan. Server menyalinnya di latar belakang.\n", n)
		return nil
	}
	return errUsage
}

func runToken(ctx context.Context, args []string, tokens *service.Tokens, stdout, stderr io.Writer) error {
	if len(args) == 0 {
		return errUsage
	}
	switch args[0] {
	case "create":
		flags := flag.NewFlagSet("token create", flag.ContinueOnError)
		flags.SetOutput(stderr)
		name := flags.String("name", "", "nama token, misalnya laptop")
		if err := flags.Parse(args[1:]); err != nil {
			return err
		}
		if flags.NArg() > 0 {
			return errUsage
		}
		id, secret, err := tokens.Create(ctx, *name)
		if err != nil {
			return err
		}
		// Hanya token yang ke stdout, supaya mudah dipakai di skrip.
		fmt.Fprintf(stderr, "Token dibuat dengan ID %d. Simpan sekarang, token tidak akan ditampilkan lagi.\n", id)
		fmt.Fprintln(stdout, secret)
		return nil

	case "list":
		if len(args) > 1 {
			return errUsage
		}
		list, err := tokens.List(ctx)
		if err != nil {
			return err
		}
		tw := tabwriter.NewWriter(stdout, 0, 0, 2, ' ', 0)
		fmt.Fprintln(tw, "ID\tNAMA\tDIBUAT\tSTATUS")
		for _, t := range list {
			status := "aktif"
			if t.RevokedAt != nil {
				status = "dicabut " + t.RevokedAt.Format(time.DateTime)
			}
			fmt.Fprintf(tw, "%d\t%s\t%s\t%s\n", t.ID, t.Name, t.CreatedAt.Format(time.DateTime), status)
		}
		return tw.Flush()

	case "revoke":
		if len(args) != 2 {
			return errUsage
		}
		id, err := strconv.ParseInt(args[1], 10, 64)
		if err != nil {
			return errors.New("ID token harus berupa angka")
		}
		if err := tokens.Revoke(ctx, id); errors.Is(err, domain.ErrNotFound) {
			return fmt.Errorf("token aktif dengan ID %d tidak ditemukan", id)
		} else if err != nil {
			return err
		}
		fmt.Fprintf(stdout, "Token %d dicabut.\n", id)
		return nil
	}
	return errUsage
}
