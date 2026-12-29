// Package config memuat konfigurasi aplikasi dari environment.
package config

import (
	"errors"
	"fmt"
	"log/slog"
	"math"
	"net"
	"net/netip"
	"net/url"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"golang.org/x/crypto/bcrypt"

	"github.com/Arifzyn19/AR-CDN/internal/backup"
)

const bytesPerMB = 1 << 20

// MaxTelegramPartMB menjaga part tetap di bawah batas download Bot API, 20 MB.
// 19 MiB masih aman meskipun batas itu dihitung dengan 1 MB = 1.000.000 byte.
const MaxTelegramPartMB = 19

const (
	DriverLocal    = "local"
	DriverTelegram = "telegram"
)

// Secret adalah nilai yang tidak boleh ikut tercetak. Pakai Reveal untuk
// mengambil isinya.
type Secret string

func (s Secret) Reveal() string { return string(s) }

func (Secret) String() string               { return "[rahasia]" }
func (Secret) GoString() string             { return "[rahasia]" }
func (Secret) MarshalText() ([]byte, error) { return []byte("[rahasia]"), nil }

var telegramTokenFormat = regexp.MustCompile(`^[0-9]+:[A-Za-z0-9_-]+$`)

// Telegram kosong (Token == "") kalau driver Telegram tidak dikonfigurasi.
type Telegram struct {
	Token        Secret
	ChannelID    int64
	PartSize     int64 // byte
	SendInterval time.Duration
}

// S3 kosong (Bucket == "") kalau storage S3 tidak dikonfigurasi. Kredensial tanpa
// Enabled hanya dipakai untuk membaca dan menghapus salinan yang sudah ada.
type S3 struct {
	Enabled   bool // salin file baru ke S3
	Endpoint  string
	Region    string
	Bucket    string
	AccessKey Secret
	SecretKey Secret
}

