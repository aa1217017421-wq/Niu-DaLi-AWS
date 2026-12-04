package moonshot

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/QuantumNous/new-api/common"
	channelconstant "github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/relay/channel"
	"github.com/QuantumNous/new-api/relay/channel/claude"
	"github.com/QuantumNous/new-api/relay/channel/openai"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/relaykit/dto"
	kitreasoning "github.com/QuantumNous/new-api/relaykit/relayconvert/reasoning"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"

	"github.com/gin-gonic/gin"
)

type Adaptor struct {
	chatResponse  bool
	openaiAdaptor openai.Adaptor
}

type kimiToolHistory struct {
	reasoning string
	content   []dto.MediaContent
}

func (a *Adaptor) ConvertGeminiRequest(*gin.Context, *relaycommon.RelayInfo, *dto.GeminiChatRequest) (any, error) {
	//TODO implement me
	return nil, errors.New("not implemented")
}

func (a *Adaptor) ConvertClaudeRequest(c *gin.Context, info *relaycommon.RelayInfo, req *dto.ClaudeRequest) (any, error) {
	// K3.1 vendors commonly expose Chat Completions only. Keep coding-plan
	// endpoints and older Moonshot models on their existing native Messages path.
	_, codingPlan := channelconstant.ChannelSpecialBases[info.ChannelBaseUrl]
	if dto.IsKimiK31Model(getUpstreamModelName(info, req.Model)) && !codingPlan {
		result, err := service.ConvertRequest(c, info, types.RelayFormatOpenAI, req)
		if err != nil {
			return nil, kitreasoning.AsClientError(err)
		}
		if err := types.RejectConversionLoss(types.ConversionLossPolicySafe, result.Diagnostics); err != nil {
			return nil, err
		}
		request, ok := result.Value.(*dto.GeneralOpenAIRequest)
		if !ok {
			return nil, fmt.Errorf("expected Chat Completions request, got %T", result.Value)
		}
		if err := validateChatConversionTools(request); err != nil {
			return nil, err
		}
		// Kimi requires the original thinking on assistant tool calls when the
		// client returns a tool result. The generic Messages converter omits it.
		historyByToolCall := make(map[string][]*kimiToolHistory)
		for _, message := range req.Messages {
			if message.Role != "assistant" || message.IsStringContent() {
				continue
			}
			blocks, err := message.ParseContent()
			if err != nil {
				return nil, kitreasoning.AsClientError(err)
			}
			var thinking strings.Builder
			history := &kimiToolHistory{}
			for _, block := range blocks {
				if block.Type == "redacted_thinking" {
					return nil, kitreasoning.AsClientError(errors.New("Moonshot Chat conversion does not support redacted thinking history"))
				}
				if block.Type == "thinking" && block.Thinking != nil {
					thinking.WriteString(*block.Thinking)
				} else if block.Type == "thinking" {
					return nil, kitreasoning.AsClientError(errors.New("Moonshot Chat conversion requires plaintext thinking history"))
				}
				if block.Type == "text" || block.Type == "input_text" {
					history.content = append(history.content, dto.MediaContent{
						Type: "text", Text: block.GetText(), CacheControl: block.CacheControl,
					})
				}
			}
			history.reasoning = thinking.String()
			seen := make(map[string]bool)
			for _, block := range blocks {
				if block.Type == "tool_use" {
					if block.Id == "" || seen[block.Id] {
						return nil, kitreasoning.AsClientError(errors.New("Moonshot Chat conversion requires distinct nonempty tool IDs within an assistant turn"))
					}
					seen[block.Id] = true
					historyByToolCall[block.Id] = append(historyByToolCall[block.Id], history)
				}
			}
			if len(seen) > 0 {
				for _, block := range blocks {
					switch block.Type {
					case "thinking", "text", "input_text", "tool_use":
					default:
						return nil, kitreasoning.AsClientError(fmt.Errorf("Moonshot Chat conversion does not support assistant tool-history block %q", block.Type))
					}
				}
			}
		}
		if err := restoreKimiToolHistory(request.Messages, historyByToolCall); err != nil {
			return nil, err
		}
		if request.ReasoningConversion != nil && request.ReasoningConversion.Mode == "disabled" {
			request.THINKING = []byte(`{"type":"disabled"}`)
			request.ReasoningEffort = ""
		}
		if req.Thinking != nil && req.Thinking.Type == "enabled" {
			// Preserve the client's native thinking control. A Claude token
			// budget must not turn into an unsupported Kimi effort such as medium.
			request.THINKING, err = common.Marshal(req.Thinking)
			if err != nil {
				return nil, err
			}
			if req.GetEfforts() == "" {
				request.ReasoningEffort = ""
			}
		}
		cacheTTL := ""
		if len(req.CacheControl) > 0 && common.GetJsonType(req.CacheControl) != "null" {
			var control struct {
				Type string `json:"type"`
				TTL  string `json:"ttl"`
			}
			if err := common.Unmarshal(req.CacheControl, &control); err != nil || control.Type != "ephemeral" {
				return nil, kitreasoning.AsClientError(errors.New("cache_control must be an ephemeral cache control object"))
			}
			cacheTTL = control.TTL
			if cacheTTL == "" {
				cacheTTL = "5m"
			}
		}
		if req.TTL != nil && cacheTTL == "" {
			cacheTTL = *req.TTL
		}
		if cacheTTL != "" {
			request.PromptCacheOptions, err = common.Marshal(map[string]string{"mode": "implicit", "ttl": cacheTTL})
			if err != nil {
				return nil, err
			}
		}
		converted, err := a.ConvertOpenAIRequest(c, info, request)
		if err != nil {
			return nil, err
		}
		a.chatResponse = true
		return converted, nil
	}
	adaptor := claude.Adaptor{}
	return adaptor.ConvertClaudeRequest(c, info, req)
}

