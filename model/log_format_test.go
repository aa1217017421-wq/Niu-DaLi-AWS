package model

import (
	"testing"

	"github.com/QuantumNous/new-api/common"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestFormatUserLogsStripsQuotaSaturation verifies the admin-only quota
// saturation marker (nested under other.admin_info) is removed for non-admin
// log views, since formatUserLogs strips the whole admin_info object.
func TestFormatUserLogsStripsQuotaSaturation(t *testing.T) {
	other := common.MapToJsonStr(map[string]any{
		"model_price": 0.004,
		"admin_info": map[string]any{
			"quota_saturation": map[string]any{
				"op":      "QuotaFromDecimal",
				"kind":    "overflow",
				"clamped": common.MaxQuota,
			},
		},
	})
	logs := []*Log{{Other: other}}

	formatUserLogs(logs, 0)

	parsed, err := common.StrToMap(logs[0].Other)
	require.NoError(t, err)
	_, hasAdminInfo := parsed["admin_info"]
	require.False(t, hasAdminInfo, "admin_info (and nested quota_saturation) must be stripped for non-admin views")
	// Non-admin billing fields remain visible.
	require.Contains(t, parsed, "model_price")
}

func TestTaskPluginLogVisibilityIsRoleSeparated(t *testing.T) {
	other := common.MapToJsonStr(map[string]any{
		"model_price": 1.25,
		"admin_info": map[string]any{
			"task_plugin": map[string]any{
				"key":     "document-parser",
				"name":    "Document Parser",
				"version": "1.2.3",
			},
		},
		"root_info": map[string]any{
			"upstream_task_id": "upstream-private",
			"task_plugin": map[string]any{
				"generation": 42,
			},
		},
	})

	t.Run("user", func(t *testing.T) {
		logs := []*Log{{Other: other}}
		formatUserLogs(logs, 0)

		parsed, err := common.StrToMap(logs[0].Other)
		require.NoError(t, err)
		assert.NotContains(t, parsed, "admin_info")
		assert.NotContains(t, parsed, "root_info")
		assert.Equal(t, 1.25, parsed["model_price"])
	})

	t.Run("admin", func(t *testing.T) {
		logs := []*Log{{Other: other}}
		FormatAdminLogs(logs)

		parsed, err := common.StrToMap(logs[0].Other)
		require.NoError(t, err)
		assert.Contains(t, parsed, "admin_info")
		assert.NotContains(t, parsed, "root_info")
	})

	t.Run("root", func(t *testing.T) {
		logs := []*Log{{Other: other}}
		FormatRootLogs(logs)

		parsed, err := common.StrToMap(logs[0].Other)
		require.NoError(t, err)
		assert.Contains(t, parsed, "admin_info")
		assert.Contains(t, parsed, "root_info")
	})
}

func TestLegacyLogOtherVisibilityIsRoleSeparated(t *testing.T) {
	other := common.MapToJsonStr(map[string]any{
		"request_path":  "/v1/chat/completions",
		"channel_id":    202,
		"channel_name":  "legacy-secret-channel",
		"channel_type":  1,
		"reject_reason": "legacy-policy-rejection",
		"admin_info": map[string]any{
			"existing_admin_field": "preserved",
		},
		"root_info": map[string]any{
			"upstream_request_id": "upstream-private",
		},
		"audit_info": map[string]any{
			"method": "POST",
		},
	})

	t.Run("user", func(t *testing.T) {
		logs := []*Log{{
			Id:          99,
			ChannelId:   77,
			ChannelName: "resolved-secret-channel",
			Other:       other,
		}}

		formatUserLogs(logs, 10)

		assert.Equal(t, 11, logs[0].Id)
		assert.Equal(t, 77, logs[0].ChannelId)
		assert.Empty(t, logs[0].ChannelName)
		parsed, err := common.StrToMap(logs[0].Other)
		require.NoError(t, err)
		assert.Equal(t, "/v1/chat/completions", parsed["request_path"])
		for _, key := range []string{
			"channel_id",
			"channel_name",
			"channel_type",
			"reject_reason",
			"admin_info",
			"root_info",
			"audit_info",
		} {
			assert.NotContains(t, parsed, key)
		}
	})

	t.Run("admin", func(t *testing.T) {
		logs := []*Log{{Other: other}}

		FormatAdminLogs(logs)

		parsed, err := common.StrToMap(logs[0].Other)
		require.NoError(t, err)
		assert.Equal(t, "legacy-secret-channel", parsed["channel_name"])
		assert.NotContains(t, parsed, "reject_reason")
		assert.NotContains(t, parsed, "root_info")
		assert.Contains(t, parsed, "audit_info")
		adminInfo, ok := parsed["admin_info"].(map[string]any)
		require.True(t, ok)
		assert.Equal(t, "preserved", adminInfo["existing_admin_field"])
		assert.Equal(t, "legacy-policy-rejection", adminInfo["reject_reason"])
	})

	t.Run("root", func(t *testing.T) {
		logs := []*Log{{Other: other}}

		FormatRootLogs(logs)

		parsed, err := common.StrToMap(logs[0].Other)
		require.NoError(t, err)
		assert.Equal(t, "legacy-secret-channel", parsed["channel_name"])
		assert.NotContains(t, parsed, "reject_reason")
		assert.Contains(t, parsed, "root_info")
		assert.Contains(t, parsed, "audit_info")
		adminInfo, ok := parsed["admin_info"].(map[string]any)
		require.True(t, ok)
		assert.Equal(t, "preserved", adminInfo["existing_admin_field"])
		assert.Equal(t, "legacy-policy-rejection", adminInfo["reject_reason"])
	})
}

func TestLegacyRejectReasonDoesNotOverrideScopedValue(t *testing.T) {
	other := common.MapToJsonStr(map[string]any{
		"reject_reason": "legacy-value",
		"admin_info": map[string]any{
			"reject_reason": "scoped-value",
		},
	})
	logs := []*Log{{Other: other}}

	FormatRootLogs(logs)

	parsed, err := common.StrToMap(logs[0].Other)
	require.NoError(t, err)
	assert.NotContains(t, parsed, "reject_reason")
	adminInfo, ok := parsed["admin_info"].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, "scoped-value", adminInfo["reject_reason"])
}

