package plugins

import (
	"io/fs"
	"maps"
	"math"
	"slices"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/pkg/billingexpr"
	"github.com/QuantumNous/new-api/pkg/jsplugin"
	"github.com/QuantumNous/new-api/setting/billing_setting"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var expectedKeys = []string{"88api-seedance", "alibaba", "doubao", "google", "hailuo", "jimeng", "kling", "mengwuxian", "routek-seedance", "sora", "sunoapi", "vertex-ai", "vidu", "xai"}

// The built-in request processing plugins and the stage hooks each exports.
var requestPluginHooks = map[string][]string{
	"auto-reasoning":     {"request"},
	"content-moderation": {"ingress", "reply"},
	"image-compress":     {"outbound"},
	"param-override":     {"outbound"},
	"request-filter":     {"ingress", "egress", "reply"},
	"request-redact":     {"ingress", "egress", "reply"},
}

func TestBuiltInVendorPluginsDeclareNativeRoutesAndLegacyChannelTypes(t *testing.T) {
	generation := jsplugin.DefaultRegistry.Generation()
	require.NotNil(t, generation)

	// Each declared vendor path is also served under /{key} (pinned); a route
	// whose first segment is the key or a proper prefix of it (/ali, /suno)
	// is the plugin's own address and gets no copy.
	const vertexModel = "/projects/:project/locations/:location/publishers/google/models/:model"
	routes := []struct {
		method    string
		path      string
		key       string
		routeType jsplugin.RouteType
		action    string
		renderer  string
		pinned    bool
		ownPrefix bool
	}{
		{"POST", "/v1/videos/text2video", "kling", jsplugin.RouteTypeSubmit, "text_to_video", "taskCreated", false, false},
		{"POST", "/kling/v1/videos/text2video", "kling", jsplugin.RouteTypeSubmit, "text_to_video", "taskCreated", true, false},
		{"POST", "/v1/videos/image2video", "kling", jsplugin.RouteTypeSubmit, "image_to_video", "taskCreated", false, false},
		{"GET", "/v1/videos/text2video/:task_id", "kling", jsplugin.RouteTypeQuery, "", "taskStatus", false, false},
		{"GET", "/kling/v1/videos/image2video/:task_id", "kling", jsplugin.RouteTypeQuery, "", "taskStatus", true, false},
		{"POST", "/api/common/v3/submit_task_v2", "jimeng", jsplugin.RouteTypeSubmit, "", "taskSubmitted", false, false},
		{"POST", "/api/common/v3/get_result_v2", "jimeng", jsplugin.RouteTypeDynamic, "", "taskResult", false, false},
		{"POST", "/jimeng/api/common/v3/submit_task_v2", "jimeng", jsplugin.RouteTypeSubmit, "", "taskSubmitted", true, false},
		{"POST", "/suno/submit/:action", "sunoapi", jsplugin.RouteTypeSubmit, "", "renderSubmit", false, true},
		{"POST", "/suno/fetch", "sunoapi", jsplugin.RouteTypeDynamic, "", "renderTasks", false, true},
		{"GET", "/suno/fetch/:task_id", "sunoapi", jsplugin.RouteTypeQuery, "", "renderTask", false, true},
		{"POST", "/api/v3/contents/generations/tasks", "doubao", jsplugin.RouteTypeSubmit, "", "taskCreated", false, false},
		{"GET", "/api/v3/contents/generations/tasks/:task_id", "doubao", jsplugin.RouteTypeQuery, "", "taskStatus", false, false},
		{"POST", "/api/v3/images/generations", "doubao", jsplugin.RouteTypeSubmit, "", "imageCreated", false, false},
		{"GET", "/doubao/api/v3/contents/generations/tasks/:task_id", "doubao", jsplugin.RouteTypeQuery, "", "taskStatus", true, false},
		{"POST", "/api/v1/services/aigc/video-generation/video-synthesis", "alibaba", jsplugin.RouteTypeSubmit, "", "taskCreated", false, false},
		{"POST", "/alibaba/api/v1/services/aigc/video-generation/video-synthesis", "alibaba", jsplugin.RouteTypeSubmit, "", "taskCreated", true, false},
		{"POST", "/ali/api/v1/services/aigc/video-generation/video-synthesis", "alibaba", jsplugin.RouteTypeSubmit, "", "taskCreated", false, true},
		{"GET", "/api/v1/tasks/:task_id", "alibaba", jsplugin.RouteTypeQuery, "", "taskStatus", false, false},
		{"GET", "/ali/api/v1/tasks/:task_id", "alibaba", jsplugin.RouteTypeQuery, "", "taskStatus", false, true},
		{"POST", "/v1/videos/generations", "xai", jsplugin.RouteTypeSubmit, "", "videoCreated", false, false},
		{"POST", "/v1/videos/edits", "xai", jsplugin.RouteTypeSubmit, "", "videoCreated", false, false},
		{"POST", "/v1/videos/extensions", "xai", jsplugin.RouteTypeSubmit, "", "videoCreated", false, false},
		{"GET", "/v1/videos/:request_id", "xai", jsplugin.RouteTypeQuery, "", "videoStatus", false, false},
		{"GET", "/xai/v1/videos/:request_id", "xai", jsplugin.RouteTypeQuery, "", "videoStatus", true, false},
		{"POST", "/v1/video_generation", "hailuo", jsplugin.RouteTypeSubmit, "", "taskCreated", false, false},
		{"GET", "/v1/query/video_generation", "hailuo", jsplugin.RouteTypeQuery, "", "taskStatus", false, false},
		{"GET", "/hailuo/v1/query/video_generation", "hailuo", jsplugin.RouteTypeQuery, "", "taskStatus", true, false},
		{"GET", "/hailuo/v1/query/video_generation/:task_id", "hailuo", jsplugin.RouteTypeQuery, "", "taskStatus", false, true},
		{"GET", "/v1/files/retrieve", "hailuo", jsplugin.RouteTypeQuery, "", "fileRetrieve", false, false},
		{"GET", "/hailuo/v1/files/retrieve", "hailuo", jsplugin.RouteTypeQuery, "", "fileRetrieve", true, false},
		{"POST", "/v2/video_generation", "hailuo", jsplugin.RouteTypeSubmit, "", "taskCreated", false, false},
		{"GET", "/v2/query/video_generation/:task_id", "hailuo", jsplugin.RouteTypeQuery, "", "h3TaskStatus", false, false},
		{"POST", "/ent/v2/text2video", "vidu", jsplugin.RouteTypeSubmit, "", "taskCreated", false, false},
		{"POST", "/ent/v2/img2video", "vidu", jsplugin.RouteTypeSubmit, "", "taskCreated", false, false},
		{"POST", "/ent/v2/start-end2video", "vidu", jsplugin.RouteTypeSubmit, "", "taskCreated", false, false},
		{"POST", "/ent/v2/reference2video", "vidu", jsplugin.RouteTypeSubmit, "", "taskCreated", false, false},
		{"GET", "/ent/v2/tasks/:task_id/creations", "vidu", jsplugin.RouteTypeQuery, "", "taskStatus", false, false},
		{"POST", "/vidu/ent/v2/text2video", "vidu", jsplugin.RouteTypeSubmit, "", "taskCreated", true, false},
		{"POST", "/v1beta/models/:model", "google", jsplugin.RouteTypeSubmit, "", "operation", false, false},
		{"GET", "/v1beta/models/:model/operations/:task_id", "google", jsplugin.RouteTypeQuery, "", "operation", false, false},
		{"POST", "/google/v1beta/models/:model", "google", jsplugin.RouteTypeSubmit, "", "operation", true, false},
		{"POST", "/v1" + vertexModel, "vertex-ai", jsplugin.RouteTypeDynamic, "", "operation", false, false},
		{"POST", "/v1beta1" + vertexModel, "vertex-ai", jsplugin.RouteTypeDynamic, "", "operation", false, false},
		{"POST", "/vertex-ai/v1beta1" + vertexModel, "vertex-ai", jsplugin.RouteTypeDynamic, "", "operation", true, false},
	}
	for _, expected := range routes {
		t.Run(expected.method+" "+expected.path, func(t *testing.T) {
			binding, found := generation.LookupDeclaredRoute(expected.method, expected.path)
			require.True(t, found)
			require.Equal(t, expected.key, binding.Plugin.Meta.Key)
			require.Equal(t, expected.routeType, binding.Route.Type)
			require.Equal(t, expected.action, binding.Route.Action)
			require.Equal(t, expected.renderer, binding.Route.Render)
			assert.Equal(t, expected.pinned, binding.Pinned)
			assert.Equal(t, expected.ownPrefix, binding.OwnPrefix)
		})
	}
	for _, missing := range []struct{ method, path string }{
		{"POST", "/jimeng/"},
		{"POST", "/sunoapi/suno/fetch"},
		{"POST", "/alibaba/ali/api/v1/services/aigc/video-generation/video-synthesis"},
		{"GET", "/v1/query/video_generation/:task_id"},
	} {
		_, found := generation.LookupDeclaredRoute(missing.method, missing.path)
		assert.False(t, found, missing.method+" "+missing.path)
	}
	// MiniMax's v1 query and file retrieval take their ids from the query
	// string.
	for path, param := range map[string]string{"/v1/query/video_generation": "task_id", "/v1/files/retrieve": "file_id"} {
		binding, found := generation.LookupDeclaredRoute("GET", path)
		require.True(t, found, path)
		assert.True(t, binding.Route.TaskIDInQuery(), path)
		assert.Equal(t, param, binding.Route.TaskIDParam, path)
	}

	// The legacy Wan edit route serves both the wan2.5 image-list body and the
	// wanx2.1-imageedit function API, under the /ali prefix and at the
	// DashScope path.
	for _, path := range []string{"/ali/api/v1/services/aigc/image2image/image-synthesis", "/api/v1/services/aigc/image2image/image-synthesis"} {
		imageEdit, found := generation.LookupDeclaredRoute("POST", path)
		require.True(t, found, path)
		assert.Equal(t, "alibaba", imageEdit.Plugin.Meta.Key)
		assert.ElementsMatch(t, []string{"wan2.5-i2i-preview", "wanx2.1-imageedit"}, imageEdit.Route.Models)
	}

	channelTypes := []struct {
		value int
		key   string
	}{
		{1, "sora"},
		{36, "sunoapi"},
		{45, "doubao"},
		{50, "kling"},
		{51, "jimeng"},
		{54, "doubao"},
		{55, "sora"},
		{48, "xai"},
	}
	for _, channelType := range channelTypes {
		plugins := generation.PluginsByChannelType(channelType.value)
		require.Len(t, plugins, 1, channelType.value)
		require.Equal(t, channelType.key, plugins[0].Meta.Key)
	}
}

func loadSeedance88Plugin(t *testing.T) *jsplugin.LoadedPlugin {
	t.Helper()
	source, err := Source("88api-seedance")
	require.NoError(t, err)
	plugin, err := jsplugin.NewRegistry().RegisterFactory(source, jsplugin.Options{Key: "88api-seedance"})
	require.NoError(t, err)
	return plugin
}

func callSeedance88Hook(t *testing.T, plugin *jsplugin.LoadedPlugin, hook string, args ...any) map[string]any {
	t.Helper()
	value, err := plugin.Engine.Call(t.Context(), hook, args...)
	require.NoError(t, err)
	encoded, err := common.Marshal(value)
	require.NoError(t, err)
	var result map[string]any
	require.NoError(t, common.Unmarshal(encoded, &result))
	return result
}

func decodeSeedance88Request(t *testing.T, plugin *jsplugin.LoadedPlugin, model string, body map[string]any) (map[string]any, error) {
	t.Helper()
	value, err := plugin.Engine.CallPath(t.Context(), "protocols", []string{"openai_video", "decodeRequest"}, map[string]any{
		"model": model, "body": body,
	})
	if err != nil {
		return nil, err
	}
	encoded, err := common.Marshal(value)
	require.NoError(t, err)
	var result map[string]any
	require.NoError(t, common.Unmarshal(encoded, &result))
	return result, nil
}

func TestSeedance88VideoRequests(t *testing.T) {
	plugin := loadSeedance88Plugin(t)
	const model = "seedance-2.0官方版"

	t.Run("forwards every documented JSON parameter and explicit seed zero", func(t *testing.T) {
		request := map[string]any{
			"model": model, "prompt": "orbit the reference product", "duration": float64(8),
			"resolution": "720p", "ratio": "16:9", "images": []any{"https://images.example/product.jpg"},
			"negative_prompt": "blur", "seed": float64(0),
		}
		intent, err := decodeSeedance88Request(t, plugin, model, map[string]any{"kind": "json", "value": request})
		require.NoError(t, err)
		assert.Equal(t, "image_to_video", intent["action"])
		assert.Equal(t, request, intent["requestBody"])
		for _, upstream := range []string{"vendor", "new_api"} {
			descriptor := callSeedance88Hook(t, plugin, "buildSubmitRequest", map[string]any{
				"model": model, "upstreamModel": model, "requestBody": intent["requestBody"],
				"baseUrl": "https://api.88api.ai", "apiKey": "test-channel-key", "authHeader": "Bearer test-channel-key",
				"upstream": map[string]any{"kind": upstream},
			})
			assert.Equal(t, "https://api.88api.ai/v1/videos", descriptor["url"])
			assert.Equal(t, "POST", descriptor["method"])
			assert.Equal(t, request, descriptor["body"])
			assert.Equal(t, "Bearer test-channel-key", descriptor["headers"].(map[string]any)["Authorization"])
		}
	})

	t.Run("model mapping keeps the client identity and sends the upstream model", func(t *testing.T) {
		intentValue, err := plugin.Engine.CallPath(t.Context(), "protocols", []string{"openai_video", "decodeRequest"}, map[string]any{
			"model": "customer-video", "upstreamModel": model,
			"body": map[string]any{"kind": "json", "value": map[string]any{"model": "customer-video", "prompt": "a cat"}},
		})
		require.NoError(t, err)
		intentData, err := common.Marshal(intentValue)
		require.NoError(t, err)
		var intent map[string]any
		require.NoError(t, common.Unmarshal(intentData, &intent))
		assert.Equal(t, "customer-video", intent["model"])
		descriptor := callSeedance88Hook(t, plugin, "buildSubmitRequest", map[string]any{
			"model": "customer-video", "upstreamModel": model, "requestBody": intent["requestBody"],
			"baseUrl": "https://api.88api.ai", "apiKey": "test-channel-key",
		})
		assert.NotContains(t, descriptor, "model")
		assert.Equal(t, model, descriptor["body"].(map[string]any)["model"])
	})

	t.Run("multipart forwards one opaque image reference and normalized parameters", func(t *testing.T) {
		file := map[string]any{"ref": "request_file:input_reference#0", "field": "input_reference", "filename": "product.webp", "mimeType": "image/webp", "size": 42}
		intent, err := decodeSeedance88Request(t, plugin, model, map[string]any{
			"kind": "multipart", "files": []any{file},
			"fields": map[string]any{
				"model": []string{model}, "prompt": []string{"orbit the product"}, "seconds": []string{"8"},
				"resolution": []string{"720p"}, "ratio": []string{"9:16"}, "negative_prompt": []string{"blur"}, "seed": []string{"0"},
			},
		})
		require.NoError(t, err)
		assert.Equal(t, "image_to_video", intent["action"])
		descriptor := callSeedance88Hook(t, plugin, "buildSubmitRequest", map[string]any{
			"model": model, "upstreamModel": model, "requestBody": intent["requestBody"], "files": []any{file},
			"baseUrl": "https://api.88api.ai", "apiKey": "test-channel-key",
		})
		assert.Equal(t, "multipart", descriptor["bodyType"])
		parts, ok := descriptor["parts"].([]any)
		require.True(t, ok)
		values := map[string]any{}
		for _, partValue := range parts {
			part := partValue.(map[string]any)
			name := part["name"].(string)
			if name == "input_reference" {
				assert.Equal(t, file["ref"], part["fileRef"])
				assert.Equal(t, file["filename"], part["filename"])
			} else {
				values[name] = part["value"]
			}
		}
		assert.Equal(t, map[string]any{
			"model": model, "prompt": "orbit the product", "duration": float64(8), "resolution": "720p",
			"ratio": "9:16", "negative_prompt": "blur", "seed": float64(0),
		}, values)
		assert.Len(t, parts, len(values)+1)
	})

	t.Run("first and last frames survive JSON and multipart decoding", func(t *testing.T) {
		frames := map[string]any{"firstFrame": "https://images.example/start.jpg", "lastFrame": "https://images.example/end.jpg"}
		for _, body := range []map[string]any{
			{"kind": "json", "value": map[string]any{"model": model, "prompt": "smooth transition", "metadata": frames}},
			{"kind": "multipart", "fields": map[string]any{"model": []string{model}, "prompt": []string{"smooth transition"}, "metadata": []string{`{"firstFrame":"https://images.example/start.jpg","lastFrame":"https://images.example/end.jpg"}`}}},
		} {
			intent, err := decodeSeedance88Request(t, plugin, model, body)
			require.NoError(t, err)
			assert.Equal(t, "image_to_video", intent["action"])
			assert.Equal(t, frames, intent["requestBody"].(map[string]any)["metadata"])
		}
	})
}

func TestSeedance88VideoValidationAndUsage(t *testing.T) {
	plugin := loadSeedance88Plugin(t)
	const model = "seedance-2.0官方版"
	valid := []struct {
		model      string
		parameters map[string]any
		seconds    float64
		resolution string
	}{
		{"seedance-2.5官方版", map[string]any{}, 4, "720p"},
		{"seedance-2.5官方版", map[string]any{"duration": 30}, 30, "720p"},
		{model, map[string]any{"duration": 4}, 4, "720p"},
		{model, map[string]any{"duration": 15}, 15, "720p"},
		{"seedance-2.0-fast官方版", map[string]any{"seconds": "15"}, 15, "720p"},
		{"seedance-2.0-mini官方版", map[string]any{}, 5, "480p"},
		{"seedance-2.0-mini官方版", map[string]any{"duration": 15, "resolution": "720p"}, 15, "720p"},
	}
	for _, tc := range valid {
		t.Run(tc.model+" valid boundary", func(t *testing.T) {
			request := map[string]any{"model": tc.model, "prompt": "a cat"}
			maps.Copy(request, tc.parameters)
			intent, err := decodeSeedance88Request(t, plugin, tc.model, map[string]any{"kind": "json", "value": request})
			require.NoError(t, err)
			facts := callSeedance88Hook(t, plugin, "extractUsage", map[string]any{"model": tc.model, "upstreamModel": tc.model, "requestBody": intent["requestBody"]})
			assert.Equal(t, map[string]any{"seconds": tc.seconds, "resolution": tc.resolution}, facts)
			assert.Equal(t, tc.seconds, intent["requestBody"].(map[string]any)["duration"])
			assert.Equal(t, "16:9", intent["requestBody"].(map[string]any)["ratio"])
		})
	}

	invalid := []struct {
		name       string
		model      string
		parameters map[string]any
	}{
		{"below duration minimum", model, map[string]any{"duration": 3}},
		{"above duration maximum", model, map[string]any{"duration": 16}},
		{"above 2.5 duration maximum", "seedance-2.5官方版", map[string]any{"duration": 31}},
		{"fractional duration", model, map[string]any{"duration": 4.5}},
		{"string duration in JSON", model, map[string]any{"duration": "8"}},
		{"unbounded duration", model, map[string]any{"duration": 1e30}},
		{"numeric seconds", model, map[string]any{"seconds": 8}},
		{"fractional seconds", model, map[string]any{"seconds": "4.5"}},
		{"conflicting seconds and duration", model, map[string]any{"duration": 8, "seconds": "8"}},
		{"unsupported resolution", model, map[string]any{"resolution": "1080p"}},
		{"unsupported ratio", model, map[string]any{"ratio": "auto"}},
		{"callback is unsupported", model, map[string]any{"callback_url": "https://callback.example"}},
		{"audio is unsupported even false", model, map[string]any{"generate_audio": false}},
		{"unsupported parameter", model, map[string]any{"n": 2}},
		{"image alias", model, map[string]any{"image": "https://images.example/a.jpg"}},
		{"last frame without first", model, map[string]any{"metadata": map[string]any{"lastFrame": "https://images.example/end.jpg"}}},
		{"reference images and first frame", model, map[string]any{"images": []any{"https://images.example/a.jpg"}, "metadata": map[string]any{"firstFrame": "https://images.example/start.jpg"}}},
		{"mini frames unsupported", "seedance-2.0-mini官方版", map[string]any{"metadata": map[string]any{"firstFrame": "https://images.example/start.jpg"}}},
		{"metadata duration bypass", model, map[string]any{"metadata": map[string]any{"duration": 1e30}}},
		{"unsafe seed", model, map[string]any{"seed": 1e30}},
		{"fractional seed", model, map[string]any{"seed": 1.5}},
		{"missing prompt", model, map[string]any{"prompt": " "}},
	}
	for _, tc := range invalid {
		t.Run(tc.name, func(t *testing.T) {
			request := map[string]any{"model": tc.model, "prompt": "a cat"}
			maps.Copy(request, tc.parameters)
			_, err := decodeSeedance88Request(t, plugin, tc.model, map[string]any{"kind": "json", "value": request})
			require.Error(t, err)
		})
	}

	t.Run("image limits follow the selected model", func(t *testing.T) {
		for _, tc := range []struct {
			model string
			limit int
		}{{model, 9}, {"seedance-2.5官方版", 30}} {
			images := make([]any, tc.limit+1)
			for i := range images {
				images[i] = "https://images.example/reference.jpg"
			}
			request := map[string]any{"model": tc.model, "prompt": "a cat", "images": images[:tc.limit]}
			_, err := decodeSeedance88Request(t, plugin, tc.model, map[string]any{"kind": "json", "value": request})
			require.NoError(t, err)
			request["images"] = images
			_, err = decodeSeedance88Request(t, plugin, tc.model, map[string]any{"kind": "json", "value": request})
			require.Error(t, err)
		}
	})

	t.Run("multipart rejects duplicated scalars and conflicting files", func(t *testing.T) {
		file := map[string]any{"ref": "request_file:input_reference", "field": "input_reference", "filename": "a.png", "mimeType": "image/png", "size": 42}
		for _, body := range []map[string]any{
			{"kind": "multipart", "fields": map[string]any{"prompt": []string{"a cat"}, "duration": []string{"8", "8"}}},
			{"kind": "multipart", "fields": map[string]any{"prompt": []string{"a cat"}, "duration": []string{"1e30"}}},
			{"kind": "multipart", "fields": map[string]any{"prompt": []string{"a cat"}, "duration": []string{"8"}, "seconds": []string{"8"}}},
			{"kind": "multipart", "fields": map[string]any{"prompt": []string{"a cat"}, "images": []string{`["https://images.example/a.jpg"]`}}, "files": []any{file}},
			{"kind": "multipart", "fields": map[string]any{"prompt": []string{"a cat"}}, "files": []any{file, file}},
			{"kind": "multipart", "fields": map[string]any{"prompt": []string{"a cat"}, "generate_audio": []string{"false"}}},
			{"kind": "multipart", "fields": map[string]any{"prompt": []string{"a cat"}, "metadata": []string{`{"firstFrame":"https://images.example/start.jpg"}`}}, "files": []any{file}},
		} {
			_, err := decodeSeedance88Request(t, plugin, model, body)
			require.Error(t, err)
		}
	})

	t.Run("driver and billing hooks defend against invalid normalized duration", func(t *testing.T) {
		ctx := map[string]any{"model": model, "upstreamModel": model, "baseUrl": "https://api.88api.ai", "apiKey": "test-channel-key", "requestBody": map[string]any{"model": model, "prompt": "a cat", "duration": 1e30}}
		for _, hook := range []string{"buildSubmitRequest", "extractUsage"} {
			_, err := plugin.Engine.Call(t.Context(), hook, ctx)
			require.Error(t, err, hook)
		}
	})

	t.Run("legacy per-call prices do not treat duration facts as multipliers", func(t *testing.T) {
		value, err := plugin.Engine.Call(t.Context(), "extractUsage", map[string]any{
			"model": model, "requestBody": map[string]any{"model": model, "prompt": "a cat", "duration": 8}, "usagePurpose": "billing_ratios",
		})
		require.NoError(t, err)
		assert.Nil(t, value)
	})
}

func TestSeedance88VideoLifecycle(t *testing.T) {
	plugin := loadSeedance88Plugin(t)
	const model = "seedance-2.0官方版"
	ctx := map[string]any{"model": model, "upstreamModel": model, "baseUrl": "https://api.88api.ai", "apiKey": "test-channel-key", "requestBody": map[string]any{"model": model, "prompt": "a cat", "duration": 8}}
	submission := callSeedance88Hook(t, plugin, "parseSubmitResponse", ctx, map[string]any{"statusCode": 200, "body": map[string]any{"id": "video_upstream", "status": "queued"}})
	assert.Equal(t, "video_upstream", submission["taskId"])
	_, err := plugin.Engine.Call(t.Context(), "parseSubmitResponse", ctx, map[string]any{"statusCode": 200, "body": map[string]any{"status": "queued"}})
	require.Error(t, err)

	t.Run("polling uses escaped id and upstream authentication", func(t *testing.T) {
		query := callSeedance88Hook(t, plugin, "buildQueryRequest", map[string]any{"baseUrl": ctx["baseUrl"], "apiKey": ctx["apiKey"], "taskId": "id/with?query"})
		assert.Equal(t, "https://api.88api.ai/v1/videos/id%2Fwith%3Fquery", query["url"])
		assert.Equal(t, "Bearer test-channel-key", query["headers"].(map[string]any)["Authorization"])
		for _, taskID := range []string{".", ".."} {
			_, err := plugin.Engine.Call(t.Context(), "buildQueryRequest", map[string]any{"baseUrl": ctx["baseUrl"], "apiKey": ctx["apiKey"], "taskId": taskID})
			require.Error(t, err, "dot segments must not change the upstream request path")
		}
	})

	t.Run("status determines success and preserves upstream failures", func(t *testing.T) {
		for _, tc := range []struct {
			status string
			want   string
		}{{"queued", "QUEUED"}, {"in_progress", "IN_PROGRESS"}, {"completed", "SUCCESS"}, {"failed", "FAILURE"}, {"unknown", "UNKNOWN"}, {"unexpected", "UNKNOWN"}, {"", "UNKNOWN"}} {
			result := callSeedance88Hook(t, plugin, "parseTaskResult", map[string]any{}, map[string]any{
				"status": tc.status, "progress": 100, "url": "https://cdn.example/video.mp4?signature=abc%2Bdef",
				"error": map[string]any{"code": "provider_error", "message": "video failed"},
			})
			assert.Equal(t, tc.want, result["status"], tc.status)
			if tc.want == "FAILURE" {
				assert.Contains(t, result["reason"], "video failed")
			}
		}
		rendered, err := plugin.Engine.CallPath(t.Context(), "protocols", []string{"openai_video", "render"}, map[string]any{}, map[string]any{"status": "FAILURE", "data": map[string]any{"status": "failed", "error": map[string]any{"code": "provider_error", "message": "video failed"}}})
		require.NoError(t, err)
		encoded, err := common.Marshal(rendered)
		require.NoError(t, err)
		var response map[string]any
		require.NoError(t, common.Unmarshal(encoded, &response))
		assert.Equal(t, map[string]any{"code": "provider_error", "message": "video failed"}, response["error"])
	})

	t.Run("completion never replaces the frozen submitted billing facts", func(t *testing.T) {
		for _, duration := range []any{0, -1, 4.5, 15, 1e30, "15"} {
			facts := callSeedance88Hook(t, plugin, "extractUsageOnComplete", map[string]any{"model": model, "state": submission["state"]}, map[string]any{"status": "SUCCESS"}, map[string]any{"status": "completed", "duration": duration, "resolution": "1080p"})
			assert.Empty(t, facts)
		}
	})

	t.Run("completed results retain a playable URL and only publish successful artifacts", func(t *testing.T) {
		for _, field := range []string{"url", "video_url", "result_url"} {
			result := callSeedance88Hook(t, plugin, "parseTaskResult", map[string]any{}, map[string]any{"status": "completed", field: "https://cdn.example/video.mp4"})
			assert.Equal(t, "SUCCESS", result["status"])
			assert.Equal(t, "https://cdn.example/video.mp4", result["url"])
		}
		for _, status := range []string{"QUEUED", "IN_PROGRESS", "FAILURE", "SUCCESS"} {
			value, err := plugin.Engine.Call(t.Context(), "listArtifacts", map[string]any{"status": status, "data": map[string]any{"url": "https://cdn.example/video.mp4"}})
			require.NoError(t, err)
			encoded, err := common.Marshal(value)
			require.NoError(t, err)
			var artifacts []map[string]any
			require.NoError(t, common.Unmarshal(encoded, &artifacts))
			if status == "SUCCESS" {
				require.Len(t, artifacts, 1)
				assert.Equal(t, "video", artifacts[0]["key"])
				assert.Equal(t, "video", artifacts[0]["type"])
			} else {
				assert.Empty(t, artifacts)
			}
		}
	})

	t.Run("content uses the result URL verbatim without any API credential", func(t *testing.T) {
		const videoURL = "https://cdn.example/video.mp4?signature=abc%2Bdef&expires=123"
		for _, field := range []string{"url", "video_url", "result_url"} {
			for _, method := range []string{"GET", "HEAD"} {
				content := callSeedance88Hook(t, plugin, "buildContentRequest", map[string]any{
					"baseUrl": ctx["baseUrl"], "apiKey": ctx["apiKey"], "authHeader": "Bearer test-channel-key", "artifactKey": "video",
					"data": map[string]any{field: videoURL}, "clientRequest": map[string]any{"method": method, "headers": map[string]any{"Authorization": "Bearer client-key"}},
				})
				assert.Equal(t, videoURL, content["url"])
				assert.Equal(t, "GET", content["method"], "the host suppresses the media body for client HEAD requests")
				assert.Equal(t, true, content["credentialless"])
				assert.Empty(t, content["headers"])
			}
		}
	})
}

func TestBuiltInTaskPluginResponsesAndUsageContracts(t *testing.T) {
	generation := jsplugin.DefaultRegistry.Generation()
	require.NotNil(t, generation)

	entries, err := fs.ReadDir(taskPlugins, "tasks")
	require.NoError(t, err)
	actualKeys := make([]string, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir() {
			actualKeys = append(actualKeys, entry.Name())
		}
	}
	// Every other directory holds a request processing plugin, which has no
	// task part.
	allKeys := slices.Concat(expectedKeys, slices.Collect(maps.Keys(requestPluginHooks)))
	slices.Sort(allKeys)
	assert.Equal(t, allKeys, actualKeys)

	for _, key := range expectedKeys {
		t.Run(key, func(t *testing.T) {
			_, found := generation.Get(key)
			require.True(t, found, "factory plugin was excluded from the active generation")

			source, sourceErr := Source(key)
			require.NoError(t, sourceErr)
			registry := jsplugin.NewRegistry()
			plugin, registerErr := registry.RegisterFactory(source, jsplugin.Options{Key: key})
			require.NoError(t, registerErr)

			var responsesClaim jsplugin.ProtocolClaim
			foundResponses := false
			for _, claim := range plugin.Meta.Protocols {
				if claim.Name == "openai_responses" {
					responsesClaim = claim
					foundResponses = true
					break
				}
			}
			require.Equal(t, key != "mengwuxian" && key != "88api-seedance" && key != "routek-seedance", foundResponses, "plugins without a Responses surface must not claim its models")
			if foundResponses {
				assert.Equal(t, []string{"stream", "sync", "background"}, responsesClaim.Supports)
			}
			for _, model := range plugin.Meta.Models {
				binding, claimed := registry.Generation().LookupEndpoint("POST", "/v1/responses", model)
				require.Equal(t, foundResponses, claimed, model)
				if claimed {
					assert.Same(t, plugin, binding.Plugin)
				}
			}
			for _, hook := range []string{"decodeRequest", "renderEvents", "renderFinal"} {
				callable, callableErr := plugin.Engine.HasCallablePath(t.Context(), "protocols", "openai_responses", hook)
				require.NoError(t, callableErr)
				assert.Equal(t, foundResponses, callable, hook)
			}
			for _, hook := range []string{"extractUsage", "extractUsageOnComplete"} {
				assert.True(t, plugin.Engine.HasExport(hook), hook)
			}
			require.NotEmpty(t, plugin.Meta.UsageSchema)
			for usageKey, schema := range plugin.Meta.UsageSchema {
				assert.NotEmpty(t, schema.Description, usageKey)
			}
		})
	}
}

func TestBuiltInRequestPluginsExportTheirStageHooks(t *testing.T) {
	generation := jsplugin.DefaultRegistry.Generation()
	require.NotNil(t, generation)

	for key, hooks := range requestPluginHooks {
		t.Run(key, func(t *testing.T) {
			plugin, found := generation.Get(key)
			require.True(t, found, "factory plugin was excluded from the active generation")
			assert.Equal(t, hooks, plugin.TransformHooks())
			// A request may skip a failure only of the plugins whose work is
			// an improvement, never of a policy or a configured override.
			assert.Equal(t, key == "auto-reasoning" || key == "image-compress", plugin.Meta.Optional)
			assert.False(t, plugin.Engine.HasExport("buildSubmitRequest"))
			assert.Empty(t, plugin.Meta.Relay)
			assert.NotEmpty(t, plugin.Meta.NameI18n["zh"])
			// An instance saved without config takes the schema defaults.
			_, err := plugin.ValidateConfig(nil)
			require.NoError(t, err)
			// The icon endpoint serves the sidecar logo from this data URI.
			mediaType, data, err := jsplugin.DecodeIconDataURI(IconDataURI(key))
			require.NoError(t, err)
			assert.Equal(t, "image/svg+xml", mediaType)
			assert.NotEmpty(t, data)
		})
	}
}

func TestBuiltInResponsesDecodersEchoChannelMappedAlias(t *testing.T) {
	bodyOverrides := map[string]map[string]any{}
	for _, key := range expectedKeys {
		t.Run(key, func(t *testing.T) {
			source, sourceErr := Source(key)
			require.NoError(t, sourceErr)
			registry := jsplugin.NewRegistry()
			plugin, registerErr := registry.RegisterFactory(source, jsplugin.Options{Key: key})
			require.NoError(t, registerErr)
			if key == "mengwuxian" || key == "88api-seedance" || key == "routek-seedance" {
				return
			}
			require.NotEmpty(t, plugin.Meta.Models)

			alias := "alias-under-test"
			upstreamModel := plugin.Meta.Models[0]
			body := map[string]any{"model": alias, "input": "a cat walking on the beach"}
			if override, ok := bodyOverrides[key]; ok {
				body = override
			}
			value, callErr := plugin.Engine.CallPath(t.Context(), "protocols", []string{"openai_responses", "decodeRequest"}, map[string]any{
				"model": alias, "upstreamModel": upstreamModel, "stream": false,
				"body": map[string]any{"kind": "json", "value": body},
			})
			require.NoError(t, callErr)
			encoded, marshalErr := common.Marshal(value)
			require.NoError(t, marshalErr)
			var decoded map[string]any
			require.NoError(t, common.Unmarshal(encoded, &decoded))
			assert.Equal(t, "submit", decoded["kind"])
			assert.Equal(t, alias, decoded["model"])
		})
	}
}

func TestBuiltInPluginsAddressNewAPIUpstreamOnNativeRoutes(t *testing.T) {
	generation := jsplugin.DefaultRegistry.Generation()
	require.NotNil(t, generation)

	const base = "https://upstream.example"
	cases := []struct {
		key                string
		driver             map[string]any
		vendorKey          string
		vendorAuthPrefix   string
		vendorSubmit       string
		gatewaySubmit      string
		vendorQuery        string
		gatewayQuery       string
		content            string
		legacyKeyHeuristic bool
	}{
		{
			key:              "doubao",
			driver:           map[string]any{"action": "text_to_video", "model": "doubao-seedance-1-0-pro-250528", "upstreamModel": "doubao-seedance-1-0-pro-250528", "requestBody": map[string]any{"model": "doubao-seedance-1-0-pro-250528", "prompt": "a cat"}},
			vendorKey:        "vendor-key",
			vendorAuthPrefix: "Bearer vendor-key",
			vendorSubmit:     "/api/v3/contents/generations/tasks",
			gatewaySubmit:    "/doubao/api/v3/contents/generations/tasks",
			vendorQuery:      "/api/v3/contents/generations/tasks/tid",
			gatewayQuery:     "/doubao/api/v3/contents/generations/tasks/tid",
		},
		{
			key:              "alibaba",
			driver:           map[string]any{"action": "text_to_video", "model": "wan2.2-t2v-plus", "upstreamModel": "wan2.2-t2v-plus", "requestBody": map[string]any{"model": "wan2.2-t2v-plus", "prompt": "a cat"}},
			vendorKey:        "vendor-key",
			vendorAuthPrefix: "Bearer vendor-key",
			vendorSubmit:     "/api/v1/services/aigc/video-generation/video-synthesis",
			gatewaySubmit:    "/ali/api/v1/services/aigc/video-generation/video-synthesis",
			vendorQuery:      "/api/v1/tasks/tid",
			gatewayQuery:     "/ali/api/v1/tasks/tid",
		},
		{
			key:                "kling",
			driver:             map[string]any{"action": "text_to_video", "model": "kling-v1", "upstreamModel": "kling-v1", "requestBody": map[string]any{"prompt": "a cat"}},
			vendorKey:          "ak|sk",
			vendorAuthPrefix:   "Bearer ey",
			vendorSubmit:       "/v1/videos/text2video",
			gatewaySubmit:      "/kling/v1/videos/text2video",
			vendorQuery:        "/v1/videos/text2video/tid",
			gatewayQuery:       "/kling/v1/videos/text2video/tid",
			legacyKeyHeuristic: true,
		},
		{
			key:                "jimeng",
			driver:             map[string]any{"action": "text_to_video", "model": "jimeng_vgfm_t2v_l20", "upstreamModel": "jimeng_vgfm_t2v_l20", "requestBody": map[string]any{"prompt": "a cat"}},
			vendorKey:          "ak|sk",
			vendorAuthPrefix:   "HMAC-SHA256",
			vendorSubmit:       "/?Action=CVSync2AsyncSubmitTask&Version=2022-08-31",
			gatewaySubmit:      "/jimeng/api/common/v3/submit_task_v2",
			vendorQuery:        "/?Action=CVSync2AsyncGetResult&Version=2022-08-31",
			gatewayQuery:       "/jimeng/api/common/v3/get_result_v2",
			legacyKeyHeuristic: true,
		},
		{
			key:              "sunoapi",
			driver:           map[string]any{"action": "MUSIC", "model": "suno_music", "upstreamModel": "suno_music", "requestBody": map[string]any{"prompt": "a song"}},
			vendorKey:        "vendor-key",
			vendorAuthPrefix: "Bearer vendor-key",
			vendorSubmit:     "/suno/submit/MUSIC",
			gatewaySubmit:    "/suno/submit/MUSIC",
			vendorQuery:      "/suno/fetch",
			gatewayQuery:     "/suno/fetch",
		},
		{
			key:              "sora",
			driver:           map[string]any{"action": "text_to_video", "model": "sora-2", "upstreamModel": "sora-2", "requestBody": map[string]any{"prompt": "a cat"}},
			vendorKey:        "vendor-key",
			vendorAuthPrefix: "Bearer vendor-key",
			vendorSubmit:     "/v1/videos",
			gatewaySubmit:    "/v1/videos",
			vendorQuery:      "/v1/videos/tid",
			gatewayQuery:     "/v1/videos/tid",
			content:          "/v1/videos/tid/content",
		},
		{
			key:              "xai",
			driver:           map[string]any{"action": "text_to_video", "model": "grok-imagine-video", "upstreamModel": "grok-imagine-video", "requestBody": map[string]any{"model": "grok-imagine-video", "prompt": "a cat"}},
			vendorKey:        "vendor-key",
			vendorAuthPrefix: "Bearer vendor-key",
			vendorSubmit:     "/v1/videos/generations",
			gatewaySubmit:    "/xai/v1/videos/generations",
			vendorQuery:      "/v1/videos/tid",
			gatewayQuery:     "/xai/v1/videos/tid",
		},
		{
			key:              "hailuo",
			driver:           map[string]any{"action": "text_to_video", "model": "MiniMax-Hailuo-2.3", "upstreamModel": "MiniMax-Hailuo-2.3", "requestBody": map[string]any{"model": "MiniMax-Hailuo-2.3", "prompt": "a cat"}},
			vendorKey:        "vendor-key",
			vendorAuthPrefix: "Bearer vendor-key",
			vendorSubmit:     "/v1/video_generation",
			gatewaySubmit:    "/hailuo/v1/video_generation",
			vendorQuery:      "/v1/query/video_generation?task_id=tid",
			gatewayQuery:     "/hailuo/v1/query/video_generation/tid",
		},
		{
			key:              "vidu",
			driver:           map[string]any{"action": "text_to_video", "model": "viduq2", "upstreamModel": "viduq2", "requestBody": map[string]any{"model": "viduq2", "prompt": "a cat"}},
			vendorKey:        "vendor-key",
			vendorAuthPrefix: "Token vendor-key",
			vendorSubmit:     "/ent/v2/text2video",
			gatewaySubmit:    "/vidu/ent/v2/text2video",
			vendorQuery:      "/ent/v2/tasks/tid/creations",
			gatewayQuery:     "/vidu/ent/v2/tasks/tid/creations",
		},
	}
	variants := []struct {
		name      string
		upstream  map[string]any
		gateway   bool
		legacyKey bool
	}{
		{"vendor signal", map[string]any{"kind": "vendor"}, false, false},
		{"no signal from an older host", nil, false, false},
		{"new_api signal", map[string]any{"kind": "new_api"}, true, false},
		{"legacy sk- key without a signal", nil, true, true},
	}
	for _, tc := range cases {
		t.Run(tc.key, func(t *testing.T) {
			plugin, found := generation.Get(tc.key)
			require.True(t, found)
			require.True(t, plugin.Meta.SupportsUpstream(jsplugin.UpstreamKindNewAPI), "%s must declare new_api to be bindable to a New API channel", tc.key)
			call := func(hook string, args ...any) map[string]any {
				value, err := plugin.Engine.Call(t.Context(), hook, args...)
				require.NoError(t, err, hook)
				encoded, err := common.Marshal(value)
				require.NoError(t, err)
				var descriptor map[string]any
				require.NoError(t, common.Unmarshal(encoded, &descriptor))
				return descriptor
			}
			for _, variant := range variants {
				if variant.legacyKey && !tc.legacyKeyHeuristic {
					continue
				}
				t.Run(variant.name, func(t *testing.T) {
					apiKey := tc.vendorKey
					if variant.legacyKey {
						apiKey = "sk-legacy"
					} else if variant.gateway {
						apiKey = "sk-gateway"
					}
					authHeader := apiKey
					if variant.gateway && !variant.legacyKey {
						authHeader = "Bearer " + apiKey
					}
					ctx := map[string]any{"baseUrl": base, "apiKey": apiKey, "authHeader": authHeader, "publicTaskId": "task_pub", "requestHeaders": map[string]any{}, "files": []any{}}
					for key, value := range tc.driver {
						ctx[key] = value
					}
					if variant.upstream != nil {
						ctx["upstream"] = variant.upstream
					}
					wantSubmit, wantQuery := tc.vendorSubmit, tc.vendorQuery
					if variant.gateway {
						wantSubmit, wantQuery = tc.gatewaySubmit, tc.gatewayQuery
					}

					submit := call("buildSubmitRequest", ctx)
					assert.Equal(t, base+wantSubmit, submit["url"])
					headers, _ := submit["headers"].(map[string]any)
					authorization, _ := headers["Authorization"].(string)
					if variant.gateway {
						assert.Equal(t, "Bearer "+apiKey, authorization, "a gateway receives its own token as a Bearer header")
					} else {
						assert.True(t, strings.HasPrefix(authorization, tc.vendorAuthPrefix), "vendor Authorization %q", authorization)
					}

					queryCtx := map[string]any{"taskId": "tid", "publicTaskId": "task_pub", "action": tc.driver["action"], "model": tc.driver["model"], "upstreamModel": tc.driver["upstreamModel"], "baseUrl": base, "apiKey": apiKey, "authHeader": authHeader, "data": nil, "state": nil}
					if variant.upstream != nil {
						queryCtx["upstream"] = variant.upstream
					}
					var query map[string]any
					if plugin.Meta.FetchMode == "batch" {
						query = call("buildBatchQueryRequest", queryCtx, []any{queryCtx})
					} else {
						query = call("buildQueryRequest", queryCtx)
					}
					assert.Equal(t, base+wantQuery, query["url"])

					if tc.content == "" {
						return
					}
					contentCtx := map[string]any{"baseUrl": base, "apiKey": apiKey, "authHeader": authHeader, "artifactKey": "video", "upstreamTaskId": "tid", "data": map[string]any{}, "clientRequest": map[string]any{"method": "GET", "headers": map[string]any{}}}
					if variant.upstream != nil {
						contentCtx["upstream"] = variant.upstream
					}
					assert.Equal(t, base+tc.content, call("buildContentRequest", contentCtx)["url"])
				})
			}
		})
	}

	// A gateway's native route streams interleaved output as DashScope does.
	t.Run("alibaba asks for an interleaved image stream", func(t *testing.T) {
		plugin, found := generation.Get("alibaba")
		require.True(t, found)
		for _, variant := range []struct {
			name             string
			upstream         map[string]any
			wantResponseType string
			wantSSEHeader    bool
		}{
			{"vendor", map[string]any{"kind": "vendor"}, "sse", true},
			{"new_api", map[string]any{"kind": "new_api"}, "sse", true},
		} {
			t.Run(variant.name, func(t *testing.T) {
				value, err := plugin.Engine.Call(t.Context(), "buildSubmitRequest", map[string]any{
					"baseUrl": base, "apiKey": "key", "authHeader": "key", "publicTaskId": "task_pub", "upstream": variant.upstream,
					"model": "wan2.6-image", "upstreamModel": "wan2.6-image",
					"requestBody": map[string]any{"model": "wan2.6-image", "prompt": "a cat", "metadata": map[string]any{"upstream_mode": "sync", "parameters": map[string]any{"enable_interleave": true}}},
				})
				require.NoError(t, err)
				encoded, err := common.Marshal(value)
				require.NoError(t, err)
				var descriptor struct {
					URL          string            `json:"url"`
					ResponseType string            `json:"responseType"`
					Headers      map[string]string `json:"headers"`
				}
				require.NoError(t, common.Unmarshal(encoded, &descriptor))
				assert.Equal(t, variant.wantResponseType, descriptor.ResponseType)
				_, hasSSEHeader := descriptor.Headers["X-DashScope-Sse"]
				assert.Equal(t, variant.wantSSEHeader, hasSSEHeader)
			})
		}
	})
}

func TestSeedance88ExtendedInputs(t *testing.T) {
	plugin := loadSeedance88Plugin(t)
	for _, model := range []string{"seedance-2.5官方版", "seedance-2.0官方版", "seedance-2.0-fast官方版", "seedance-2.0-mini官方版", "SD2.0", "SD2.5"} {
		t.Run(model, func(t *testing.T) {
			body := map[string]any{"model": model, "images": []any{"https://images.example/a.png", "https://images.example/b.png"}, "metadata": map[string]any{"referenceVideos": []any{"https://media.example/v.mp4"}, "referenceAudios": []any{"https://media.example/a.wav"}}}
			decoded, err := decodeSeedance88Request(t, plugin, model, map[string]any{"kind": "json", "value": body})
			require.NoError(t, err)
			request := decoded["requestBody"].(map[string]any)
			assert.NotEmpty(t, request["prompt"])
			assert.Equal(t, body["metadata"], request["metadata"])
			assert.Equal(t, "image_to_video", decoded["action"])
		})
	}
	for _, model := range []string{"SD2.0", "SD2.5"} {
		for _, resolution := range []string{"480p", "720p", "1080p"} {
			body := map[string]any{"model": model, "prompt": "walk", "resolution": resolution}
			_, err := decodeSeedance88Request(t, plugin, model, map[string]any{"kind": "json", "value": body})
			require.NoError(t, err)
		}
	}
	for _, metadata := range []map[string]any{
		{"firstFrame": "https://images.example/a.png", "referenceVideos": []any{"https://media.example/v.mp4"}},
		{"referenceAudios": []any{"data:audio/wav;base64,AA=="}},
		{"referenceVideos": []any{"https://a.example/1", "https://a.example/2", "https://a.example/3", "https://a.example/4"}},
	} {
		_, err := decodeSeedance88Request(t, plugin, "seedance-2.0官方版", map[string]any{"kind": "json", "value": map[string]any{"prompt": "walk", "metadata": metadata}})
		require.Error(t, err)
	}
}

func TestRoutekSeedanceConvertsPlatformMediaAndPreservesGenerationParameters(t *testing.T) {
	plugin, found := jsplugin.DefaultRegistry.Generation().Get("routek-seedance")
	require.True(t, found)
	assert.Equal(t, "1.3.1", plugin.Meta.Version)
	assert.Contains(t, plugin.Meta.RequiredCapabilities, jsplugin.CapabilityMediaAssets)
	const model = "doubao-seedance-2-5"
	assets := map[string]any{
		"media_image": map[string]any{"type": "image", "url": "https://platform.example/image/source?signature=test", "fileRef": "asset_file:media_image"},
		"media_video": map[string]any{"type": "video", "url": "https://platform.example/video/source?signature=test", "fileRef": "asset_file:media_video"},
		"media_audio": map[string]any{"type": "audio", "url": "https://platform.example/audio/source?signature=test", "fileRef": "asset_file:media_audio"},
	}
	for _, tc := range []struct {
		name      string
		media     []any
		legacy    bool
		video     bool
		wantError string
	}{
		{name: "first and last frame", media: []any{map[string]any{"asset_id": "media_image", "role": "first_frame"}, map[string]any{"asset_id": "media_image", "role": "last_frame"}}},
		{name: "image and video references", media: []any{map[string]any{"asset_id": "media_image", "role": "reference_image"}, map[string]any{"asset_id": "media_video", "role": "reference_video"}}, video: true},
		// Reference audio is an audio_url entry and keeps the no-reference-video price.
		{name: "image and audio references", media: []any{map[string]any{"asset_id": "media_image", "role": "reference_image"}, map[string]any{"asset_id": "media_audio", "role": "reference_audio"}}},
		{name: "legacy text request"},
		{name: "unknown asset", media: []any{map[string]any{"asset_id": "media_other", "role": "reference_image"}}, wantError: "Media asset is unavailable"},
		{name: "wrong type", media: []any{map[string]any{"asset_id": "media_image", "role": "reference_video"}}, wantError: "requires a video"},
		{name: "audio role requires an audio asset", media: []any{map[string]any{"asset_id": "media_image", "role": "reference_audio"}}, wantError: "requires an audio"},
		// The upstream accepts this at creation and fails it later; reject it before any charge.
		{name: "audio-only reference is rejected before submission", media: []any{map[string]any{"asset_id": "media_audio", "role": "reference_audio"}}, wantError: "at least one reference image or video"},
		{name: "unknown role", media: []any{map[string]any{"asset_id": "media_image", "role": "thumbnail"}}, wantError: "Unsupported media role"},
		{name: "ambiguous legacy media", media: []any{map[string]any{"asset_id": "media_image", "role": "reference_image"}}, legacy: true, wantError: "cannot be combined"},
		{name: "invalid frame combination", media: []any{map[string]any{"asset_id": "media_image", "role": "first_frame"}, map[string]any{"asset_id": "media_video", "role": "reference_video"}}, wantError: "cannot be mixed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			request := map[string]any{"model": model, "prompt": "orbit the product", "duration": 6, "resolution": "720p", "seed": 0, "generate_audio": false, "watermark": false}
			if tc.media != nil {
				request["media"] = tc.media
			}
			if tc.legacy {
				request["images"] = []string{"https://legacy.example/image.png"}
			}
			value, err := plugin.Engine.CallPath(t.Context(), "protocols", []string{"openai_video", "decodeRequest"}, map[string]any{
				"model": model, "assets": assets, "body": map[string]any{"kind": "json", "value": request},
			})
			if tc.wantError != "" {
				require.ErrorContains(t, err, tc.wantError)
				return
			}
			require.NoError(t, err)
			encoded, err := common.Marshal(value)
			require.NoError(t, err)
			var intent map[string]any
			require.NoError(t, common.Unmarshal(encoded, &intent))
			body := intent["requestBody"].(map[string]any)
			assert.NotContains(t, body, "media")
			assert.Equal(t, float64(6), body["duration"])
			assert.Equal(t, float64(0), body["seed"])
			assert.Equal(t, false, body["generate_audio"])
			assert.Equal(t, false, body["watermark"])
			content := body["content"].([]any)
			if tc.media != nil {
				require.Len(t, content, 3)
				for i, media := range tc.media {
					entry := content[i+1].(map[string]any)
					assert.Equal(t, media.(map[string]any)["role"], entry["role"])
					if entry["role"] == "reference_audio" {
						assert.Equal(t, map[string]any{"url": "https://platform.example/audio/source?signature=test"}, entry["audio_url"])
					}
				}
			} else {
				require.Len(t, content, 1)
			}
			descriptor, err := plugin.Engine.Call(t.Context(), "buildSubmitRequest", map[string]any{"model": model, "upstreamModel": model, "requestBody": body, "baseUrl": "https://routek.ai", "apiKey": "test-key", "assets": assets})
			require.NoError(t, err)
			encoded, err = common.Marshal(descriptor)
			require.NoError(t, err)
			var submitted map[string]any
			require.NoError(t, common.Unmarshal(encoded, &submitted))
			assert.Equal(t, body, submitted["body"], "the selected driver preserves the normalized request")
			facts := callRoutekSeedanceHook(t, plugin, "extractUsage", map[string]any{"model": model, "requestBody": body})
			wantVideoInput := "none"
			if tc.video {
				wantVideoInput = "video"
			}
			assert.Equal(t, wantVideoInput, facts["video_input"])
		})
	}
}

