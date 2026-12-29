package service

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strings"
	"time"

	"github.com/Arifzyn19/AR-CDN/internal/domain"
	"github.com/Arifzyn19/AR-CDN/internal/repository"
)

const tokenPrefix = "arcdn_"

type Tokens struct {
	repo *repository.Repository
}

func NewTokens(repo *repository.Repository) *Tokens { return &Tokens{repo: repo} }

// Create membuat token baru. secret hanya tersedia di sini; yang disimpan cuma
// hash-nya.
func (s *Tokens) Create(ctx context.Context, name string) (id int64, secret string, err error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return 0, "", errors.New("nama token wajib diisi")
	}
	secret = tokenPrefix + strings.ToLower(rand.Text()+rand.Text())
	id, err = s.repo.CreateToken(ctx, name, hashToken(secret), time.Now())
	if err != nil {
		return 0, "", err
	}
	return id, secret, nil
}

func (s *Tokens) List(ctx context.Context) ([]domain.Token, error) { return s.repo.ListTokens(ctx) }

func (s *Tokens) Revoke(ctx context.Context, id int64) error {
	return s.repo.RevokeToken(ctx, id, time.Now())
}

// Verify mengembalikan domain.ErrUnauthorized kalau token tidak dikenal atau
// sudah dicabut.
func (s *Tokens) Verify(ctx context.Context, secret string) error {
	if !strings.HasPrefix(secret, tokenPrefix) {
		return domain.ErrUnauthorized
	}
	ok, err := s.repo.TokenActive(ctx, hashToken(secret))
	if err != nil {
		return err
	}
	if !ok {
		return domain.ErrUnauthorized
	}
	return nil
}

// hashToken cukup memakai SHA-256 karena token acak berentropi tinggi, bukan
// password buatan manusia.
func hashToken(secret string) string {
	sum := sha256.Sum256([]byte(secret))
	return hex.EncodeToString(sum[:])
}
