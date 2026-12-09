package api

import (
	"bytes"
	"cmp"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Mag1cFall/Antigravity2API/internal/antigravity"
)

// interactionRequest 为 Interactions 创建请求
type interactionRequest struct {
	Model      string          `json:"model"`
	Input      json.RawMessage `json:"input"`
	System     string          `json:"system_instruction"`
	Stream     bool            `json:"stream"`
	Store      *bool           `json:"store"`
	PreviousID string          `json:"previous_interaction_id"`
	Formats    json.RawMessage `json:"response_format"`
	MIME       string          `json:"response_mime_type"`
	Modalities []string        `json:"response_modalities"`
	Safety     []struct {
		Type      string `json:"type"`
		Threshold string `json:"threshold"`
	} `json:"safety_settings"`
	Tools      []responsesTool `json:"tools"`
	Generation struct {
		Temperature       *float64        `json:"temperature"`
		TopP              *float64        `json:"top_p"`
		TopK              *int            `json:"top_k"`
		MaxOutputTokens   *int64          `json:"max_output_tokens"`
		Seed              *int64          `json:"seed"`
		StopSequences     []string        `json:"stop_sequences"`
		ThinkingLevel     string          `json:"thinking_level"`
		ThinkingSummaries string          `json:"thinking_summaries"`
		Speech            json.RawMessage `json:"speech_config"`
		ToolChoice        json.RawMessage `json:"tool_choice"`
		Image             *struct {
			AspectRatio string `json:"aspect_ratio"`
			ImageSize   string `json:"image_size"`
		} `json:"image_config"`
	} `json:"generation_config"`
	// Background 为 true 时立即返回 in_progress 的交互，生成在后台继续，WebhookConfig 为结束时通知的地址
	Background    bool                      `json:"background"`
	WebhookConfig *interactionWebhookConfig `json:"webhook_config"`
	// CachedContent 为显式缓存的资源名
	CachedContent string `json:"cached_content"`
	// cache 为 cached_content 引用的显式缓存，stream 为后台交互写出的事件记录
	cache  *geminiCache
	stream *streamLog
}

// interactionFormat 为文本与图片的返回配置
type interactionFormat struct {
	Type        string          `json:"type"`
	MIME        string          `json:"mime_type"`
	Schema      json.RawMessage `json:"schema"`
	AspectRatio string          `json:"aspect_ratio"`
	ImageSize   string          `json:"image_size"`
}

// interactionInput 为输入内容块或执行步骤
type interactionInput struct {
	Type      string             `json:"type"`
	Text      *string            `json:"text"`
	Data      string             `json:"data"`
	URI       string             `json:"uri"`
	MIME      string             `json:"mime_type"`
	Content   []interactionInput `json:"content"`
	ID        string             `json:"id"`
	CallID    string             `json:"call_id"`
	Name      string             `json:"name"`
	Arguments json.RawMessage    `json:"arguments"`
	Result    json.RawMessage    `json:"result"`
	IsError   bool               `json:"is_error"`
	Signature string             `json:"signature"`
	// Resolution 为图片与视频的媒体分辨率，Processing 为视频的片段与帧率
	Resolution string          `json:"resolution"`
	Processing json.RawMessage `json:"processing"`
	// RemovedTools 与 AddedTools 为 system_input 步骤撤下与加入的工具
	RemovedTools []responsesTool `json:"removed_tools"`
	AddedTools   []responsesTool `json:"added_tools"`
}

// interactionRecord 为已保存交互的资源对象与请求输入步骤，inherited 为已删除或淘汰的祖先交互并入的输入步骤，stream 为后台交互的事件记录
type interactionRecord struct {
	object    json.RawMessage
	input     []json.RawMessage
	inherited []json.RawMessage
	stream    *streamLog
}

// savedInteraction 是 interactionRecord 写入续接状态库的形式
type savedInteraction struct {
	Object    json.RawMessage   `json:"object"`
	Input     []json.RawMessage `json:"input,omitempty"`
	Inherited []json.RawMessage `json:"inherited,omitempty"`
}

// MarshalJSON 把交互资源编码为 savedInteraction
func (record *interactionRecord) MarshalJSON() ([]byte, error) {
	return json.Marshal(savedInteraction{Object: record.object, Input: record.input, Inherited: record.inherited})
}

// UnmarshalJSON 从 savedInteraction 读回交互资源
func (record *interactionRecord) UnmarshalJSON(data []byte) error {
	var saved savedInteraction
	if err := json.Unmarshal(data, &saved); err != nil {
		return err
	}
	record.object, record.input, record.inherited = saved.Object, saved.Input, saved.Inherited
	return nil
}

