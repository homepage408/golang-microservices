package http

import (
	"net/http"

	"github.com/gin-gonic/gin"

	authv1 "github.com/homepage408/golang-microservices/gen/auth/v1"
)

type authHandler struct {
	client authv1.AuthServiceClient
}

type loginRequest struct {
	Email    string `json:"email"`
	Password string `json:"password"`
}

type tokenResponse struct {
	AccessToken string `json:"access_token"`
	TokenType   string `json:"token_type"`
	ExpiresIn   int64  `json:"expires_in"`
}

func (h authHandler) login(c *gin.Context) {
	var req loginRequest
	if err := readJSON(c, &req); err != nil {
		writeError(c, err)
		return
	}
	resp, err := h.client.Login(c.Request.Context(), &authv1.LoginRequest{Email: req.Email, Password: req.Password})
	if err != nil {
		writeError(c, err)
		return
	}
	writeData(c, http.StatusOK, tokenResponse{
		AccessToken: resp.GetTokens().GetAccessToken(),
		TokenType:   "Bearer",
		ExpiresIn:   resp.GetTokens().GetAccessExpiresInSeconds(),
	})
}
