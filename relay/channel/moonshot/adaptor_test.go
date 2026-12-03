package moonshot

import (
	"encoding/base64"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relaykit/dto"
	kitreasoning "github.com/QuantumNous/new-api/relaykit/relayconvert/reasoning"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/system_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestConvertOpenAIRequestKimiK26UsesOnlyAllowedTemperature(t *testing.T) {
	request := &dto.GeneralOpenAIRequest{
		Model:       "kimi-k2.6",
		Temperature: common.GetPointer[float64](0.7),
	}
	info := &relaycommon.RelayInfo{
		ChannelMeta: &relaycommon.ChannelMeta{
			UpstreamModelName: "kimi-k2.6",
		},
	}

	converted, err := (&Adaptor{}).ConvertOpenAIRequest(nil, info, request)

	require.NoError(t, err)
	convertedRequest, ok := converted.(*dto.GeneralOpenAIRequest)
	require.True(t, ok)
	require.NotNil(t, convertedRequest.Temperature)
	require.Equal(t, 1.0, *convertedRequest.Temperature)
}

func TestKimiCrossProtocolRequests(t *testing.T) {
	for _, format := range []types.RelayFormat{types.RelayFormatClaude, types.RelayFormatOpenAIResponses} {
		t.Run(string(format), func(t *testing.T) {
			info := &relaycommon.RelayInfo{
				RelayFormat: format, IsStream: true,
				ChannelMeta: &relaycommon.ChannelMeta{ChannelBaseUrl: "https://vendor.example/", UpstreamModelName: "kimi-k3.1-pro-highspeed", SupportStreamOptions: true},
			}
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
			a := &Adaptor{}
			a.Init(info)
			var converted any
			var err error
			if format == types.RelayFormatClaude {
				converted, err = a.ConvertClaudeRequest(c, info, &dto.ClaudeRequest{
					Model: "kimi-k3.1-pro-highspeed", MaxTokens: common.GetPointer[uint](256),
					TTL: common.GetPointer("1h"), Stream: common.GetPointer(true), System: "system rules",
					Messages: []dto.ClaudeMessage{{Role: "user", Content: "hello"}},
				})
			} else {
				converted, err = a.ConvertOpenAIResponsesRequest(c, info, dto.OpenAIResponsesRequest{
					Model: "kimi-k3.1-pro-highspeed", Input: []byte(`"hello"`), Instructions: []byte(`"system rules"`),
					MaxOutputTokens: common.GetPointer[uint](256), Stream: common.GetPointer(true),
				})
			}
			require.NoError(t, err)
			request, ok := converted.(*dto.GeneralOpenAIRequest)
			require.True(t, ok)
			require.Len(t, request.Messages, 2)
			assert.Equal(t, "system rules", request.Messages[0].StringContent())
			assert.Equal(t, "hello", request.Messages[1].StringContent())
			require.NotNil(t, request.StreamOptions)
			assert.True(t, request.StreamOptions.IncludeUsage)
			if format == types.RelayFormatClaude {
				assert.Equal(t, uint(256), *request.MaxTokens)
				assert.JSONEq(t, `{"mode":"implicit","ttl":"1h"}`, string(request.PromptCacheOptions))
			} else {
				assert.Equal(t, uint(256), *request.MaxCompletionTokens)
			}
			url, err := a.GetRequestURL(info)
			require.NoError(t, err)
			assert.Equal(t, "https://vendor.example/v1/chat/completions", url)
		})
	}
}

func TestMoonshotKeepsNativeMessagesAndResponsesPassthrough(t *testing.T) {
	for _, tc := range []struct{ model, base, want string }{
		{"kimi-k2.5", "https://vendor.example", "https://vendor.example/anthropic/v1/messages"},
		{"kimi-k3.1-pro-highspeed", "kimi-coding-plan", "https://api.kimi.com/coding/v1/messages"},
	} {
		t.Run(tc.model+tc.base, func(t *testing.T) {
			info := &relaycommon.RelayInfo{RelayFormat: types.RelayFormatClaude, ChannelMeta: &relaycommon.ChannelMeta{ChannelBaseUrl: tc.base, UpstreamModelName: tc.model}}
			a := &Adaptor{}
			_, err := a.ConvertClaudeRequest(nil, info, &dto.ClaudeRequest{Model: tc.model})
			require.NoError(t, err)
			url, err := a.GetRequestURL(info)
			require.NoError(t, err)
			assert.Equal(t, tc.want, url)
		})
	}
	info := &relaycommon.RelayInfo{RelayFormat: types.RelayFormatOpenAIResponses, ChannelMeta: &relaycommon.ChannelMeta{ChannelBaseUrl: "https://vendor.example"}}
	url, err := (&Adaptor{}).GetRequestURL(info)
	require.NoError(t, err)
	assert.Equal(t, "https://vendor.example/v1/responses", url)
}

func TestMoonshotResponsesRejectUnsupportedStateAndTools(t *testing.T) {
	for _, request := range []dto.OpenAIResponsesRequest{
		{Model: "kimi-k3.1-pro-highspeed", Input: []byte(`"hello"`), PreviousResponseID: "resp_previous"},
		{Model: "kimi-k3.1-pro-highspeed", Input: []byte(`"hello"`), Tools: []byte(`[{"type":"web_search"}]`)},
	} {
		info := &relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{UpstreamModelName: request.Model}}
		_, err := (&Adaptor{}).ConvertOpenAIResponsesRequest(nil, info, request)
		require.Error(t, err)
		assert.True(t, kitreasoning.IsClientError(err))
	}
}

