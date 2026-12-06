package controller

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/jsplugin"
	"github.com/QuantumNous/new-api/plugins"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestTaskLogDTOSeparatesUserAdminAndRootDetails(t *testing.T) {
	task := &model.Task{
		TaskID:   "task_public",
		Platform: "document-parser",
		PrivateData: model.TaskPrivateData{
			Key:            "channel-secret-canary",
			UpstreamTaskID: "upstream-private",
			NodeName:       "node-a",
			Execution: &model.TaskExecutionSnapshot{
				RequestID:   "request-public",
				RequestPath: "/v1/documents",
				TaskPlugin: &model.TaskPluginSnapshot{
					Key:     "document-parser",
					Name:    "Document Parser",
					Version: "1.2.3",
					Author: &model.TaskPluginAuthorSnapshot{
						Name: "Community Author",
						URL:  "https://plugins.example/author",
					},
					APIVersion: 1,
					Generation: 42,
				},
			},
		},
	}

	userView := tasksToDto([]*model.Task{task}, false, common.RoleCommonUser)[0]
	assert.Nil(t, userView.AdminInfo)
	assert.Nil(t, userView.RootInfo)

	adminView := tasksToDto([]*model.Task{task}, false, common.RoleAdminUser)[0]
	require.NotNil(t, adminView.AdminInfo)
	require.NotNil(t, adminView.AdminInfo.TaskPlugin)
	assert.Equal(t, "document-parser", adminView.AdminInfo.TaskPlugin.Key)
	assert.Equal(t, "Document Parser", adminView.AdminInfo.TaskPlugin.Name)
	assert.Equal(t, "1.2.3", adminView.AdminInfo.TaskPlugin.Version)
	require.NotNil(t, adminView.AdminInfo.TaskPlugin.Author)
	assert.Equal(t, "Community Author", adminView.AdminInfo.TaskPlugin.Author.Name)
	assert.Equal(t, "https://plugins.example/author", adminView.AdminInfo.TaskPlugin.Author.URL)
	assert.Equal(t, "request-public", adminView.AdminInfo.RequestID)
	assert.Equal(t, "/v1/documents", adminView.AdminInfo.RequestPath)
	assert.Nil(t, adminView.RootInfo)

	rootView := tasksToDto([]*model.Task{task}, false, common.RoleRootUser)[0]
	require.NotNil(t, rootView.AdminInfo)
	require.NotNil(t, rootView.RootInfo)
	require.NotNil(t, rootView.RootInfo.TaskPlugin)
	assert.Equal(t, 1, rootView.RootInfo.TaskPlugin.APIVersion)
	assert.Equal(t, uint64(42), rootView.RootInfo.TaskPlugin.Generation)
	assert.Equal(t, "upstream-private", rootView.RootInfo.UpstreamTaskID)
	assert.Equal(t, "node-a", rootView.RootInfo.NodeName)

	adminJSON, err := common.Marshal(adminView)
	require.NoError(t, err)
	assert.NotContains(t, string(adminJSON), "channel-secret-canary")
	assert.NotContains(t, string(adminJSON), "upstream-private")

	rootJSON, err := common.Marshal(rootView)
	require.NoError(t, err)
	assert.NotContains(t, string(rootJSON), "channel-secret-canary")
	assert.Contains(t, string(rootJSON), "upstream-private")
}

func TestTaskLogDTODoesNotInventHistoricalPluginProvenance(t *testing.T) {
	task := &model.Task{
		TaskID:   "task_without_snapshot",
		Platform: "document-parser",
	}

	adminView := tasksToDto([]*model.Task{task}, false, common.RoleAdminUser)[0]

	assert.Nil(t, adminView.AdminInfo)
	assert.Nil(t, adminView.RootInfo)
}