// handleInteraction 把 Interactions 请求接入规范生成链路，previous_interaction_id 续接已保存的交互；background 时保存并返回 in_progress 的交互，生成在本请求内继续且不随客户端断开而停止，流式时客户端跟随事件记录
func (s *server) handleInteraction(w http.ResponseWriter, r *http.Request) {
	var request interactionRequest
	if err := decodeJSON(r, &request); err != nil {
		writeGeminiError(w, http.StatusBadRequest, "INVALID_ARGUMENT", err.Error())
		return
	}
	var previous responseHistory
	if request.PreviousID != "" {
		var ok bool
		if previous, ok = s.interactions.Load(request.PreviousID); !ok {
			writeGeminiError(w, http.StatusBadRequest, "INVALID_ARGUMENT", "previous_interaction_id was not found")
			return
		}
	}
	request.Tools = interactionTools(request.Tools, append(slices.Clone(previous.Steps), interactionInputSteps(request.Input)...))
	generate, err := request.toGenerateRequest(newID("int"))
	if err == nil && request.Background && request.Store != nil && !*request.Store {
		err = errors.New("store=false is incompatible with background=true")
	}
	if err == nil && request.WebhookConfig != nil {
		err = request.WebhookConfig.validate(request.Background)
	}
	if err == nil {
		err = inlineRemoteMedia(r.Context(), generate.Contents)
	}
	if err != nil {
		writeGeminiError(w, http.StatusBadRequest, "INVALID_ARGUMENT", err.Error())
		return
	}
	generate.Session = clientSession(r)
	current := cloneResponseContents(generate.Contents)
	if request.PreviousID != "" {
		generate.Contents = append(cloneResponseContents(previous.Contents), generate.Contents...)
	}
	cache, ok := s.applyGeminiCache(w, request.CachedContent, &generate)
	if !ok {
		return
	}
	request.cache = cache
	if err := resolveInteractionResults(generate.Contents); err != nil {
		writeGeminiError(w, http.StatusBadRequest, "INVALID_ARGUMENT", err.Error())
		return
	}
	client := r.Context()
	ctx := client
	generate.Unary = !request.Stream || s.fakeStream()
	if !request.Stream && !request.Background {
		var stopKeepalive func()
		w, stopKeepalive = s.nonstreamKeepalive(w)
		defer stopKeepalive()
	}
	created := time.Now().UTC().Format(time.RFC3339)
	if request.Background {
		var end func()
		ctx, end = s.startBackground(client, generate.ID)
		request.stream = newStreamLog()
		following := make(chan struct{})
		failure := &bytes.Buffer{}
		defer func() {
			s.endBackgroundInteraction(ctx, request, generate, previous, current, created, failure.Bytes())
			request.stream.finish()
			<-following
			end()
		}()
		started := interactionObject(generate, request.PreviousID, created, "in_progress", nil)
		s.storeInteraction(request, previous, current, generationResult{}, started)
		if request.Stream {
			out := w
			go func() {
				defer close(following)
				if streamHeaders(out) == nil {
					_ = request.stream.follow(client, out, -1)
				}
			}()
		} else {
			close(following)
			body, _ := json.Marshal(officialOrder("interactions", started))
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("Content-Length", strconv.Itoa(len(body)))
			w.Header().Set("Connection", "close")
			_, _ = w.Write(body)
			_ = http.NewResponseController(w).Flush()
		}
		w = &discardResponseWriter{header: http.Header{}, body: failure}
	}
	r = r.WithContext(ctx)
	start := func() (<-chan antigravity.Event, error) { return s.service.Generate(ctx, generate) }
	events, _, err := startGeneration(ctx, request.Stream, start)
	if err != nil {
		if shouldWriteRequestError(r, err) {
			writeGeminiRequestError(w, err)
		}
		if request.Background && shouldWriteRequestError(r, err) {
			_ = writeSSE(request.stream, "error", officialOrder("interactions", map[string]any{"event_type": "error", "event_id": "1", "error": map[string]any{"code": geminiErrorStatus(err), "message": publicReason(err)}}))
		}
		return
	}
	switch {
	case request.Background:
		if err := s.streamInteraction(request.stream, r, request, generate, previous, current, created, events); err != nil {
			writeGeminiRequestError(w, err)
		}
		return
	case request.Stream:
		_ = s.streamInteraction(w, r, request, generate, previous, current, created, events)
		return
	}
	result, err := consumeEvents(ctx, events, nil)
	if err != nil {
		if shouldWriteRequestError(r, err) {
			writeGeminiRequestError(w, err)
		}
		return
	}
	response := interactionObject(generate, request.PreviousID, created, interactionStatus(result), cache.usage(result.usage))
	response["steps"] = interactionSteps(result, request.Generation.ThinkingSummaries != "none")
	if request.Store == nil || *request.Store {
		s.storeInteraction(request, previous, current, result, response)
	}
	writeJSON(w, http.StatusOK, officialOrder("interactions", response))
}

// endBackgroundInteraction 在后台交互结束时把仍为 in_progress 的记录保存为终态：被取消时为 cancelled，其他情况为 failed；带 webhook_config 时发送终态事件，failure 为后台生成失败时写出的 Gemini 错误
func (s *server) endBackgroundInteraction(ctx context.Context, request interactionRequest, generate antigravity.GenerateRequest, previous responseHistory, current []antigravity.Content, created string, failure []byte) {
	record, ok := s.interactions.Interaction(generate.ID)
	if !ok {
		return
	}
	var stored struct {
		Status string `json:"status"`
	}
	_ = json.Unmarshal(record.object, &stored)
	if stored.Status == "in_progress" {
		stored.Status = "failed"
		if errors.Is(ctx.Err(), context.Canceled) {
			stored.Status = "cancelled"
		}
		s.storeInteraction(request, previous, current, generationResult{}, interactionObject(generate, request.PreviousID, created, stored.Status, nil))
	}
	if request.WebhookConfig != nil {
		sendInteractionWebhook(*request.WebhookConfig, generate.ID, stored.Status, failure)
	}
}

// discardResponseWriter 记下后台交互立即返回之后的写出
type discardResponseWriter struct {
	header http.Header
	body   *bytes.Buffer
}

