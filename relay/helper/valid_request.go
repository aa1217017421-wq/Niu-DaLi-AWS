package helper

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"reflect"
	"slices"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/logger"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/samber/lo"

	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
)

func GetAndValidateRequest(c *gin.Context, format types.RelayFormat) (request dto.Request, err error) {
	relayMode := relayconstant.Path2RelayMode(c.Request.URL.Path)

	switch format {
	case types.RelayFormatOpenAI:
		request, err = GetAndValidateTextRequest(c, relayMode)
	case types.RelayFormatGemini:
		if strings.Contains(c.Request.URL.Path, ":embedContent") {
			request, err = GetAndValidateGeminiEmbeddingRequest(c)
		} else if strings.Contains(c.Request.URL.Path, ":batchEmbedContents") {
			request, err = GetAndValidateGeminiBatchEmbeddingRequest(c)
		} else {
			request, err = GetAndValidateGeminiRequest(c)
		}
	case types.RelayFormatClaude:
		request, err = GetAndValidateClaudeRequest(c)
	case types.RelayFormatOpenAIResponses:
		request, err = GetAndValidateResponsesRequest(c)
	case types.RelayFormatOpenAIResponsesCompaction:
		request, err = GetAndValidateResponsesCompactionRequest(c)
	case types.RelayFormatOpenAIAlphaSearch:
		request, err = GetAndValidateAlphaSearchRequest(c)
	case types.RelayFormatDeepSeekTools:
		request, err = GetAndValidateDeepSeekToolsRequest(c)

	case types.RelayFormatOpenAIImage:
		request, err = GetAndValidOpenAIImageRequest(c, relayMode)
	case types.RelayFormatEmbedding:
		request, err = GetAndValidateEmbeddingRequest(c, relayMode)
	case types.RelayFormatRerank:
		request, err = GetAndValidateRerankRequest(c)
	case types.RelayFormatOpenAIAudio:
		request, err = GetAndValidAudioRequest(c, relayMode)
	case types.RelayFormatOpenAIRealtime:
		request = &dto.BaseRequest{}
	default:
		return nil, fmt.Errorf("unsupported relay format: %s", format)
	}
	return request, err
}

func GetAndValidAudioRequest(c *gin.Context, relayMode int) (*dto.AudioRequest, error) {
	audioRequest := &dto.AudioRequest{}
	err := common.UnmarshalBodyReusableNoCopy(c, audioRequest)
	if err != nil {
		return nil, err
	}
	switch relayMode {
	case relayconstant.RelayModeAudioSpeech:
		if audioRequest.Model == "" {
			return nil, errors.New("model is required")
		}
	default:
		if audioRequest.Model == "" {
			return nil, errors.New("model is required")
		}
		if audioRequest.ResponseFormat == "" {
			audioRequest.ResponseFormat = "json"
		}
	}
	return audioRequest, nil
}

func GetAndValidateRerankRequest(c *gin.Context) (*dto.RerankRequest, error) {
	var rerankRequest *dto.RerankRequest
	err := common.UnmarshalBodyReusableNoCopy(c, &rerankRequest)
	if err != nil {
		logger.LogError(c, common.LogText("getAndValidateTextRequest failed: %s", err.Error()))
		return nil, types.NewError(err, types.ErrorCodeInvalidRequest, types.ErrOptionWithSkipRetry())
	}

	if rerankRequest.Query == "" {
		return nil, types.NewError(fmt.Errorf("query is empty"), types.ErrorCodeInvalidRequest, types.ErrOptionWithSkipRetry())
	}
	if len(rerankRequest.Documents) == 0 {
		return nil, types.NewError(fmt.Errorf("documents is empty"), types.ErrorCodeInvalidRequest, types.ErrOptionWithSkipRetry())
	}
	return rerankRequest, nil
}

