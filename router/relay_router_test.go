package router

import (
	"embed"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/jsplugin"
	"github.com/QuantumNous/new-api/plugins"
	"github.com/QuantumNous/new-api/setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestListModelsSupportsOpenAIAndGeminiAuthentication(t *testing.T) {
	setupRelayRouterTestDB(t)

	user := model.User{
		Username: "models-user",
		Status:   common.UserStatusEnabled,
		Group:    "default",
		Quota:    100,
	}
	require.NoError(t, model.DB.Create(&user).Error)
	require.NoError(t, model.DB.Create(&model.Token{
		UserId:         user.Id,
		Key:            "modelstestkey",
		Status:         common.TokenStatusEnabled,
		ExpiredTime:    -1,
		UnlimitedQuota: true,
	}).Error)

	engine := gin.New()
	SetRelayRouter(engine)

	tests := []struct {
		name           string
		path           string
		headerName     string
		expectedObject string
		expectedField  string
	}{
		{
			name:           "OpenAI bearer token",
			path:           "/v1/models",
			headerName:     "Authorization",
			expectedObject: "list",
			expectedField:  "data",
		},
		{
			name:          "Gemini API key header",
			path:          "/v1/models",
			headerName:    "x-goog-api-key",
			expectedField: "models",
		},
		{
			name:          "Gemini API key query",
			path:          "/v1/models?key=modelstestkey",
			expectedField: "models",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			recorder := httptest.NewRecorder()
			request := httptest.NewRequest(http.MethodGet, test.path, nil)
			if test.headerName != "" {
				value := "modelstestkey"
				if test.headerName == "Authorization" {
					value = "Bearer " + value
				}
				request.Header.Set(test.headerName, value)
			}

			engine.ServeHTTP(recorder, request)

			require.Equal(t, http.StatusOK, recorder.Code)
			var payload map[string]any
			require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &payload))
			assert.Contains(t, payload, test.expectedField)
			assert.NotContains(t, payload, "error")
			if test.expectedObject != "" {
				assert.Equal(t, test.expectedObject, payload["object"])
			}
		})
	}
}

func TestRelayRouterRegistersClaudeTokenCountingEndpoint(t *testing.T) {
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	SetRelayRouter(engine)

	for _, route := range engine.Routes() {
		if route.Method == http.MethodPost && route.Path == "/v1/messages/count_tokens" {
			return
		}
	}

	t.Fatal("POST /v1/messages/count_tokens route is not registered")
}