func (w *discardResponseWriter) Header() http.Header            { return w.header }
func (w *discardResponseWriter) Write(data []byte) (int, error) { return w.body.Write(data) }
func (w *discardResponseWriter) WriteHeader(int)                {}

// interactionList 解析单对象或数组形式的联合字段
func interactionList[T any](raw json.RawMessage) ([]T, error) {
	value := strings.TrimSpace(string(raw))
	if value == "" || value == "null" {
		return nil, nil
	}
	var values []T
	if strings.HasPrefix(value, "[") {
		err := json.Unmarshal(raw, &values)
		return values, err
	}
	var item T
	if err := json.Unmarshal(raw, &item); err != nil {
		return nil, err
	}
	return []T{item}, nil
}

// toGenerateRequest 映射模型、输入步骤、生成参数、返回格式与工具
func (request interactionRequest) toGenerateRequest(id string) (antigravity.GenerateRequest, error) {
	generate := antigravity.GenerateRequest{ID: id, Model: strings.TrimPrefix(strings.TrimSpace(request.Model), "models/"), System: request.System}
	if generate.Model == "" {
		return generate, fmt.Errorf("model is required")
	}
	var err error
	if generate.Contents, err = interactionContents(request.Input); err != nil {
		return generate, err
	}
	generation := request.Generation
	generate.Config = antigravity.GenerationConfig{
		Temperature: generation.Temperature, TopP: generation.TopP, TopK: generation.TopK,
		MaxOutputTokens: generation.MaxOutputTokens, Seed: generation.Seed,
		StopSequences: normalizeStopSequences(generation.StopSequences), ReasoningEffort: generation.ThinkingLevel,
		HideThinking: generation.ThinkingSummaries == "none",
	}
	if generation.ThinkingSummaries != "" && generation.ThinkingSummaries != "auto" && generation.ThinkingSummaries != "none" {
		return generate, fmt.Errorf("thinking_summaries must be auto or none")
	}
	if rawJSONConfigured(generation.Speech) {
		return generate, fmt.Errorf("audio output is not supported: no model in the catalog generates audio")
	}
	formats, err := interactionList[json.RawMessage](request.Formats)
	if err != nil {
		return generate, fmt.Errorf("response_format: %w", err)
	}
	for _, raw := range formats {
		var format interactionFormat
		if err := json.Unmarshal(raw, &format); err != nil {
			return generate, fmt.Errorf("response_format: %w", err)
		}
		switch format.Type {
		case "text":
			generate.Config.ResponseModalities = append(generate.Config.ResponseModalities, "TEXT")
			if format.MIME == "" && len(format.Schema) > 0 {
				format.MIME = "application/json"
			}
			if format.MIME != "" && format.MIME != "text/plain" && format.MIME != "application/json" {
				return generate, fmt.Errorf("text mime_type must be text/plain or application/json")
			}
			if len(format.Schema) > 0 && format.MIME != "application/json" {
				return generate, fmt.Errorf("response_format.schema requires application/json")
			}
			generate.Config.ResponseMIMEType, generate.Config.ResponseSchema = format.MIME, format.Schema
		case "", "object", "array", "string", "number", "integer", "boolean", "null":
			generate.Config.ResponseModalities = append(generate.Config.ResponseModalities, "TEXT")
			generate.Config.ResponseMIMEType, generate.Config.ResponseSchema = "application/json", raw
		case "image":
			if format.MIME != "" && format.MIME != "image/jpeg" {
				return generate, fmt.Errorf("image mime_type must be image/jpeg")
			}
			generate.Config.ResponseModalities = append(generate.Config.ResponseModalities, "IMAGE")
			generate.Config.ImageConfig = &antigravity.ImageConfig{AspectRatio: format.AspectRatio, ImageSize: format.ImageSize}
		case "audio":
			return generate, fmt.Errorf("audio output is not supported: no model in the catalog generates audio")
		default:
			return generate, fmt.Errorf("unsupported response_format type %q", format.Type)
		}
	}
	if request.MIME != "" {
		generate.Config.ResponseMIMEType = request.MIME
	}
	if len(generate.Config.ResponseModalities) == 0 {
		for _, modality := range request.Modalities {
			if strings.EqualFold(modality, "audio") {
				return generate, fmt.Errorf("audio output is not supported: no model in the catalog generates audio")
			}
			generate.Config.ResponseModalities = append(generate.Config.ResponseModalities, strings.ToUpper(modality))
		}
	}
	if image := generation.Image; image != nil && generate.Config.ImageConfig == nil {
		generate.Config.ImageConfig = &antigravity.ImageConfig{AspectRatio: image.AspectRatio, ImageSize: image.ImageSize}
	}
	var safety []antigravity.SafetySetting
	for _, setting := range request.Safety {
		safety = append(safety, antigravity.SafetySetting{Category: "HARM_CATEGORY_" + setting.Type, Threshold: setting.Threshold})
	}
	generate.Config.SafetySettings = geminiSafetySettings(safety)
	tools := make([]responsesTool, 0, len(request.Tools))
	for _, tool := range request.Tools {
		switch tool.Type {
		case "function":
		case "google_search":
			tool.Type = "web_search"
		case "url_context", "google_maps", "code_execution", "computer_use", "file_search", "mcp_server", "retrieval":
			continue
		default:
			return generate, fmt.Errorf("unsupported interaction tool %q", tool.Type)
		}
		tools = append(tools, tool)
	}
	if generate.Tools, err = mapResponsesTools(tools, nil); err != nil {
		return generate, err
	}
	generate.Tools.ToolConfig, err = interactionToolChoice(generation.ToolChoice)
	return generate, err
}

