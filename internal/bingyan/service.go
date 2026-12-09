package bingyan

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"time"

	"hustorbit-backend/internal/store"
)

type Service struct {
	store  *store.Store
	client *client
	cipher cipher.AEAD
	now    func() time.Time
}

type Result struct {
	Body      []byte
	Headers   http.Header
	FetchedAt time.Time
	Notice    *Issue
}

type Expired struct {
	Binding store.BingyanBinding
}

func (*Expired) Error() string { return "bingyan binding expired" }

var safeID = regexp.MustCompile(`^[0-9A-Za-z_-]{1,128}$`)

func New(database *store.Store, origin, encodedKey string) (*Service, error) {
	upstream, err := newClient(origin)
	if err != nil {
		return nil, err
	}
	service := &Service{store: database, client: upstream, now: time.Now}
	if encodedKey == "" {
		return service, nil
	}
	key, err := base64.StdEncoding.DecodeString(encodedKey)
	if err != nil || len(key) != 32 {
		return nil, errors.New("BINGYAN_ENCRYPTION_KEY must be a base64-encoded 32-byte key")
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	service.cipher, err = cipher.NewGCMWithRandomNonce(block)
	return service, err
}

func (s *Service) Connect(ctx context.Context, userID int64, key string) (store.BingyanBinding, error) {
	if s.cipher == nil {
		return store.BingyanBinding{}, unavailable()
	}
	previous, err := s.store.BingyanBinding(ctx, userID)
	if err != nil {
		return store.BingyanBinding{}, err
	}
	payload, _, issue := s.client.get(ctx, key, Endpoints[Me], "", "")
	if issue != nil {
		return store.BingyanBinding{}, issue
	}
	var profile struct {
		Nickname *string `json:"nickname"`
	}
	if err := json.Unmarshal(payload, &profile); err != nil || profile.Nickname == nil {
		return store.BingyanBinding{}, unavailable()
	}
	binding := store.BingyanBinding{
		UserID: userID, Generation: rand.Text(), KeyVersion: 1, KeyMasked: mask(key),
		Status: "connected", UpdatedAt: s.now(),
	}
	binding.Cipher = s.cipher.Seal(nil, nil, []byte(key), keyContext(binding))
	if err := s.store.SaveBingyanBinding(ctx, binding, previous.Generation); err != nil {
		return store.BingyanBinding{}, err
	}
	return binding, nil
}

func ValidKey(value string) bool {
	if len(value) < 8 || len(value) > 200 {
		return false
	}
	for _, char := range value {
		if char < '!' || char > '~' {
			return false
		}
	}
	return true
}

func mask(key string) string {
	prefix := ""
	if strings.HasPrefix(key, "byk_") && len(key) > 8 {
		prefix = "byk_"
	}
	return prefix + "****" + key[len(key)-4:]
}

func keyContext(binding store.BingyanBinding) []byte {
	return fmt.Appendf(nil, "hustorbit/bingyan/v%d/%d/%s", binding.KeyVersion, binding.UserID, binding.Generation)
}

func (s *Service) Fetch(ctx context.Context, binding store.BingyanBinding, route Route, id, query string) (Result, error) {
	if binding.Status == "expired" {
		return Result{}, &Expired{Binding: binding}
	}
	if binding.Status != "connected" {
		return Result{}, NotConnected()
	}
	endpoint := Endpoints[route]
	if endpoint.Param != "" && !safeID.MatchString(id) {
		return Result{}, &Issue{Status: http.StatusBadRequest, Code: "VALIDATION_FAILED", Message: "冰岩资源 ID 不合法"}
	}
	if s.cipher == nil || binding.KeyVersion != 1 {
		return Result{}, unavailable()
	}
	key, err := s.cipher.Open(nil, nil, binding.Cipher, keyContext(binding))
	if err != nil {
		return Result{}, unavailable()
	}

	cacheKey := endpoint.UpstreamPath + "/" + id + "?" + query
	now := s.now()
	var cached store.BingyanCache
	if endpoint.TTL != 0 {
		cached, err = s.store.ReadBingyanCache(ctx, binding, cacheKey, now)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return Result{}, err
		}
		if now.Before(cached.FreshUntil) {
			return Result{Body: cached.Payload, FetchedAt: cached.FetchedAt}, nil
		}
	}
	until, err := s.store.BingyanBackoff(ctx, binding, endpoint.LocalPath, now)
	if err != nil {
		return Result{}, err
	}
	if !until.IsZero() {
		remaining := int((until.Sub(now) + time.Second - 1) / time.Second)
		issue := rateLimited()
		issue.RetryAfter = &remaining
		return s.fallback(ctx, binding, cached, nil, issue)
	}
	payload, headers, issue := s.client.get(ctx, string(key), endpoint, id, query)
	if issue == nil {
		at := s.now()
		err := s.store.SaveBingyanResponse(ctx, binding, cacheKey, payload, at, endpoint.TTL)
		return Result{Body: payload, Headers: headers, FetchedAt: at}, err
	}
	if issue.Code == "BINGYAN_KEY_INVALID" {
		binding.UpdatedAt = s.now()
		if err := s.store.ExpireBingyanBinding(ctx, binding, binding.UpdatedAt); err != nil {
			return Result{Headers: headers}, err
		}
		binding.Status, binding.Cipher = "expired", nil
		return Result{Headers: headers}, &Expired{Binding: binding}
	}
	if issue.Status == http.StatusTooManyRequests && issue.RetryAfter != nil && *issue.RetryAfter > 0 {
		until := s.now().Add(time.Duration(min(*issue.RetryAfter, 86400)) * time.Second)
		if err := s.store.SaveBingyanBackoff(ctx, binding, endpoint.LocalPath, until); err != nil {
			return Result{Headers: headers}, err
		}
	}
	return s.fallback(ctx, binding, cached, headers, issue)
}

func (s *Service) fallback(ctx context.Context, binding store.BingyanBinding, cached store.BingyanCache, headers http.Header, issue *Issue) (Result, error) {
	if cached.Payload != nil && (issue.Status == http.StatusTooManyRequests || issue.Status == http.StatusServiceUnavailable) {
		latest, err := s.store.BingyanBinding(ctx, binding.UserID)
		if err != nil {
			return Result{}, err
		}
		if latest.Generation != binding.Generation || latest.Status != "connected" {
			return Result{}, store.ErrBingyanBindingChanged
		}
		return Result{Body: cached.Payload, FetchedAt: cached.FetchedAt, Headers: headers, Notice: issue}, nil
	}
	return Result{Headers: headers}, issue
}