func TestClaudeMessageRoutesPreserveAuthenticationAndErrorSemantics(t *testing.T) {
	setupRelayRouterTestDB(t)
	require.NoError(t, i18n.Init())
	user := model.User{Id: 19001, Username: "messages-user", Status: common.UserStatusEnabled, Group: "default", Quota: 100}
	require.NoError(t, model.DB.Create(&user).Error)
	blockedIPs := "10.0.0.0/8"
	for _, token := range []model.Token{
		{UserId: user.Id, Key: "messagesvalid", Status: common.TokenStatusEnabled, ExpiredTime: -1, UnlimitedQuota: true},
		{UserId: user.Id, Key: "messagesexpired", Status: common.TokenStatusEnabled, ExpiredTime: time.Now().Add(-time.Hour).Unix(), UnlimitedQuota: true},
		{UserId: user.Id, Key: "messagesdisabled", Status: common.TokenStatusDisabled, ExpiredTime: -1, UnlimitedQuota: true},
		{UserId: user.Id, Key: "messageslimited", Status: common.TokenStatusEnabled, ExpiredTime: -1, UnlimitedQuota: true, ModelLimitsEnabled: true, ModelLimits: "allowed-model"},
		{UserId: user.Id, Key: "messagesip", Status: common.TokenStatusEnabled, ExpiredTime: -1, UnlimitedQuota: true, AllowIps: &blockedIPs},
	} {
		require.NoError(t, model.DB.Create(&token).Error)
	}
	// A model with only a disabled channel is configured but unavailable (503);
	// a model no channel lists is not found (404).
	require.NoError(t, model.DB.Create(&model.Ability{Group: "default", Model: "paused-model", ChannelId: 19001, Enabled: false}).Error)
	engine := gin.New()
	SetRelayRouter(engine)

	tests := []struct {
		name, key, body, errorType string
		status                     int
	}{
		{name: "missing credential", errorType: "authentication_error", status: http.StatusUnauthorized},
		{name: "invalid credential", key: "doesnotexist", errorType: "authentication_error", status: http.StatusUnauthorized},
		{name: "expired credential", key: "messagesexpired", errorType: "authentication_error", status: http.StatusUnauthorized},
		{name: "disabled credential", key: "messagesdisabled", errorType: "authentication_error", status: http.StatusUnauthorized},
		{name: "IP restriction", key: "messagesip", errorType: "permission_error", status: http.StatusForbidden},
		{name: "model restriction", key: "messageslimited", errorType: "permission_error", status: http.StatusForbidden},
		{name: "malformed request", key: "messagesvalid", body: "{", errorType: "invalid_request_error", status: http.StatusBadRequest},
		{name: "model not configured", key: "messagesvalid", errorType: "not_found_error", status: http.StatusNotFound},
		{name: "no eligible channel", key: "messagesvalid", body: `{"model":"paused-model","max_tokens":16,"messages":[{"role":"user","content":"Hello"}]}`, errorType: "overloaded_error", status: http.StatusServiceUnavailable},
	}
	for _, path := range []string{"/v1/messages", "/anthropic/v1/messages"} {
		for _, test := range tests {
			t.Run(path+"/"+test.name, func(t *testing.T) {
				body := test.body
				if body == "" {
					body = `{"model":"unconfigured-model","max_tokens":16,"messages":[{"role":"user","content":"Hello"}]}`
				}
				request := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
				request.Header.Set("Content-Type", "application/json")
				request.Header.Set("x-api-key", test.key)
				request.RemoteAddr = "192.0.2.1:10000"
				recorder := httptest.NewRecorder()
				engine.ServeHTTP(recorder, request)

				require.Equal(t, test.status, recorder.Code, recorder.Body.String())
				assert.Contains(t, recorder.Header().Get("Content-Type"), "application/json")
				var payload struct {
					Type  string `json:"type"`
					Error struct {
						Type, Message string
					} `json:"error"`
				}
				require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &payload))
				assert.Equal(t, "error", payload.Type)
				assert.Equal(t, test.errorType, payload.Error.Type)
				assert.NotEmpty(t, payload.Error.Message)
				assert.Equal(t, "/v1/messages", request.URL.Path)
				if test.key != "" {
					assert.NotContains(t, recorder.Body.String(), test.key)
				}
			})
		}
	}

	request := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{}`))
	recorder := httptest.NewRecorder()
	engine.ServeHTTP(recorder, request)
	assert.Equal(t, http.StatusUnauthorized, recorder.Code)
	assert.Contains(t, recorder.Body.String(), `"type":"new_api_error"`)
	assert.NotContains(t, recorder.Body.String(), `"type":"authentication_error"`)
}

func TestClaudeMessageAliasSharesCanonicalRateLimit(t *testing.T) {
	setupRelayRouterTestDB(t)
	require.NoError(t, i18n.Init())
	user := model.User{Id: 19002, Username: "messages-limit-user", Status: common.UserStatusEnabled, Group: "default", Quota: 100}
	require.NoError(t, model.DB.Create(&user).Error)
	require.NoError(t, model.DB.Create(&model.Token{
		UserId: user.Id, Key: "messagesratelimit", Status: common.TokenStatusEnabled, ExpiredTime: -1,
		UnlimitedQuota: true, ModelLimitsEnabled: true, ModelLimits: "allowed-model",
	}).Error)
	previousEnabled, previousCount, previousSuccess := setting.ModelRequestRateLimitEnabled, setting.ModelRequestRateLimitCount, setting.ModelRequestRateLimitSuccessCount
	previousDuration, previousGroups := setting.ModelRequestRateLimitDurationMinutes, setting.ModelRequestRateLimitGroup
	setting.ModelRequestRateLimitEnabled = true
	setting.ModelRequestRateLimitCount = 1
	setting.ModelRequestRateLimitSuccessCount = 0
	setting.ModelRequestRateLimitDurationMinutes = 1
	setting.ModelRequestRateLimitGroup = map[string][2]int{}
	t.Cleanup(func() {
		setting.ModelRequestRateLimitEnabled, setting.ModelRequestRateLimitCount, setting.ModelRequestRateLimitSuccessCount = previousEnabled, previousCount, previousSuccess
		setting.ModelRequestRateLimitDurationMinutes, setting.ModelRequestRateLimitGroup = previousDuration, previousGroups
	})
	engine := gin.New()
	SetRelayRouter(engine)
	for i, path := range []string{"/v1/messages", "/anthropic/v1/messages"} {
		request := httptest.NewRequest(http.MethodPost, path, strings.NewReader(`{"model":"denied-model","max_tokens":16,"messages":[{"role":"user","content":"Hello"}]}`))
		request.Header.Set("Content-Type", "application/json")
		request.Header.Set("Authorization", "Bearer messagesratelimit")
		recorder := httptest.NewRecorder()
		engine.ServeHTTP(recorder, request)
		if i == 0 {
			assert.Equal(t, http.StatusForbidden, recorder.Code)
		} else {
			assert.Equal(t, http.StatusTooManyRequests, recorder.Code)
			assert.Contains(t, recorder.Body.String(), `"type":"error"`)
			assert.Contains(t, recorder.Body.String(), `"type":"rate_limit_error"`)
		}
	}
}

func TestAnthropicAPIPrefixDoesNotFallBackToDashboardHTML(t *testing.T) {
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	SetRelayRouter(engine)
	SetWebRouter(engine, WebAssets{BuildFS: embed.FS{}, IndexPage: []byte("<html>dashboard</html>")}, func(c *gin.Context) { c.Next() })
	for _, path := range []string{"/anthropic/v1/messages", "/anthropic/v1/missing"} {
		request := httptest.NewRequest(http.MethodGet, path, nil)
		recorder := httptest.NewRecorder()
		engine.ServeHTTP(recorder, request)
		assert.Equal(t, http.StatusNotFound, recorder.Code)
		assert.Contains(t, recorder.Header().Get("Content-Type"), "application/json")
		assert.Contains(t, recorder.Header().Get("Cache-Control"), "no-store")
		assert.NotContains(t, recorder.Body.String(), "<html>")
	}
}

func TestGeminiRelayHandsLongRunningPredictionToPluginRoute(t *testing.T) {
	setupRelayRouterTestDB(t)
	require.NoError(t, i18n.Init())
	user := model.User{Username: "veo-user", Status: common.UserStatusEnabled, Group: "default", Quota: 100}
	require.NoError(t, model.DB.Create(&user).Error)
	require.NoError(t, model.DB.Create(&model.Token{UserId: user.Id, Key: "veotestkey", Status: common.TokenStatusEnabled, ExpiredTime: -1, UnlimitedQuota: true}).Error)

	engine := gin.New()
	SetRelayRouter(engine)
	source, err := plugins.Source("google")
	require.NoError(t, err)
	registry := jsplugin.NewRegistry()
	_, err = registry.RegisterFactory(source, jsplugin.Options{Key: "google"})
	require.NoError(t, err)
	// The plugin route authenticates as in production, then names itself.
	handlers := func(generation *jsplugin.RoutingGeneration, group jsplugin.RouteGroup) []gin.HandlerFunc {
		production := productionPluginRouteHandlers(generation, group)
		return []gin.HandlerFunc{production[0], production[1], production[2], func(c *gin.Context) {
			c.String(http.StatusOK, "plugin %s for user %d", group.Bindings[0].Plugin.Meta.Key, c.GetInt("id"))
		}}
	}
	require.NoError(t, registry.SetGenerationPreparer(newPluginGenerationBuilder(engine.Routes(), nil, handlers).prepare))
	require.Empty(t, registry.RoutingErrors())
	previousRegistry := defaultPluginDispatcher.registry
	defaultPluginDispatcher.registry = registry
	t.Cleanup(func() { defaultPluginDispatcher.registry = previousRegistry })
	engine.NoRoute(defaultPluginDispatcher.dispatch)

	for _, testCase := range []struct {
		method   string
		path     string
		toPlugin bool
	}{
		{method: http.MethodPost, path: "/v1beta/models/veo-3.1-generate-preview:predictLongRunning", toPlugin: true},
		{method: http.MethodGet, path: "/v1beta/models/veo-3.1-generate-preview/operations/task_sample", toPlugin: true},
		{method: http.MethodPost, path: "/v1beta/models/gemini-2.5-flash:generateContent"},
	} {
		t.Run(testCase.path, func(t *testing.T) {
			request := httptest.NewRequest(testCase.method, testCase.path, strings.NewReader(`{}`))
			request.Header.Set("x-goog-api-key", "veotestkey")
			recorder := httptest.NewRecorder()
			engine.ServeHTTP(recorder, request)

			if testCase.toPlugin {
				assert.Equal(t, fmt.Sprintf("plugin google for user %d", user.Id), recorder.Body.String())
				return
			}
			// The relay looks for a Gemini channel serving the model; there is none.
			assert.Equal(t, http.StatusNotFound, recorder.Code)
			assert.Contains(t, recorder.Body.String(), `"code":"model_not_found"`)
		})
	}
}

func setupRelayRouterTestDB(t *testing.T) {
	t.Helper()

	gin.SetMode(gin.TestMode)
	originalIsMasterNode := common.IsMasterNode
	originalRedisEnabled := common.RedisEnabled
	originalSQLitePath := common.SQLitePath
	originalMainDatabaseType := common.MainDatabaseType()
	originalLogDatabaseType := common.LogDatabaseType()
	originalSQLDSN, hadSQLDSN := os.LookupEnv("SQL_DSN")

	common.IsMasterNode = false
	common.RedisEnabled = false
	common.SQLitePath = fmt.Sprintf("file:%s?mode=memory&cache=shared", strings.ReplaceAll(t.Name(), "/", "_"))
	common.SetDatabaseTypes(common.DatabaseTypeSQLite, common.DatabaseTypeSQLite)
	require.NoError(t, os.Setenv("SQL_DSN", "local"))
	require.NoError(t, model.InitDB())
	model.LOG_DB = model.DB
	require.NoError(t, model.DB.AutoMigrate(&model.User{}, &model.UserGroupAssignment{}, &model.Token{}, &model.Ability{}))

	t.Cleanup(func() {
		if sqlDB, err := model.DB.DB(); err == nil {
			_ = sqlDB.Close()
		}
		common.IsMasterNode = originalIsMasterNode
		common.RedisEnabled = originalRedisEnabled
		common.SQLitePath = originalSQLitePath
		common.SetDatabaseTypes(originalMainDatabaseType, originalLogDatabaseType)
		if hadSQLDSN {
			require.NoError(t, os.Setenv("SQL_DSN", originalSQLDSN))
		} else {
			require.NoError(t, os.Unsetenv("SQL_DSN"))
		}
	})
}