func TestKimiMessagesThinkingDisabledAndResponsesStrictTool(t *testing.T) {
	info := &relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{UpstreamModelName: "kimi-k3.1-pro-highspeed"}}
	converted, err := (&Adaptor{}).ConvertClaudeRequest(nil, info, &dto.ClaudeRequest{
		Model: "kimi-k3.1-pro-highspeed", MaxTokens: common.GetPointer[uint](256),
		Temperature: common.GetPointer(0.6), Thinking: &dto.Thinking{Type: "disabled"},
		Messages: []dto.ClaudeMessage{{Role: "user", Content: "hello"}},
	})
	require.NoError(t, err)
	request := converted.(*dto.GeneralOpenAIRequest)
	assert.JSONEq(t, `{"type":"disabled"}`, string(request.THINKING))
	assert.Empty(t, request.ReasoningEffort)
	converted, err = (&Adaptor{}).ConvertClaudeRequest(nil, info, &dto.ClaudeRequest{
		Model: "kimi-k3.1-pro-highspeed", MaxTokens: common.GetPointer[uint](2048),
		Thinking: &dto.Thinking{Type: "enabled", BudgetTokens: common.GetPointer(1024)},
		TTL:      common.GetPointer("1h"), CacheControl: []byte(`{"type":"ephemeral","ttl":"5m"}`),
		Messages: []dto.ClaudeMessage{{Role: "user", Content: "hello"}},
	})
	require.NoError(t, err)
	request = converted.(*dto.GeneralOpenAIRequest)
	assert.JSONEq(t, `{"type":"enabled","budget_tokens":1024}`, string(request.THINKING))
	assert.Empty(t, request.ReasoningEffort)
	assert.JSONEq(t, `{"mode":"implicit","ttl":"5m"}`, string(request.PromptCacheOptions))
	converted, err = (&Adaptor{}).ConvertOpenAIResponsesRequest(nil, info, dto.OpenAIResponsesRequest{
		Model: "kimi-k3.1-pro-highspeed", Input: []byte(`"hello"`),
		Tools: []byte(`[{"type":"function","name":"lookup","strict":true,"parameters":{"type":"object","properties":{"enabled":{"type":"boolean"}},"required":["enabled"],"additionalProperties":false}}]`),
	})
	require.NoError(t, err)
	request = converted.(*dto.GeneralOpenAIRequest)
	require.Len(t, request.Tools, 1)
	require.NotNil(t, request.Tools[0].Function.Strict)
	assert.True(t, *request.Tools[0].Function.Strict)
	assert.Equal(t, "lookup", request.Tools[0].Function.Name)
}

