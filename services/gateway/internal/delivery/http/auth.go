package http

import (
	"net/http"
	"time"

	"github.com/gin-gonic/gin"

	authv1 "github.com/homepage408/golang-microservices/gen/auth/v1"
	"github.com/homepage408/golang-microservices/pkg/apperror"
)

type authHandler struct {
	client  authv1.AuthServiceClient
	cookies CookieOptions
	limits  limits
}

type registerRequest struct {
	Email    string `json:"email"`
	Password string `json:"password"`
	FullName string `json:"full_name"`
}

type registerResponse struct {
	UserID   string `json:"user_id"`
	Email    string `json:"email"`
	FullName string `json:"full_name"`
}

type loginRequest struct {
	Email    string `json:"email"`
	Password string `json:"password"`
}

// tokenResponse leaves out the refresh token, which only travels as a cookie
// that scripts cannot read.
type tokenResponse struct {
	AccessToken string `json:"access_token"`
	TokenType   string `json:"token_type"`
	ExpiresIn   int64  `json:"expires_in"`
}

func (h authHandler) register(c *gin.Context) {
	var req registerRequest
	if err := readJSON(c, &req); err != nil {
		writeError(c, err)
		return
	}
	resp, err := h.client.Register(c.Request.Context(), &authv1.RegisterRequest{
		Email: req.Email, Password: req.Password, FullName: req.FullName,
	})
	if err != nil {
		writeError(c, err)
		return
	}
	writeData(c, http.StatusCreated, registerResponse{resp.GetUserId(), resp.GetEmail(), resp.GetFullName()})
}

func (h authHandler) login(c *gin.Context) {
	var req loginRequest
	if err := readJSON(c, &req); err != nil {
		writeError(c, err)
		return
	}
	if !h.limits.perEmail(c, "login", req.Email, 5, 30, time.Minute) {
		return
	}
	resp, err := h.client.Login(c.Request.Context(), &authv1.LoginRequest{Email: req.Email, Password: req.Password})
	if err != nil {
		writeError(c, err)
		return
	}
	h.writeTokens(c, resp.GetTokens())
}

func (h authHandler) refresh(c *gin.Context) {
	token := refreshToken(c)
	if token == "" {
		writeError(c, apperror.New(apperror.InvalidRefreshToken))
		return
	}
	resp, err := h.client.Refresh(c.Request.Context(), &authv1.RefreshRequest{RefreshToken: token})
	if err != nil {
		// Only a refused token is useless; after an outage it still works.
		if apperror.From(err).Code == apperror.InvalidRefreshToken {
			h.cookies.clear(c)
		}
		writeError(c, err)
		return
	}
	h.writeTokens(c, resp.GetTokens())
}

func (h authHandler) logout(c *gin.Context) {
	if token := refreshToken(c); token != "" {
		if _, err := h.client.Logout(c.Request.Context(), &authv1.LogoutRequest{RefreshToken: token}); err != nil {
			// The cookie stays, so that the client can try again instead of
			// believing that the session has ended.
			writeError(c, err)
			return
		}
	}
	h.cookies.clear(c)
	c.Status(http.StatusNoContent)
	c.Writer.WriteHeaderNow()
}

func (h authHandler) writeTokens(c *gin.Context, tokens *authv1.TokenPair) {
	h.cookies.set(c, tokens.GetRefreshToken(), tokens.GetRefreshExpiresAt().AsTime())
	writeData(c, http.StatusOK, tokenResponse{
		AccessToken: tokens.GetAccessToken(),
		TokenType:   "Bearer",
		ExpiresIn:   tokens.GetAccessExpiresInSeconds(),
	})
}