func GetAndValidateEmbeddingRequest(c *gin.Context, relayMode int) (*dto.EmbeddingRequest, error) {
	var embeddingRequest *dto.EmbeddingRequest
	err := common.UnmarshalBodyReusableNoCopy(c, &embeddingRequest)
	if err != nil {
		logger.LogError(c, common.LogText("getAndValidateTextRequest failed: %s", err.Error()))
		return nil, types.NewError(err, types.ErrorCodeInvalidRequest, types.ErrOptionWithSkipRetry())
	}

	if embeddingRequest.Input == nil {
		return nil, fmt.Errorf("input is empty")
	}
	if relayMode == relayconstant.RelayModeModerations && embeddingRequest.Model == "" {
		embeddingRequest.Model = "omni-moderation-latest"
	}
	if relayMode == relayconstant.RelayModeEmbeddings && embeddingRequest.Model == "" {
		embeddingRequest.Model = c.Param("model")
	}
	return embeddingRequest, nil
}

// maxTokensLimit bounds user-supplied max token fields. These values feed
// pre-consume quota math (preConsumedTokens * ratio); an unbounded value can
// overflow the conversion and corrupt billing.
const maxTokensLimit = math.MaxInt32 / 2

// ExceedsMaxTokensLimit checks token limits before they reach billing arithmetic.
func ExceedsMaxTokensLimit(values ...*uint) bool {
	for _, v := range values {
		if lo.FromPtrOr(v, uint(0)) > maxTokensLimit {
			return true
		}
	}
	return false
}

func GetAndValidateResponsesRequest(c *gin.Context) (*dto.OpenAIResponsesRequest, error) {
	request := &dto.OpenAIResponsesRequest{}
	err := common.UnmarshalBodyReusableNoCopy(c, request)
	if err != nil {
		return nil, err
	}
	if request.Model == "" {
		return nil, errors.New("model is required")
	}
	if request.Input == nil {
		return nil, errors.New("input is required")
	}
	if ExceedsMaxTokensLimit(request.MaxOutputTokens) {
		return nil, errors.New("max_output_tokens is invalid")
	}
	if err := validateSafetyIdentifier(c, request.SafetyIdentifier); err != nil {
		return nil, err
	}
	if request.Reasoning != nil {
		if err := validateKimiReasoningEffort(c, request.Model, "reasoning.effort", request.Reasoning.Effort); err != nil {
			return nil, err
		}
	}
	return request, nil
}

func GetAndValidateAlphaSearchRequest(c *gin.Context) (*dto.AlphaSearchRequest, error) {
	request := &dto.AlphaSearchRequest{}
	if err := common.UnmarshalBodyReusableNoCopy(c, request); err != nil {
		return nil, err
	}
	if request.Model == "" {
		return nil, errors.New("model is required")
	}
	storage, err := common.GetBodyStorage(c)
	if err != nil {
		return nil, err
	}
	rawBody, err := storage.Bytes()
	if err != nil {
		return nil, err
	}
	request.RawBody = rawBody
	return request, nil
}

// GetAndValidateDeepSeekToolsRequest keeps the raw body for forwarding. The
// upstream validates query/url itself, and no field changes the per-call price.
func GetAndValidateDeepSeekToolsRequest(c *gin.Context) (*dto.DeepSeekToolsRequest, error) {
	request := &dto.DeepSeekToolsRequest{}
	if err := common.UnmarshalBodyReusableNoCopy(c, request); err != nil {
		return nil, err
	}
	storage, err := common.GetBodyStorage(c)
	if err != nil {
		return nil, err
	}
	rawBody, err := storage.Bytes()
	if err != nil {
		return nil, err
	}
	if len(rawBody) == 0 {
		return nil, errors.New("request body is empty")
	}
	request.RawBody = rawBody
	return request, nil
}

func GetAndValidateResponsesCompactionRequest(c *gin.Context) (*dto.OpenAIResponsesCompactionRequest, error) {
	request := &dto.OpenAIResponsesCompactionRequest{}
	if err := common.UnmarshalBodyReusableNoCopy(c, request); err != nil {
		return nil, err
	}
	if request.Model == "" {
		return nil, errors.New("model is required")
	}
	return request, nil
}