func callRoutekSeedanceHook(t *testing.T, plugin *jsplugin.LoadedPlugin, hook string, args ...any) map[string]any {
	t.Helper()
	value, err := plugin.Engine.Call(t.Context(), hook, args...)
	require.NoError(t, err)
	encoded, err := common.Marshal(value)
	require.NoError(t, err)
	var result map[string]any
	require.NoError(t, common.Unmarshal(encoded, &result))
	return result
}

// Raw Ark content takes the same submission rule as platform media, so an
// audio-only request is refused before any charge is reserved.
func TestRoutekSeedanceRejectsAudioOnlyContentAtSubmission(t *testing.T) {
	plugin, found := jsplugin.DefaultRegistry.Generation().Get("routek-seedance")
	require.True(t, found)
	const model = "doubao-seedance-2-0-mini"
	request := map[string]any{"model": model, "prompt": "a host speaks to the camera", "duration": 5, "resolution": "720p",
		"content": []any{map[string]any{"type": "audio_url", "audio_url": map[string]any{"url": "https://media.example/voice.mp3"}, "role": "reference_audio"}}}
	_, err := plugin.Engine.CallPath(t.Context(), "protocols", []string{"openai_video", "decodeRequest"}, map[string]any{
		"model": model, "body": map[string]any{"kind": "json", "value": request},
	})
	require.ErrorContains(t, err, "at least one reference image or video")
}