func TestKimiToolHistoryPreservesThinkingAndTurnOrder(t *testing.T) {
	for _, format := range []types.RelayFormat{types.RelayFormatClaude, types.RelayFormatOpenAIResponses} {
		t.Run(string(format), func(t *testing.T) {
			info := &relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{UpstreamModelName: "kimi-k3.1-pro-highspeed"}}
			var converted any
			var err error
			if format == types.RelayFormatClaude {
				var request dto.ClaudeRequest
				require.NoError(t, common.UnmarshalJsonStr(`{"model":"kimi-k3.1-pro-highspeed","max_tokens":2048,"messages":[
					{"role":"user","content":"first"},
					{"role":"assistant","content":[{"type":"thinking","thinking":"first thought","signature":"opaque"},{"type":"text","text":"first "},{"type":"text","text":"text"},{"type":"tool_use","id":"call_1","name":"add","input":{"a":1}},{"type":"tool_use","id":"call_2","name":"add","input":{"a":2}}]},
					{"role":"user","content":[{"type":"tool_result","tool_use_id":"call_1","content":"1"},{"type":"tool_result","tool_use_id":"call_2","content":"2"}]},
					{"role":"user","content":"next"},
					{"role":"assistant","content":[{"type":"thinking","thinking":"second "},{"type":"thinking","thinking":"thought"},{"type":"text","text":"second text"},{"type":"tool_use","id":"call_2","name":"add","input":{"a":3}}]},
					{"role":"user","content":[{"type":"tool_result","tool_use_id":"call_2","content":"3"}]}
				]}`, &request))
				converted, err = (&Adaptor{}).ConvertClaudeRequest(nil, info, &request)
			} else {
				converted, err = (&Adaptor{}).ConvertOpenAIResponsesRequest(nil, info, dto.OpenAIResponsesRequest{
					Model: "kimi-k3.1-pro-highspeed", Input: []byte(`[
						{"role":"user","content":"first"},
						{"type":"reasoning","summary":[{"type":"summary_text","text":"first thought"}]},
						{"type":"message","role":"assistant","content":[{"type":"output_text","text":"first text"}]},
						{"type":"function_call","call_id":"call_1","name":"add","arguments":"{\"a\":1}"},
						{"type":"function_call","call_id":"call_2","name":"add","arguments":"{\"a\":2}"},
						{"type":"function_call_output","call_id":"call_1","output":"1"},
						{"type":"function_call_output","call_id":"call_2","output":"2"},
						{"role":"user","content":"next"},
						{"type":"reasoning","summary":[{"type":"summary_text","text":"second "},{"type":"summary_text","text":"thought"}]},
						{"type":"message","role":"assistant","content":[{"type":"output_text","text":"second text"}]},
						{"type":"function_call","call_id":"call_2","name":"add","arguments":"{\"a\":3}"},
						{"type":"function_call_output","call_id":"call_2","output":"3"}
					]`),
				})
			}
			require.NoError(t, err)
			encoded, err := common.Marshal(converted)
			require.NoError(t, err)
			var request dto.GeneralOpenAIRequest
			require.NoError(t, common.Unmarshal(encoded, &request))
			require.Len(t, request.Messages, 7)
			assert.Equal(t, []string{"user", "assistant", "tool", "tool", "user", "assistant", "tool"}, []string{
				request.Messages[0].Role, request.Messages[1].Role, request.Messages[2].Role, request.Messages[3].Role,
				request.Messages[4].Role, request.Messages[5].Role, request.Messages[6].Role,
			})
			assert.Equal(t, "first thought", request.Messages[1].GetReasoningContent())
			assert.Equal(t, "second thought", request.Messages[5].GetReasoningContent())
			assert.Equal(t, "first text", request.Messages[1].StringContent())
			assert.Equal(t, "second text", request.Messages[5].StringContent())
			assert.Equal(t, "next", request.Messages[4].StringContent())
			assert.Equal(t, "call_1", request.Messages[1].ParseToolCalls()[0].ID)
			assert.Equal(t, "call_2", request.Messages[1].ParseToolCalls()[1].ID)
			assert.Equal(t, "call_2", request.Messages[5].ParseToolCalls()[0].ID)
			assert.Equal(t, "call_1", request.Messages[2].ToolCallId)
			assert.Equal(t, "call_2", request.Messages[3].ToolCallId)
			assert.Equal(t, "call_2", request.Messages[6].ToolCallId)
		})
	}
	for _, input := range []string{
		`[{"type":"reasoning","encrypted_content":"opaque","summary":[{"type":"summary_text","text":"not the original"}]}]`,
		`[{"type":"reasoning","content":[{"type":"reasoning_text","text":"unsupported representation"}]}]`,
		`[{"type":"function_call","call_id":"call_1","name":"add","arguments":"{}"},{"type":"function_call","call_id":"call_1","name":"add","arguments":"{}"}]`,
		`[{"type":"reasoning","summary":[{"type":"summary_text","text":"first"}]},{"type":"function_call","call_id":"call_1","name":"add","arguments":"{}"},{"type":"reasoning","summary":[{"type":"summary_text","text":"second"}]},{"type":"function_call","call_id":"call_2","name":"add","arguments":"{}"}]`,
	} {
		_, err := (&Adaptor{}).ConvertOpenAIResponsesRequest(nil, &relaycommon.RelayInfo{}, dto.OpenAIResponsesRequest{
			Model: "kimi-k3.1-pro-highspeed", Input: []byte(input),
		})
		require.Error(t, err)
		assert.True(t, kitreasoning.IsClientError(err))
	}
}

