package openai

import (
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/samber/lo"
)

func applyUsagePostProcessing(info *relaycommon.RelayInfo, usage *dto.Usage, responseBody []byte) {
	if info == nil || usage == nil {
		return
	}
	// A channel model mapping can send K3.1 upstream under an alias.
	isKimiK31 := dto.IsKimiK31Model(info.UpstreamModelName) || dto.IsKimiK31Model(info.OriginModelName)

	switch info.ChannelType {
	case constant.ChannelTypeDeepSeek:
		if usage.PromptTokensDetails.CachedTokens == 0 && usage.PromptCacheHitTokens != 0 {
			usage.PromptTokensDetails.CachedTokens = usage.PromptCacheHitTokens
		}
	case constant.ChannelTypeZhipu_v4:
		// 智普的cached_tokens在标准位置: usage.prompt_tokens_details.cached_tokens
		if usage.PromptTokensDetails.CachedTokens == 0 {
			if usage.InputTokensDetails != nil && usage.InputTokensDetails.CachedTokens > 0 {
				usage.PromptTokensDetails.CachedTokens = usage.InputTokensDetails.CachedTokens
			} else if cachedTokens, ok := extractCachedTokensFromBody(responseBody); ok {
				usage.PromptTokensDetails.CachedTokens = cachedTokens
			} else if usage.PromptCacheHitTokens > 0 {
				usage.PromptTokensDetails.CachedTokens = usage.PromptCacheHitTokens
			}
		}
	case constant.ChannelTypeMoonshot:
		// Moonshot的cached_tokens在非标准位置: choices[].usage.cached_tokens
		if usage.PromptTokensDetails.CachedTokens == 0 {
			if usage.InputTokensDetails != nil && usage.InputTokensDetails.CachedTokens > 0 {
				usage.PromptTokensDetails.CachedTokens = usage.InputTokensDetails.CachedTokens
			} else if cachedTokens, ok := extractMoonshotCachedTokensFromBody(responseBody); ok {
				usage.PromptTokensDetails.CachedTokens = cachedTokens
			} else if cachedTokens, ok := extractCachedTokensFromBody(responseBody); ok {
				usage.PromptTokensDetails.CachedTokens = cachedTokens
			} else if usage.PromptCacheHitTokens > 0 {
				usage.PromptTokensDetails.CachedTokens = usage.PromptCacheHitTokens
			}
		}
		// Without Msh cache-write headers, Kimi K3.1 Chat reports the TTL
		// split only in OpenAI-style body fields that Usage does not decode.
		if isKimiK31 && usage.ClaudeCacheCreation5mTokens == 0 && usage.ClaudeCacheCreation1hTokens == 0 {
			usage.ClaudeCacheCreation5mTokens, usage.ClaudeCacheCreation1hTokens =
				extractKimiCacheWriteTTLsFromBody(responseBody, usage.PromptTokensDetails.CacheCreationTokensTotal())
		}
	case constant.ChannelTypeOpenAI:
		if usage.PromptTokensDetails.CachedTokens == 0 {
			if cachedTokens, ok := extractLlamaCachedTokensFromBody(responseBody); ok {
				usage.PromptTokensDetails.CachedTokens = cachedTokens
			}
		}
	}

	// Kimi's native Chat response includes Claude-named cache TTL counters,
	// but prompt_tokens still includes cache reads and writes. Record the
	// actual dialect so those counters cannot trigger legacy Claude billing.
	// Moonshot responses without a TTL split keep their existing provenance.
	hasCacheTTL := usage.ClaudeCacheCreation5mTokens > 0 || usage.ClaudeCacheCreation1hTokens > 0
	hasCacheUsage := hasCacheTTL || usage.PromptTokensDetails.CachedTokens > 0 ||
		usage.PromptTokensDetails.CacheCreationTokensTotal() > 0
	if isKimiK31 &&
		(info.ChannelType == constant.ChannelTypeSub2API && hasCacheUsage ||
			info.ChannelType == constant.ChannelTypeMoonshot && hasCacheTTL) &&
		usage.UsageSemantic == "" && usage.UsageSource == "" && usage.BillingUsage == nil {
		usage.BillingUsage = dto.NewOpenAIChatBillingUsage(usage)
	}
}

