// Package http serves the public REST API.
package http

import (
	"fmt"
	"log/slog"

	"github.com/gin-gonic/gin"

	authv1 "github.com/homepage408/golang-microservices/gen/auth/v1"
	"github.com/homepage408/golang-microservices/pkg/apperror"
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

	auth := authHandler{client: opts.Auth}
	r.Group("/api/v1/auth", noStore).
		POST("/login", auth.login)
	return r, nil
}