func TestLegacyRejectReasonHandlesNullAdminInfo(t *testing.T) {
	logs := []*Log{{Other: `{"reject_reason":"legacy-value","admin_info":null}`}}

	FormatAdminLogs(logs)

	parsed, err := common.StrToMap(logs[0].Other)
	require.NoError(t, err)
	assert.NotContains(t, parsed, "reject_reason")
	adminInfo, ok := parsed["admin_info"].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, "legacy-value", adminInfo["reject_reason"])
}

// TestUserErrorLogsHideOnlyUpstreamBalance pins the user view of error logs:
// Kimi K3.1 errors are shown like any other model's, except that an error about
// the gateway's account with the upstream (balance, rejected key) becomes the
// public template.
func TestUserErrorLogsHideOnlyUpstreamBalance(t *testing.T) {
	const diagnostic = "status_code=400, messages.content: image could not be read"
	const other = `{"status_code":400,"error_code":"invalid_request","error_type":"invalid_request_error","stream_status":{"status":"error","end_reason":"error","end_error":"upstream closed"}}`
	upstreamError := Log{
		ModelName:         "kimi-k3.1-pro",
		Type:              LogTypeError,
		RequestId:         "local-request",
		UpstreamRequestId: "upstream-request",
		ChannelId:         17,
		ChannelName:       "private-provider",
		Content:           diagnostic,
		Other:             other,
	}
	balance := upstreamError
	balance.Content = "status_code=403, 用户额度不足, 剩余额度: ¥-0.003830"
	balance.Other = `{"status_code":403,"error_code":"insufficient_user_quota","error_type":"new_api_error"}`
	rejectedKey := upstreamError
	rejectedKey.Content = "status_code=401, Token is invalid or unavailable"
	rejectedKey.Other = `{"status_code":401}`

	admin := balance
	FormatAdminLogs([]*Log{&admin})
	assert.Equal(t, balance.Content, admin.Content, "operators keep the upstream balance error")

	formatUserLogs([]*Log{&upstreamError, &balance, &rejectedKey}, 0)

	assert.Equal(t, diagnostic, upstreamError.Content)
	assert.JSONEq(t, other, upstreamError.Other)
	assert.Equal(t, "upstream-request", upstreamError.UpstreamRequestId)
	assert.Empty(t, upstreamError.ChannelName)
	assert.Equal(t, common.PublicRelayFailureMessage("local-request"), balance.Content)
	assert.JSONEq(t, `{"status_code":403}`, balance.Other)
	assert.Equal(t, common.PublicRelayFailureMessage("local-request"), rejectedKey.Content)
}