func TestRoutekSeedanceBillingSecondsPreserveOutputDuration(t *testing.T) {
	plugin, found := jsplugin.DefaultRegistry.Generation().Get("routek-seedance")
	require.True(t, found)
	for _, tc := range []struct {
		model      string
		resolution string
		ratio      string
		mediaType  string
	}{
		{"doubao-seedance-2-0", "720p", "1:1", ""},
		{"doubao-seedance-2-0-260128", "1080p", "16:9", ""},
		{"doubao-seedance-2-0-fast", "720p", "9:16", "video_url"},
		{"doubao-seedance-2-0-fast-260128", "720p", "21:9", ""},
		{"doubao-seedance-2-0-mini", "720p", "4:3", "image_url"},
		{"doubao-seedance-2-0-mini-260615", "720p", "3:4", "video_url"},
		{"doubao-seedance-2-5", "1080p", "9:16", ""},
		{"doubao-seedance-2-5-260628", "720p", "16:9", "audio_url"},
	} {
		t.Run(tc.model, func(t *testing.T) {
			request := map[string]any{"prompt": "a walking cat", "duration": 6, "resolution": tc.resolution, "ratio": tc.ratio}
			if tc.mediaType != "" {
				roles := map[string]string{"image_url": "reference_image", "video_url": "reference_video", "audio_url": "reference_audio"}
				request["content"] = []any{map[string]any{"type": tc.mediaType, tc.mediaType: map[string]any{"url": "https://media.example/reference"}, "role": roles[tc.mediaType]}}
			}
			ctx := map[string]any{"model": tc.model, "upstreamModel": tc.model, "requestBody": request}
			facts := callRoutekSeedanceHook(t, plugin, "extractUsage", ctx)
			wantVideoInput := "none"
			if tc.mediaType == "video_url" {
				wantVideoInput = "video"
			}
			assert.Equal(t, map[string]any{"seconds": float64(6), "billable_seconds": float64(6), "resolution": tc.resolution, "video_input": wantVideoInput}, facts)
			schema, _ := plugin.Meta.UsageForModels(tc.model)
			assert.Equal(t, "second", schema["billable_seconds"].Unit)
			assert.True(t, schema["billable_seconds"].Aggregate)
			assert.NotContains(t, schema, "tokens", "retail price inputs stay in seconds")
			ctx["usagePurpose"] = "billing_ratios"
			value, err := plugin.Engine.Call(t.Context(), "extractUsage", ctx)
			require.NoError(t, err)
			assert.Nil(t, value, "usage facts must not become legacy pricing multipliers")
		})
	}

	t.Run("legacy models keep their per-second facts", func(t *testing.T) {
		for _, model := range []string{"sd-2.5-ch4", "SD2.0满血稳定933"} {
			ctx := map[string]any{"model": model, "requestBody": map[string]any{"prompt": "a cat", "duration": 6}}
			facts := callRoutekSeedanceHook(t, plugin, "extractUsage", ctx)
			assert.Equal(t, map[string]any{"seconds": float64(6), "resolution": "720p"}, facts)
			completed := callRoutekSeedanceHook(t, plugin, "extractUsageOnComplete", ctx, map[string]any{"status": "SUCCESS"}, map[string]any{"duration": 6, "resolution": "720p", "usage": map[string]any{"total_tokens": 216899}})
			assert.Equal(t, facts, completed)
			schema, _ := plugin.Meta.UsageForModels(model)
			assert.NotContains(t, schema, "billable_seconds")
			assert.NotContains(t, schema, "video_input")
		}
	})
}

