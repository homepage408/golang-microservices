package http

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"math"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/homepage408/golang-microservices/pkg/apperror"
	"github.com/homepage408/golang-microservices/pkg/grpcx"
	"github.com/homepage408/golang-microservices/pkg/jwtx"
	"github.com/homepage408/golang-microservices/services/gateway/internal/ratelimit"
)

// requireUser only lets requests with a valid access token pass, and stores
// the user for the services behind the gateway.
func requireUser(verifier *jwtx.Verifier) gin.HandlerFunc {
	return func(c *gin.Context) {
		scheme, token, _ := strings.Cut(c.GetHeader("Authorization"), " ")
		if !strings.EqualFold(scheme, "Bearer") {
			rejectToken(c, errors.New("no bearer token"))
			return
		}
		user, err := verifier.Verify(token)
		if err != nil {
			rejectToken(c, err)
			return
		}
		ctx := c.Request.Context()
		id := grpcx.IdentityFrom(ctx)
		id.UserID, id.Role = user.ID, user.Role
		c.Request = c.Request.WithContext(grpcx.WithIdentity(ctx, id))
		c.Next()
	}
}

func rejectToken(c *gin.Context, cause error) {
	c.Header("WWW-Authenticate", "Bearer")
	writeError(c, apperror.Wrap(apperror.InvalidAccessToken, cause))
}

// requireRole runs after requireUser. The services check the role again.
func requireRole(roles ...string) gin.HandlerFunc {
	return func(c *gin.Context) {
		if !slices.Contains(roles, grpcx.IdentityFrom(c.Request.Context()).Role) {
			writeError(c, apperror.New(apperror.Forbidden))
			return
		}
		c.Next()
	}
}

// requireKnownOrigin protects endpoints that authenticate with a cookie, which
// browsers send along with requests from any site. Clients that are not
// browsers send no Origin.
func requireKnownOrigin(allowed []string) gin.HandlerFunc {
	return func(c *gin.Context) {
		if origins := c.Request.Header.Values("Origin"); len(origins) > 0 &&
			(len(origins) > 1 || !slices.Contains(allowed, origins[0])) {
			writeError(c, apperror.New(apperror.OriginNotAllowed))
			return
		}
		c.Next()
	}
}

// limits applies rate limits under a name per route.
type limits struct{ limiter *ratelimit.Limiter }

func (l limits) allow(c *gin.Context, name, subject string, limit ratelimit.Limit) bool {
	wait, ok := l.limiter.Allow(c.Request.Context(), name+":"+subject, limit)
	if !ok {
		c.Header("Retry-After", strconv.Itoa(int(math.Ceil(wait.Seconds()))))
		writeError(c, apperror.New(apperror.RateLimited))
	}
	return ok
}

func (l limits) perIP(name string, count int64, per time.Duration) gin.HandlerFunc {
	return func(c *gin.Context) {
		if l.allow(c, name+":ip", ipSubject(c.ClientIP()), ratelimit.Limit{Count: count, Per: per}) {
			c.Next()
		}
	}
}

// perUser runs after requireUser.
func (l limits) perUser(name string, count int64, per time.Duration) gin.HandlerFunc {
	return func(c *gin.Context) {
		if l.allow(c, name+":user", grpcx.IdentityFrom(c.Request.Context()).UserID, ratelimit.Limit{Count: count, Per: per}) {
			c.Next()
		}
	}
}

// perEmail is called by the handler, once it knows the email. One IP address only
// gets fromIP attempts, so it cannot use up the total and lock out the owner of
// the email. The total slows down guessing from many addresses.
func (l limits) perEmail(c *gin.Context, name, email string, fromIP, total int64, per time.Duration) bool {
	sum := sha256.Sum256([]byte(strings.ToLower(strings.TrimSpace(email))))
	subject := hex.EncodeToString(sum[:16])
	return l.allow(c, name+":email-ip", subject+":"+ipSubject(c.ClientIP()), ratelimit.Limit{Count: fromIP, Per: per}) &&
		l.allow(c, name+":email", subject, ratelimit.Limit{Count: total, Per: per})
}

// ipSubject treats an IPv6 /64 as one client, because a single customer
// usually gets that many addresses.
func ipSubject(ip string) string {
	addr, err := netip.ParseAddr(ip)
	if err != nil {
		return "unknown"
	}
	addr = addr.Unmap().WithZone("")
	if addr.Is6() {
		if prefix, err := addr.Prefix(64); err == nil {
			return prefix.String()
		}
	}
	return addr.String()
}