func GetAndValidOpenAIImageRequest(c *gin.Context, relayMode int) (*dto.ImageRequest, error) {
	imageRequest := &dto.ImageRequest{}

	switch relayMode {
	case relayconstant.RelayModeImagesEdits:
		if strings.Contains(c.Request.Header.Get("Content-Type"), "multipart/form-data") {
			form, err := common.ParseMultipartFormReusable(c)
			if err != nil {
				return nil, fmt.Errorf("failed to parse image edit form request: %w", err)
			}
			formData := url.Values(form.Value)
			c.Request.MultipartForm = form
			c.Request.PostForm = formData
			imageRequest.Prompt = formData.Get("prompt")
			imageRequest.Model = formData.Get("model")
			if nValue := strings.TrimSpace(formData.Get("n")); nValue != "" {
				n, err := strconv.Atoi(nValue)
				if err != nil || n < 0 || n > dto.MaxImageN {
					return nil, fmt.Errorf("n must be an integer between 1 and %d", dto.MaxImageN)
				}
				imageRequest.N = common.GetPointer(uint(n))
			}
			imageRequest.Quality = formData.Get("quality")
			imageRequest.Size = formData.Get("size")
			if parameters := formData.Get("parameters"); parameters != "" {
				imageRequest.Extra = map[string]json.RawMessage{"parameters": json.RawMessage(parameters)}
			}
			if streamValue := strings.TrimSpace(formData.Get("stream")); streamValue != "" {
				stream, err := strconv.ParseBool(streamValue)
				if err != nil {
					return nil, fmt.Errorf("invalid stream value: %w", err)
				}
				imageRequest.Stream = common.GetPointer(stream)
			}
			if imageValue := formData.Get("image"); imageValue != "" {
				imageRequest.Image, _ = common.Marshal(imageValue)
			}

			if imageRequest.Model == "gpt-image-1" {
				if imageRequest.Quality == "" {
					imageRequest.Quality = "standard"
				}
			}
			if imageRequest.N == nil || *imageRequest.N == 0 {
				imageRequest.N = common.GetPointer(uint(1))
			}

			hasWatermark := formData.Has("watermark")
			if hasWatermark {
				watermark := formData.Get("watermark") == "true"
				imageRequest.Watermark = &watermark
			}
			break
		}
		fallthrough
	default:
		err := common.UnmarshalBodyReusableNoCopy(c, imageRequest)
		if err != nil {
			return nil, err
		}

		if imageRequest.Model == "" {
			return nil, errors.New("model is required")
		}

		if strings.Contains(imageRequest.Size, "×") {
			return nil, errors.New("size an unexpected error occurred in the parameter, please use 'x' instead of the multiplication sign '×'")
		}

		if imageRequest.N != nil && *imageRequest.N > dto.MaxImageN {
			return nil, fmt.Errorf("n must be an integer between 1 and %d", dto.MaxImageN)
		}

		if err := imageRequest.NormalizeLegacyDalleImageRequest(); err != nil {
			return nil, err
		}
		if imageRequest.Model == "gpt-image-1" {
			if imageRequest.Quality == "" {
				imageRequest.Quality = "auto"
			}
		}

		//if imageRequest.Prompt == "" {
		//	return nil, errors.New("prompt is required")
		//}

		if imageRequest.N == nil || *imageRequest.N == 0 {
			imageRequest.N = common.GetPointer(uint(1))
		}
	}

	// Provider parameters can override the top-level count. Validate before
	// pricing so malformed multipliers return a client error, not a pricing
	// failure after reservation has started.
	if raw, exists := imageRequest.Extra["parameters"]; exists {
		parameters := &dto.ImageBillingParameters{}
		if err := common.Unmarshal(raw, parameters); err != nil {
			return nil, fmt.Errorf("invalid image parameters: %w", err)
		}
		imageRequest.BillingParameters = parameters
	}
	if _, err := imageRequest.ImageCount(false); err != nil {
		return nil, err
	}
	return imageRequest, nil
}

