// Package http serves the public REST API.
package http

import (
	"fmt"
	"log/slog"
	"time"

	"github.com/gin-gonic/gin"

	authv1 "github.com/homepage408/golang-microservices/gen/auth/v1"
	userv1 "github.com/homepage408/golang-microservices/gen/user/v1"
	"github.com/homepage408/golang-microservices/pkg/apperror"
	"github.com/homepage408/golang-microservices/pkg/jwtx"
	"github.com/homepage408/golang-microservices/services/gateway/internal/ratelimit"
)

const (
	healthPath = "/healthz"
	readyPath  = "/readyz"
)

// Options holds everything the router needs.
type Options struct {
	Log            *slog.Logger
	AllowedOrigins []string
	TrustedProxies []string
	Auth           authv1.AuthServiceClient
	User           userv1.UserServiceClient
	Verifier       *jwtx.Verifier
	Limiter        *ratelimit.Limiter
	Cookies        CookieOptions
	Readiness      *Readiness
}

// NewRouter returns the handler of the public API.
func NewRouter(opts Options) (*gin.Engine, error) {
	gin.SetMode(gin.ReleaseMode)
	r := gin.New()
	r.HandleMethodNotAllowed = true
	r.RedirectTrailingSlash = false
	if err := r.SetTrustedProxies(opts.TrustedProxies); err != nil {
		return nil, fmt.Errorf("trusted proxies: %w", err)
	}

	r.Use(
		requestContext,
		accessLog(opts.Log),
		recovery(opts.Log),
		limitBody,
		cors(opts.AllowedOrigins),
	)
	r.NoRoute(func(c *gin.Context) { writeError(c, apperror.New(apperror.NotFound)) })
	r.NoMethod(func(c *gin.Context) { writeError(c, apperror.New(apperror.MethodNotAllowed)) })

	r.GET(healthPath, func(c *gin.Context) { writeData(c, 200, gin.H{"status": "ok"}) })
	r.GET(readyPath, opts.Readiness.handle)

	limit := limits{opts.Limiter}
	auth := authHandler{client: opts.Auth, cookies: opts.Cookies, limits: limit}
	knownOrigin := requireKnownOrigin(opts.AllowedOrigins)
	authRoutes := r.Group("/api/v1/auth", noStore)
	authRoutes.POST("/register", limit.perIP("register", 5, time.Hour), auth.register)
	authRoutes.POST("/login", limit.perIP("login", 10, time.Minute), auth.login)
	authRoutes.POST("/refresh", limit.perIP("refresh", 30, time.Minute), knownOrigin, auth.refresh)
	authRoutes.POST("/logout", limit.perIP("logout", 30, time.Minute), knownOrigin, auth.logout)

	user := userHandler{client: opts.User}
	userRoutes := r.Group("/api/v1/users", noStore, requireUser(opts.Verifier))
	userRoutes.GET("/me", limit.perUser("me", 120, time.Minute), user.me)
	return r, nil
}