// interactionToolChoice 把调用模式或 allowed_tools 映射为工具选择
func interactionToolChoice(raw json.RawMessage) (antigravity.ToolConfig, error) {
	if !rawJSONConfigured(raw) {
		return antigravity.ToolConfig{Mode: "auto"}, nil
	}
	var mode string
	var names []string
	if json.Unmarshal(raw, &mode) != nil {
		var config struct {
			AllowedTools struct {
				Mode  string   `json:"mode"`
				Tools []string `json:"tools"`
			} `json:"allowed_tools"`
		}
		if err := json.Unmarshal(raw, &config); err != nil {
			return antigravity.ToolConfig{}, fmt.Errorf("generation_config.tool_choice: %w", err)
		}
		mode, names = config.AllowedTools.Mode, config.AllowedTools.Tools
	}
	switch mode {
	case "", "auto":
		mode = "auto"
	case "any":
		mode = "required"
	case "none", "validated":
	default:
		return antigravity.ToolConfig{}, fmt.Errorf("unsupported generation_config.tool_choice %q", mode)
	}
	return antigravity.ToolConfig{Mode: mode, AllowedFunctionNames: names}, nil
}

// interactionContents 按输入步骤顺序转换内容，合并相邻同角色的内容，思考签名接到其后的模型内容；system_input 的正文写成 system-reminder 放进下一个 user 消息，之后没有 user 消息时作为末尾的 user 消息
func interactionContents(raw json.RawMessage) ([]antigravity.Content, error) {
	var text string
	if json.Unmarshal(raw, &text) == nil {
		if strings.TrimSpace(text) == "" {
			return nil, nil
		}
		return []antigravity.Content{{Role: antigravity.RoleUser, Parts: []antigravity.Part{{Text: text}}}}, nil
	}
	items, err := interactionList[interactionInput](raw)
	if err != nil {
		return nil, fmt.Errorf("input: %w", err)
	}
	var contents []antigravity.Content
	var reminders []antigravity.Part
	pendingSignature := ""
	for _, item := range items {
		role := antigravity.RoleUser
		var parts []antigravity.Part
		switch item.Type {
		case "system_input":
			texts := make([]string, 0, len(item.Content))
			for _, content := range item.Content {
				if content.Type != "text" || content.Text == nil {
					return nil, fmt.Errorf("system_input content must be text")
				}
				texts = append(texts, *content.Text)
			}
			if text := strings.Join(texts, "\n"); strings.TrimSpace(text) != "" {
				reminders = append(reminders, systemReminder(text))
			}
			continue
		case "user_input", "model_output":
			if item.Type == "model_output" {
				role = antigravity.RoleAssistant
			}
			for _, content := range item.Content {
				mapped, err := content.parts()
				if err != nil {
					return nil, err
				}
				parts = append(parts, mapped...)
			}
		case "function_call":
			if item.ID == "" || item.Name == "" || len(item.Arguments) == 0 {
				return nil, fmt.Errorf("function_call requires id, name and arguments")
			}
			role = antigravity.RoleAssistant
			parts = []antigravity.Part{{FunctionCall: &antigravity.FunctionCall{ID: item.ID, Name: item.Name, Arguments: item.Arguments, ThoughtSignature: pendingSignature}, ThoughtSignature: pendingSignature}}
			pendingSignature = ""
		case "function_result":
			if item.CallID == "" || len(item.Result) == 0 {
				return nil, fmt.Errorf("function_result requires call_id and result")
			}
			content, media, err := functionResultContent(item.Result, interactionResultParts)
			if err != nil {
				return nil, fmt.Errorf("function_result: %w", err)
			}
			if item.IsError {
				content = json.RawMessage(`{"error":` + string(content) + `}`)
			}
			role = antigravity.RoleTool
			parts = []antigravity.Part{{FunctionResult: &antigravity.FunctionResult{ID: item.CallID, Name: item.Name, Content: content, Parts: media}}}
		case "thought":
			role = antigravity.RoleAssistant
			if item.Signature != "" {
				pendingSignature = item.Signature
			}
		case "google_search_call", "google_search_result", "url_context_call", "url_context_result", "code_execution_call", "code_execution_result",
			"google_maps_call", "google_maps_result", "file_search_call", "file_search_result",
			"mcp_server_tool_call", "mcp_server_tool_result", "retrieval_call", "retrieval_result", "processing_call", "processing_result":
			continue
		default:
			if parts, err = item.parts(); err != nil {
				return nil, err
			}
		}
		if len(parts) == 0 {
			continue
		}
		if role == antigravity.RoleUser && len(reminders) > 0 {
			parts, reminders = append(reminders, parts...), nil
		}
		if pendingSignature != "" {
			if role == antigravity.RoleAssistant {
				parts[0].ThoughtSignature = pendingSignature
			} else if len(contents) > 0 && contents[len(contents)-1].Role == antigravity.RoleAssistant {
				contents[len(contents)-1].Parts = append(contents[len(contents)-1].Parts, antigravity.Part{ThoughtSignature: pendingSignature})
			}
			pendingSignature = ""
		}
		if len(contents) > 0 && contents[len(contents)-1].Role == role {
			contents[len(contents)-1].Parts = append(contents[len(contents)-1].Parts, parts...)
		} else {
			contents = append(contents, antigravity.Content{Role: role, Parts: parts})
		}
	}
	if pendingSignature != "" && len(contents) > 0 && contents[len(contents)-1].Role == antigravity.RoleAssistant {
		contents[len(contents)-1].Parts = append(contents[len(contents)-1].Parts, antigravity.Part{ThoughtSignature: pendingSignature})
	}
	return appendTrailingReminders(contents, reminders), nil
}