func TestTaskLogDTOReplacesLegacyVideoURLWithAvailabilityFlag(t *testing.T) {
	task := &model.Task{
		TaskID:     "task_legacy_video",
		Platform:   "jimeng",
		Action:     constant.TaskActionTextToVideo,
		Status:     model.TaskStatusSuccess,
		FailReason: "https://private-upstream.invalid/video.mp4?signature=secret",
	}

	view := tasksToDto([]*model.Task{task}, false, common.RoleCommonUser)[0]
	assert.True(t, view.LegacyVideoAvailable)
	assert.Empty(t, view.ResultURL)
	assert.Empty(t, view.FailReason)
	encoded, err := common.Marshal(view)
	require.NoError(t, err)
	assert.NotContains(t, string(encoded), "private-upstream.invalid")
	assert.NotContains(t, string(encoded), "result_url")
	assert.Contains(t, string(encoded), "legacy_video_available")
}

func TestTaskLogDTOKeepsFailureDiagnosticsPrivateAndDoesNotMarkPluginTaskLegacy(t *testing.T) {
	failed := &model.Task{
		TaskID:     "task_failed",
		Platform:   "jimeng",
		Action:     constant.TaskActionTextToVideo,
		Status:     model.TaskStatusFailure,
		FailReason: "梦无限 rejected the request",
		Data:       []byte(`{"error_message":"梦无限 rejected the request","provider_name":"梦无限","prompt":"a lighthouse"}`),
		PrivateData: model.TaskPrivateData{
			Execution: &model.TaskExecutionSnapshot{RequestID: "request-public"},
		},
	}
	failedView := tasksToDto([]*model.Task{failed}, false, common.RoleCommonUser)[0]
	assert.Equal(t, common.MessageWithRequestId("The model request failed. Contact support with the request ID.", "request-public"), failedView.FailReason)
	var publicData map[string]any
	require.NoError(t, common.Unmarshal(failedView.Data, &publicData))
	assert.Equal(t, failedView.FailReason, publicData["error_message"])
	assert.NotContains(t, publicData, "provider_name")
	assert.Equal(t, "a lighthouse", publicData["prompt"])
	assert.False(t, failedView.LegacyVideoAvailable)
	adminView := tasksToDto([]*model.Task{failed}, false, common.RoleAdminUser)[0]
	assert.Equal(t, "梦无限 rejected the request", adminView.FailReason)
	assert.JSONEq(t, `{"error_message":"梦无限 rejected the request","provider_name":"梦无限","prompt":"a lighthouse"}`, string(adminView.Data))
	assert.Equal(t, "梦无限 rejected the request", failed.FailReason)

	pluginTask := &model.Task{
		TaskID:     "task_plugin_video",
		Platform:   "community-video",
		Action:     constant.TaskActionTextToVideo,
		Status:     model.TaskStatusSuccess,
		FailReason: "https://stale-upstream.invalid/plugin-video.mp4",
		PrivateData: model.TaskPrivateData{
			ResultURL: "https://private-upstream.invalid/plugin-video.mp4",
			Execution: &model.TaskExecutionSnapshot{
				TaskPlugin: &model.TaskPluginSnapshot{Key: "community-video"},
			},
		},
	}
	pluginView := tasksToDto([]*model.Task{pluginTask}, false, common.RoleCommonUser)[0]
	assert.False(t, pluginView.LegacyVideoAvailable)
	assert.Empty(t, pluginView.ResultURL)
	assert.Empty(t, pluginView.FailReason)
}

func TestTaskLogDTOUsesCurrentPluginDisplayNameForHistoricalTasks(t *testing.T) {
	previousRegistry := jsplugin.DefaultRegistry
	jsplugin.DefaultRegistry = jsplugin.NewRegistry()
	t.Cleanup(func() { jsplugin.DefaultRegistry = previousRegistry })
	source, err := plugins.Source("mengwuxian")
	require.NoError(t, err)
	_, err = jsplugin.DefaultRegistry.RegisterFactory(source, jsplugin.Options{})
	require.NoError(t, err)
	task := &model.Task{
		TaskID:   "task_historical",
		Platform: "mengwuxian",
		PrivateData: model.TaskPrivateData{
			Execution: &model.TaskExecutionSnapshot{
				TaskPlugin: &model.TaskPluginSnapshot{Key: "mengwuxian", Name: "梦无限", Version: "1.0.2"},
			},
		},
	}
	view := tasksToDto([]*model.Task{task}, false, common.RoleCommonUser)[0]
	assert.Equal(t, "大力牛VIdeo", view.PlatformName)
	assert.Equal(t, "mengwuxian", view.Platform)
	assert.Nil(t, view.AdminInfo)
	assert.Equal(t, "梦无限", task.PrivateData.Execution.TaskPlugin.Name)
	unknown := tasksToDto([]*model.Task{{Platform: "unavailable-plugin"}}, false, common.RoleCommonUser)[0]
	assert.Empty(t, unknown.PlatformName)
	assert.Equal(t, "unavailable-plugin", unknown.Platform)
}