func TestRoutekSeedanceCompletionBillingSeconds(t *testing.T) {
	plugin, found := jsplugin.DefaultRegistry.Generation().Get("routek-seedance")
	require.True(t, found)
	for _, tc := range []struct {
		name       string
		usage      any
		resolution string
		state      map[string]any
		wantTokens float64
		wantBill   bool
		status     string
	}{
		{name: "total tokens take precedence", usage: map[string]any{"total_tokens": 216899, "completion_tokens": 129600}, resolution: "720p", wantTokens: 216899, wantBill: true},
		{name: "explicit zero is measured usage", usage: map[string]any{"total_tokens": 0, "completion_tokens": 216899}, resolution: "720p", wantBill: true},
		{name: "completion tokens when total is absent", usage: map[string]any{"completion_tokens": 129600}, resolution: "720p", wantTokens: 129600, wantBill: true},
		{name: "1080p conversion", usage: map[string]any{"total_tokens": 291600}, resolution: "1080p", wantTokens: 291600, wantBill: true},
		{name: "submitted resolution survives missing result", usage: map[string]any{"total_tokens": 216899}, state: map[string]any{"billing_resolution": "720p"}, wantTokens: 216899, wantBill: true},
		{name: "no resolution is not guessed", usage: map[string]any{"total_tokens": 216899}},
		{name: "missing usage", resolution: "720p"},
		{name: "missing token fields", usage: map[string]any{}, resolution: "720p"},
		{name: "array usage", usage: []any{216899}, resolution: "720p"},
		{name: "null total does not fall back", usage: map[string]any{"total_tokens": nil, "completion_tokens": 216899}, resolution: "720p"},
		{name: "negative total does not fall back", usage: map[string]any{"total_tokens": -1, "completion_tokens": 216899}, resolution: "720p"},
		{name: "fractional total", usage: map[string]any{"total_tokens": 1.5}, resolution: "720p"},
		{name: "string total", usage: map[string]any{"total_tokens": "216899"}, resolution: "720p"},
		{name: "NaN total", usage: map[string]any{"total_tokens": math.NaN()}, resolution: "720p"},
		{name: "infinite total", usage: map[string]any{"total_tokens": math.Inf(1)}, resolution: "720p"},
		{name: "huge finite integer is retained for host saturation", usage: map[string]any{"total_tokens": 1e30}, resolution: "720p", wantTokens: 1e30, wantBill: true},
		{name: "non-success does not settle", usage: map[string]any{"total_tokens": 216899}, resolution: "720p", status: "IN_PROGRESS"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			status := tc.status
			if status == "" {
				status = "SUCCESS"
			}
			ctx := map[string]any{"model": "doubao-seedance-2-5", "state": tc.state}
			body := map[string]any{"duration": 6, "usage": tc.usage}
			if tc.resolution != "" {
				body["resolution"] = tc.resolution
			}
			facts := callRoutekSeedanceHook(t, plugin, "extractUsageOnComplete", ctx, map[string]any{"status": status}, body)
			if status != "SUCCESS" {
				assert.Empty(t, facts)
				return
			}
			assert.Equal(t, float64(6), facts["seconds"], "output duration must remain physical duration")
			if !tc.wantBill {
				assert.NotContains(t, facts, "billable_seconds", "invalid or absent usage must preserve the frozen estimate")
				return
			}
			tokensPerSecond := float64(21600)
			if tc.resolution == "1080p" {
				tokensPerSecond = 48600
			}
			assert.Equal(t, tc.wantTokens/tokensPerSecond, facts["billable_seconds"])
			assert.NotContains(t, facts, "input_seconds", "aggregate usage does not reveal physical input duration")
		})
	}
}