// extractKimiCacheWriteTTLsFromBody reads Kimi's cache-write TTL split from
// usage.prompt_tokens_details.cache_write_tokens_details or, equivalently,
// usage.cache_creation. Each tier is a subset of the reported cache-write
// total; any remainder stays a generic write. A missing total, negative or
// oversized tier, or disagreement between the two shapes returns zeros so
// the existing aggregate billing applies.
func extractKimiCacheWriteTTLsFromBody(body []byte, total int) (cache5m, cache1h int) {
	if len(body) == 0 || total <= 0 {
		return 0, 0
	}

	var payload struct {
		Usage struct {
			PromptTokensDetails struct {
				CacheWriteTokensDetails *struct {
					TTL5m *int `json:"ttl_5m_tokens"`
					TTL1h *int `json:"ttl_1h_tokens"`
				} `json:"cache_write_tokens_details"`
			} `json:"prompt_tokens_details"`
			CacheCreation *struct {
				Ephemeral5m *int `json:"ephemeral_5m_input_tokens"`
				Ephemeral1h *int `json:"ephemeral_1h_input_tokens"`
			} `json:"cache_creation"`
		} `json:"usage"`
	}
	if err := common.Unmarshal(body, &payload); err != nil {
		return 0, 0
	}

	type ttlSplit struct{ cache5m, cache1h int }
	var splits []ttlSplit
	if details := payload.Usage.PromptTokensDetails.CacheWriteTokensDetails; details != nil && (details.TTL5m != nil || details.TTL1h != nil) {
		splits = append(splits, ttlSplit{lo.FromPtr(details.TTL5m), lo.FromPtr(details.TTL1h)})
	}
	if creation := payload.Usage.CacheCreation; creation != nil && (creation.Ephemeral5m != nil || creation.Ephemeral1h != nil) {
		splits = append(splits, ttlSplit{lo.FromPtr(creation.Ephemeral5m), lo.FromPtr(creation.Ephemeral1h)})
	}
	if len(splits) == 0 || len(splits) == 2 && splits[0] != splits[1] {
		return 0, 0
	}
	split := splits[0]
	// Compare without adding the tiers, so huge values cannot overflow.
	if split.cache5m < 0 || split.cache1h < 0 || split.cache5m > total || split.cache1h > total-split.cache5m {
		return 0, 0
	}
	return split.cache5m, split.cache1h
}

func extractCachedTokensFromBody(body []byte) (int, bool) {
	if len(body) == 0 {
		return 0, false
	}

	var payload struct {
		Usage struct {
			PromptTokensDetails struct {
				CachedTokens *int `json:"cached_tokens"`
			} `json:"prompt_tokens_details"`
			CachedTokens         *int `json:"cached_tokens"`
			PromptCacheHitTokens *int `json:"prompt_cache_hit_tokens"`
		} `json:"usage"`
	}

	if err := common.Unmarshal(body, &payload); err != nil {
		return 0, false
	}

	if payload.Usage.PromptTokensDetails.CachedTokens != nil {
		return *payload.Usage.PromptTokensDetails.CachedTokens, true
	}
	if payload.Usage.CachedTokens != nil {
		return *payload.Usage.CachedTokens, true
	}
	if payload.Usage.PromptCacheHitTokens != nil {
		return *payload.Usage.PromptCacheHitTokens, true
	}
	return 0, false
}

// extractMoonshotCachedTokensFromBody 从Moonshot的非标准位置提取cached_tokens
// Moonshot的流式响应格式: {"choices":[{"usage":{"cached_tokens":111}}]}
func extractMoonshotCachedTokensFromBody(body []byte) (int, bool) {
	if len(body) == 0 {
		return 0, false
	}

	var payload struct {
		Choices []struct {
			Usage struct {
				CachedTokens *int `json:"cached_tokens"`
			} `json:"usage"`
		} `json:"choices"`
	}

	if err := common.Unmarshal(body, &payload); err != nil {
		return 0, false
	}

	// 遍历choices查找cached_tokens
	for _, choice := range payload.Choices {
		if choice.Usage.CachedTokens != nil && *choice.Usage.CachedTokens > 0 {
			return *choice.Usage.CachedTokens, true
		}
	}

	return 0, false
}

// extractLlamaCachedTokensFromBody 从llama.cpp的非标准位置提取cache_n
func extractLlamaCachedTokensFromBody(body []byte) (int, bool) {
	if len(body) == 0 {
		return 0, false
	}

	var payload struct {
		Timings struct {
			CachedTokens *int `json:"cache_n"`
		} `json:"timings"`
	}

	if err := common.Unmarshal(body, &payload); err != nil {
		return 0, false
	}

	if payload.Timings.CachedTokens == nil {
		return 0, false
	}
	return *payload.Timings.CachedTokens, true
}