func (a *Adaptor) ConvertAudioRequest(c *gin.Context, info *relaycommon.RelayInfo, request dto.AudioRequest) (io.Reader, error) {
	//TODO implement me
	return nil, errors.New("not supported")
}

func (a *Adaptor) ConvertImageRequest(c *gin.Context, info *relaycommon.RelayInfo, request dto.ImageRequest) (any, error) {
	adaptor := openai.Adaptor{}
	return adaptor.ConvertImageRequest(c, info, request)
}

func (a *Adaptor) Init(info *relaycommon.RelayInfo) {
	a.chatResponse = false
	a.openaiAdaptor.Init(info)
}

func (a *Adaptor) GetRequestURL(info *relaycommon.RelayInfo) (string, error) {
	baseURL := info.ChannelBaseUrl
	if specialPlan, ok := channelconstant.ChannelSpecialBases[baseURL]; ok {
		if info.RelayFormat == types.RelayFormatClaude {
			return fmt.Sprintf("%s/v1/messages", specialPlan.ClaudeBaseURL), nil
		}
		if info.RelayFormat == types.RelayFormatOpenAI || a.chatResponse {
			return fmt.Sprintf("%s/chat/completions", specialPlan.OpenAIBaseURL), nil
		}
	}

	switch info.RelayFormat {
	case types.RelayFormatClaude:
		if a.chatResponse {
			return fmt.Sprintf("%s/v1/chat/completions", strings.TrimRight(baseURL, "/")), nil
		}
		return fmt.Sprintf("%s/anthropic/v1/messages", info.ChannelBaseUrl), nil
	case types.RelayFormatOpenAIResponses:
		if !a.chatResponse {
			return fmt.Sprintf("%s/v1/responses", strings.TrimRight(baseURL, "/")), nil
		}
		return fmt.Sprintf("%s/v1/chat/completions", strings.TrimRight(baseURL, "/")), nil
	default:
		if info.RelayMode == constant.RelayModeRerank {
			return fmt.Sprintf("%s/v1/rerank", info.ChannelBaseUrl), nil
		} else if info.RelayMode == constant.RelayModeEmbeddings {
			return fmt.Sprintf("%s/v1/embeddings", info.ChannelBaseUrl), nil
		} else if info.RelayMode == constant.RelayModeChatCompletions {
			return fmt.Sprintf("%s/v1/chat/completions", info.ChannelBaseUrl), nil
		} else if info.RelayMode == constant.RelayModeCompletions {
			return fmt.Sprintf("%s/v1/completions", info.ChannelBaseUrl), nil
		} else if info.RelayMode == constant.RelayModeResponses {
			return fmt.Sprintf("%s/v1/responses", info.ChannelBaseUrl), nil
		}
		return fmt.Sprintf("%s/v1/chat/completions", info.ChannelBaseUrl), nil
	}
}

