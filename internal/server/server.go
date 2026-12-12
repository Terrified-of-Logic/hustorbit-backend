// Package server wires routes and middleware into an http.Server.
package server

import (
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"

	"hustorbit-backend/internal/agent"
	"hustorbit-backend/internal/bingyan"
	"hustorbit-backend/internal/config"
	"hustorbit-backend/internal/store"
)

type Server struct {
	*http.Server
	api *api
}

// New builds the HTTP server with all routes mounted.
func New(cfg config.Config, logger *slog.Logger, database *store.Store) (*Server, error) {
	key := []byte(cfg.JWTSecret)
	if len(key) == 0 && (cfg.Env == "" || cfg.Env == "development") {
		key = make([]byte, 32)
		rand.Read(key)
	}
	if len(key) < 32 {
		return nil, errors.New("JWT_SECRET must be at least 32 bytes")
	}
	upstream, err := bingyan.New(database, cfg.BingyanBaseURL, cfg.BingyanEncryptionKey)
	if err != nil {
		return nil, err
	}
	assistant, err := agent.New(cfg.AI.APIKey, cfg.AI.Endpoint)
	if err != nil {
		return nil, err
	}
	api := &api{store: database, logger: logger, signingKey: key, secureCookies: cfg.Env != "development", bingyan: upstream, agent: assistant, loginLimit: newLoginLimiter()}
	router := gin.New()
	// gin 默认信任所有代理，客户端可以伪造 X-Forwarded-For 绕过按 IP 的登录限流。
	// 只信任显式配置的代理；未配置时 ClientIP 就是连接地址。
	if err := router.SetTrustedProxies(cfg.TrustedProxies); err != nil {
		return nil, fmt.Errorf("TRUSTED_PROXIES: %w", err)
	}
	protection := http.NewCrossOriginProtection()
	router.Use(requestLogger(logger), gin.CustomRecoveryWithWriter(io.Discard, api.recover))
	router.Use(func(c *gin.Context) {
		if err := protection.Check(c.Request); err != nil {
			respondError(c, http.StatusForbidden, "FORBIDDEN", "不允许跨站请求")
			return
		}
		c.Next()
	})
	router.Match([]string{http.MethodGet, http.MethodHead}, "/healthz", func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{"status": "ok"})
	})
	router.Match([]string{http.MethodGet, http.MethodHead}, "/api/v1/ping", func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{"message": "pong"})
	})
	public := router.Group("/api/v1/content")
	public.GET("/colleges", api.collegeDirectory)
	public.GET("/competitions", api.publicCompetitions)
	public.GET("/competitions/:id", api.getCompetition)
	public.GET("/curricula/:college", api.publicCurricula)
	public.GET("/policies/:college", api.publicPolicies)
	account := router.Group("/api/v1", privateResponse)
	account.POST("/auth/register", api.register)
	account.POST("/auth/login", api.login)
	account.GET("/me", api.requireBearer, api.getMe)
	account.GET("/me/data/export", api.requireBearer, api.exportPersonalData)
	account.DELETE("/me/data/:scope", api.requireBearer, api.clearPersonalData)
	account.DELETE("/me", api.requireBearer, api.deleteAccount)
	account.PUT("/profile", api.requireBearer, api.saveProfile)
	account.PUT("/profile/personalization", api.requireBearer, api.setPersonalization)
	account.POST("/profile/fields/:field/revert", api.requireBearer, api.revertProfilePreference)
	account.GET("/ai/consent", api.requireBearer, api.getAIConsent)
	account.PUT("/ai/consent", api.requireBearer, api.saveAIConsent)
	account.POST("/ai/chat", api.requireBearer, api.chat)
	account.GET("/ai/sessions", api.requireBearer, api.listAIChatSessions)
	account.GET("/ai/sessions/:sessionId", api.requireBearer, api.getAIChatSession)
	account.DELETE("/ai/sessions/:sessionId", api.requireBearer, api.deleteAIChat)
	account.DELETE("/ai/chat/:sessionId", api.requireBearer, api.deleteAIChat)
	account.GET("/profile/candidates", api.requireBearer, api.listProfileCandidates)
	account.POST("/profile/candidates/:id/accept", api.requireBearer, api.acceptProfileCandidate)
	account.DELETE("/profile/candidates/:id", api.requireBearer, api.rejectProfileCandidate)
	account.DELETE("/profile/clarifications/:id", api.requireBearer, api.dismissProfileClarification)
	account.GET("/competitions", api.requireBearer, api.listCompetitions)
	account.GET("/competitions/leads", api.requireBearer, api.myCompetitionLeads)
	account.POST("/competitions/leads", api.requireBearer, api.submitCompetitionLead)
	account.GET("/competitions/:id", api.requireBearer, api.getCompetition)
	account.GET("/competitions/:id/recognitions", api.requireBearer, api.competitionRecognitions)
	account.GET("/home", api.requireBearer, api.home)
	account.GET("/recommendation", api.requireBearer, api.recommendation)
	account.GET("/favorites", api.requireBearer, api.listFavorites)
	account.POST("/favorites/competitions/:id", api.requireBearer, api.updateFavorite)
	account.DELETE("/favorites/competitions/:id", api.requireBearer, api.updateFavorite)
	account.GET("/plans/:competitionId", api.requireBearer, api.getPlan)
	account.PUT("/plans/:competitionId/tasks", api.requireBearer, api.savePlanTasks)
	account.POST("/plans/:competitionId/tasks", api.requireBearer, api.savePlanTasks)
	account.POST("/plans/:competitionId/acknowledge", api.requireBearer, api.acknowledgePlan)
	account.GET("/curricula", api.requireBearer, api.listCurricula)
	account.GET("/curricula/:id", api.requireBearer, api.getCurriculum)
	account.POST("/curricula/select", api.requireBearer, api.selectCurriculum)
	account.GET("/grades", api.requireBearer, api.listGrades)
	account.POST("/grades", api.requireBearer, api.saveGrade)
	account.POST("/grades/import/preview", api.requireBearer, api.previewGradeImport)
	account.POST("/grades/import/commit", api.requireBearer, api.commitGradeImport)
	account.PUT("/grades/:id", api.requireBearer, api.saveGrade)
	account.DELETE("/grades/:id", api.requireBearer, api.deleteGrade)
	account.GET("/academic/policies", api.requireBearer, api.listPolicies)
	account.GET("/academic/policies/general", api.requireBearer, api.getGeneralPolicy)
	account.GET("/scenarios", api.requireBearer, api.listScenarios)
	account.POST("/scenarios", api.requireBearer, api.saveScenario)
	account.PUT("/scenarios/:id", api.requireBearer, api.saveScenario)
	account.DELETE("/scenarios/:id", api.requireBearer, api.deleteScenario)
	api.registerBingyanRoutes(account)
	api.registerWorkspaceRoutes(account)
	api.registerAdminRoutes(account)
	api.registerTeamRoutes(account)
	account.GET("/courses", api.requireBearer, api.listCourses)
	account.GET("/courses/:courseId/materials", api.requireBearer, api.courseMaterials)
	account.GET("/courses/:courseId/evaluation", api.requireBearer, api.courseEvaluation)
	account.GET("/courses/:courseId/credits", api.requireBearer, api.courseCredits)
	account.POST("/courses/:courseId/credits/confirm", api.requireBearer, api.confirmCourseCredits)
	account.DELETE("/courses/:courseId/credits/confirm", api.requireBearer, api.resetCourseCredit)

	account.POST("/auth/logout", api.logout)
	account.PUT("/auth/password", api.requireBearer, api.changePassword)
	account.GET("/auth/me", api.requireSession, api.legacyMe)
	account.GET("/me/profile", api.requireSession, api.getProfile)
	account.PUT("/me/profile", api.requireSession, api.putProfile)

	return &Server{api: api, Server: &http.Server{
		Addr:              cfg.Addr(),
		Handler:           router,
		ReadHeaderTimeout: cfg.ReadTimeout,
		ReadTimeout:       cfg.ReadTimeout,
		WriteTimeout:      cfg.WriteTimeout,
		IdleTimeout:       60 * time.Second,
	}}, nil
}

type api struct {
	store         *store.Store
	logger        *slog.Logger
	signingKey    []byte
	secureCookies bool
	bingyan       *bingyan.Service
	agent         *agent.Service
	loginLimit    *loginLimiter
}

var beijing = time.FixedZone("Asia/Shanghai", 8*60*60)
