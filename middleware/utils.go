package middleware

import (
	"net/http"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/logger"
	pluginruntime "github.com/QuantumNous/new-api/pkg/jsplugin"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/gin-gonic/gin"
)

func abortWithOpenAiMessage(c *gin.Context, statusCode int, message string, code ...types.ErrorCode) {
	codeStr := ""
	if len(code) > 0 {
		codeStr = string(code[0])
	}
	userId := c.GetInt("id")
	_, preparedPluginRoute := c.Get(pluginruntime.ContextKeyRouteRequest)
	if !preparedPluginRoute || !RespondTaskPluginError(c, &dto.TaskError{
		Code:       codeStr,
		Message:    message,
		StatusCode: statusCode,
	}) {
		responseMessage := common.MessageWithRequestId(message, c.GetString(common.RequestIdKey))
		if c.Request.URL.Path == "/v1/messages" || c.Request.URL.Path == "/v1/messages/count_tokens" {
			errorType := "api_error"
			switch statusCode {
			case http.StatusBadRequest:
				errorType = "invalid_request_error"
			case http.StatusUnauthorized:
				errorType = "authentication_error"
			case http.StatusForbidden:
				errorType = "permission_error"
			case http.StatusNotFound:
				errorType = "not_found_error"
			case http.StatusRequestEntityTooLarge:
				errorType = "request_too_large"
			case http.StatusTooManyRequests:
				errorType = "rate_limit_error"
			case http.StatusServiceUnavailable:
				errorType = "overloaded_error"
			}
			c.JSON(statusCode, gin.H{"type": "error", "error": types.ClaudeError{Type: errorType, Message: responseMessage}})
		} else {
			c.JSON(statusCode, gin.H{
				"error": gin.H{
					"message": responseMessage,
					"type":    "new_api_error",
					"code":    codeStr,
				},
			})
		}
	}
	c.Abort()
	logger.LogError(c.Request.Context(), common.LogText("user %d | %s", userId, message))
}

// invalidRequestStatus is the status of a request whose body could not be
// read or parsed: 413 when the body exceeds MAX_REQUEST_BODY_MB, else 400.
func invalidRequestStatus(err error) int {
	if common.IsRequestBodyTooLargeError(err) {
		return http.StatusRequestEntityTooLarge
	}
	return http.StatusBadRequest
}

func abortWithMidjourneyMessage(c *gin.Context, statusCode int, code int, description string) {
	c.JSON(statusCode, gin.H{
		"description": description,
		"type":        "new_api_error",
		"code":        code,
	})
	c.Abort()
	logger.LogError(c.Request.Context(), description)
}