var (
	bucketFormat = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9.-]{1,61}[A-Za-z0-9]$`)
	regionFormat = regexp.MustCompile(`^[a-z0-9-]+$`)
)

// Config adalah seluruh konfigurasi yang sudah divalidasi.
type Config struct {
	Addr            string
	DataDir         string
	MaxFileSize     int64 // byte
	RequestTimeout  time.Duration
	UploadTimeout   time.Duration
	ShutdownTimeout time.Duration
	LogLevel        slog.Level
	TrustedProxies  []netip.Prefix
	PasswordHash    Secret // hash bcrypt untuk login panel
	ImageBaseURL    string
	VideoBaseURL    string
	CORSOrigins     []string // berisi "*", daftar origin, atau kosong
	CacheMaxSize    int64    // byte
	StorageDriver   string   // driver untuk file baru
	Telegram        Telegram
	S3              S3
	BackupRecipient string // kunci publik, kosong kalau backup belum disiapkan
	BackupKeep      int
}

func (c Config) DatabasePath() string { return filepath.Join(c.DataDir, "arcdn.db") }
func (c Config) TempDir() string      { return filepath.Join(c.DataDir, "tmp") }
func (c Config) CacheDir() string     { return filepath.Join(c.DataDir, "cache") }
func (c Config) BackupDir() string    { return filepath.Join(c.DataDir, "backups") }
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

	if raw := getenv("ARCDN_TRUSTED_PROXIES"); raw != "" {
		for item := range strings.SplitSeq(raw, ",") {
			prefix, ok := parsePrefix(strings.TrimSpace(item))
			if !ok {
				errs = append(errs, errors.New("ARCDN_TRUSTED_PROXIES harus berupa daftar IP atau CIDR dipisah koma, misalnya 127.0.0.1"))
				break
			}
			cfg.TrustedProxies = append(cfg.TrustedProxies, prefix)
		}
	}

	cfg.BackupRecipient = getenv("ARCDN_BACKUP_RECIPIENT")
	if cfg.BackupRecipient != "" && !backup.ValidRecipient(cfg.BackupRecipient) {
		errs = append(errs, errors.New("ARCDN_BACKUP_RECIPIENT formatnya salah. Isi dengan kunci publik dari \"arcdn backup key\", bukan kunci rahasianya"))
	}
	keep, err := strconv.Atoi(value("ARCDN_BACKUP_KEEP", "14"))
	if err != nil || keep < 1 {
		errs = append(errs, errors.New("ARCDN_BACKUP_KEEP harus berupa bilangan bulat positif"))
	}
	cfg.BackupKeep = keep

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

	cacheMB, err := strconv.ParseInt(value("ARCDN_CACHE_MAX_SIZE_MB", "1024"), 10, 64)
	if err != nil || cacheMB < mb || cacheMB > math.MaxInt32 {
		errs = append(errs, errors.New("ARCDN_CACHE_MAX_SIZE_MB harus berupa bilangan bulat, minimal sebesar ARCDN_MAX_FILE_SIZE_MB"))
	}
	cfg.CacheMaxSize = cacheMB * bytesPerMB

	// Hash bcrypt memuat tanda $, yang hilang kalau .env dibaca shell tanpa kutip
	// tunggal. Kesalahan itu ketahuan di sini, bukan saat login.
	cfg.PasswordHash = Secret(getenv("ARCDN_PANEL_PASSWORD_HASH"))
	if _, err := bcrypt.Cost([]byte(cfg.PasswordHash)); err != nil {
		errs = append(errs, errors.New("ARCDN_PANEL_PASSWORD_HASH kosong atau formatnya salah. Buat dengan \"arcdn password\", dan pakai kutip tunggal di .env"))
	}

	baseURL := func(name string) string {
		origin, ok := parseOrigin(getenv(name))
		if !ok {
			errs = append(errs, fmt.Errorf("%s wajib diisi alamat tanpa path, misalnya https://img.example.com", name))
		}
		return origin
	}
	cfg.ImageBaseURL = baseURL("ARCDN_IMAGE_BASE_URL")
	cfg.VideoBaseURL = baseURL("ARCDN_VIDEO_BASE_URL")

	switch raw := value("ARCDN_CORS_ORIGINS", "*"); raw {
	case "none":
	case "*":
		cfg.CORSOrigins = []string{"*"}
	default:
		for item := range strings.SplitSeq(raw, ",") {
			origin, ok := parseOrigin(strings.TrimSpace(item))
			if !ok {
				errs = append(errs, errors.New("ARCDN_CORS_ORIGINS harus *, none, atau daftar origin dipisah koma, misalnya https://example.com"))
				break
			}
			cfg.CORSOrigins = append(cfg.CORSOrigins, origin)
		}
	}

	cfg.StorageDriver = value("ARCDN_STORAGE_DRIVER", DriverLocal)
	if cfg.StorageDriver != DriverLocal && cfg.StorageDriver != DriverTelegram {
		errs = append(errs, errors.New("ARCDN_STORAGE_DRIVER harus local atau telegram"))
	}

	// Kredensial Telegram tetap dibaca walaupun driver utamanya lokal, supaya
	// file lama di Telegram masih bisa diambil. Nilainya tidak pernah disebut di
	// pesan error.
	token, channel := getenv("ARCDN_TELEGRAM_BOT_TOKEN"), getenv("ARCDN_TELEGRAM_CHANNEL_ID")
	if cfg.StorageDriver == DriverTelegram || token != "" || channel != "" {
		if !telegramTokenFormat.MatchString(token) {
			errs = append(errs, errors.New("ARCDN_TELEGRAM_BOT_TOKEN kosong atau formatnya salah"))
		}
		id, err := strconv.ParseInt(channel, 10, 64)
		if err != nil || id >= 0 {
			errs = append(errs, errors.New("ARCDN_TELEGRAM_CHANNEL_ID harus berupa ID channel, misalnya -1001234567890"))
		}
		partMB, err := strconv.ParseInt(value("ARCDN_TELEGRAM_PART_SIZE_MB", strconv.Itoa(MaxTelegramPartMB)), 10, 64)
		if err != nil || partMB < 1 || partMB > MaxTelegramPartMB {
			errs = append(errs, fmt.Errorf("ARCDN_TELEGRAM_PART_SIZE_MB harus antara 1 dan %d", MaxTelegramPartMB))
		}
		cfg.Telegram = Telegram{
			Token:        Secret(token),
			ChannelID:    id,
			PartSize:     partMB * bytesPerMB,
			SendInterval: duration("ARCDN_TELEGRAM_SEND_INTERVAL", "1s"),
		}
	}

	s3, s3Errs := loadS3(getenv)
	cfg.S3 = s3
	errs = append(errs, s3Errs...)

	if len(errs) > 0 {
		return Config{}, errors.Join(errs...)
	}
	return cfg, nil
}

// loadS3 tidak pernah menyebut nilai kredensial di pesan error.
func loadS3(getenv func(string) string) (cfg S3, errs []error) {
	switch getenv("ARCDN_S3_ENABLED") {
	case "", "false":
	case "true":
		cfg.Enabled = true
	default:
		errs = append(errs, errors.New("ARCDN_S3_ENABLED harus true atau false"))
	}
	endpoint, key, secret := getenv("ARCDN_S3_ENDPOINT"), getenv("ARCDN_S3_ACCESS_KEY_ID"), getenv("ARCDN_S3_SECRET_ACCESS_KEY")
	cfg.Region, cfg.Bucket = getenv("ARCDN_S3_REGION"), getenv("ARCDN_S3_BUCKET")
	if !cfg.Enabled && endpoint+key+secret+cfg.Region+cfg.Bucket == "" {
		return cfg, errs
	}

	origin, ok := parseOrigin(endpoint)
	// HTTP polos hanya masuk akal untuk server di mesin yang sama.
	if u, err := url.Parse(origin); !ok || err != nil || (u.Scheme != "https" && u.Hostname() != "localhost" && u.Hostname() != "127.0.0.1") {
		errs = append(errs, errors.New("ARCDN_S3_ENDPOINT harus berupa alamat https tanpa nama bucket, misalnya https://ID_AKUN.r2.cloudflarestorage.com"))
	}
	cfg.Endpoint = origin
	if !regionFormat.MatchString(cfg.Region) {
		errs = append(errs, errors.New("ARCDN_S3_REGION wajib diisi: auto untuk R2, atau region yang tertulis di endpoint B2 dan AWS, misalnya us-east-005"))
	}
	if !bucketFormat.MatchString(cfg.Bucket) {
		errs = append(errs, errors.New("ARCDN_S3_BUCKET kosong atau formatnya salah"))
	}
	if key == "" || strings.ContainsAny(key, " \t\r\n/,") {
		errs = append(errs, errors.New("ARCDN_S3_ACCESS_KEY_ID kosong atau formatnya salah"))
	}
	if secret == "" || strings.ContainsAny(secret, " \t\r\n") {
		errs = append(errs, errors.New("ARCDN_S3_SECRET_ACCESS_KEY kosong atau formatnya salah"))
	}
	cfg.AccessKey, cfg.SecretKey = Secret(key), Secret(secret)
	return cfg, errs
}

// parsePrefix menerima satu IP atau CIDR. Rentang yang mencakup semua alamat
// ditolak, karena sama saja dengan mempercayai siapa pun.
func parsePrefix(raw string) (netip.Prefix, bool) {
	if addr, err := netip.ParseAddr(raw); err == nil && addr.Zone() == "" {
		addr = addr.Unmap()
		return netip.PrefixFrom(addr, addr.BitLen()), true
	}
	prefix, err := netip.ParsePrefix(raw)
	return prefix, err == nil && prefix.Bits() > 0
}

// parseOrigin menerima skema dan host saja. Hasilnya huruf kecil tanpa garis
// miring di akhir, sama seperti header Origin dari browser.
func parseOrigin(raw string) (string, bool) {
	u, err := url.Parse(strings.TrimSuffix(raw, "/"))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" {
		return "", false
	}
	origin := u.Scheme + "://" + strings.ToLower(u.Host)
	return origin, strings.EqualFold(origin, u.String())
}
