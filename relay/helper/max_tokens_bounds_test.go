package helper

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/relaykit/types"

	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestMaxTokensBounds guards the billing invariant that user-supplied max
// token fields are bounded on every relay format. These values feed
// pre-consume quota math (preConsumedTokens * ratio); a huge or
// wrapped-negative value (e.g. 18446744073686646784 parsed into *uint) must
// be rejected at validation instead of corrupting the pre-charge.
func TestMaxTokensBounds(t *testing.T) {
	gin.SetMode(gin.TestMode)

	newJSONContext := func(t *testing.T, body string) *gin.Context {
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest(http.MethodPost, "/relay", bytes.NewBufferString(body))
		c.Request.Header.Set("Content-Type", "application/json")
		return c
	}

	const hugeN = "18446744073686646784"

	t.Run("openai max_tokens overflow rejected", func(t *testing.T) {
		c := newJSONContext(t, `{"model":"gpt-4o","messages":[{"role":"user","content":"hi"}],"max_tokens":`+hugeN+`}`)
		_, err := GetAndValidateTextRequest(c, relayconstant.RelayModeChatCompletions)
		require.Error(t, err)
		require.Contains(t, err.Error(), "max_tokens is invalid")
	})

	t.Run("openai max_completion_tokens overflow rejected", func(t *testing.T) {
		c := newJSONContext(t, `{"model":"gpt-4o","messages":[{"role":"user","content":"hi"}],"max_completion_tokens":`+hugeN+`}`)
		_, err := GetAndValidateTextRequest(c, relayconstant.RelayModeChatCompletions)
		require.Error(t, err)
		require.Contains(t, err.Error(), "max_tokens is invalid")
	})

	t.Run("claude max_tokens overflow rejected", func(t *testing.T) {
		c := newJSONContext(t, `{"model":"claude-sonnet-4","messages":[{"role":"user","content":"hi"}],"max_tokens":`+hugeN+`}`)
		_, err := GetAndValidateClaudeRequest(c)
		require.Error(t, err)
		require.Contains(t, err.Error(), "max_tokens is invalid")
	})

	t.Run("claude normal max_tokens accepted", func(t *testing.T) {
		c := newJSONContext(t, `{"model":"claude-sonnet-4","messages":[{"role":"user","content":"hi"}],"max_tokens":8192}`)
		req, err := GetAndValidateClaudeRequest(c)
		require.NoError(t, err)
		require.EqualValues(t, 8192, *req.MaxTokens)
	})

	t.Run("gemini maxOutputTokens overflow rejected", func(t *testing.T) {
		c := newJSONContext(t, `{"contents":[{"parts":[{"text":"hi"}]}],"generationConfig":{"maxOutputTokens":`+hugeN+`}}`)
		_, err := GetAndValidateGeminiRequest(c)
		require.Error(t, err)
		require.Contains(t, err.Error(), "maxOutputTokens is invalid")
	})

	t.Run("responses max_output_tokens overflow rejected", func(t *testing.T) {
		c := newJSONContext(t, `{"model":"gpt-4o","input":"hi","max_output_tokens":`+hugeN+`}`)
		_, err := GetAndValidateResponsesRequest(c)
		require.Error(t, err)
		require.Contains(t, err.Error(), "max_output_tokens is invalid")
	})
}

