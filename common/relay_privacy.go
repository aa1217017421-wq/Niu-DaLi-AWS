package common

import (
	"bytes"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/constant"
	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

var (
	upstreamURLPattern = regexp.MustCompile(`(?i)\b(?:https?|wss?)://[^\s"'<>]+`)
	upstreamIPPattern  = regexp.MustCompile(`\b(?:\d{1,3}\.){3}\d{1,3}(?::\d{1,5})?\b`)
	// Only hostnames ending in a common top-level domain count, so dotted
	// parameter paths such as messages.content stay readable.
	upstreamHostPattern = regexp.MustCompile(`(?i)\b(?:[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?\.)+(?:com|cn|net|org|io|ai|dev|app|cloud|co|me|info|top|xyz|tech|site|vip|cc|tv|hk|tw|jp|sg|us|uk|de|ru|online|shop|ink|work|pro|ltd|link|run|so|sh|im|fun|asia|biz)(?::\d{1,5})?\b`)

	// Codes and phrases of errors about the gateway's own account with an
	// upstream: its balance, arrears, prepayment and API key.
	upstreamAccountCodes   = []string{"insufficient_quota", "insufficient_user_quota", "pre_consume_token_quota_failed", "insufficient_balance", "billing_hard_limit_reached", "billing_not_active", "payment_required", "exceeded_current_quota_error", "token_unavailable", "invalid_api_key"}
	upstreamAccountPhrases = []string{"额度不足", "余额不足", "预扣费", "欠费", "剩余额度", "账户余额", "请充值", "令牌额度", "无效的令牌", "insufficient balance", "insufficient quota", "insufficient_quota", "not enough quota", "quota to pre-consume", "exceeded your current quota", "quota exhausted", "credit balance", "account balance", "arrears", "payment required", "invalid api key", "incorrect api key", "token is invalid"}
)

// UpstreamErrorPrivacy decides what of an upstream error a client may see under
// error pass-through. The upstream's addresses and the state of the gateway's
// account with the upstream (balance, arrears, API key) stay private;
// everything else, including the client's own parameters, is returned as the
// upstream wrote it.
type UpstreamErrorPrivacy struct {
	RequestID string
	// Upstream reports that a channel was selected, so the error can come
	// from an upstream. Errors raised before routing are the gateway's own.
	Upstream bool
	// CredentialsRejected marks an upstream 401: the client's key never
	// reaches the upstream, so the rejected key is the gateway's.
	CredentialsRejected bool
	// Hosts are upstream hosts, masked wherever they appear.
	Hosts []string
	// RequestBody returns what the client sent. An address found there is the
	// client's own and stays readable. It is called only when an error contains
	// an address.
	RequestBody func() []byte
	// OwnQuota marks a gateway error about the client's own quota, which reads
	// like an upstream balance error but belongs to the client.
	OwnQuota bool

	body       []byte
	bodyLoaded bool
}

// NewUpstreamErrorPrivacy describes the upstream of the request in c: its
// channel host, the client's request body and whether the error at hand is the
// client's own quota error.
func NewUpstreamErrorPrivacy(c *gin.Context) *UpstreamErrorPrivacy {
	privacy := &UpstreamErrorPrivacy{
		RequestID: c.GetString(RequestIdKey),
		Upstream:  GetContextKeyInt(c, constant.ContextKeyChannelId) > 0,
		OwnQuota:  GetContextKeyBool(c, constant.ContextKeyRelayErrorOwnQuota),
		RequestBody: func() []byte {
			storage, err := GetBodyStorage(c)
			if err != nil {
				return nil
			}
			body, err := storage.Bytes()
			if err != nil {
				return nil
			}
			return body
		},
	}
	if baseURL, err := url.Parse(GetContextKeyString(c, constant.ContextKeyChannelBaseUrl)); err == nil && baseURL.Hostname() != "" {
		privacy.Hosts = []string{baseURL.Hostname()}
	}
	return privacy
}

// IsUpstreamAccountError reports whether an upstream error is about the
// account the gateway holds with that upstream: its balance, arrears, a failed
// prepayment or its API key.
func IsUpstreamAccountError(code, message string) bool {
	code = strings.ToLower(code)
	for _, candidate := range upstreamAccountCodes {
		if code == candidate {
			return true
		}
	}
	message = strings.ToLower(message)
	for _, phrase := range upstreamAccountPhrases {
		if strings.Contains(message, phrase) {
			return true
		}
	}
	return false
}

// Message returns the client copy of an upstream error message. hidden reports
// that the message described the upstream account and was replaced by the
// privacy template.
func (p *UpstreamErrorPrivacy) Message(code, message string) (public string, hidden bool) {
	if p.Upstream && !p.OwnQuota && (p.CredentialsRejected || IsUpstreamAccountError(code, message)) {
		return PublicRelayFailureMessage(p.RequestID), true
	}
	return p.MaskAddresses(message), false
}

// MaskAddresses masks the upstream's hosts and every URL, IP address or
// hostname in message that the client did not send itself.
func (p *UpstreamErrorPrivacy) MaskAddresses(message string) string {
	for _, host := range p.Hosts {
		if host != "" {
			message = strings.ReplaceAll(message, host, "***")
		}
	}
	for _, pattern := range []*regexp.Regexp{upstreamURLPattern, upstreamIPPattern, upstreamHostPattern} {
		message = pattern.ReplaceAllStringFunc(message, func(address string) string {
			if p.sentByClient(address) {
				return address
			}
			if scheme, _, ok := strings.Cut(address, "://"); ok {
				return scheme + "://***"
			}
			return "***"
		})
	}
	return message
}

func (p *UpstreamErrorPrivacy) sentByClient(address string) bool {
	if !p.bodyLoaded {
		p.bodyLoaded = true
		if p.RequestBody != nil {
			p.body = p.RequestBody()
		}
	}
	// JSON encoders may escape the slashes of a URL the client sent.
	return len(p.body) > 0 && (bytes.Contains(p.body, []byte(address)) || bytes.Contains(p.body, []byte(strings.ReplaceAll(address, "/", `\/`))))
}

// filterJSON applies Message to the error envelopes of an upstream JSON
// document: an "error" object or string, and the flat "message" of Responses
// error events. A hidden account error loses its upstream code and details.
func (p *UpstreamErrorPrivacy) filterJSON(data []byte) ([]byte, bool) {
	hiddenAny := false
	for _, prefix := range []string{"", "response."} {
		upstreamError := gjson.GetBytes(data, prefix+"error")
		path, code := prefix+"error.message", upstreamError.Get("code").String()
		switch {
		case upstreamError.Type == gjson.String:
			path, code = prefix+"error", ""
		case upstreamError.IsObject():
		case strings.Contains(gjson.GetBytes(data, prefix+"type").String(), "error"):
			path, code = prefix+"message", gjson.GetBytes(data, prefix+"code").String()
		default:
			continue
		}
		message := gjson.GetBytes(data, path)
		if message.Type != gjson.String {
			continue
		}
		public, hidden := p.Message(code, message.String())
		if public == message.String() {
			continue
		}
		if clean, err := sjson.SetBytes(data, path, public); err == nil {
			data = clean
		}
		if !hidden {
			continue
		}
		hiddenAny = true
		if upstreamError.IsObject() {
			publicError := map[string]any{"type": "api_error", "code": "upstream_error", "message": public}
			if errorJSON, err := Marshal(publicError); err == nil {
				if clean, err := sjson.SetRawBytes(data, prefix+"error", errorJSON); err == nil {
					data = clean
				}
			}
		} else if path == prefix+"message" {
			if clean, err := sjson.SetBytes(data, prefix+"code", "upstream_error"); err == nil {
				data = clean
			}
		}
	}
	return data, hiddenAny
}

// PassthroughErrorText is the client copy of a non-JSON upstream error body.
func (p *UpstreamErrorPrivacy) PassthroughErrorText(body []byte) ([]byte, bool) {
	public, hidden := p.Message("", string(body))
	return []byte(public), hidden
}

// RelayErrorPassthroughHeader overrides RelayErrorPassthrough for one request.
// "true" forwards upstream errors verbatim, "false" restores the privacy
// template. Unset or unparsable values fall back to the global setting.
const RelayErrorPassthroughHeader = "X-Error-Passthrough"

// RelayErrorPassthroughNoHeader is the inverted spelling of the same switch:
// operators ask for it as "X-Error-No", where true means "do not hand the
// upstream error back". Its default (absent/false) therefore matches the
// pass-through default. Unlike the header above, this one is negative, so the
// parsed value is inverted before use.
const RelayErrorPassthroughNoHeader = "X-Error-No"

// RelayErrorPassthroughFor resolves the effective error pass-through mode for a
// request. getHeader is called with the two header names above; passing nil
// reads the global setting only.
func RelayErrorPassthroughFor(getHeader func(string) string) bool {
	if getHeader != nil {
		if value, ok := parseOptionalBool(getHeader(RelayErrorPassthroughHeader)); ok {
			return value
		}
		if value, ok := parseOptionalBool(getHeader(RelayErrorPassthroughNoHeader)); ok {
			return !value
		}
	}
	return RelayErrorPassthrough
}

// parseOptionalBool reports a recognised boolean and whether the value carried
// one. An unknown value is ignored rather than treated as false, so a typo
// cannot silently turn error redaction back on.
func parseOptionalBool(value string) (bool, bool) {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "1", "t", "true", "yes", "on":
		return true, true
	case "0", "f", "false", "no", "off":
		return false, true
	}
	return false, false
}

