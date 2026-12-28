// Package http serves the public REST API.
package http

import (
	"fmt"
	"log/slog"
	"time"

	"github.com/gin-gonic/gin"

	authv1 "github.com/homepage408/golang-microservices/gen/auth/v1"
	bookingv1 "github.com/homepage408/golang-microservices/gen/booking/v1"
	eventv1 "github.com/homepage408/golang-microservices/gen/event/v1"
	paymentv1 "github.com/homepage408/golang-microservices/gen/payment/v1"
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
	Event          eventv1.EventServiceClient
	Booking        bookingv1.BookingServiceClient
	Payment        paymentv1.PaymentServiceClient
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

	event := eventHandler{client: opts.Event}
	eventRoutes := r.Group("/api/v1/events")
	eventRoutes.GET("", limit.perIP("event-list", 60, time.Minute), event.list)
	eventRoutes.GET("/:id", limit.perIP("event-get", 60, time.Minute), event.get)

	booking := bookingHandler{client: opts.Booking}
	eventRoutes.GET("/:id/availability", limit.perIP("availability", 60, time.Minute), noStore, booking.availability)
	bookingRoutes := r.Group("/api/v1/bookings", noStore, requireUser(opts.Verifier))
	bookingRoutes.POST("", limit.perUser("booking-create", 10, time.Minute), booking.create)
	bookingRoutes.GET("", limit.perUser("booking-list", 60, time.Minute), booking.list)
	bookingRoutes.GET("/:id", limit.perUser("booking-get", 60, time.Minute), booking.get)
	bookingRoutes.POST("/:id/cancel", limit.perUser("booking-cancel", 10, time.Minute), booking.cancel)

	payment := paymentHandler{client: opts.Payment}
	bookingRoutes.POST("/:id/payments", limit.perUser("payment-create", 10, time.Minute), payment.create)
	r.POST("/api/v1/webhooks/payments/:provider", limit.perIP("payment-webhook", 600, time.Minute), noStore, payment.webhook)

	organizer := organizerHandler{client: opts.Event}
	organizerRoutes := r.Group("/api/v1/organizer/events", noStore, requireUser(opts.Verifier), requireRole("organizer"))
	organizerRoutes.GET("", limit.perUser("my-events", 60, time.Minute), organizer.list)
	organizerRoutes.POST("", limit.perUser("event-create", 20, time.Minute), organizer.create)
	organizerRoutes.PATCH("/:id", limit.perUser("event-update", 20, time.Minute), organizer.update)
	organizerRoutes.PUT("/:id/ticket-types", limit.perUser("ticket-types", 20, time.Minute), organizer.setTicketTypes)
	organizerRoutes.POST("/:id/publish", limit.perUser("event-publish", 20, time.Minute), organizer.publish)
	return r, nil
}