func TestSGLangMinTokensBounds(t *testing.T) {
	for _, tc := range []struct {
		value string
		valid bool
	}{
		{"0", true}, {"8192", true}, {"-1", false}, {"18446744073686646784", false},
	} {
		t.Run(tc.value, func(t *testing.T) {
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", bytes.NewBufferString(`{"model":"served-model","messages":[{"role":"user","content":"hi"}],"min_tokens":`+tc.value+`}`))
			c.Request.Header.Set("Content-Type", "application/json")
			request, err := GetAndValidateTextRequest(c, relayconstant.RelayModeChatCompletions)
			if !tc.valid {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			require.NotNil(t, request.MinTokens)
		})
	}
}

// These requests go through the public format dispatcher, before channel
// privacy filtering can remove an invalid safety_identifier.
func TestOpenAIRequestSafetyIdentifierType(t *testing.T) {
	for _, format := range []types.RelayFormat{types.RelayFormatOpenAI, types.RelayFormatOpenAIResponses} {
		for _, tc := range []struct {
			name  string
			field string
			valid bool
		}{
			{"omitted", "", true},
			{"string", `,"safety_identifier":"user-123"`, true},
			{"empty string", `,"safety_identifier":""`, true},
			{"null", `,"safety_identifier":null`, true},
			{"array", `,"safety_identifier":["user-123"]`, false},
			{"object", `,"safety_identifier":{"id":"user-123"}`, false},
			{"number", `,"safety_identifier":0`, false},
			{"boolean", `,"safety_identifier":false`, false},
		} {
			t.Run(string(format)+"/"+tc.name, func(t *testing.T) {
				c := newOpenAIContractContext(t, format, "kimi-k3.1-pro-highspeed", tc.field)
				request, err := GetAndValidateRequest(c, format)
				if tc.valid {
					require.NoError(t, err)
					assert.NotNil(t, request)
					return
				}
				require.Error(t, err)
				var apiErr *types.NewAPIError
				require.ErrorAs(t, err, &apiErr)
				assert.Equal(t, http.StatusBadRequest, apiErr.StatusCode)
				assert.Equal(t, "safety_identifier", apiErr.ToOpenAIError().Param)
				assert.True(t, common.GetContextKeyBool(c, constant.ContextKeyPublicRequestValidationError))
			})
		}
	}
}

func TestKimiReasoningEffortContract(t *testing.T) {
	for _, format := range []types.RelayFormat{types.RelayFormatOpenAI, types.RelayFormatOpenAIResponses} {
		for _, tc := range []struct {
			name   string
			model  string
			effort string
			valid  bool
		}{
			{"default", "kimi-k3.1-pro-highspeed", "", true},
			{"low", "kimi-k3.1-pro-highspeed", "low", true},
			{"high", "kimi-k3.1-pro", "high", true},
			{"max", "KIMI-K3.1-PRO-HIGHSPEED", "max", true},
			{"ultra", "kimi-k3.1-pro-highspeed", "ultra", false},
			{"none", "kimi-k3.1-pro", "none", false},
			{"case sensitive effort", "kimi-k3.1-pro", "HIGH", false},
			{"other model preserves none", "other-model", "none", true},
			{"other model preserves vendor effort", "other-model", "ultra", true},
		} {
			t.Run(string(format)+"/"+tc.name, func(t *testing.T) {
				field := ""
				param := "reasoning_effort"
				if tc.effort != "" {
					if format == types.RelayFormatOpenAIResponses {
						field = `,"reasoning":{"effort":"` + tc.effort + `"}`
						param = "reasoning.effort"
					} else {
						field = `,"reasoning_effort":"` + tc.effort + `"`
					}
				}
				request, err := GetAndValidateRequest(newOpenAIContractContext(t, format, tc.model, field), format)
				if tc.valid {
					require.NoError(t, err)
					assert.NotNil(t, request)
					return
				}
				require.Error(t, err)
				var apiErr *types.NewAPIError
				require.ErrorAs(t, err, &apiErr)
				assert.Equal(t, http.StatusBadRequest, apiErr.StatusCode)
				assert.Equal(t, param, apiErr.ToOpenAIError().Param)
			})
		}
	}

	t.Run("explicit thinking disabled keeps the highspeed sampling contract", func(t *testing.T) {
		c := newOpenAIContractContext(t, types.RelayFormatOpenAI, "kimi-k3.1-pro-highspeed", `,"thinking":{"type":"disabled"},"temperature":0.6,"top_p":0.95`)
		request, err := GetAndValidateTextRequest(c, relayconstant.RelayModeChatCompletions)
		require.NoError(t, err)
		assert.JSONEq(t, `{"type":"disabled"}`, string(request.THINKING))
		require.NotNil(t, request.Temperature)
		assert.Equal(t, 0.6, *request.Temperature)
	})
}

func newOpenAIContractContext(t *testing.T, format types.RelayFormat, model, field string) *gin.Context {
	t.Helper()
	gin.SetMode(gin.TestMode)
	path := "/v1/chat/completions"
	content := `,"messages":[{"role":"user","content":"hi"}]`
	if format == types.RelayFormatOpenAIResponses {
		path = "/v1/responses"
		content = `,"input":"hi"`
	}
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, path, bytes.NewBufferString(`{"model":"`+model+`"`+content+field+`}`))
	c.Request.Header.Set("Content-Type", "application/json")
	return c
}