func TestKimiCrossProtocolResponsesAndUsage(t *testing.T) {
	for _, format := range []types.RelayFormat{types.RelayFormatClaude, types.RelayFormatOpenAIResponses} {
		for _, stream := range []bool{false, true} {
			t.Run(string(format)+map[bool]string{false: "/json", true: "/stream"}[stream], func(t *testing.T) {
				recorder := httptest.NewRecorder()
				c, _ := gin.CreateTestContext(recorder)
				c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
				c.Set(common.RequestIdKey, "kimi-compat-test")
				info := &relaycommon.RelayInfo{
					RelayFormat: format, RelayMode: relayconstant.RelayModeChatCompletions, IsStream: stream,
					DisablePing: true, StartTime: time.Now(),
					ChannelMeta: &relaycommon.ChannelMeta{UpstreamModelName: "kimi-k3.1-pro-highspeed"},
				}
				info.EnsureClaudeConvertInfo()
				body := `{"id":"chat_1","model":"kimi-k3.1-pro-highspeed","choices":[{"index":0,"message":{"role":"assistant","content":"hello"},"finish_reason":"stop"}],"usage":{"prompt_tokens":10,"completion_tokens":3,"total_tokens":13}}`
				if stream {
					oldTimeout := constant.StreamingTimeout
					constant.StreamingTimeout = 30
					t.Cleanup(func() { constant.StreamingTimeout = oldTimeout })
					body = "data: {\"id\":\"chat_1\",\"model\":\"kimi-k3.1-pro-highspeed\",\"choices\":[{\"index\":0,\"delta\":{\"role\":\"assistant\",\"content\":\"hello\"}}]}\n\n" +
						"data: {\"id\":\"chat_1\",\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"stop\"}]}\n\n" +
						"data: {\"id\":\"chat_1\",\"choices\":[],\"usage\":{\"prompt_tokens\":10,\"completion_tokens\":3,\"total_tokens\":13}}\n\n" + "data: [DONE]\n\n"
				}
				resp := &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(body))}
				if stream {
					resp.Header.Set("Content-Type", "text/event-stream")
				}
				usage, apiErr := (&Adaptor{chatResponse: true}).DoResponse(c, resp, info)
				require.Nil(t, apiErr)
				require.NotNil(t, usage)
				assert.Equal(t, 10, usage.(*dto.Usage).PromptTokens)
				assert.Equal(t, 3, usage.(*dto.Usage).CompletionTokens)
				assert.Contains(t, recorder.Body.String(), "hello")
				if stream {
					if format == types.RelayFormatClaude {
						assert.Contains(t, recorder.Body.String(), "event: message_start")
						assert.Contains(t, recorder.Body.String(), "event: message_stop")
					} else {
						assert.Contains(t, recorder.Body.String(), "event: response.created")
						assert.Contains(t, recorder.Body.String(), "event: response.completed")
					}
				}
			})
		}
	}
}