// claudeMessageRoles are the roles the Messages API accepts on an input
// message. Anthropic documents "user" and "assistant" for the conversation and
// keeps "system" in the schema, so it is accepted here as well; only values no
// Claude model accepts are rejected.
var claudeMessageRoles = map[string]bool{"user": true, "assistant": true, "system": true}

// validateClaudeRequest enforces the Messages API contract for native
// /v1/messages traffic.
//
// A compatibility gateway must not repair a request it cannot serve faithfully.
// When a parameter is invalid, the caller needs the same failure it would get
// from Anthropic, otherwise it ships code that only works through this gateway.
// This is deliberately limited to the native Claude format: requests converted
// from another protocol are rendered from that protocol's own fields, where a
// missing or differently-shaped value is expected rather than an error.
//
// Deliberately NOT enforced:
//   - max_tokens == 0. Anthropic defines 0 as "populate the prompt cache", and
//     relay/channel/claude/adaptor.go maps both 0 and a missing max_tokens to
//     the per-model default. See
//     TestConvertClaudeRequestTreatsZeroMaxTokensAsUnset.
//   - Sampling controls a model no longer accepts (temperature / top_p / top_k
//     on claude-opus-5-5 and siblings). The converter clears them and records a
//     diagnostic, so only out-of-range values are rejected here.
//   - Unknown JSON fields. Vendor extensions (chat_template_kwargs,
//     context_management, mcp_servers, output_config, ...) are forwarded
//     verbatim.
func validateClaudeRequest(request *dto.ClaudeRequest) error {
	for i, message := range request.Messages {
		if !claudeMessageRoles[message.Role] {
			return fmt.Errorf("messages.%d.role: %q is not a valid role; expected \"user\", \"assistant\" or \"system\"", i, message.Role)
		}
	}

	// Sampling controls are range-checked but not rejected for models that no
	// longer accept them: the converter clears an unsupported control and
	// records a diagnostic instead (see ClaudeRender.ClearSampling), which is
	// what the cross-protocol paths already do. Rejecting here would make one
	// model answer 400 through native /v1/messages while the same request
	// succeeds through /v1/chat/completions. Values outside the documented
	// ranges are invalid for every model and stay errors.
	if request.Temperature != nil && (*request.Temperature < 0 || *request.Temperature > 1) {
		return fmt.Errorf("temperature: %v is out of range; expected 0.0 to 1.0", *request.Temperature)
	}
	if request.TopP != nil && (*request.TopP <= 0 || *request.TopP > 1) {
		return fmt.Errorf("top_p: %v is out of range; expected greater than 0.0 and at most 1.0", *request.TopP)
	}
	if request.TopK != nil && *request.TopK < 0 {
		return fmt.Errorf("top_k: %d is out of range; expected 0 or greater", *request.TopK)
	}
	return nil
}

func GetAndValidateClaudeRequest(c *gin.Context) (textRequest *dto.ClaudeRequest, err error) {
	textRequest = &dto.ClaudeRequest{}
	err = common.UnmarshalBodyReusableNoCopy(c, textRequest)
	if err != nil {
		return nil, err
	}
	if textRequest.Messages == nil || len(textRequest.Messages) == 0 {
		return nil, errors.New("field messages is required")
	}
	if textRequest.Model == "" {
		return nil, errors.New("field model is required")
	}
	if ExceedsMaxTokensLimit(textRequest.MaxTokens, textRequest.MaxTokensToSample) {
		return nil, errors.New("max_tokens is invalid")
	}
	if !dto.IsKimiK31Model(textRequest.Model) {
		textRequest.TTL = nil
	} else if textRequest.TTL != nil && *textRequest.TTL != "5m" && *textRequest.TTL != "1h" {
		return nil, requestFieldError(c, "ttl", "ttl must be 5m or 1h")
	}
	if err = validateClaudeRequest(textRequest); err != nil {
		return nil, err
	}

	//if textRequest.Stream {
	//	relayInfo.IsStream = true
	//}

	return textRequest, nil
}

