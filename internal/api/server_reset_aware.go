package api

import (
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/auth"
)

// resetAwareStatus reports which Claude account served the last request, which one the next
// request goes to and why, and each account's 5-hour and weekly windows. It uses the normal
// API key, so the client relay can show it.
func (s *Server) resetAwareStatus(c *gin.Context) {
	if s.handlers == nil || s.handlers.AuthManager == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "auth manager not ready"})
		return
	}
	manager := s.handlers.AuthManager
	selector := auth.UnwrapResetAwareSelector(manager.Selector())
	if selector == nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "routing strategy is not reset-aware"})
		return
	}
	c.JSON(http.StatusOK, selector.Status(manager.List(), time.Now()))
}