func TestLogFormattingPreservesLargeIntegerLexemes(t *testing.T) {
	const other = `{"public_id":9007199254740993,"admin_info":{"admin_id":9007199254740995},"root_info":{"generation":18446744073709551615}}`

	t.Run("user", func(t *testing.T) {
		logs := []*Log{{Other: other}}

		formatUserLogs(logs, 0)

		assert.Contains(t, logs[0].Other, `"public_id":9007199254740993`)
		assert.NotContains(t, logs[0].Other, "admin_id")
		assert.NotContains(t, logs[0].Other, "generation")
	})

	t.Run("admin", func(t *testing.T) {
		logs := []*Log{{Other: other}}

		FormatAdminLogs(logs)

		assert.Contains(t, logs[0].Other, `"public_id":9007199254740993`)
		assert.Contains(t, logs[0].Other, `"admin_id":9007199254740995`)
		assert.NotContains(t, logs[0].Other, "generation")
	})

	t.Run("root", func(t *testing.T) {
		logs := []*Log{{Other: other}}

		FormatRootLogs(logs)

		assert.Equal(t, other, logs[0].Other)
	})

	t.Run("unprivileged", func(t *testing.T) {
		const unprivileged = `{"public_id":9007199254740993,"model_price":0.004}`

		userLogs := []*Log{{Other: unprivileged}}
		formatUserLogs(userLogs, 0)
		assert.Equal(t, unprivileged, userLogs[0].Other)

		adminLogs := []*Log{{Other: unprivileged}}
		FormatAdminLogs(adminLogs)
		assert.Equal(t, unprivileged, adminLogs[0].Other)
	})
}

// TestFormatViewerLogsHidesUpstreamAndPricing protects the read-only viewer
// contract: usage counts stay visible while channel identity, upstream ids,
// client IPs, ratio-bearing content and every non-usage metadata key go away.
func TestFormatViewerLogsHidesUpstreamAndPricing(t *testing.T) {
	other := common.MapToJsonStr(map[string]any{
		"request_path":          "/v1/chat/completions",
		"frt":                   321,
		"cache_tokens":          40,
		"cache_creation_tokens": 8,
		"model_ratio":           2.5,
		"completion_ratio":      4,
		"group_ratio":           0.8,
		"user_group_ratio":      0.6,
		"cache_ratio":           0.1,
		"model_price":           0.02,
		"expr_b64":              "cHJpY2U=",
		"is_model_mapped":       true,
		"upstream_model_name":   "upstream-secret-model",
		"channel_name":          "legacy-secret-channel",
		"admin_info": map[string]any{
			"use_channel": []int{3, 7},
		},
		"root_info": map[string]any{
			"upstream_task_id": "upstream-private",
		},
	})
	logs := []*Log{{
		Type:              LogTypeConsume,
		Username:          "alice",
		ModelName:         "gpt-4o",
		Quota:             1234,
		PromptTokens:      100,
		CompletionTokens:  50,
		ChannelId:         7,
		ChannelName:       "secret-channel",
		UpstreamRequestId: "upstream-req-1",
		Ip:                "203.0.113.9",
		Content:           "模型倍率 2.50，补全倍率 4.00，分组倍率 0.80",
		Other:             other,
	}}

	FormatViewerLogs(logs)

	log := logs[0]
	assert.Equal(t, "alice", log.Username)
	assert.Equal(t, "gpt-4o", log.ModelName)
	assert.Equal(t, 1234, log.Quota)
	assert.Equal(t, 100, log.PromptTokens)
	assert.Equal(t, 50, log.CompletionTokens)
	assert.Zero(t, log.ChannelId)
	assert.Empty(t, log.ChannelName)
	assert.Empty(t, log.UpstreamRequestId)
	assert.Empty(t, log.Ip)
	assert.Empty(t, log.Content)

	parsed, err := common.StrToMap(log.Other)
	require.NoError(t, err)
	assert.Equal(t, map[string]any{
		"request_path":          "/v1/chat/completions",
		"frt":                   float64(321),
		"cache_tokens":          float64(40),
		"cache_creation_tokens": float64(8),
	}, parsed)
}

func TestFormatViewerLogsFailsClosedOnInvalidOther(t *testing.T) {
	logs := []*Log{{Other: `{"model_ratio":2.5`}}

	FormatViewerLogs(logs)

	assert.Equal(t, "{}", logs[0].Other)
}

func TestIsViewerVisibleLogType(t *testing.T) {
	cases := map[int]bool{
		LogTypeUnknown: false,
		LogTypeTopup:   false,
		LogTypeConsume: true,
		LogTypeManage:  false,
		LogTypeSystem:  false,
		LogTypeError:   false,
		LogTypeRefund:  true,
		LogTypeLogin:   false,
	}
	for logType, want := range cases {
		assert.Equal(t, want, IsViewerVisibleLogType(logType), "log type %d", logType)
	}
}