// PublicRelayFailureMessage keeps upstream diagnostics out of client responses.
func PublicRelayFailureMessage(requestID string) string {
	return MessageWithRequestId("The model request failed. Contact support with the request ID.", requestID)
}

// PublicRelayJSON removes routing/accounting provenance from a client copy.
// Only protocol envelopes are inspected: generated text, tool arguments, image
// data and user metadata must never be traversed or rewritten. Callers retain
// the original upstream bytes for usage accounting and server-side diagnostics.
//
// When redactErrors is set, upstream failure text is replaced as well; when it
// is clear only gateway provenance is removed. See PassthroughRelayJSON for the
// pass-through contract.
func PublicRelayJSON(data []byte, requestID string, redactErrors bool) []byte {
	return publicRelayJSON(data, requestID, redactErrors, redactErrors)
}

// PassthroughRelayJSON is PublicRelayJSON for relay error pass-through. It
// strips gateway provenance (channel names, upstream URLs, cost fields) and
// keeps upstream error codes and messages, so a client can act on the
// upstream's own diagnosis. privacy, when set, masks upstream addresses in the
// messages and hides upstream balance errors; hidden reports the latter.
func PassthroughRelayJSON(data []byte, privacy *UpstreamErrorPrivacy) (public []byte, hidden bool) {
	data = publicRelayJSON(data, "", false, false)
	if privacy == nil || !gjson.ValidBytes(data) {
		return data, false
	}
	return privacy.filterJSON(data)
}