// interactionTools 返回按步骤中 system_input 的 removed_tools 与 added_tools 依次增删后的工具，同一步骤先撤下再加入
func interactionTools(tools []responsesTool, steps []json.RawMessage) []responsesTool {
	tools = slices.Clone(tools)
	for _, raw := range steps {
		var step interactionInput
		if json.Unmarshal(raw, &step) != nil || step.Type != "system_input" {
			continue
		}
		for _, removed := range append(slices.Clone(step.RemovedTools), step.AddedTools...) {
			tools = slices.DeleteFunc(tools, func(tool responsesTool) bool { return sameInteractionTool(tool, removed) })
		}
		tools = append(tools, step.AddedTools...)
	}
	return tools
}

// sameInteractionTool 判断两个工具是否为同一工具：函数工具按函数名，内置工具按类型
func sameInteractionTool(a, b responsesTool) bool {
	if a.Type == "function" || b.Type == "function" {
		return a.Type == b.Type && a.Name == b.Name
	}
	return a.Type == b.Type
}

// interactionResultParts 转换函数结果中的媒体内容块
func interactionResultParts(raw json.RawMessage) ([]antigravity.Part, error) {
	items, err := interactionList[interactionInput](raw)
	if err != nil {
		return nil, err
	}
	var parts []antigravity.Part
	for _, item := range items {
		mapped, err := item.parts()
		if err != nil {
			return nil, err
		}
		parts = append(parts, mapped...)
	}
	return parts, nil
}

// parts 复用 Gemini 的文本、内联媒体与文件 URI 输入映射，resolution 写为媒体分辨率，processing 对象写为视频片段与帧率
func (content interactionInput) parts() ([]antigravity.Part, error) {
	var part geminiPart
	if content.Resolution != "" {
		part.MediaResolution, _ = json.Marshal(map[string]string{"level": "MEDIA_RESOLUTION_" + strings.ToUpper(content.Resolution)})
	}
	var processing struct {
		StartOffset string   `json:"start_offset"`
		EndOffset   string   `json:"end_offset"`
		FPS         *float64 `json:"fps"`
	}
	if json.Unmarshal(content.Processing, &processing) == nil {
		metadata := map[string]any{}
		if processing.StartOffset != "" {
			metadata["startOffset"] = processing.StartOffset
		}
		if processing.EndOffset != "" {
			metadata["endOffset"] = processing.EndOffset
		}
		if processing.FPS != nil {
			metadata["fps"] = *processing.FPS
		}
		if len(metadata) > 0 {
			part.VideoMetadata, _ = json.Marshal(metadata)
		}
	}
	switch content.Type {
	case "text":
		if content.Text == nil {
			return nil, fmt.Errorf("text content requires text")
		}
		part.Text = content.Text
	case "image", "audio", "video", "document":
		if (content.Data == "") == (content.URI == "") {
			return nil, fmt.Errorf("%s content requires exactly one of data or uri", content.Type)
		}
		if content.Data != "" {
			mimeType := content.MIME
			if mimeType == "" {
				data, err := decodeBase64Flexible(content.Data)
				if err != nil {
					return nil, fmt.Errorf("%s data: %w", content.Type, err)
				}
				mimeType = detectMediaType("", data)
			}
			part.InlineData = &geminiBlobPart{MIMEType: mimeType, Data: content.Data}
		} else {
			part.FileData, _ = json.Marshal(map[string]string{"mimeType": content.MIME, "fileUri": content.URI})
		}
	default:
		return nil, fmt.Errorf("unsupported input type %q", content.Type)
	}
	parts, _, err := mapGeminiParts([]geminiPart{part})
	return parts, err
}

// resolveInteractionResults 按完整调用历史补齐函数结果的函数名
func resolveInteractionResults(contents []antigravity.Content) error {
	calls := make(map[string]string)
	for _, content := range contents {
		for _, part := range content.Parts {
			if part.FunctionCall != nil {
				calls[part.FunctionCall.ID] = part.FunctionCall.Name
			}
			if result := part.FunctionResult; result != nil {
				name := cmp.Or(calls[result.ID], result.Name)
				if name == "" || result.Name != "" && result.Name != name {
					return fmt.Errorf("function result %q must match a preceding function call", result.ID)
				}
				result.Name = name
			}
		}
	}
	return nil
}

// interactionObject 构造交互资源的标识、状态与用量
func interactionObject(request antigravity.GenerateRequest, previousID, created, status string, usage *antigravity.Usage) map[string]any {
	object := map[string]any{
		"id": request.ID, "object": "interaction", "model": request.Model,
		"created": created, "updated": time.Now().UTC().Format(time.RFC3339), "status": status,
	}
	if previousID != "" {
		object["previous_interaction_id"] = previousID
	}
	if usage != nil {
		object["usage"] = map[string]any{
			"total_input_tokens": usage.InputTokens, "total_cached_tokens": usage.CachedTokens, "total_output_tokens": usage.OutputTokens,
			"total_thought_tokens": usage.ReasoningTokens, "total_tokens": usage.TotalTokens,
		}
	}
	return object
}

