package api

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/Mag1cFall/Antigravity2API/internal/antigravity"
)

// imageToolName 为 Responses image_generation 工具声明给模型的函数名
const imageToolName = "image_generation"

// imageToolDeclaration 为 image_generation 工具声明给模型的函数
var imageToolDeclaration = antigravity.FunctionDeclaration{
	Name:        imageToolName,
	Description: "Generate an image from a detailed description, or edit the images the user attached. The image is shown to the user.",
	Parameters:  json.RawMessage(`{"type":"object","properties":{"prompt":{"type":"string","description":"Detailed description of the image to generate or of the edit to apply"}},"required":["prompt"]}`),
}

// hostedImages 在请求带 image_generation 工具时将模型对该工具的调用替换为图像生成模型输出的图片事件
// 从首个调用起暂存到文本生成结束且无错误后再请求图像模型；规则见 docs/protocol.md「API 投影」
func (s *server) hostedImages(ctx context.Context, tools []responsesTool, session string, contents []antigravity.Content, events <-chan antigravity.Event) <-chan antigravity.Event {
	index := slices.IndexFunc(tools, func(tool responsesTool) bool { return tool.Type == "image_generation" })
	if index < 0 {
		return events
	}
	out := make(chan antigravity.Event)
	go func() {
		defer close(out)
		send := func(items []antigravity.Event) bool {
			for _, item := range items {
				select {
				case out <- item:
				case <-ctx.Done():
					return false
				}
			}
			return true
		}
		var pending []antigravity.Event
		for event := range events {
			if len(pending) > 0 || event.Kind == antigravity.EventToolCall && event.ToolCall.Name == imageToolName {
				pending = append(pending, event)
			} else if !send([]antigravity.Event{event}) {
				return
			}
		}
		failed := slices.ContainsFunc(pending, func(event antigravity.Event) bool { return event.Kind == antigravity.EventError })
		for _, event := range pending {
			replaced := []antigravity.Event{event}
			if !failed && event.Kind == antigravity.EventToolCall && event.ToolCall.Name == imageToolName {
				replaced = s.hostedImage(ctx, tools[index], session, contents, event.ToolCall.Arguments)
			}
			if !send(replaced) {
				return
			}
		}
	}()
	return out
}

// hostedImage 以调用参数中的提示词与最近一条 user 消息中的图片请求图像生成模型，返回不带签名的图片事件
func (s *server) hostedImage(ctx context.Context, tool responsesTool, session string, contents []antigravity.Content, arguments json.RawMessage) []antigravity.Event {
	var call struct {
		Prompt string `json:"prompt"`
	}
	json.Unmarshal(arguments, &call)
	models, err := s.service.Models(ctx)
	if err != nil {
		return []antigravity.Event{{Kind: antigravity.EventError, Err: err}}
	}
	config, _, err := openAIImageConfig(tool.Size, tool.Quality)
	if err != nil {
		return []antigravity.Event{{Kind: antigravity.EventError, Err: fmt.Errorf("image_generation tool: %w", err)}}
	}
	parts := []antigravity.Part{{Text: call.Prompt}}
	for index := len(contents) - 1; index >= 0; index-- {
		if contents[index].Role != antigravity.RoleUser {
			continue
		}
		for _, part := range contents[index].Parts {
			if part.InlineData != nil && strings.HasPrefix(part.InlineData.MIME, "image/") {
				parts = append(parts, antigravity.Part{InlineData: part.InlineData})
			}
		}
		break
	}
	if rawJSONConfigured(tool.InputImageMask) {
		mask, err := imageGenerationMask(ctx, tool.InputImageMask)
		if err != nil {
			return []antigravity.Event{{Kind: antigravity.EventError, Err: fmt.Errorf("image_generation tool: %w", err)}}
		}
		parts = append(parts, antigravity.Part{InlineData: &antigravity.Blob{MIME: "image/png", Data: mask}}, antigravity.Part{Text: imageEditMaskInstruction})
	}
	result, err := s.generateResult(ctx, antigravity.GenerateRequest{
		ID: newID("ig"), Model: cmp.Or(catalogModel(models, "image_generation"), antigravity.DefaultImageModel), Session: session,
		Contents: []antigravity.Content{{Role: antigravity.RoleUser, Parts: parts}},
		Config:   antigravity.GenerationConfig{ResponseModalities: []string{"IMAGE"}, ImageConfig: config},
	})
	if err == nil && len(result.media) == 0 {
		err = fmt.Errorf("the image model returned no image: finish reason %s", result.finishReason)
	}
	if err != nil {
		return []antigravity.Event{{Kind: antigravity.EventError, Err: err}}
	}
	events := make([]antigravity.Event, 0, len(result.media))
	for _, media := range result.media {
		events = append(events, antigravity.Event{Kind: antigravity.EventMedia, Media: &media})
	}
	return events
}

// imageGenerationMask 读取 input_image_mask 的 image_url 或 file_id 指向的 PNG 并转换为编辑遮罩
func imageGenerationMask(ctx context.Context, raw json.RawMessage) ([]byte, error) {
	var mask struct {
		ImageURL string `json:"image_url"`
		FileID   string `json:"file_id"`
	}
	if err := json.Unmarshal(raw, &mask); err != nil {
		return nil, fmt.Errorf("input_image_mask: %w", err)
	}
	parts := []antigravity.Part{{File: &antigravity.FileRef{ID: mask.FileID}}}
	if mask.ImageURL != "" {
		part, err := mediaURLPart(mask.ImageURL, "", "")
		if err != nil {
			return nil, fmt.Errorf("input_image_mask: %w", err)
		}
		parts[0] = part
	}
	if err := inlineRemoteParts(ctx, parts, map[string]*antigravity.Blob{}); err != nil {
		return nil, fmt.Errorf("input_image_mask: %w", err)
	}
	if parts[0].InlineData == nil {
		return nil, fmt.Errorf("input_image_mask must be a PNG image")
	}
	return imageEditMask(parts[0].InlineData.Data)
}

// generateResult 完成一次生成并返回汇总结果
func (s *server) generateResult(ctx context.Context, request antigravity.GenerateRequest) (generationResult, error) {
	request.Unary = true
	events, err := s.service.Generate(ctx, request)
	if err != nil {
		return generationResult{}, err
	}
	return consumeEvents(ctx, events, nil)
}