func GetAndValidateTextRequest(c *gin.Context, relayMode int) (*dto.GeneralOpenAIRequest, error) {
	textRequest := &dto.GeneralOpenAIRequest{}
	err := common.UnmarshalBodyReusableNoCopy(c, textRequest)
	if err != nil {
		return nil, err
	}

	if relayMode == relayconstant.RelayModeModerations && textRequest.Model == "" {
		textRequest.Model = "text-moderation-latest"
	}
	if relayMode == relayconstant.RelayModeEmbeddings && textRequest.Model == "" {
		textRequest.Model = c.Param("model")
	}

	if ExceedsMaxTokensLimit(textRequest.MaxTokens, textRequest.MaxCompletionTokens) {
		return nil, errors.New("max_tokens is invalid")
	}
	if ExceedsMaxTokensLimit(textRequest.MinTokens) {
		return nil, errors.New("min_tokens is invalid")
	}
	if textRequest.Model == "" {
		return nil, errors.New("model is required")
	}
	if err := validateSafetyIdentifier(c, textRequest.SafetyIdentifier); err != nil {
		return nil, err
	}
	if textRequest.WebSearchOptions != nil {
		if textRequest.WebSearchOptions.SearchContextSize != "" {
			validSizes := map[string]bool{
				"high":   true,
				"medium": true,
				"low":    true,
			}
			if !validSizes[textRequest.WebSearchOptions.SearchContextSize] {
				return nil, errors.New("invalid search_context_size, must be one of: high, medium, low")
			}
		} else {
			textRequest.WebSearchOptions.SearchContextSize = "medium"
		}
	}
	switch relayMode {
	case relayconstant.RelayModeCompletions:
		if textRequest.Prompt == "" {
			return nil, errors.New("field prompt is required")
		}
	case relayconstant.RelayModeChatCompletions:
		// For FIM (Fill-in-the-middle) requests with prefix/suffix, messages is optional
		// It will be filled by provider-specific adaptors if needed (e.g., SiliconFlow)。Or it is allowed by model vendor(s) (e.g., DeepSeek)
		if len(textRequest.Messages) == 0 && textRequest.Prefix == nil && textRequest.Suffix == nil {
			return nil, errors.New("field messages is required")
		}
		if err := ValidateKimiChatRequest(c, textRequest); err != nil {
			return nil, err
		}
	case relayconstant.RelayModeEmbeddings:
	case relayconstant.RelayModeModerations:
		if textRequest.Input == nil || textRequest.Input == "" {
			return nil, errors.New("field input is required")
		}
	case relayconstant.RelayModeEdits:
		if textRequest.Instruction == "" {
			return nil, errors.New("field instruction is required")
		}
	}
	return textRequest, nil
}

