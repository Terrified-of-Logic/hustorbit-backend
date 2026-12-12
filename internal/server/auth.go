package server

import (
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"errors"
	"math"
	"net/http"
	"strconv"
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
	ip := c.ClientIP()
	if wait := a.loginLimit.blocked(input.Nickname, ip); wait > 0 {
		tooManyAttempts(c, wait)
		return
	}
	user, err := a.store.Authenticate(c.Request.Context(), input.Nickname, input.Password)
	if errors.Is(err, store.ErrInvalidUsername) || errors.Is(err, store.ErrInvalidPassword) {
		invalidCredentialField(c, err)
		return
	}
	if errors.Is(err, store.ErrCredentials) {
		a.loginLimit.fail(input.Nickname, ip)
		respondError(c, http.StatusUnauthorized, "AUTH_INVALID_CREDENTIALS", "昵称或密码错误")
		return
	}
	if err != nil {
		a.fail(c, err)
		return
	}

	a.loginLimit.succeed(input.Nickname)
	a.respondWithToken(c, http.StatusOK, user)
}

func tooManyAttempts(c *gin.Context, wait time.Duration) {
	minutes := int(math.Ceil(wait.Minutes()))
	c.Header("Retry-After", strconv.Itoa(int(math.Ceil(wait.Seconds()))))
	respondError(c, http.StatusTooManyRequests, "AUTH_TOO_MANY_ATTEMPTS", "尝试次数过多，请 "+strconv.Itoa(minutes)+" 分钟后再试")
}

type passwordChange struct {
	CurrentPassword string `json:"currentPassword"`
	NewPassword     string `json:"newPassword"`
}

// changePassword 校验当前密码后修改，并作废该账号此前签发的全部 token（含其他设备），
// 再给当前设备签发新 token，用户无需重新登录。
// 当前密码输错与登录失败共用限流，防止借这个接口猜密码。
func (a *api) changePassword(c *gin.Context) {
	var input passwordChange
	if !readJSON(c, &input) {
		return
	}
	user := currentUser(c)
	ip := c.ClientIP()
	if wait := a.loginLimit.blocked(user.Username, ip); wait > 0 {
		tooManyAttempts(c, wait)
		return
	}
	if input.CurrentPassword == input.NewPassword {
		validationError(c, "newPassword", "新密码不能与当前密码相同")
		return
	}
	validAfter, err := a.store.ChangePassword(c.Request.Context(), user.ID, input.CurrentPassword, input.NewPassword)
	switch {
	case errors.Is(err, store.ErrInvalidPassword):
		validationError(c, "newPassword", err.Error())
		return
	case errors.Is(err, store.ErrCredentials):
		a.loginLimit.fail(user.Username, ip)
		validationError(c, "currentPassword", "当前密码不正确")
		return
	case err != nil:
		a.fail(c, err)
		return
	}
	a.loginLimit.succeed(user.Username)
	// 签发时间只精确到秒，分界判断是“<= validAfter 即失效”，
	// 所以新 token 记在分界后一秒，旧 token（含同一秒签发的）全部失效。
	a.issueToken(c, http.StatusOK, user, time.Unix(validAfter+1, 0))
}

func (a *api) respondWithToken(c *gin.Context, status int, user store.User) {
	a.issueToken(c, status, user, time.Now())
}

func (a *api) issueToken(c *gin.Context, status int, user store.User, now time.Time) {
	claims := jwt.RegisteredClaims{
		ID: rand.Text(), Subject: user.Key, Issuer: tokenIssuer, IssuedAt: jwt.NewNumericDate(now),
		ExpiresAt: jwt.NewNumericDate(now.Add(sessionTTL)),
	}
	token, err := jwt.NewWithClaims(jwt.SigningMethodHS256, claims).SignedString(a.signingKey)
	if err != nil {
		a.fail(c, err)
		return
	}
	c.JSON(status, gin.H{"token": token, "account": accountOf(user)})
}

func bearerToken(c *gin.Context) string {
	parts := strings.Fields(c.GetHeader("Authorization"))
	if len(parts) == 2 && strings.EqualFold(parts[0], "Bearer") {
		return parts[1]
	}
	return ""
}

func (a *api) parseBearer(raw string) (jwt.RegisteredClaims, error) {
	var claims jwt.RegisteredClaims
	_, err := jwt.ParseWithClaims(raw, &claims, func(*jwt.Token) (any, error) { return a.signingKey, nil },
		jwt.WithValidMethods([]string{jwt.SigningMethodHS256.Alg()}), jwt.WithExpirationRequired(), jwt.WithIssuer(tokenIssuer))
	return claims, err
}

func (a *api) requireBearer(c *gin.Context) {
	raw := bearerToken(c)
	if raw == "" {
		respondError(c, http.StatusUnauthorized, "AUTH_REQUIRED", "请先登录")
		return
	}
	claims, err := a.parseBearer(raw)
	if errors.Is(err, jwt.ErrTokenExpired) {
		respondError(c, http.StatusUnauthorized, "AUTH_TOKEN_EXPIRED", "登录已过期，请重新登录")
		return
	}
	if err != nil || claims.Subject == "" {
		respondError(c, http.StatusUnauthorized, "AUTH_REQUIRED", "登录凭据无效，请重新登录")
		return
	}
	hash := sha256.Sum256([]byte(raw))
	revoked, err := a.store.TokenRevoked(c.Request.Context(), hash[:])
	if err != nil {
		a.fail(c, err)
		return
	}
	if revoked {
		respondError(c, http.StatusUnauthorized, "AUTH_REQUIRED", "请重新登录")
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
	// 修改密码后，签发时间早于分界的 token 一律失效。
	validAfter, err := a.store.TokensValidAfter(c.Request.Context(), user.ID)
	if err != nil {
		a.fail(c, err)
		return
	}
	if claims.IssuedAt == nil || claims.IssuedAt.Unix() <= validAfter {
		respondError(c, http.StatusUnauthorized, "AUTH_REQUIRED", "密码已修改，请重新登录")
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
	if raw := bearerToken(c); raw != "" {
		if claims, err := a.parseBearer(raw); err == nil {
			user, err := a.store.UserByKey(c.Request.Context(), claims.Subject)
			switch {
			case errors.Is(err, sql.ErrNoRows):
			case err != nil:
				a.fail(c, err)
				return
			default:
				hash := sha256.Sum256([]byte(raw))
				if err := a.store.RevokeToken(c.Request.Context(), user.ID, hash[:], claims.ExpiresAt.Unix()); err != nil {
					a.fail(c, err)
					return
				}
			}
		}
	}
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