func publicRelayJSON(data []byte, requestID string, redactErrors, redactFailureFields bool) []byte {
	if !gjson.ValidBytes(data) {
		return data
	}
	if gjson.ParseBytes(data).IsArray() {
		items := gjson.ParseBytes(data).Array()
		public := make([]RawMessage, len(items))
		for i, item := range items {
			public[i] = publicRelayJSON([]byte(item.Raw), requestID, redactErrors, redactFailureFields)
		}
		if clean, err := Marshal(public); err == nil {
			return clean
		}
		return data
	}
	prefixes := []string{"", "response.", "message."}
	if gjson.GetBytes(data, "data.task_id").Exists() {
		prefixes = append(prefixes, "data.")
	}
	for _, prefix := range prefixes {
		for _, key := range []string{"system_fingerprint", "usage_source", "usage_semantic", "upstream", "upstream_url", "upstream_request_id", "trace_id", "request_id", "provider_metadata", "provider", "provider_name", "channel_id", "channel_name", "usage.usage_source", "usage.usage_semantic", "usage.billing_usage", "usage.cost", "usage.cost_details", "usageMetadata.usage_source", "usageMetadata.usage_semantic", "usageMetadata.provider"} {
			path := prefix + key
			if !gjson.GetBytes(data, path).Exists() {
				continue
			}
			if clean, err := sjson.DeleteBytes(data, path); err == nil {
				data = clean
			}
		}
	}
	if redactFailureFields {
		for _, prefix := range prefixes {
			for _, field := range []string{"fail_reason", "failReason", "failure_reason", "error_message"} {
				value := gjson.GetBytes(data, prefix+field)
				if !value.Exists() || value.Type == gjson.Null || value.Raw == `""` {
					continue
				}
				if clean, err := sjson.SetBytes(data, prefix+field, PublicRelayFailureMessage(requestID)); err == nil {
					data = clean
				}
			}
		}
	}

	if !redactErrors {
		return data
	}
	// Upstream failures can contain URLs, credentials, HTML and provider names.
	// Keep the protocol's error shape and correlation IDs, not its diagnostic text.
	for _, prefix := range []string{"", "response."} {
		path := prefix + "error"
		upstreamError := gjson.GetBytes(data, path)
		eventType := gjson.GetBytes(data, prefix+"type").String()
		if !strings.Contains(eventType, "error") && (!upstreamError.Exists() || upstreamError.Type == gjson.Null || upstreamError.Raw == `""` || upstreamError.Raw == `{}`) {
			continue
		}
		if !upstreamError.Exists() && eventType != "error" && eventType != "upstream_error" {
			continue
		}
		message := PublicRelayFailureMessage(requestID)
		code := "upstream_error"
		// These protocol codes drive client retry/cancellation behavior.
		switch candidate := upstreamError.Get("code").String(); candidate {
		case "invalid_input", "server_error", "invalid_request", "invalid_request_error", "access_denied", "insufficient_quota", "insufficient_user_quota", "rate_limit_exceeded", "response_not_found", "response_not_active", "response_already_completed", "context_length_exceeded", "model_not_found", "unsupported_parameter":
			code = candidate
		}
		errorType := "api_error"
		switch candidate := upstreamError.Get("type").String(); candidate {
		case "invalid_request_error", "server_error", "rate_limit_error", "authentication_error", "permission_error", "not_found_error", "overloaded_error":
			errorType = candidate
		}
		if !upstreamError.Exists() {
			// Responses SSE uses a flat error event, unlike WebSocket errors.
			if clean, err := sjson.SetBytes(data, prefix+"message", message); err == nil {
				data = clean
			}
			// Keep a standardized error code; never copy diagnostic fields.
			if candidate := gjson.GetBytes(data, prefix+"code").String(); candidate == "server_error" || candidate == "context_length_exceeded" || candidate == "invalid_request_error" {
				code = candidate
			}
			if clean, err := sjson.SetBytes(data, prefix+"code", code); err == nil {
				data = clean
			}
		} else {
			publicError := map[string]any{"code": code, "message": message}
			if upstreamError.Get("type").Exists() {
				publicError["type"] = errorType
			}
			if number := upstreamError.Get("code"); number.Type == gjson.Number && number.Int() >= 400 && number.Int() <= 599 && number.Float() == float64(number.Int()) {
				publicError["code"] = number.Int()
			}
			switch status := upstreamError.Get("status").String(); status {
			case "INVALID_ARGUMENT", "UNAUTHENTICATED", "PERMISSION_DENIED", "NOT_FOUND", "RESOURCE_EXHAUSTED", "INTERNAL", "UNAVAILABLE", "DEADLINE_EXCEEDED":
				publicError["status"] = status
			}
			if clean, err := sjson.DeleteBytes(data, prefix+"message"); err == nil {
				data = clean
			}
			errorJSON, err := Marshal(publicError)
			if err != nil {
				continue
			}
			if clean, err := sjson.SetRawBytes(data, path, errorJSON); err == nil {
				data = clean
			}
		}
		for _, field := range []string{"metadata", "debug", "details"} {
			if clean, err := sjson.DeleteBytes(data, prefix+field); err == nil {
				data = clean
			}
		}
	}
	return data
}