// ValidateKimiChatRequest applies K3.1's model-specific contract both before
// channel selection and after model mapping or protocol conversion. It also
// rewrites the OpenAI-style reasoning_effort "none" into Kimi's native
// thinking switch and drops tools that can never be called, which is what
// re-encoded requests send upstream. Pass-through channels forward the
// client body unchanged.
func ValidateKimiChatRequest(c *gin.Context, request *dto.GeneralOpenAIRequest) error {
	if !dto.IsKimiK31Model(request.Model) {
		return nil
	}
	if err := validateKimiReasoningEffort(c, request.Model, "reasoning_effort", request.ReasoningEffort); err != nil {
		return err
	}
	thinking := gjson.GetBytes(request.THINKING, "type").String()
	if request.ReasoningEffort == "none" {
		if thinking != "" && thinking != "disabled" {
			return requestFieldError(c, "reasoning_effort", "reasoning_effort none conflicts with thinking type "+thinking)
		}
		if thinking == "" {
			request.THINKING = []byte(`{"type":"disabled"}`)
			thinking = "disabled"
		}
		request.ReasoningEffort = ""
	}
	thinkingDisabled := thinking == "disabled"
	if strings.EqualFold(request.Model, "kimi-k3.1-pro-highspeed") {
		temperature := 1.0
		if thinkingDisabled {
			temperature = 0.6
		}
		if request.Temperature != nil && *request.Temperature != temperature {
			return requestFieldError(c, "temperature", fmt.Sprintf("temperature must be %g in this thinking mode", temperature))
		}
		if request.TopP != nil && *request.TopP != 0.95 {
			return requestFieldError(c, "top_p", "top_p must be 0.95")
		}
	}

	if mode := gjson.GetBytes(request.PromptCacheOptions, "mode"); mode.Exists() && mode.String() != "implicit" {
		return requestFieldError(c, "prompt_cache_options.mode", "prompt_cache_options.mode must be implicit")
	}
	if ttl := gjson.GetBytes(request.PromptCacheOptions, "ttl"); ttl.Exists() && ttl.String() != "5m" && ttl.String() != "1h" {
		return requestFieldError(c, "prompt_cache_options.ttl", "prompt_cache_options.ttl must be 5m or 1h")
	}
	// Kimi enables thinking by default, including when its controls are omitted.
	if tool, ok := request.ToolChoice.(map[string]any); ok && tool["type"] == "function" && !thinkingDisabled {
		return requestFieldError(c, "tool_choice", "tool_choice cannot name a function when thinking is enabled")
	}
	if err := dropUncallableKimiTools(c, request); err != nil {
		return err
	}
	for i := range request.Messages {
		message := &request.Messages[i]
		if message.Role == "developer" {
			field := fmt.Sprintf("messages[%d].role", i)
			return requestFieldError(c, field, "the developer role is unsupported; use system instead")
		}
		if message.IsStringContent() {
			continue
		}
		for _, content := range message.ParseContent() {
			if content.Type != dto.ContentTypeImageURL {
				continue
			}
			image := content.GetImageMedia()
			if image == nil || !(strings.HasPrefix(image.Url, "data:") || strings.HasPrefix(image.Url, "http://") || strings.HasPrefix(image.Url, "https://")) {
				field := fmt.Sprintf("messages[%d].content", i)
				return requestFieldError(c, field, "image_url must be an HTTP(S) URL or a data URL")
			}
		}
	}
	return nil
}

// dropUncallableKimiTools removes function tools that can never be called
// because a required argument must take a value from an empty enum, and
// removes optional properties whose enum is empty. Moonshot rejects any tool
// schema containing `enum: []`, while the model could never produce valid
// arguments for it anyway. Forcing a call to a dropped tool is an error.
func dropUncallableKimiTools(c *gin.Context, request *dto.GeneralOpenAIRequest) error {
	if len(request.Tools) == 0 {
		return nil
	}
	var dropped []string
	callable := make([]dto.ToolCallRequest, 0, len(request.Tools))
	for _, tool := range request.Tools {
		var schema, original map[string]any
		if tool.Type != "function" || common.Unmarshal(tool.Function.Parameters, &schema) != nil || schema == nil {
			callable = append(callable, tool)
			continue
		}
		_ = common.Unmarshal(tool.Function.Parameters, &original)
		if !kimiSchemaSatisfiable(schema) {
			dropped = append(dropped, tool.Function.Name)
			continue
		}
		// Re-encode only when optional empty-enum properties were removed, so
		// untouched schemas keep the client's property order.
		if !reflect.DeepEqual(schema, original) {
			encoded, err := common.Marshal(schema)
			if err != nil {
				return requestFieldError(c, "tools", "tool "+tool.Function.Name+" parameters could not be encoded")
			}
			tool.Function.Parameters = encoded
		}
		callable = append(callable, tool)
	}
	if len(dropped) == 0 {
		// Keep any schema rewritten above even when no tool was dropped.
		request.Tools = callable
		return nil
	}
	reason := " requires a value from an empty enum, so it can never be called"
	if choice, ok := request.ToolChoice.(map[string]any); ok {
		function, _ := choice["function"].(map[string]any)
		name, _ := function["name"].(string)
		if slices.Contains(dropped, name) {
			return requestFieldError(c, "tool_choice", "tool_choice names function "+name+", which"+reason)
		}
	}
	request.Tools = callable
	if len(callable) > 0 {
		return nil
	}
	if request.ToolChoice == "required" {
		return requestFieldError(c, "tool_choice", "tool_choice is required, but every tool"+reason)
	}
	request.Tools = nil
	request.ToolChoice = nil
	return nil
}