func TestMoonshotEmptyStreamFailsBeforeOutput(t *testing.T) {
	oldTimeout := constant.StreamingTimeout
	constant.StreamingTimeout = 30
	t.Cleanup(func() { constant.StreamingTimeout = oldTimeout })
	for _, body := range []string{"", "data: {}\n\ndata: [DONE]\n\n", "data: {\"choices\":[],\"usage\":{\"prompt_tokens\":11,\"completion_tokens\":1,\"total_tokens\":12}}\n\ndata: [DONE]\n\n"} {
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
		info := &relaycommon.RelayInfo{RelayFormat: types.RelayFormatClaude, IsStream: true, DisablePing: true, StreamStatus: relaycommon.NewStreamStatus(), ChannelMeta: &relaycommon.ChannelMeta{UpstreamModelName: "kimi-k3.1-pro-highspeed"}}
		info.EnsureClaudeConvertInfo()
		resp := &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"text/event-stream"}}, Body: io.NopCloser(strings.NewReader(body))}
		usage, apiErr := (&Adaptor{chatResponse: true}).DoResponse(c, resp, info)
		require.NotNil(t, apiErr)
		assert.Equal(t, http.StatusBadGateway, apiErr.StatusCode)
		assert.Nil(t, usage)
		assert.False(t, c.Writer.Written())
		assert.True(t, info.StreamStatus.ResponseFailed())
	}
}

func TestConvertOpenAIRequestKimiK26KeepsOmittedTemperatureOmitted(t *testing.T) {
	request := &dto.GeneralOpenAIRequest{
		Model: "kimi-k2.6",
	}
	info := &relaycommon.RelayInfo{
		ChannelMeta: &relaycommon.ChannelMeta{
			UpstreamModelName: "kimi-k2.6",
		},
	}

	converted, err := (&Adaptor{}).ConvertOpenAIRequest(nil, info, request)

	require.NoError(t, err)
	convertedRequest, ok := converted.(*dto.GeneralOpenAIRequest)
	require.True(t, ok)
	require.Nil(t, convertedRequest.Temperature)
}

func TestConvertOpenAIRequestOtherMoonshotModelKeepsTemperature(t *testing.T) {
	request := &dto.GeneralOpenAIRequest{
		Model:       "kimi-k2.5",
		Temperature: common.GetPointer[float64](0.7),
	}
	info := &relaycommon.RelayInfo{
		ChannelMeta: &relaycommon.ChannelMeta{
			UpstreamModelName: "kimi-k2.5",
		},
	}

	converted, err := (&Adaptor{}).ConvertOpenAIRequest(nil, info, request)

	require.NoError(t, err)
	convertedRequest, ok := converted.(*dto.GeneralOpenAIRequest)
	require.True(t, ok)
	require.NotNil(t, convertedRequest.Temperature)
	require.Equal(t, 0.7, *convertedRequest.Temperature)
}

