package server

import (
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/golang-jwt/jwt/v5"

	"hustorbit-backend/internal/store"
)

const (
	sessionCookie = "hustorbit_session"
	sessionUser   = "session_user"
	sessionTTL    = 7 * 24 * time.Hour
	tokenIssuer   = "hustorbit"
)

type credentials struct {
	Nickname string `json:"nickname"`
	Password string `json:"password"`
}

type accountResponse struct {
	ID        string    `json:"id"`
	Nickname  string    `json:"nickname"`
	CreatedAt time.Time `json:"createdAt"`
}

func accountOf(user store.User) accountResponse {
	return accountResponse{ID: user.Key, Nickname: user.Username, CreatedAt: user.CreatedAt.In(beijing)}
}

func readCredentials(c *gin.Context, input *credentials) bool {
	if !readJSON(c, input) {
		return false
	}
	if err := store.ValidateCredentials(input.Nickname, input.Password); err != nil {
		invalidCredentialField(c, err)
		return false
	}
	return true
}

func invalidCredentialField(c *gin.Context, err error) {
	field := "nickname"
	if errors.Is(err, store.ErrInvalidPassword) {
		field = "password"
	}
	validationError(c, field, err.Error())
}

func (a *api) register(c *gin.Context) {
	var input credentials
	if !readCredentials(c, &input) {
		return
	}
	user, err := a.store.CreateUser(c.Request.Context(), input.Nickname, input.Password)
	if errors.Is(err, store.ErrUsernameInUse) {
		respondError(c, http.StatusConflict, "NICKNAME_TAKEN", "昵称已注册")
		return
	}
	if err != nil {
		a.fail(c, err)
		return
	}
	a.respondWithToken(c, http.StatusCreated, user)
}

func (a *api) login(c *gin.Context) {
	var input credentials
	if !readJSON(c, &input) {
		return
	}
	user, err := a.store.Authenticate(c.Request.Context(), input.Nickname, input.Password)
	if errors.Is(err, store.ErrInvalidUsername) || errors.Is(err, store.ErrInvalidPassword) {
		invalidCredentialField(c, err)
		return
	}
	if errors.Is(err, store.ErrCredentials) {
		respondError(c, http.StatusUnauthorized, "AUTH_INVALID_CREDENTIALS", "昵称或密码错误")
		return
	}
	if err != nil {
		a.fail(c, err)
		return
	}

	a.respondWithToken(c, http.StatusOK, user)
}

func (a *api) respondWithToken(c *gin.Context, status int, user store.User) {
	now := time.Now()
	claims := jwt.RegisteredClaims{
		Subject: user.Key, Issuer: tokenIssuer, IssuedAt: jwt.NewNumericDate(now),
		ExpiresAt: jwt.NewNumericDate(now.Add(sessionTTL)),
	}
	token, err := jwt.NewWithClaims(jwt.SigningMethodHS256, claims).SignedString(a.signingKey)
	if err != nil {
		a.fail(c, err)
		return
	}
	c.JSON(status, gin.H{"token": token, "account": accountOf(user)})
}

func (a *api) requireBearer(c *gin.Context) {
	parts := strings.Fields(c.GetHeader("Authorization"))
	if len(parts) != 2 || !strings.EqualFold(parts[0], "Bearer") {
		respondError(c, http.StatusUnauthorized, "AUTH_REQUIRED", "请先登录")
		return
	}
	var claims jwt.RegisteredClaims
	_, err := jwt.ParseWithClaims(parts[1], &claims, func(*jwt.Token) (any, error) {
		return a.signingKey, nil
	}, jwt.WithValidMethods([]string{jwt.SigningMethodHS256.Alg()}), jwt.WithExpirationRequired(), jwt.WithIssuer(tokenIssuer))
	if errors.Is(err, jwt.ErrTokenExpired) {
		respondError(c, http.StatusUnauthorized, "AUTH_TOKEN_EXPIRED", "登录已过期，请重新登录")
		return
	}
	if err != nil || claims.Subject == "" {
		respondError(c, http.StatusUnauthorized, "AUTH_REQUIRED", "登录凭据无效，请重新登录")
		return
	}
	user, err := a.store.UserByKey(c.Request.Context(), claims.Subject)
	if errors.Is(err, sql.ErrNoRows) {
		respondError(c, http.StatusUnauthorized, "AUTH_REQUIRED", "请先登录")
		return
	}
	if err != nil {
		a.fail(c, err)
		return
	}
	c.Set(sessionUser, user)
	c.Next()
}

func (a *api) requireSession(c *gin.Context) {
	hash := cookieHash(c.Request)
	if hash == nil {
		respondError(c, http.StatusUnauthorized, "AUTH_REQUIRED", "请先登录")
		return
	}
	user, err := a.store.SessionUser(c.Request.Context(), hash, time.Now())
	if errors.Is(err, sql.ErrNoRows) {
		respondError(c, http.StatusUnauthorized, "AUTH_REQUIRED", "请先登录")
		return
	}
	if err != nil {
		a.fail(c, err)
		return
	}
	c.Set(sessionUser, user)
	c.Next()
}

func (a *api) legacyMe(c *gin.Context) {
	c.JSON(http.StatusOK, currentUser(c))
}

func (a *api) logout(c *gin.Context) {
	if hash := cookieHash(c.Request); hash != nil {
		if err := a.store.DeleteSession(c.Request.Context(), hash); err != nil {
			a.fail(c, err)
			return
		}
	}
	a.setCookie(c, "", -1, time.Unix(1, 0))
	c.Status(http.StatusNoContent)
}

func (a *api) setCookie(c *gin.Context, value string, maxAge int, expiresAt time.Time) {
	http.SetCookie(c.Writer, &http.Cookie{
		Name: sessionCookie, Value: value, Path: "/", MaxAge: maxAge, Expires: expiresAt,
		HttpOnly: true, Secure: a.secureCookies, SameSite: http.SameSiteLaxMode,
	})
}

func cookieHash(r *http.Request) []byte {
	cookie, err := r.Cookie(sessionCookie)
	if err != nil {
		return nil
	}
	token, err := base64.RawURLEncoding.DecodeString(cookie.Value)
	if err != nil || len(token) != 32 {
		return nil
	}
	hash := sha256.Sum256(token)
	return hash[:]
}

func currentUser(c *gin.Context) store.User {
	return c.MustGet(sessionUser).(store.User)
}