func (a *Adaptor) SetupRequestHeader(c *gin.Context, req *http.Header, info *relaycommon.RelayInfo) error {
	channel.SetupApiRequestHeader(info, c, req)
	req.Set("Authorization", fmt.Sprintf("Bearer %s", info.ApiKey))
	return nil
}

func (a *Adaptor) ConvertOpenAIRequest(c *gin.Context, info *relaycommon.RelayInfo, request *dto.GeneralOpenAIRequest) (any, error) {
	if request == nil {
		return nil, errors.New("request is nil")
	}
	if err := helper.ValidateKimiChatRequest(c, request); err != nil {
		return nil, kitreasoning.AsClientError(err)
	}
	if err := inlineRemoteMedia(c, request); err != nil {
		return nil, kitreasoning.AsClientError(err)
	}
	if info != nil && info.SupportStreamOptions && info.IsStream {
		request.StreamOptions = &dto.StreamOptions{IncludeUsage: true}
	}
	if request.Temperature != nil && isTemperatureOneOnlyModel(getUpstreamModelName(info, request.Model)) && *request.Temperature != 1.0 {
		request.Temperature = common.GetPointer[float64](1.0)
	}
	return request, nil
}

// inlineRemoteMedia replaces http(s) image_url and video_url parts with base64
// data URLs. Moonshot's Chat API accepts media only as data URLs or ms:// file
// IDs and rejects web URLs ("unsupported image url" / "unsupported video url"),
// so the gateway downloads them through the SSRF-protected file service.
func inlineRemoteMedia(c *gin.Context, request *dto.GeneralOpenAIRequest) error {
	for i := range request.Messages {
		message := &request.Messages[i]
		if message.Content == nil || message.IsStringContent() {
			continue
		}
		// Edit the generic JSON form: ParseContent would drop fields such as
		// cache_control and object-form video_url parts, and Content may hold
		// client JSON or converted parts.
		raw, err := common.Marshal(message.Content)
		if err != nil {
			return err
		}
		if !bytes.Contains(raw, []byte("://")) {
			continue
		}
		var parts []any
		if err := common.Unmarshal(raw, &parts); err != nil {
			continue
		}
		inlined := false
		for _, item := range parts {
			part, _ := item.(map[string]any)
			partType, _ := part["type"].(string)
			var mimeFamily string
			switch partType {
			case dto.ContentTypeImageURL:
				mimeFamily = "image/"
			case dto.ContentTypeVideoUrl:
				mimeFamily = "video/"
			default:
				continue
			}
			// The media sits under a key named after the part type, as a URL
			// string or an object with a url field.
			url, _ := part[partType].(string)
			media, _ := part[partType].(map[string]any)
			if media != nil {
				url, _ = media["url"].(string)
			}
			scheme, _, _ := strings.Cut(url, "://")
			if !strings.EqualFold(scheme, "http") && !strings.EqualFold(scheme, "https") {
				continue
			}
			data, mimeType, err := service.GetBase64Data(c, types.NewURLFileSource(url), "inline "+partType+" for Moonshot")
			if err != nil {
				return fmt.Errorf("%s could not be downloaded: %w", partType, err)
			}
			if !strings.HasPrefix(mimeType, mimeFamily) {
				return fmt.Errorf("%s %s returned %s, not %s", partType, url, mimeType, strings.TrimSuffix(mimeFamily, "/"))
			}
			dataURL := "data:" + mimeType + ";base64," + data
			if media != nil {
				media["url"] = dataURL
			} else {
				part[partType] = dataURL
			}
			inlined = true
		}
		if inlined {
			// SetNullContent also clears the parsed copy that still holds the web URL.
			message.SetNullContent()
			message.Content = parts
		}
	}
	return nil
}

