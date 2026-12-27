package http

import (
	"net/http"
	"time"

	"github.com/gin-gonic/gin"

	userv1 "github.com/homepage408/golang-microservices/gen/user/v1"
)

type userHandler struct{ client userv1.UserServiceClient }

type userResponse struct {
	UserID    string    `json:"user_id"`
	Email     string    `json:"email"`
	FullName  string    `json:"full_name"`
	CreatedAt time.Time `json:"created_at"`
}

func (h userHandler) me(c *gin.Context) {
	resp, err := h.client.GetMe(c.Request.Context(), &userv1.GetMeRequest{})
	if err != nil {
		writeError(c, err)
		return
	}
	writeData(c, http.StatusOK, userResponse{
		UserID: resp.GetUserId(), Email: resp.GetEmail(), FullName: resp.GetFullName(),
		CreatedAt: resp.GetCreatedAt().AsTime().Truncate(time.Second),
	})
}