// PublicRelaySSE filters complete SSE frames, including multiline data events.
// Comments and event framing are kept; [DONE] is not interpreted as JSON.
//
// redactErrors selects the error policy for the payload: true replaces upstream
// failure text with the privacy template, false (relay error pass-through)
// removes gateway provenance and applies privacy, when set, to error messages.
func PublicRelaySSE(frame []byte, requestID string, redactErrors bool, privacy *UpstreamErrorPrivacy) []byte {
	newline := []byte("\n")
	if bytes.Contains(frame, []byte("\r\n")) {
		newline = []byte("\r\n")
	}
	lines := bytes.Split(frame, newline)
	var payload []byte
	errorEvent := false
	first := -1
	for i, line := range lines {
		if bytes.HasPrefix(line, []byte("event:")) && strings.Contains(strings.ToLower(string(line[6:])), "error") {
			errorEvent = true
		}
		if !bytes.HasPrefix(line, []byte("data:")) {
			continue
		}
		if first >= 0 {
			payload = append(payload, '\n')
		} else {
			first = i
		}
		payload = append(payload, bytes.TrimPrefix(line[5:], []byte(" "))...)
	}
	if first < 0 {
		return frame
	}
	input := payload
	if errorEvent && redactErrors {
		// The client needs a parseable error envelope to react to. Under
		// pass-through an unparsable frame is forwarded as the upstream wrote it.
		if !gjson.ValidBytes(input) {
			input = []byte(`{"type":"error"}`)
		} else if clean, err := sjson.SetBytes(input, "type", "error"); err == nil {
			input = clean
		}
	}
	clean := publicRelayJSON(input, requestID, redactErrors, redactErrors)
	if !redactErrors && privacy != nil && bytes.Contains(clean, []byte("error")) && gjson.ValidBytes(clean) {
		clean, _ = privacy.filterJSON(clean)
	}
	if bytes.Equal(clean, payload) {
		return frame
	}
	var out bytes.Buffer
	for i, line := range lines {
		if bytes.HasPrefix(line, []byte("data:")) {
			if i != first {
				continue
			}
			out.WriteString("data: ")
			// Sanitization can retain newlines from a multiline upstream JSON object.
			out.Write(bytes.ReplaceAll(clean, []byte("\n"), append(append([]byte{}, newline...), []byte("data: ")...)))
		} else {
			out.Write(line)
		}
		if i < len(lines)-1 {
			out.Write(newline)
		}
	}
	return out.Bytes()
}

const (
	KimiCacheWriteTokens5mHeader = "Msh-Usage-Cache-Write-Tokens-5m"
	KimiCacheWriteTokens1hHeader = "Msh-Usage-Cache-Write-Tokens-1h"
)

// RelayProtocolHeader is an allowlist, so new infrastructure fingerprint headers
// cannot accidentally become public. Gateway-owned CORS/security/request headers
// are applied separately; an upstream must not overwrite them.
func RelayProtocolHeader(name string, values []string) bool {
	switch http.CanonicalHeaderKey(name) {
	case KimiCacheWriteTokens5mHeader, KimiCacheWriteTokens1hHeader:
		if len(values) != 1 {
			return false
		}
		// A token count is public usage data. Reject duplicate values and anything
		// other than a canonical nonnegative int32 count.
		count, err := strconv.ParseUint(values[0], 10, 31)
		return err == nil && strconv.FormatUint(count, 10) == values[0]
	case "Content-Type", "Content-Disposition", "Content-Encoding", "Cache-Control", "Expires", "Last-Modified", "Etag", "Retry-After", "Content-Range", "Accept-Ranges", "X-Accel-Buffering", "X-Reasoning-Included", "X-Codex-Turn-State":
		return true
	}
	return false
}