// interactionStatus 把生成终态换成交互状态：有函数调用为 requires_action，非正常结束为 incomplete
func interactionStatus(result generationResult) string {
	switch openAIFinishReason(result.finishReason, len(result.toolCalls) > 0) {
	case "length":
		return "incomplete"
	case "tool_calls":
		return "requires_action"
	}
	return "completed"
}

// interactionStep 把一个规范事件投影为步骤与流式增量
func interactionStep(event antigravity.Event) (map[string]any, map[string]any) {
	var content map[string]any
	switch event.Kind {
	case antigravity.EventText:
		content = map[string]any{"type": "text", "text": event.Text}
	case antigravity.EventReasoning:
		content = map[string]any{"type": "text", "text": event.Text}
		step := map[string]any{"type": "thought", "summary": []map[string]any{content}}
		if event.ThoughtSignature != "" {
			step["signature"] = event.ThoughtSignature
		}
		return step, map[string]any{"type": "thought_summary", "content": content}
	case antigravity.EventThoughtSignature:
		return map[string]any{"type": "thought", "signature": event.ThoughtSignature}, map[string]any{"type": "thought_signature", "signature": event.ThoughtSignature}
	case antigravity.EventToolCall:
		call := event.ToolCall
		return map[string]any{"type": "function_call", "id": call.ID, "name": call.Name, "arguments": call.Arguments}, nil
	case antigravity.EventMedia:
		kind, _, _ := strings.Cut(event.Media.MIME, "/")
		if kind != "image" && kind != "audio" && kind != "video" {
			kind = "document"
		}
		content = map[string]any{"type": kind, "mime_type": event.Media.MIME, "data": base64.StdEncoding.EncodeToString(event.Media.Data)}
	}
	if content == nil {
		return nil, nil
	}
	return map[string]any{"type": "model_output", "content": []map[string]any{content}}, content
}

// interactionCallStream 返回函数调用步骤的 step.start 内容与 arguments_delta 增量，start 带空参数对象，增量以 JSON 字符串携带完整参数
func interactionCallStream[V any](step map[string]V) (map[string]any, map[string]any) {
	start := make(map[string]any, len(step))
	for key, value := range step {
		start[key] = value
	}
	start["arguments"] = map[string]any{}
	arguments, _ := json.Marshal(step["arguments"])
	return start, map[string]any{"type": "arguments_delta", "arguments": string(arguments)}
}

// interactionEvents 返回要输出的事件：正文、媒体与函数调用的签名先作为思考步骤，不要求思考摘要时思考只保留签名
func interactionEvents(event antigravity.Event, summaries bool) []antigravity.Event {
	if event.Kind == antigravity.EventReasoning && !summaries {
		if event.ThoughtSignature == "" {
			return nil
		}
		event = antigravity.Event{Kind: antigravity.EventThoughtSignature, ThoughtSignature: event.ThoughtSignature}
	}
	signature := event.ThoughtSignature
	switch event.Kind {
	case antigravity.EventToolCall:
		signature = cmp.Or(event.ToolCall.ThoughtSignature, signature)
	case antigravity.EventText, antigravity.EventMedia:
	default:
		signature = ""
	}
	if signature != "" {
		return []antigravity.Event{{Kind: antigravity.EventThoughtSignature, ThoughtSignature: signature}, event}
	}
	return []antigravity.Event{event}
}

// interactionSteps 汇总最终采用的上游尝试的完整步骤，相邻同类的模型输出与思考合并，搜索来源写入正文 text 内容的 annotations
func interactionSteps(result generationResult, summaries bool) []map[string]any {
	steps := make([]map[string]any, 0)
	for _, original := range mergedTextEvents(currentAttempt(result.events)) {
		for _, event := range interactionEvents(original, summaries) {
			step, _ := interactionStep(event)
			if step == nil {
				continue
			}
			if len(steps) == 0 || step["type"] != steps[len(steps)-1]["type"] || step["type"] == "function_call" {
				steps = append(steps, step)
				continue
			}
			previous := steps[len(steps)-1]
			field := "content"
			if step["type"] == "thought" {
				field = "summary"
			}
			items, _ := step[field].([]map[string]any)
			prior, _ := previous[field].([]map[string]any)
			for _, item := range items {
				if len(prior) > 0 && item["type"] == "text" && prior[len(prior)-1]["type"] == "text" {
					prior[len(prior)-1]["text"] = prior[len(prior)-1]["text"].(string) + item["text"].(string)
				} else {
					prior = append(prior, item)
				}
			}
			if len(prior) > 0 {
				previous[field] = prior
			}
			if signature, ok := step["signature"]; ok {
				previous["signature"] = signature
			}
		}
	}
	if result.grounding != nil {
		for _, step := range steps {
			contents, _ := step["content"].([]map[string]any)
			for _, content := range contents {
				if text, ok := content["text"].(string); ok {
					if annotations := interactionAnnotations(text, result.grounding); len(annotations) > 0 {
						content["annotations"] = annotations
					}
				}
			}
		}
	}
	return steps
}

