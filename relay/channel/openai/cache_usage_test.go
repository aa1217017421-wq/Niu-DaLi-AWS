package openai

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestKimiChatCacheUsagePreservesAccountingDialect(t *testing.T) {
	gin.SetMode(gin.TestMode)
	oldTimeout := constant.StreamingTimeout
	constant.StreamingTimeout = 30
	t.Cleanup(func() { constant.StreamingTimeout = oldTimeout })

	for _, model := range []string{"kimi-k3.1-pro", "kimi-k3.1-pro-highspeed"} {
		for _, stream := range []bool{false, true} {
			for _, tc := range []struct {
				name  string
				usage string
				read  int
				write int
				fiveM int
				oneH  int
			}{
				{"5m creation", `{"prompt_tokens":3540,"completion_tokens":37,"total_tokens":3577,"prompt_tokens_details":{"cached_tokens":0,"cache_write_tokens":3328},"claude_cache_creation_5_m_tokens":3328,"claude_cache_creation_1_h_tokens":0}`, 0, 3328, 3328, 0},
				{"1h creation", `{"prompt_tokens":3540,"completion_tokens":37,"total_tokens":3577,"prompt_tokens_details":{"cached_tokens":0,"cache_write_tokens":3328},"claude_cache_creation_5_m_tokens":0,"claude_cache_creation_1_h_tokens":3328}`, 0, 3328, 0, 3328},
				{"cache hit", `{"prompt_tokens":3540,"completion_tokens":37,"total_tokens":3577,"prompt_tokens_details":{"cached_tokens":3328,"cache_write_tokens":0},"claude_cache_creation_5_m_tokens":0,"claude_cache_creation_1_h_tokens":0}`, 3328, 0, 0, 0},
			} {
				mode := "json"
				if stream {
					mode = "stream"
				}
				t.Run(model+"/"+mode+"/"+tc.name, func(t *testing.T) {
					recorder := httptest.NewRecorder()
					ctx, _ := gin.CreateTestContext(recorder)
					ctx.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
					info := &relaycommon.RelayInfo{
						OriginModelName: "public-alias",
						ChannelMeta: &relaycommon.ChannelMeta{
							ChannelType:       constant.ChannelTypeSub2API,
							UpstreamModelName: model,
						},
						RelayFormat:        types.RelayFormatOpenAI,
						RelayMode:          relayconstant.RelayModeChatCompletions,
						IsStream:           stream,
						ShouldIncludeUsage: true,
						DisablePing:        true,
						StreamStatus:       relaycommon.NewStreamStatus(),
					}
					body := `{"id":"test","object":"chat.completion","model":"` + model + `","choices":[{"index":0,"message":{"role":"assistant","content":"OK"},"finish_reason":"stop"}],"usage":` + tc.usage + `}`
					contentType := "application/json"
					if stream {
						// Kimi duplicates its cumulative snapshot on the final choice
						// and the root usage frame; accounting must count it once.
						body = "data: " + `{"id":"test","model":"` + model + `","choices":[{"index":0,"delta":{"content":"OK"},"finish_reason":"stop","usage":` + tc.usage + `}]}` + "\n\n" +
							"data: " + `{"id":"test","model":"` + model + `","choices":[],"usage":` + tc.usage + `}` + "\n\ndata: [DONE]\n\n"
						contentType = "text/event-stream"
					}
					response := &http.Response{
						StatusCode: http.StatusOK,
						Body:       io.NopCloser(strings.NewReader(body)),
						Header:     http.Header{"Content-Type": {contentType}},
					}
					var usage *dto.Usage
					var apiErr *types.NewAPIError
					if stream {
						usage, apiErr = OaiStreamHandler(ctx, info, response)
					} else {
						usage, apiErr = OpenaiHandler(ctx, info, response)
					}
					require.Nil(t, apiErr)
					require.NotNil(t, usage)
					require.NotNil(t, usage.BillingUsage)
					canonical, ok := usage.BillingUsage.CanonicalUsage()
					require.True(t, ok)
					assert.Equal(t, dto.BillingUsageSemanticOpenAI, canonical.UsageSemantic)
					assert.Equal(t, 3540, canonical.PromptTokens)
					assert.Equal(t, 37, canonical.CompletionTokens)
					assert.Equal(t, tc.read, canonical.PromptTokensDetails.CachedTokens)
					assert.Equal(t, tc.write, canonical.PromptTokensDetails.CacheCreationTokensTotal())
					assert.Equal(t, tc.fiveM, canonical.ClaudeCacheCreation5mTokens)
					assert.Equal(t, tc.oneH, canonical.ClaudeCacheCreation1hTokens)
					assert.Contains(t, recorder.Body.String(), `"cache_write_tokens":`)
					assert.NotContains(t, recorder.Body.String(), `"billing_usage"`)
				})
			}
		}
	}
}

func TestKimiChatCacheUsageKeepsExistingProvenance(t *testing.T) {
	info := &relaycommon.RelayInfo{
		OriginModelName: "kimi-k3.1-pro",
		ChannelMeta:     &relaycommon.ChannelMeta{ChannelType: constant.ChannelTypeSub2API},
	}
	for _, tc := range []struct {
		name, usage, semantic, source string
	}{
		{"explicit upstream dialect", `{"prompt_tokens":200,"completion_tokens":37,"usage_semantic":"anthropic","usage_source":"claude_messages","claude_cache_creation_5_m_tokens":3328}`, dto.BillingUsageSemanticAnthropic, "claude_messages"},
		{"local estimate without cache", `{"prompt_tokens":200,"completion_tokens":37}`, "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var usage dto.Usage
			require.NoError(t, common.UnmarshalJsonStr(tc.usage, &usage))
			applyUsagePostProcessing(info, &usage, nil)
			assert.Equal(t, tc.semantic, usage.UsageSemantic)
			assert.Equal(t, tc.source, usage.UsageSource)
			assert.Nil(t, usage.BillingUsage)
		})
	}
}