func getUpstreamModelName(info *relaycommon.RelayInfo, fallback string) string {
	if info != nil && info.ChannelMeta != nil && info.UpstreamModelName != "" {
		return info.UpstreamModelName
	}
	return fallback
}

func isTemperatureOneOnlyModel(model string) bool {
	return strings.EqualFold(model, "kimi-k2.6")
}

// ConvertOpenAIResponsesRequest converts Responses requests to Chat
// Completions: Kimi's own /v1/responses serves kimi-k3 only, and K3.1 vendors
// commonly expose Chat Completions only. A Responses request relayed without
// conversion (pass-through) still goes to /v1/responses.
func (a *Adaptor) ConvertOpenAIResponsesRequest(c *gin.Context, info *relaycommon.RelayInfo, request dto.OpenAIResponsesRequest) (any, error) {
	historyByToolCall := make(map[string][]*kimiToolHistory)
	if common.GetJsonType(request.Input) == "array" {
		var items []json.RawMessage
		if err := common.Unmarshal(request.Input, &items); err != nil {
			return nil, kitreasoning.AsClientError(err)
		}
		filtered := make([]json.RawMessage, 0, len(items))
		var thinking strings.Builder
		var history *kimiToolHistory
		seen := make(map[string]bool)
		for _, item := range items {
			var historyItem struct {
				Type             string                              `json:"type"`
				Role             string                              `json:"role"`
				CallID           string                              `json:"call_id"`
				Summary          []dto.ResponsesReasoningSummaryPart `json:"summary"`
				EncryptedContent json.RawMessage                     `json:"encrypted_content"`
			}
			if err := common.Unmarshal(item, &historyItem); err != nil {
				return nil, kitreasoning.AsClientError(err)
			}
			if historyItem.Type == "reasoning" {
				// Chat-derived Responses expose the original Kimi reasoning as
				// summary text. Do not turn this item into an empty user turn.
				if len(historyItem.EncryptedContent) > 0 && common.GetJsonType(historyItem.EncryptedContent) != "null" || len(historyItem.Summary) == 0 {
					return nil, kitreasoning.AsClientError(errors.New("Moonshot Chat conversion requires plaintext reasoning summary history"))
				}
				for _, part := range historyItem.Summary {
					if part.Type != "summary_text" {
						return nil, kitreasoning.AsClientError(fmt.Errorf("Moonshot Chat conversion does not support reasoning summary type %q", part.Type))
					}
					thinking.WriteString(part.Text)
				}
				history = nil
				continue
			}
			if historyItem.Type == "function_call" {
				if historyItem.CallID == "" || seen[historyItem.CallID] {
					return nil, kitreasoning.AsClientError(errors.New("Moonshot Chat conversion requires distinct nonempty tool IDs within an assistant turn"))
				}
				seen[historyItem.CallID] = true
				if history == nil {
					history = &kimiToolHistory{reasoning: thinking.String()}
				}
				historyByToolCall[historyItem.CallID] = append(historyByToolCall[historyItem.CallID], history)
			} else {
				history = nil
				seen = make(map[string]bool)
				if historyItem.Type == "function_call_output" || historyItem.Role != "assistant" {
					thinking.Reset()
				}
			}
			filtered = append(filtered, item)
		}
		var err error
		request.Input, err = common.Marshal(filtered)
		if err != nil {
			return nil, err
		}
	}
	result, err := service.ConvertRequest(c, info, types.RelayFormatOpenAI, &request)
	if err != nil {
		return nil, kitreasoning.AsClientError(err)
	}
	if err := types.RejectConversionLoss(types.ConversionLossPolicySafe, result.Diagnostics); err != nil {
		return nil, err
	}
	chatRequest, ok := result.Value.(*dto.GeneralOpenAIRequest)
	if !ok {
		return nil, fmt.Errorf("expected Chat Completions request, got %T", result.Value)
	}
	if err := validateChatConversionTools(chatRequest); err != nil {
		return nil, err
	}
	if err := restoreKimiToolHistory(chatRequest.Messages, historyByToolCall); err != nil {
		return nil, err
	}
	converted, err := a.ConvertOpenAIRequest(c, info, chatRequest)
	if err != nil {
		return nil, err
	}
	a.chatResponse = true
	return converted, nil
}

