package openai

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/pkg/billingexpr"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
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

func TestMoonshotKimiChatBodyCacheWriteTTLs(t *testing.T) {
	gin.SetMode(gin.TestMode)
	oldTimeout := constant.StreamingTimeout
	constant.StreamingTimeout = 30
	t.Cleanup(func() { constant.StreamingTimeout = oldTimeout })

	// Shanghai consume log 2952: group ratio 0.52, billed 7384 before the fix.
	const expression = `tier("standard", p * 2 + cr * 0.2 + cc * 2 + cc1h * 4 + c * 10)`
	const oneHour = `,"cache_write_tokens_details":{"ttl_5m_tokens":0,"ttl_1h_tokens":14080}},"cache_creation":{"ephemeral_5m_input_tokens":0,"ephemeral_1h_input_tokens":14080}`
	for _, tc := range []struct {
		name, origin, usage string
		fiveM, oneH         int
		marked              bool
		quota               int
	}{
		{"1h writes", "kimi-k3.1-pro", oneHour, 0, 14080, true, 14706},
		{"1h writes on highspeed", "kimi-k3.1-pro-highspeed", oneHour, 0, 14080, true, 14706},
		{"5m writes", "kimi-k3.1-pro", `,"cache_write_tokens_details":{"ttl_5m_tokens":14080,"ttl_1h_tokens":0}},"cache_creation":{"ephemeral_5m_input_tokens":14080,"ephemeral_1h_input_tokens":0}`, 14080, 0, true, 7384},
		{"cache_creation shape only", "kimi-k3.1-pro", `},"cache_creation":{"ephemeral_1h_input_tokens":14080}`, 0, 14080, true, 14706},
		{"aggregate without TTL split", "kimi-k3.1-pro", `}`, 0, 0, false, 7384},
		{"shapes disagree", "kimi-k3.1-pro", `,"cache_write_tokens_details":{"ttl_5m_tokens":0,"ttl_1h_tokens":14080}},"cache_creation":{"ephemeral_5m_input_tokens":14080,"ephemeral_1h_input_tokens":0}`, 0, 0, false, 7384},
		{"tiers exceed aggregate", "kimi-k3.1-pro", `,"cache_write_tokens_details":{"ttl_5m_tokens":14080,"ttl_1h_tokens":14080}}`, 0, 0, false, 7384},
		{"negative tier", "kimi-k3.1-pro", `,"cache_write_tokens_details":{"ttl_5m_tokens":-14080,"ttl_1h_tokens":14080}}`, 0, 0, false, 7384},
		{"other Moonshot model", "kimi-k2.5", oneHour, 0, 0, false, 7384},
	} {
		usage := `{"prompt_tokens":14120,"completion_tokens":16,"total_tokens":14136,"prompt_tokens_details":{"cached_tokens":0,"cache_write_tokens":14080` + tc.usage + `}`
		for _, stream := range []bool{false, true} {
			mode := "json"
			if stream {
				mode = "stream"
			}
			t.Run(tc.name+"/"+mode, func(t *testing.T) {
				recorder := httptest.NewRecorder()
				ctx, _ := gin.CreateTestContext(recorder)
				ctx.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
				info := &relaycommon.RelayInfo{
					OriginModelName: tc.origin,
					ChannelMeta: &relaycommon.ChannelMeta{
						ChannelType:       constant.ChannelTypeMoonshot,
						UpstreamModelName: tc.origin + "-wcy",
					},
					RelayFormat:        types.RelayFormatOpenAI,
					RelayMode:          relayconstant.RelayModeChatCompletions,
					IsStream:           stream,
					ShouldIncludeUsage: true,
					DisablePing:        true,
					StreamStatus:       relaycommon.NewStreamStatus(),
				}
				body := `{"id":"test","object":"chat.completion","model":"m","choices":[{"index":0,"message":{"role":"assistant","content":"OK"},"finish_reason":"stop"}],"usage":` + usage + `}`
				contentType := "application/json"
				if stream {
					body = `data: {"id":"test","model":"m","choices":[{"index":0,"delta":{"content":"OK"},"finish_reason":"stop"}]}` + "\n\n" +
						`data: {"id":"test","model":"m","choices":[],"usage":` + usage + "}\n\ndata: [DONE]\n\n"
					contentType = "text/event-stream"
				}
				response := &http.Response{
					StatusCode: http.StatusOK,
					Body:       io.NopCloser(strings.NewReader(body)),
					Header:     http.Header{"Content-Type": {contentType}},
				}
				var relayed *dto.Usage
				var apiErr *types.NewAPIError
				if stream {
					relayed, apiErr = OaiStreamHandler(ctx, info, response)
				} else {
					relayed, apiErr = OpenaiHandler(ctx, info, response)
				}
				require.Nil(t, apiErr)
				require.NotNil(t, relayed)

				billed := relayed
				if tc.marked {
					require.NotNil(t, relayed.BillingUsage)
					canonical, ok := relayed.BillingUsage.CanonicalUsage()
					require.True(t, ok)
					assert.Equal(t, dto.BillingUsageSemanticOpenAI, canonical.UsageSemantic)
					billed = canonical
				} else {
					assert.Nil(t, relayed.BillingUsage)
				}
				assert.Equal(t, 14080, billed.PromptTokensDetails.CacheCreationTokensTotal())
				assert.Equal(t, tc.fiveM, billed.ClaudeCacheCreation5mTokens)
				assert.Equal(t, tc.oneH, billed.ClaudeCacheCreation1hTokens)
				assert.NotContains(t, recorder.Body.String(), `"billing_usage"`)

				params := service.BuildTieredTokenParams(billed, false, billingexpr.UsedVars(expression))
				assert.Equal(t, float64(14080-tc.oneH), params.CC)
				assert.Equal(t, float64(tc.oneH), params.CC1h)
				result, err := billingexpr.ComputeTieredQuota(&billingexpr.BillingSnapshot{
					BillingMode:  "tiered_expr",
					ExprString:   expression,
					ExprHash:     billingexpr.ExprHashString(expression),
					GroupRatio:   0.52,
					QuotaPerUnit: 500_000,
				}, params)
				require.NoError(t, err)
				assert.Equal(t, tc.quota, result.ActualQuotaAfterGroup)
			})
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

func TestMoonshotKimiResponsesViaChatCacheUsage(t *testing.T) {
	gin.SetMode(gin.TestMode)
	oldTimeout := constant.StreamingTimeout
	constant.StreamingTimeout = 30
	t.Cleanup(func() { constant.StreamingTimeout = oldTimeout })

	for _, tc := range []struct {
		name, details, creation  string
		read, write, fiveM, oneH int
	}{
		{"1h writes", `"cached_tokens":0,"cache_write_tokens":14080,"cache_write_tokens_details":{"ttl_5m_tokens":0,"ttl_1h_tokens":14080}`, `,"cache_creation":{"ephemeral_1h_input_tokens":14080}`, 0, 14080, 0, 14080},
		{"5m writes", `"cached_tokens":0,"cache_write_tokens":14080,"cache_write_tokens_details":{"ttl_5m_tokens":14080,"ttl_1h_tokens":0}`, `,"cache_creation":{"ephemeral_5m_input_tokens":14080}`, 0, 14080, 14080, 0},
		{"cache hit", `"cached_tokens":14080,"cache_write_tokens":0`, "", 14080, 0, 0, 0},
	} {
		for _, mode := range []string{"json", "stream", "stream usage before choices"} {
			stream := mode != "json"
			t.Run(tc.name+"/"+mode, func(t *testing.T) {
				recorder := httptest.NewRecorder()
				ctx, _ := gin.CreateTestContext(recorder)
				ctx.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
				info := &relaycommon.RelayInfo{
					OriginModelName: "public-alias",
					ChannelMeta: &relaycommon.ChannelMeta{
						ChannelType: constant.ChannelTypeMoonshot, UpstreamModelName: "kimi-k3.1-pro-highspeed",
					},
					RelayFormat: types.RelayFormatOpenAIResponses,
					RelayMode:   relayconstant.RelayModeResponses, IsStream: stream, DisablePing: true,
				}
				usageBody := `{"prompt_tokens":14120,"completion_tokens":16,"total_tokens":14136,"prompt_tokens_details":{` + tc.details + `}` + tc.creation + `}`
				body := `{"id":"test","model":"kimi-k3.1-pro-highspeed","choices":[{"index":0,"message":{"role":"assistant","content":"OK"},"finish_reason":"stop"}],"usage":` + usageBody + `}`
				contentType := "application/json"
				if stream {
					// Preserve prompt counts from an earlier partial snapshot. A
					// repeated cumulative usage and a final empty usage must not
					// double-count or erase the terminal response's cache counters.
					partial := `{"completion_tokens":16,"prompt_tokens_details":{` + tc.details + `}` + tc.creation + `}`
					body = `data: {"id":"test","choices":[{"index":0,"delta":{"content":"OK"},"finish_reason":"stop"}],"usage":{"prompt_tokens":14120}}` + "\n\n" +
						`data: {"id":"test","choices":[],"usage":` + partial + "}\n\n" +
						`data: {"id":"test","choices":[],"usage":` + usageBody + "}\n\n" +
						`data: {"id":"test","choices":[],"usage":{}}` + "\n\ndata: [DONE]\n\n"
					if mode == "stream usage before choices" {
						inputUsage := `{"prompt_tokens":14120,"prompt_tokens_details":{` + tc.details + `}` + tc.creation + `}`
						body = `data: {"id":"test","choices":[],"usage":` + inputUsage + "}\n\n" +
							`data: {"id":"test","choices":[{"index":0,"delta":{"content":"OK"},"finish_reason":"stop"}]}` + "\n\n" +
							`data: {"id":"test","choices":[],"usage":{"completion_tokens":16}}` + "\n\n" +
							`data: {"id":"test","choices":[],"usage":{}}` + "\n\ndata: [DONE]\n\n"
					}
					contentType = "text/event-stream"
				}
				response := &http.Response{
					StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body)),
					Header: http.Header{"Content-Type": {contentType}},
				}
				var relayed *dto.Usage
				var apiErr *types.NewAPIError
				if stream {
					relayed, apiErr = OaiChatToResponsesStreamHandler(ctx, info, response)
				} else {
					relayed, apiErr = OaiChatToResponsesHandler(ctx, info, response)
				}
				require.Nil(t, apiErr)
				require.NotNil(t, relayed)
				require.NotNil(t, relayed.BillingUsage)
				canonical, ok := relayed.BillingUsage.CanonicalUsage()
				require.True(t, ok)
				assert.Equal(t, dto.BillingUsageSemanticOpenAI, canonical.UsageSemantic)
				assert.Equal(t, 14120, canonical.PromptTokens)
				assert.Equal(t, 16, canonical.CompletionTokens)
				assert.Equal(t, 14136, canonical.TotalTokens)
				assert.Equal(t, tc.read, canonical.PromptTokensDetails.CachedTokens)
				assert.Equal(t, tc.write, canonical.PromptTokensDetails.CacheCreationTokensTotal())
				assert.Equal(t, tc.fiveM, canonical.ClaudeCacheCreation5mTokens)
				assert.Equal(t, tc.oneH, canonical.ClaudeCacheCreation1hTokens)

				var terminal dto.OpenAIResponsesResponse
				if stream {
					found := false
					for _, line := range strings.Split(recorder.Body.String(), "\n") {
						data, ok := strings.CutPrefix(line, "data: ")
						if !ok {
							continue
						}
						var event dto.ResponsesStreamResponse
						require.NoError(t, common.UnmarshalJsonStr(data, &event))
						if event.Type == "response.completed" {
							require.NotNil(t, event.Response)
							terminal = *event.Response
							found = true
						}
					}
					require.True(t, found, "terminal event is required")
				} else {
					require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &terminal))
				}
				require.NotNil(t, terminal.Usage)
				assert.Equal(t, 14120, terminal.Usage.InputTokens)
				assert.Equal(t, 16, terminal.Usage.OutputTokens)
				require.NotNil(t, terminal.Usage.InputTokensDetails)
				assert.Equal(t, tc.read, terminal.Usage.InputTokensDetails.CachedTokens)
				assert.Equal(t, tc.write, terminal.Usage.InputTokensDetails.CacheCreationTokensTotal())
				assert.Equal(t, tc.fiveM, terminal.Usage.ClaudeCacheCreation5mTokens)
				assert.Equal(t, tc.oneH, terminal.Usage.ClaudeCacheCreation1hTokens)
			})
		}
	}
}