// TestGetAllLogsViewerSeesOnlyRedactedUsage protects the read-only viewer
// route contract: channel and upstream filters are ignored, non-usage log
// types are never listed, and returned rows carry no upstream details.
func TestGetAllLogsViewerSeesOnlyRedactedUsage(t *testing.T) {
	db := setupManageUserTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.Channel{}))
	previousMemoryCache := common.MemoryCacheEnabled
	common.MemoryCacheEnabled = false
	t.Cleanup(func() { common.MemoryCacheEnabled = previousMemoryCache })
	require.NoError(t, db.Create(&model.Channel{Id: 7, Name: "secret-channel-7", Key: "k7"}).Error)
	require.NoError(t, db.Create(&model.Channel{Id: 9, Name: "secret-channel-9", Key: "k9"}).Error)
	for _, entry := range []model.Log{
		{Type: model.LogTypeConsume, Username: "alice", ChannelId: 7, UpstreamRequestId: "up-1", Content: "模型倍率 2.00", Quota: 10, CreatedAt: 100, Other: `{"model_ratio":2,"cache_tokens":3}`},
		{Type: model.LogTypeConsume, Username: "bob", ChannelId: 9, UpstreamRequestId: "up-2", Content: "模型倍率 3.00", Quota: 20, CreatedAt: 101, Other: `{"group_ratio":1.5}`},
		{Type: model.LogTypeError, Username: "alice", ChannelId: 7, Content: "upstream https://secret.example failed", CreatedAt: 102},
		{Type: model.LogTypeManage, Username: "alice", Content: "admin changed quota", CreatedAt: 103},
	} {
		require.NoError(t, model.LOG_DB.Create(&entry).Error)
	}

	request := func(role int, query string) (total int, items []map[string]any) {
		gin.SetMode(gin.TestMode)
		recorder := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(recorder)
		c.Request = httptest.NewRequest(http.MethodGet, "/api/log/?"+query, nil)
		c.Set("role", role)
		GetAllLogs(c)
		require.Equal(t, http.StatusOK, recorder.Code)
		var body struct {
			Success bool `json:"success"`
			Data    struct {
				Total int              `json:"total"`
				Items []map[string]any `json:"items"`
			} `json:"data"`
		}
		require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &body))
		require.True(t, body.Success, recorder.Body.String())
		return body.Data.Total, body.Data.Items
	}

	t.Run("viewer ignores channel filter and sees only consume rows", func(t *testing.T) {
		total, items := request(common.RoleViewerUser, "channel=7&upstream_request_id=up-1")
		assert.Equal(t, 2, total)
		require.Len(t, items, 2)
		for _, item := range items {
			assert.EqualValues(t, model.LogTypeConsume, item["type"])
			assert.EqualValues(t, 0, item["channel"])
			assert.Empty(t, item["channel_name"])
			assert.Empty(t, item["content"])
			assert.NotContains(t, item, "upstream_request_id")
			assert.NotContains(t, item["other"], "ratio")
		}
	})

	t.Run("viewer cannot list non-usage log types", func(t *testing.T) {
		for _, logType := range []string{"3", "5"} {
			total, items := request(common.RoleViewerUser, "type="+logType)
			assert.Zero(t, total, "type %s", logType)
			assert.Empty(t, items, "type %s", logType)
		}
	})

	t.Run("admin keeps channel filter and details", func(t *testing.T) {
		total, items := request(common.RoleAdminUser, "channel=7")
		assert.Equal(t, 2, total)
		require.NotEmpty(t, items)
		assert.EqualValues(t, 7, items[0]["channel"])
		assert.Equal(t, "secret-channel-7", items[0]["channel_name"])
	})
}