// streamInteraction 按 Interactions 流式事件协议写出步骤与终态并返回生成错误
// 独立签名暂存、搜索标注与后台 event_id 规则见 docs/protocol.md「Interactions」
func (s *server) streamInteraction(w http.ResponseWriter, r *http.Request, request interactionRequest, generate antigravity.GenerateRequest, previous responseHistory, current []antigravity.Content, created string, events <-chan antigravity.Event) error {
	stream, err := openStream(w, sseHeartbeat)
	defer stream.stop()
	if err != nil {
		return nil
	}
	w = stream
	sequence := 0
	send := func(kind string, value map[string]any) error {
		value["event_type"] = kind
		if request.Background {
			sequence++
			value["event_id"] = strconv.Itoa(sequence)
		}
		return writeSSE(w, kind, officialOrder("interactions", value))
	}
	if err := send("interaction.created", map[string]any{"interaction": interactionObject(generate, request.PreviousID, created, "in_progress", nil)}); err != nil {
		return nil
	}
	index := -1
	active := ""
	closeStep := func() error {
		if active == "" {
			return nil
		}
		active = ""
		return send("step.stop", map[string]any{"index": index})
	}
	summaries := request.Generation.ThinkingSummaries != "none"
	var text strings.Builder
	var held []antigravity.Event
	write := func(original antigravity.Event) error {
		for _, event := range interactionEvents(original, summaries) {
			step, delta := interactionStep(event)
			if step == nil {
				continue
			}
			kind := step["type"].(string)
			if active != kind || kind == "function_call" {
				if err := closeStep(); err != nil {
					return err
				}
				index++
				active = kind
				start := map[string]any{"type": kind}
				switch kind {
				case "model_output":
					start["content"] = []any{}
				case "thought":
					start["summary"] = []any{}
				case "function_call":
					start, delta = interactionCallStream(step)
				}
				if err := send("step.start", map[string]any{"index": index, "step": start}); err != nil {
					return err
				}
				text.Reset()
			}
			if delta != nil {
				if delta["type"] == "text" {
					text.WriteString(delta["text"].(string))
				} else {
					text.Reset()
				}
				if err := send("step.delta", map[string]any{"index": index, "delta": delta}); err != nil {
					return err
				}
			}
		}
		return nil
	}
	result, err := consumeEvents(r.Context(), events, func(event antigravity.Event) error {
		switch {
		case event.Kind == antigravity.EventGrounding && text.Len() > 0:
			if annotations := interactionAnnotations(text.String(), event.Grounding); len(annotations) > 0 {
				return send("step.delta", map[string]any{"index": index, "delta": map[string]any{"type": "text_annotation_delta", "annotations": annotations}})
			}
			return nil
		case event.Kind == antigravity.EventThoughtSignature && text.Len() > 0:
			held = append(held, event)
			return nil
		case event.Kind == antigravity.EventRestart:
			held = nil
			return closeStep()
		}
		for _, signature := range held {
			if err := write(signature); err != nil {
				return err
			}
		}
		held = nil
		return write(event)
	})
	if err != nil {
		if shouldWriteRequestError(r, err) {
			send("error", map[string]any{"error": map[string]any{"code": geminiErrorStatus(err), "message": publicReason(err)}})
		}
		return err
	}
	if err := closeStep(); err != nil {
		return nil
	}
	completed := interactionObject(generate, request.PreviousID, created, interactionStatus(result), request.cache.usage(result.usage))
	if request.Store == nil || *request.Store {
		s.storeInteraction(request, previous, current, result, completed)
	}
	send("interaction.completed", map[string]any{"interaction": completed})
	return nil
}

// storeInteraction 保存续接上下文与可检索的交互资源，对象不含步骤时按生成结果补齐
func (s *server) storeInteraction(request interactionRequest, previous responseHistory, current []antigravity.Content, result generationResult, object map[string]any) {
	stored := maps.Clone(object)
	if _, ok := stored["steps"]; !ok {
		stored["steps"] = interactionSteps(result, request.Generation.ThinkingSummaries != "none")
	}
	encoded, _ := json.Marshal(officialOrder("interactions", stored))
	id, _ := object["id"].(string)
	s.interactions.Store(id, previous, result, responseState{Contents: current, Interaction: &interactionRecord{object: encoded, input: interactionInputSteps(request.Input), stream: request.stream}})
}

// Interaction 返回已保存的交互资源
func (store *responseStateStore) Interaction(id string) (*interactionRecord, bool) {
	store.mu.Lock()
	defer store.mu.Unlock()
	state, exists := store.stateLocked(id)
	return state.Interaction, exists && state.Interaction != nil
}

// interactionInputSteps 把请求输入整理为输入步骤，连续的内容块合并为一个 user_input 步骤
func interactionInputSteps(raw json.RawMessage) []json.RawMessage {
	var text string
	if json.Unmarshal(raw, &text) == nil {
		step, _ := json.Marshal(map[string]any{"type": "user_input", "content": []map[string]any{{"type": "text", "text": text}}})
		return []json.RawMessage{step}
	}
	items, _ := interactionList[json.RawMessage](raw)
	steps := make([]json.RawMessage, 0, len(items))
	var content []json.RawMessage
	flush := func() {
		if len(content) > 0 {
			step, _ := json.Marshal(map[string]any{"type": "user_input", "content": content})
			steps = append(steps, step)
			content = nil
		}
	}
	for _, item := range items {
		switch responsesItemType(item) {
		case "text", "image", "audio", "video", "document":
			content = append(content, item)
		default:
			flush()
			steps = append(steps, item)
		}
	}
	flush()
	return steps
}