func TestRoutekSeedanceBillableSecondsMatchMeasuredTokenCost(t *testing.T) {
	plugin, found := jsplugin.DefaultRegistry.Generation().Get("routek-seedance")
	require.True(t, found)
	ctx := map[string]any{"model": "doubao-seedance-2-0-mini", "requestBody": map[string]any{"prompt": "a cat", "duration": 6, "resolution": "720p"}}
	estimated := callRoutekSeedanceHook(t, plugin, "extractUsage", ctx)
	submission := callRoutekSeedanceHook(t, plugin, "parseSubmitResponse", ctx, map[string]any{"body": map[string]any{"id": "upstream_test", "status": "queued"}})
	state, ok := submission["state"].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, "720p", state["billing_resolution"])
	completed := callRoutekSeedanceHook(t, plugin, "extractUsageOnComplete", map[string]any{"model": ctx["model"], "state": state}, map[string]any{"status": "SUCCESS"}, map[string]any{"duration": 6, "usage": map[string]any{"total_tokens": 216899}})
	actual := maps.Clone(estimated)
	maps.Copy(actual, completed)
	assert.Equal(t, float64(6), actual["seconds"])
	assert.InDelta(t, 10.04162037037037, actual["billable_seconds"], 1e-12)

	for _, tc := range []struct {
		name       string
		facts      map[string]any
		expression string
		wantQuota  int
	}{
		{"initial reservation", estimated, `tier("720p", u("billable_seconds") * 0.4968)`, 1266840},
		{"measured final charge", actual, `tier("720p", u("billable_seconds") * 0.4968)`, 2120188},
		{"legacy second price remains compatible", actual, `tier("720p", u("seconds") * 0.5)`, 1275000},
	} {
		t.Run(tc.name, func(t *testing.T) {
			result, err := billingexpr.ComputeTieredQuotaWithRequest(&billingexpr.BillingSnapshot{ExprString: tc.expression, ExprHash: billingexpr.ExprHashString(tc.expression), GroupRatio: 0.85, QuotaPerUnit: 500000, ExprVersion: 1, TaskUsageBilling: true}, billingexpr.TokenParams{}, billingexpr.RequestInput{Usage: tc.facts})
			require.NoError(t, err)
			assert.Equal(t, tc.wantQuota, result.ActualQuotaAfterGroup)
		})
	}
	tokenExpression := `tier("base", u("tokens") * 23 / 1000000)`
	tokenResult, err := billingexpr.ComputeTieredQuotaWithRequest(&billingexpr.BillingSnapshot{ExprString: tokenExpression, ExprHash: billingexpr.ExprHashString(tokenExpression), GroupRatio: 0.85, QuotaPerUnit: 500000, ExprVersion: 1, TaskUsageBilling: true}, billingexpr.TokenParams{}, billingexpr.RequestInput{Usage: map[string]any{"tokens": float64(216899)}})
	require.NoError(t, err)
	assert.Equal(t, 2120188, tokenResult.ActualQuotaAfterGroup)

	t.Run("provider scoped migration prices preserve upstream rate branches", func(t *testing.T) {
		for _, tc := range []struct {
			models     []string
			expression string
			rate       float64
		}{
			{[]string{"doubao-seedance-2-0", "doubao-seedance-2-0-260128"}, `u("resolution") == "1080p" ? tier("1080p", u("billable_seconds") * 2.2356) : u("resolution") == "480p" ? tier("480p", u("billable_seconds") * 0.441945) : tier("720p", u("billable_seconds") * 0.9936)`, 46},
			{[]string{"doubao-seedance-2-0-fast", "doubao-seedance-2-0-fast-260128"}, `u("resolution") == "480p" ? tier("480p", u("billable_seconds") * 0.3554775) : tier("720p", u("billable_seconds") * 0.7992)`, 37},
			{[]string{"doubao-seedance-2-0-mini", "doubao-seedance-2-0-mini-260615"}, `u("resolution") == "480p" ? tier("480p", u("billable_seconds") * 0.2209725) : tier("720p", u("billable_seconds") * 0.4968)`, 23},
			{[]string{"doubao-seedance-2-5", "doubao-seedance-2-5-260628"}, `u("resolution") == "1080p" ? (u("video_input") == "video" ? tier("1080p_reference_video", u("billable_seconds") * 2.2356) : tier("1080p", u("billable_seconds") * 3.7422)) : u("resolution") == "480p" ? (u("video_input") == "video" ? tier("480p_reference_video", u("billable_seconds") * 0.403515) : tier("480p", u("billable_seconds") * 0.672525)) : (u("video_input") == "video" ? tier("720p_reference_video", u("billable_seconds") * 0.9072) : tier("720p", u("billable_seconds") * 1.512))`, 70},
		} {
			for _, model := range tc.models {
				t.Run(model, func(t *testing.T) {
					schema, _ := plugin.Meta.UsageForModel(model)
					require.NoError(t, billing_setting.SmokeTestTaskExpr(tc.expression, schema))
					for _, resolution := range schema["resolution"].Enum {
						for _, videoInput := range []string{"none", "video"} {
							rate := tc.rate
							if tc.rate == 70 {
								if resolution == "1080p" {
									rate = 77
									if videoInput == "video" {
										rate = 46
									}
								} else if videoInput == "video" {
									rate = 42
								}
							}
							for _, tokens := range []float64{0, 216000} {
								facts := callRoutekSeedanceHook(t, plugin, "extractUsageOnComplete", map[string]any{"model": model}, map[string]any{"status": "SUCCESS"}, map[string]any{"duration": 6, "resolution": resolution, "usage": map[string]any{"total_tokens": tokens}})
								facts["video_input"] = videoInput
								for _, group := range []float64{0.8, 0.85} {
									result, err := billingexpr.ComputeTieredQuotaWithRequest(&billingexpr.BillingSnapshot{ExprString: tc.expression, ExprHash: billingexpr.ExprHashString(tc.expression), GroupRatio: group, QuotaPerUnit: 500000, TaskUsageBilling: true}, billingexpr.TokenParams{}, billingexpr.RequestInput{Usage: facts})
									require.NoError(t, err)
									wantUSD := tokens * rate / 1000000
									assert.InDelta(t, wantUSD, result.ActualQuotaBeforeGroup/500000, 1e-12, "%s/%s/%s", model, resolution, videoInput)
									assert.Equal(t, common.QuotaRound(wantUSD*500000*group), result.ActualQuotaAfterGroup)
								}
							}
						}
					}
				})
			}
		}
	})
}

