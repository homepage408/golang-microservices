package http

import (
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
)

const (
	refreshCookieName = "refresh_token"
	// The path covers both /refresh and /logout.
	refreshCookiePath = "/api/v1/auth"
)

// CookieOptions are the attributes that depend on the deployment.
type CookieOptions struct {
	Secure   bool
	SameSite http.SameSite
	Domain   string
}

// cookie builds every version of the refresh cookie, because browsers only
// replace or delete it when all attributes match.
func (o CookieOptions) cookie(value string, maxAge int) *http.Cookie {
	return &http.Cookie{ //nolint:gosec // Secure is only configurable for ENV=local
		Name: refreshCookieName, Value: value, MaxAge: maxAge,
		Path: refreshCookiePath, Domain: o.Domain,
		HttpOnly: true, Secure: o.Secure, SameSite: o.SameSite,
	}
}

func (o CookieOptions) set(c *gin.Context, token string, expiresAt time.Time) {
	// At least one second: zero would mean a cookie without a time limit.
	maxAge := max(1, int(time.Until(expiresAt).Round(time.Second).Seconds()))
	http.SetCookie(c.Writer, o.cookie(token, maxAge))
}

func (o CookieOptions) clear(c *gin.Context) { http.SetCookie(c.Writer, o.cookie("", -1)) }

// refreshToken returns an empty string when there is no cookie.
func refreshToken(c *gin.Context) string {
	cookie, err := c.Request.Cookie(refreshCookieName)
	if err != nil {
		return ""
	}
	return cookie.Value
}