// kimiSchemaSatisfiable reports whether some value can satisfy an object
// property schema, deleting optional properties that no value can satisfy.
// Only empty enums reached through properties are recognized.
func kimiSchemaSatisfiable(schema map[string]any) bool {
	if enum, ok := schema["enum"].([]any); ok && len(enum) == 0 {
		return false
	}
	properties, _ := schema["properties"].(map[string]any)
	required, _ := schema["required"].([]any)
	for name, property := range properties {
		propertySchema, ok := property.(map[string]any)
		if !ok || kimiSchemaSatisfiable(propertySchema) {
			continue
		}
		if slices.Contains(required, any(name)) {
			return false
		}
		delete(properties, name)
	}
	return true
}

func validateSafetyIdentifier(c *gin.Context, identifier json.RawMessage) error {
	if len(identifier) == 0 {
		return nil
	}
	switch common.GetJsonType(identifier) {
	case "string", "null":
		return nil
	default:
		return requestFieldError(c, "safety_identifier", "safety_identifier must be a string or null")
	}
}

func validateKimiReasoningEffort(c *gin.Context, model, field, effort string) error {
	if !dto.IsKimiK31Model(model) {
		return nil
	}
	// "none" is the OpenAI-compatible way to turn thinking off.
	switch effort {
	case "", "none", "low", "high", "max":
		return nil
	default:
		return requestFieldError(c, field, field+" must be one of: none, low, high, max")
	}
}

func requestFieldError(c *gin.Context, field, message string) error {
	common.SetContextKey(c, constant.ContextKeyPublicRequestValidationError, true)
	return types.WithOpenAIError(types.OpenAIError{
		Message: message,
		Type:    "invalid_request_error",
		Param:   field,
		Code:    string(types.ErrorCodeInvalidRequest),
	}, http.StatusBadRequest, types.ErrOptionWithSkipRetry())
}

func GetAndValidateGeminiRequest(c *gin.Context) (*dto.GeminiChatRequest, error) {
	request := &dto.GeminiChatRequest{}
	err := common.UnmarshalBodyReusableNoCopy(c, request)
	if err != nil {
		return nil, err
	}
	if len(request.Contents) == 0 && len(request.Requests) == 0 {
		return nil, errors.New("contents is required")
	}
	if ExceedsMaxTokensLimit(request.GenerationConfig.MaxOutputTokens) {
		return nil, errors.New("maxOutputTokens is invalid")
	}

	//if c.Query("alt") == "sse" {
	//	relayInfo.IsStream = true
	//}

	return request, nil
}

func GetAndValidateGeminiEmbeddingRequest(c *gin.Context) (*dto.GeminiEmbeddingRequest, error) {
	request := &dto.GeminiEmbeddingRequest{}
	err := common.UnmarshalBodyReusableNoCopy(c, request)
	if err != nil {
		return nil, err
	}
	return request, nil
}

func GetAndValidateGeminiBatchEmbeddingRequest(c *gin.Context) (*dto.GeminiBatchEmbeddingRequest, error) {
	request := &dto.GeminiBatchEmbeddingRequest{}
	err := common.UnmarshalBodyReusableNoCopy(c, request)
	if err != nil {
		return nil, err
	}
	return request, nil
}