func TestRoutekSeedanceAcceptsUpstreamGatewayPollStatuses(t *testing.T) {
	plugin, found := jsplugin.DefaultRegistry.Generation().Get("routek-seedance")
	require.True(t, found)
	const videoURL = "https://cdn.example/video.mp4?signature=abc%2Bdef"
	for _, tc := range []struct {
		name       string
		status     string
		id         string
		wantStatus string
		wantReason string
	}{
		{name: "observed processing response without id", status: "processing", wantStatus: "IN_PROGRESS"},
		{name: "documented running response", status: "running", wantStatus: "IN_PROGRESS"},
		{name: "gateway completed response", status: "completed", wantStatus: "SUCCESS"},
		{name: "documented succeeded response", status: "succeeded", wantStatus: "SUCCESS"},
		{name: "upstream failure", status: "failed", wantStatus: "FAILURE", wantReason: "provider rejected media"},
		{name: "unknown status with output remains unknown", status: "future_status", wantStatus: "UNKNOWN", wantReason: "Unrecognized upstream status"},
		{name: "missing status remains unknown", wantStatus: "UNKNOWN", wantReason: "Unrecognized upstream status"},
		{name: "mismatched upstream id remains unknown", status: "completed", id: "other_task", wantStatus: "UNKNOWN", wantReason: "Upstream task id mismatch"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := map[string]any{
				"content": map[string]any{}, "duration": 6, "generate_audio": false,
				"model": "doubao-seedance-2-0-fast-260128", "ratio": "16:9", "resolution": "720p", "updated_at": 1795191213,
			}
			if tc.status != "" {
				body["status"] = tc.status
			}
			if tc.id != "" {
				body["id"] = tc.id
			}
			if tc.wantStatus == "SUCCESS" || tc.status == "future_status" {
				body["content"] = map[string]any{"video_url": videoURL}
			}
			if tc.status == "failed" {
				body["error"] = map[string]any{"message": "provider rejected media"}
			}
			value, err := plugin.Engine.Call(t.Context(), "parseTaskResult", map[string]any{
				"taskId": "upstream_task", "model": "doubao-seedance-2-0-fast", "upstreamModel": "doubao-seedance-2-0-fast-260128",
			}, body, map[string]any{"status": 200})
			require.NoError(t, err)
			encoded, err := common.Marshal(value)
			require.NoError(t, err)
			var result map[string]any
			require.NoError(t, common.Unmarshal(encoded, &result))
			assert.Equal(t, tc.wantStatus, result["status"])
			if tc.wantReason != "" {
				assert.Equal(t, tc.wantReason, result["reason"])
			}
			if tc.wantStatus == "SUCCESS" {
				assert.Equal(t, videoURL, result["url"])
				assert.Equal(t, "100%", result["progress"])
			} else {
				assert.NotContains(t, result, "url")
				assert.NotContains(t, result, "progress")
			}
		})
	}
}

