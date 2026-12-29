package service

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"

	"golang.org/x/crypto/bcrypt"

	"github.com/Arifzyn19/AR-CDN/internal/domain"
	"github.com/Arifzyn19/AR-CDN/internal/repository"
)

const (
	SessionLifetime = 30 * 24 * time.Hour

	passwordCost   = 12
	minPasswordLen = 12
)

// Sessions mengelola login panel untuk satu akun.
type Sessions struct {
	repo         *repository.Repository
	passwordHash []byte
	credential   string
	// Pemeriksaan bcrypt sengaja berat, jadi dijalankan satu per satu supaya
	// banjir percobaan login tidak menghabiskan CPU.
	checking chan struct{}
}

func NewSessions(repo *repository.Repository, passwordHash string) *Sessions {
	sum := sha256.Sum256([]byte(passwordHash))
	return &Sessions{repo: repo, passwordHash: []byte(passwordHash),
		credential: hex.EncodeToString(sum[:]), checking: make(chan struct{}, 1)}
}

// HashPassword membuat nilai untuk ARCDN_PANEL_PASSWORD_HASH.
func HashPassword(password string) (string, error) {
	if len(password) < minPasswordLen {
		return "", fmt.Errorf("password minimal %d karakter", minPasswordLen)
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(password), passwordCost)
	if errors.Is(err, bcrypt.ErrPasswordTooLong) {
		return "", errors.New("password maksimal 72 byte")
	}
	return string(hash), err
}

// Login mengembalikan rahasia sesi, atau domain.ErrUnauthorized kalau password
// salah.
func (s *Sessions) Login(ctx context.Context, password string) (string, error) {
	select {
	case s.checking <- struct{}{}:
	case <-ctx.Done():
		return "", ctx.Err()
	}
	err := bcrypt.CompareHashAndPassword(s.passwordHash, []byte(password))
	<-s.checking
	if errors.Is(err, bcrypt.ErrMismatchedHashAndPassword) || errors.Is(err, bcrypt.ErrPasswordTooLong) {
		return "", domain.ErrUnauthorized
	}
	if err != nil {
		return "", fmt.Errorf("memeriksa password: %w", err)
	}
	secret := strings.ToLower(rand.Text() + rand.Text())
	now := time.Now()
	if err := s.repo.CreateSession(ctx, hashToken(secret), s.credential, now, now.Add(SessionLifetime)); err != nil {
		return "", fmt.Errorf("menyimpan sesi: %w", err)
	}
	return secret, nil
}

func (s *Sessions) Verify(ctx context.Context, secret string) error {
	ok, err := s.repo.SessionActive(ctx, hashToken(secret), s.credential, time.Now())
	if err == nil && !ok {
		return domain.ErrUnauthorized
	}
	return err
}

func (s *Sessions) Logout(ctx context.Context, secret string) error {
	return s.repo.DeleteSession(ctx, hashToken(secret))
}