func TestKimiInlinesRemoteMedia(t *testing.T) {
	fetch := system_setting.GetFetchSetting()
	previous := *fetch
	maxDownloadMB := constant.MaxFileDownloadMB
	t.Cleanup(func() { *fetch = previous; constant.MaxFileDownloadMB = maxDownloadMB; service.InitHttpClient() })
	fetch.AllowPrivateIp = true
	fetch.AllowedPorts = []string{"1-65535"}
	constant.MaxFileDownloadMB = 1
	service.InitHttpClient()

	png, err := base64.StdEncoding.DecodeString("iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAIAAACQd1PeAAAADElEQVR4nGP4z8AAAAMBAQDJ/pLvAAAAAElFTkSuQmCC")
	require.NoError(t, err)
	video := []byte("\x00\x00\x00\x18ftypmp42\x00\x00\x00\x00mp42isom")
	downloads := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		downloads++
		if r.URL.Path == "/clip.mp4" {
			w.Header().Set("Content-Type", "video/mp4")
			_, _ = w.Write(video)
			return
		}
		if r.URL.Path == "/page" {
			w.Header().Set("Content-Type", "text/html")
			_, _ = w.Write([]byte("<html></html>"))
			return
		}
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write(png)
	}))
	t.Cleanup(server.Close)
	imageURL := server.URL + "/red.png"
	dataURL := "data:image/png;base64," + base64.StdEncoding.EncodeToString(png)
	info := &relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{UpstreamModelName: "kimi-k3.1-pro"}}
	newContext := func() *gin.Context {
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
		return c
	}

	tests := []struct {
		name      string
		content   string
		want      string
		err       string
		downloads int
	}{
		{
			name:      "object image keeps detail and text cache control",
			content:   `[{"type":"text","text":"color?","cache_control":{"type":"ephemeral"}},{"type":"image_url","image_url":{"url":"` + imageURL + `","detail":"low"}}]`,
			want:      `[{"type":"text","text":"color?","cache_control":{"type":"ephemeral"}},{"type":"image_url","image_url":{"url":"` + dataURL + `","detail":"low"}}]`,
			downloads: 1,
		},
		{
			name:      "string image",
			content:   `[{"type":"image_url","image_url":"` + imageURL + `"}]`,
			want:      `[{"type":"image_url","image_url":"` + dataURL + `"}]`,
			downloads: 1,
		},
		{
			name:    "data URL untouched",
			content: `[{"type":"image_url","image_url":{"url":"` + dataURL + `"}}]`,
			want:    `[{"type":"image_url","image_url":{"url":"` + dataURL + `"}}]`,
		},
		{
			name:      "non-image response",
			content:   `[{"type":"image_url","image_url":{"url":"` + server.URL + `/page"}}]`,
			err:       "not image",
			downloads: 1,
		},
		{
			name:      "object video",
			content:   `[{"type":"text","text":"what happens?"},{"type":"video_url","video_url":{"url":"` + server.URL + `/clip.mp4"}}]`,
			want:      `[{"type":"text","text":"what happens?"},{"type":"video_url","video_url":{"url":"data:video/mp4;base64,` + base64.StdEncoding.EncodeToString(video) + `"}}]`,
			downloads: 1,
		},
		{
			name:      "video URL that returns an image",
			content:   `[{"type":"video_url","video_url":{"url":"` + imageURL + `"}}]`,
			err:       "not video",
			downloads: 1,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			downloads = 0
			var request dto.GeneralOpenAIRequest
			require.NoError(t, common.UnmarshalJsonStr(`{"model":"kimi-k3.1-pro","messages":[{"role":"user","content":`+tt.content+`}]}`, &request))
			converted, err := (&Adaptor{}).ConvertOpenAIRequest(newContext(), info, &request)
			assert.Equal(t, tt.downloads, downloads)
			if tt.err != "" {
				var clientErr *kitreasoning.ClientError
				require.ErrorAs(t, err, &clientErr)
				assert.Contains(t, err.Error(), tt.err)
				return
			}
			require.NoError(t, err)
			content, err := common.Marshal(converted.(*dto.GeneralOpenAIRequest).Messages[0].Content)
			require.NoError(t, err)
			assert.JSONEq(t, tt.want, string(content))
		})
	}

	t.Run("Messages image URL", func(t *testing.T) {
		downloads = 0
		claudeInfo := &relaycommon.RelayInfo{RelayFormat: types.RelayFormatClaude, ChannelMeta: &relaycommon.ChannelMeta{ChannelBaseUrl: "https://vendor.example/", UpstreamModelName: "kimi-k3.1-pro"}}
		converted, err := (&Adaptor{}).ConvertClaudeRequest(newContext(), claudeInfo, &dto.ClaudeRequest{
			Model: "kimi-k3.1-pro", MaxTokens: common.GetPointer[uint](64),
			Messages: []dto.ClaudeMessage{{Role: "user", Content: []dto.ClaudeMediaMessage{
				{Type: "image", Source: &dto.ClaudeMessageSource{Type: "url", Url: imageURL}},
			}}},
		})
		require.NoError(t, err)
		assert.Equal(t, 1, downloads)
		content, err := common.Marshal(converted.(*dto.GeneralOpenAIRequest).Messages[0].Content)
		require.NoError(t, err)
		assert.Contains(t, string(content), `"url":"`+dataURL+`"`)
		assert.NotContains(t, string(content), imageURL)
	})

	t.Run("private address blocked before fetching", func(t *testing.T) {
		fetch.AllowPrivateIp = false
		t.Cleanup(func() { fetch.AllowPrivateIp = true })
		downloads = 0
		var request dto.GeneralOpenAIRequest
		require.NoError(t, common.UnmarshalJsonStr(`{"model":"kimi-k3.1-pro","messages":[{"role":"user","content":[{"type":"image_url","image_url":{"url":"`+imageURL+`"}}]}]}`, &request))
		_, err := (&Adaptor{}).ConvertOpenAIRequest(newContext(), info, &request)
		require.Error(t, err)
		assert.Zero(t, downloads)
	})
}