func TestResponsesViaChatRejectsEmptyStreams(t *testing.T) {
	gin.SetMode(gin.TestMode)
	oldTimeout := constant.StreamingTimeout
	constant.StreamingTimeout = 30
	t.Cleanup(func() { constant.StreamingTimeout = oldTimeout })
	for _, body := range []string{"", " \n\n", ": heartbeat\n\ndata: [DONE]\n\n", "data: {}\n\ndata: [DONE]\n\n", "data: {\"choices\":[],\"usage\":{\"prompt_tokens\":11,\"completion_tokens\":1,\"total_tokens\":12}}\n\ndata: [DONE]\n\n"} {
		t.Run(body, func(t *testing.T) {
			recorder := httptest.NewRecorder()
			ctx, _ := gin.CreateTestContext(recorder)
			ctx.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
			info := &relaycommon.RelayInfo{IsStream: true, DisablePing: true, ChannelMeta: &relaycommon.ChannelMeta{UpstreamModelName: "kimi-k3.1-pro-highspeed"}}
			response := &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body)), Header: http.Header{"Content-Type": {"text/event-stream"}}}
			usage, apiErr := OaiChatToResponsesStreamHandler(ctx, info, response)
			require.NotNil(t, apiErr)
			assert.Equal(t, http.StatusBadGateway, apiErr.StatusCode)
			assert.Nil(t, usage)
			assert.Empty(t, recorder.Body.String())
			assert.True(t, info.StreamStatus.ResponseFailed())
		})
	}
}