func TestRoutekSeedancePublicResultsUsePlatformContentURL(t *testing.T) {
	plugin, found := jsplugin.DefaultRegistry.Generation().Get("routek-seedance")
	require.True(t, found)
	for _, tc := range []struct {
		upstreamStatus string
		taskStatus     string
	}{
		{upstreamStatus: "processing", taskStatus: "IN_PROGRESS"},
		{upstreamStatus: "completed", taskStatus: "SUCCESS"},
		{upstreamStatus: "failed", taskStatus: "FAILURE"},
	} {
		t.Run(tc.upstreamStatus, func(t *testing.T) {
			const privateID = "private_upstream_task"
			const upstreamURL = "https://routek.ai/v1/videos/" + privateID + "/content?access=private-download-token"
			data := map[string]any{
				"id": privateID, "status": tc.upstreamStatus, "content": map[string]any{"video_url": upstreamURL},
				"url": upstreamURL, "video_url": upstreamURL, "download_url": upstreamURL,
				"artifacts": []any{map[string]any{"id": privateID, "url": upstreamURL}},
				"model":     "doubao-seedance-2-0-fast-260128", "duration": 6, "generate_audio": false,
				"ratio": "16:9", "resolution": "720p", "updated_at": 1795191213,
				"usage": map[string]any{"completion_tokens": 1200, "total_tokens": 1200, "upstream_url": upstreamURL},
				"error": map[string]any{"message": "Download " + upstreamURL + " for " + privateID},
			}
			task := map[string]any{"task_id": "task_public", "status": tc.taskStatus, "data": data}
			for _, surface := range []struct {
				root string
				path []string
			}{
				{root: "native", path: []string{"taskStatus"}},
				{root: "protocols", path: []string{"openai_video", "render"}},
			} {
				value, err := plugin.Engine.CallPath(t.Context(), surface.root, surface.path, map[string]any{}, task)
				require.NoError(t, err)
				encoded, err := common.Marshal(value)
				require.NoError(t, err)
				assert.NotContains(t, string(encoded), "routek.ai")
				assert.NotContains(t, string(encoded), "private-download-token")
				assert.NotContains(t, string(encoded), privateID)
				var result map[string]any
				require.NoError(t, common.Unmarshal(encoded, &result))
				assert.Equal(t, "task_public", result["id"])
				assert.Equal(t, tc.upstreamStatus, result["status"])
				assert.Equal(t, float64(6), result["duration"])
				assert.Equal(t, false, result["generate_audio"])
				assert.Equal(t, "720p", result["resolution"])
				assert.Equal(t, "16:9", result["ratio"])
				assert.Equal(t, map[string]any{"completion_tokens": float64(1200), "total_tokens": float64(1200)}, result["usage"])
				content := result["content"].(map[string]any)
				if tc.taskStatus == "SUCCESS" {
					assert.Equal(t, "/v1/videos/task_public/content", content["video_url"])
				} else {
					assert.Empty(t, content)
				}
				if tc.taskStatus == "FAILURE" {
					assert.Equal(t, map[string]any{"code": "video_generation_failed", "message": "Video generation failed"}, result["error"])
				} else {
					assert.NotContains(t, result, "error")
				}
			}
			require.Equal(t, upstreamURL, data["content"].(map[string]any)["video_url"], "presenters preserve the private snapshot for downloads")
			value, err := plugin.Engine.Call(t.Context(), "buildContentRequest", map[string]any{
				"artifactKey": "video", "upstreamTaskId": privateID, "data": data, "baseUrl": "https://routek.ai", "apiKey": "test-key",
			})
			require.NoError(t, err)
			encoded, err := common.Marshal(value)
			require.NoError(t, err)
			var request map[string]any
			require.NoError(t, common.Unmarshal(encoded, &request))
			assert.Equal(t, "https://routek.ai/v1/videos/"+privateID+"/content", request["url"])
			assert.Equal(t, "Bearer test-key", request["headers"].(map[string]any)["Authorization"])
		})
	}
}