func restoreKimiToolHistory(messages []dto.Message, historyByToolCall map[string][]*kimiToolHistory) error {
	for i := range messages {
		if messages[i].Role != "assistant" {
			continue
		}
		var history *kimiToolHistory
		for _, toolCall := range messages[i].ParseToolCalls() {
			queue := historyByToolCall[toolCall.ID]
			if len(queue) == 0 || history != nil && history != queue[0] {
				return kitreasoning.AsClientError(errors.New("Moonshot Chat conversion cannot preserve the assistant tool history"))
			}
			history = queue[0]
			historyByToolCall[toolCall.ID] = queue[1:]
		}
		if history != nil {
			if history.reasoning != "" {
				messages[i].ReasoningContent = common.GetPointer(history.reasoning)
			}
			if len(history.content) > 0 {
				messages[i].SetMediaContent(history.content)
			}
		}
	}
	for _, queue := range historyByToolCall {
		if len(queue) > 0 {
			return kitreasoning.AsClientError(errors.New("Moonshot Chat conversion cannot preserve all assistant tool history"))
		}
	}
	return nil
}

// Hosted tools require an upstream executor; Chat conversion must not silently
// accept them as if the Moonshot channel could run them.
func validateChatConversionTools(request *dto.GeneralOpenAIRequest) error {
	if request.WebSearchOptions != nil {
		return kitreasoning.AsClientError(errors.New("Moonshot Chat conversion does not support hosted web search"))
	}
	for _, tool := range request.Tools {
		if tool.Type != "function" {
			return kitreasoning.AsClientError(fmt.Errorf("Moonshot Chat conversion does not support tool type %q", tool.Type))
		}
	}
	return nil
}

func (a *Adaptor) DoRequest(c *gin.Context, info *relaycommon.RelayInfo, requestBody io.Reader) (any, error) {
	return channel.DoApiRequest(a, c, info, requestBody)
}

func (a *Adaptor) ConvertRerankRequest(c *gin.Context, relayMode int, request dto.RerankRequest) (any, error) {
	return request, nil
}

func (a *Adaptor) ConvertEmbeddingRequest(c *gin.Context, info *relaycommon.RelayInfo, request dto.EmbeddingRequest) (any, error) {
	return request, nil
}

func (a *Adaptor) DoResponse(c *gin.Context, resp *http.Response, info *relaycommon.RelayInfo) (usage any, err *types.NewAPIError) {
	if a.chatResponse {
		if info.RelayFormat == types.RelayFormatOpenAIResponses {
			if info.IsStream {
				return openai.OaiChatToResponsesStreamHandler(c, info, resp)
			}
			return openai.OaiChatToResponsesHandler(c, info, resp)
		}
		return a.openaiAdaptor.DoResponse(c, resp, info)
	}
	switch info.RelayFormat {
	case types.RelayFormatClaude:
		adaptor := claude.Adaptor{}
		return adaptor.DoResponse(c, resp, info)
	default:
		adaptor := openai.Adaptor{}
		return adaptor.DoResponse(c, resp, info)
	}
}

func (a *Adaptor) GetModelList() []string {
	return ModelList
}

func (a *Adaptor) GetChannelName() string {
	return ChannelName
}