// handleInteractionGet 返回已保存的交互，include_input 时在步骤前加入请求输入，stream 时后台交互从事件记录跟随到结束，其他交互按流式事件重放
func (s *server) handleInteractionGet(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	record, ok := s.interactions.Interaction(id)
	if !ok {
		writeInteractionNotFound(w, id)
		return
	}
	query := r.URL.Query()
	if stream, _ := strconv.ParseBool(query.Get("stream")); stream {
		if record.stream == nil {
			replayInteraction(w, record.object, query.Get("last_event_id"))
			return
		}
		after := 0
		if value := query.Get("last_event_id"); value != "" {
			sequence, err := strconv.Atoi(value)
			if err != nil || sequence < 1 {
				writeGeminiError(w, http.StatusBadRequest, "INVALID_ARGUMENT", fmt.Sprintf("last_event_id %q was not found", value))
				return
			}
			after = sequence
		}
		if streamHeaders(w) == nil {
			_ = record.stream.follow(r.Context(), w, after-1)
		}
		return
	}
	if include, _ := strconv.ParseBool(query.Get("include_input")); include && len(record.input) > 0 {
		var fields map[string]json.RawMessage
		var steps []json.RawMessage
		json.Unmarshal(record.object, &fields)
		json.Unmarshal(fields["steps"], &steps)
		fields["steps"], _ = json.Marshal(append(slices.Clone(record.input), steps...))
		writeJSON(w, http.StatusOK, officialOrder("interactions", fields))
		return
	}
	writeJSON(w, http.StatusOK, record.object)
}

// handleInteractionDelete 终止进行中的后台交互并删除已保存的交互，之后不能再作为 previous_interaction_id
func (s *server) handleInteractionDelete(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	s.stopBackground(id)
	if _, ok := s.interactions.Interaction(id); !ok || !s.interactions.Delete(id) {
		writeInteractionNotFound(w, id)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{})
}

// handleInteractionCancel 停止进行中的后台交互并返回保存的交互
func (s *server) handleInteractionCancel(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	s.stopBackground(id)
	record, ok := s.interactions.Interaction(id)
	if !ok {
		writeInteractionNotFound(w, id)
		return
	}
	writeJSON(w, http.StatusOK, record.object)
}

// replayInteraction 按创建时的流式事件格式重放已保存的交互，只输出 last_event_id 之后的事件
func replayInteraction(w http.ResponseWriter, object json.RawMessage, lastEventID string) {
	type replayEvent struct {
		kind  string
		value map[string]any
	}
	var fields map[string]json.RawMessage
	var steps []map[string]json.RawMessage
	json.Unmarshal(object, &fields)
	json.Unmarshal(fields["steps"], &steps)
	delete(fields, "steps")
	created := maps.Clone(fields)
	created["status"] = json.RawMessage(`"in_progress"`)
	delete(created, "usage")
	events := []replayEvent{{"interaction.created", map[string]any{"interaction": created}}}
	for index, step := range steps {
		var kind string
		json.Unmarshal(step["type"], &kind)
		switch kind {
		case "model_output":
			var content []json.RawMessage
			json.Unmarshal(step["content"], &content)
			events = append(events, replayEvent{"step.start", map[string]any{"index": index, "step": map[string]any{"type": kind, "content": []any{}}}})
			for _, item := range content {
				var delta map[string]json.RawMessage
				json.Unmarshal(item, &delta)
				annotations, annotated := delta["annotations"]
				delete(delta, "annotations")
				events = append(events, replayEvent{"step.delta", map[string]any{"index": index, "delta": delta}})
				if annotated {
					events = append(events, replayEvent{"step.delta", map[string]any{"index": index, "delta": map[string]any{"type": "text_annotation_delta", "annotations": annotations}}})
				}
			}
		case "thought":
			var summary []json.RawMessage
			json.Unmarshal(step["summary"], &summary)
			events = append(events, replayEvent{"step.start", map[string]any{"index": index, "step": map[string]any{"type": kind, "summary": []any{}}}})
			for _, item := range summary {
				events = append(events, replayEvent{"step.delta", map[string]any{"index": index, "delta": map[string]any{"type": "thought_summary", "content": item}}})
			}
			if signature, ok := step["signature"]; ok {
				events = append(events, replayEvent{"step.delta", map[string]any{"index": index, "delta": map[string]any{"type": "thought_signature", "signature": signature}}})
			}
		case "function_call":
			start, delta := interactionCallStream(step)
			events = append(events, replayEvent{"step.start", map[string]any{"index": index, "step": start}}, replayEvent{"step.delta", map[string]any{"index": index, "delta": delta}})
		default:
			events = append(events, replayEvent{"step.start", map[string]any{"index": index, "step": step}})
		}
		events = append(events, replayEvent{"step.stop", map[string]any{"index": index}})
	}
	events = append(events, replayEvent{"interaction.completed", map[string]any{"interaction": fields}})
	start := 0
	if lastEventID != "" {
		sequence, err := strconv.Atoi(lastEventID)
		if err != nil || sequence < 1 || sequence > len(events) {
			writeGeminiError(w, http.StatusBadRequest, "INVALID_ARGUMENT", fmt.Sprintf("last_event_id %q was not found", lastEventID))
			return
		}
		start = sequence
	}
	if err := streamHeaders(w); err != nil {
		return
	}
	for sequence := start; sequence < len(events); sequence++ {
		event := events[sequence]
		event.value["event_type"] = event.kind
		event.value["event_id"] = strconv.Itoa(sequence + 1)
		if err := writeSSE(w, event.kind, officialOrder("interactions", event.value)); err != nil {
			return
		}
	}
}

// writeInteractionNotFound 返回交互不存在的 404
func writeInteractionNotFound(w http.ResponseWriter, id string) {
	writeGeminiError(w, http.StatusNotFound, "NOT_FOUND", fmt.Sprintf("interaction %q was not found", id))
}
