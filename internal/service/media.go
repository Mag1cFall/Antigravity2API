package service

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/Mag1cFall/Antigravity2API/internal/antigravity"
	"github.com/Mag1cFall/Antigravity2API/internal/balancer"
	"github.com/Mag1cFall/Antigravity2API/internal/prompt"
	"github.com/Mag1cFall/Antigravity2API/internal/requestdb"
	"github.com/Mag1cFall/Antigravity2API/internal/tokencount"
)

// transcriptionURL 为语音转写双向流在账本中记录的地址
const transcriptionURL = "https://aicode.googleapis.com/google.gca.aicode.v1alpha.PredictionService/BidiGenerateContent"

// upstreamCall 以选定账户与其目录条目发出一次上游请求
type upstreamCall func(deadline context.Context, current *account, model antigravity.CatalogModel) (<-chan antigravity.Event, *antigravity.Exchange, error)

// transcribeAudio 经账户客户端转写音频，供单测替换为缩短节拍的替身
var transcribeAudio = func(client *antigravity.Client, ctx context.Context, model string, pcm []byte, progress func()) (antigravity.Transcription, error) {
	return client.Transcribe(ctx, model, pcm, progress)
}

// wantsImage 判断客户端是否要求输出图片
func wantsImage(config antigravity.GenerationConfig) bool {
	return slices.ContainsFunc(config.ResponseModalities, func(modality string) bool { return strings.EqualFold(modality, "IMAGE") })
}

// generateMedia 按用途模型完成生成：图像模型发 image_gen 的 generateContent，转写模型把请求中的音频经 aicode 双向流转写为正文，Tab 补全模型以编辑器版的补全请求续写光标处的文字；要求输出图片而模型不生成图片时返回 400
func (s *Service) generateMedia(ctx context.Context, request antigravity.GenerateRequest, model antigravity.CatalogModel, tier prompt.Tier) (<-chan antigravity.Event, error) {
	switch model.Kind {
	case antigravity.KindImage:
		return s.generateImage(ctx, request, model, tier)
	case antigravity.KindTranscription:
		return s.transcribe(ctx, request, model, tier)
	case antigravity.KindTab:
		return s.complete(ctx, request, model, tier)
	}
	var images []string
	for _, candidate := range s.pool.Models() {
		if candidate.Kind == antigravity.KindImage {
			images = append(images, candidate.ID)
		}
	}
	return nil, &Error{Status: http.StatusBadRequest, Message: fmt.Sprintf("model %s does not generate images; image output requires an image generation model (%s)", model.ID, strings.Join(images, ", "))}
}

// generateImage 以 image_gen 信封发出非流式 generateContent，新会话先写轨迹 ACL；图片、正文与签名按流式事件转发
func (s *Service) generateImage(ctx context.Context, request antigravity.GenerateRequest, model antigravity.CatalogModel, tier prompt.Tier) (<-chan antigravity.Event, error) {
	id := identify(request)
	session, err := s.conversations.begin(id)
	if err != nil {
		return nil, err
	}
	conversation := antigravity.NewConversation(session.Cascade, session.Trajectory, request.Contents)
	contents := slices.DeleteFunc(cloneContents(request.Contents), func(content antigravity.Content) bool { return len(content.Parts) == 0 })
	return s.dispatch(ctx, request, model, session, id, "image_gen", conversation.Step+1, tier, func(deadline context.Context, current *account, catalog antigravity.CatalogModel) (<-chan antigravity.Event, *antigravity.Exchange, error) {
		envelope, err := antigravity.BuildImageEnvelope(current.client.Project(), catalog, conversation, request.System, contents, request.Config, time.Now())
		if err != nil {
			return nil, nil, &Error{Status: http.StatusBadRequest, Message: err.Error()}
		}
		if session.New {
			current.client.WriteTrajectoryACL(deadline, session.Trajectory)
			session.New = false
		}
		return current.client.GenerateContent(deadline, envelope)
	})
}

// transcriptionTokens 是 Gemini API 定价页估算 Gemini 3.5 Transcribe 费用所用的每秒音频 token 数
const transcriptionTokens = 25

// transcribe 把请求中的音频解码为 16 kHz PCM，经 aicode 双向流转写，转写文本作为正文输出；上游不返回用量，用量按音频时长与转写文本的本地计数估算
func (s *Service) transcribe(ctx context.Context, request antigravity.GenerateRequest, model antigravity.CatalogModel, tier prompt.Tier) (<-chan antigravity.Event, error) {
	blobs := audioParts(request.Contents)
	if len(blobs) == 0 {
		return nil, &Error{Status: http.StatusBadRequest, Message: fmt.Sprintf("model %s transcribes audio: the request contains no audio", model.ID)}
	}
	var pcm []byte
	for _, blob := range blobs {
		decoded, err := transcriptionPCM(blob)
		if err != nil {
			return nil, &Error{Status: http.StatusBadRequest, Message: err.Error()}
		}
		pcm = append(pcm, decoded...)
	}
	id := identify(request)
	session, err := s.conversations.begin(id)
	if err != nil {
		return nil, err
	}
	return s.dispatch(ctx, request, model, session, id, "audio_transcription", 0, tier, func(deadline context.Context, current *account, catalog antigravity.CatalogModel) (<-chan antigravity.Event, *antigravity.Exchange, error) {
		exchange := &antigravity.Exchange{URL: transcriptionURL}
		var touch func()
		if w, ok := deadline.(*watchdog); ok {
			touch = w.touch
		}
		result, err := transcribeAudio(current.client, deadline, "models/"+catalog.ID, pcm, touch)
		exchange.Response = []byte(strings.Join(result.Messages, "\n"))
		if err != nil {
			return nil, exchange, err
		}
		events := make(chan antigravity.Event, 3)
		if result.Text != "" {
			events <- antigravity.Event{Kind: antigravity.EventText, Text: result.Text, ProviderModel: catalog.ID}
		}
		input, output := int64(len(pcm))*transcriptionTokens/(antigravity.VoiceMicRate*2), tokencount.Text(catalog.ModelProvider, result.Text)
		events <- antigravity.Event{Kind: antigravity.EventUsage, Usage: &antigravity.Usage{InputTokens: input, OutputTokens: output, TotalTokens: input + output}, ProviderModel: catalog.ID}
		events <- antigravity.Event{Kind: antigravity.EventFinish, FinishReason: "STOP", ProviderModel: catalog.ID}
		close(events)
		return events, exchange, nil
	})
}

// acquireMedia 为用途模型向账户池申请槽位；目录未列出图像模型时账户池按默认图像模型自己的冷却在全部就绪账户中选号
func (s *Service) acquireMedia(ctx context.Context, model antigravity.CatalogModel, session string, request antigravity.GenerateRequest, tried map[string]bool) (*balancer.Lease, error) {
	return s.pool.Acquire(ctx, model.ID, session, skip(request, tried, s.store.Enabled), s.lowerTier(model))
}

// dispatch 按 Generate 的账户选择、401 重发、限速等待与换号规则执行 call，requestType 与 step 写入账本
func (s *Service) dispatch(ctx context.Context, request antigravity.GenerateRequest, model antigravity.CatalogModel, session conversation, id identity, requestType string, step int, tier prompt.Tier, call upstreamCall) (<-chan antigravity.Event, error) {
	trace := requestdb.TraceFrom(ctx)
	deadline := watch(ctx, s.live.Load().RequestTimeout)
	tried := make(map[string]bool)
	waited := make(map[string]bool)
	budget := newSwitchBudget(s.live.Load())
	reconnect, reconnected := "", false
	var last error
	for attempts := 1; ; attempts++ {
		lease, err := s.acquireMedia(deadline, model, session.Cascade, request, tried)
		if err != nil && reconnect != "" && !reconnected && deadline.Err() == nil {
			reconnected = true
			delete(tried, reconnect)
			attempts--
			continue
		}
		if err != nil {
			deadline.stop()
			var cooldown *balancer.CooldownError
			if last != nil && errors.As(err, &cooldown) {
				return nil, cooled(last, s.pool.Until(model.ID))
			}
			return nil, deadline.failure(err)
		}
		if wait := budget.due(lease.ID); wait > 0 {
			lease.Release()
			if err := sleep(deadline, wait); err != nil {
				deadline.stop()
				return nil, deadline.failure(cmp.Or(last, err))
			}
			attempts--
			continue
		}
		tried[lease.ID] = true
		current := s.account(lease.ID)
		if current == nil {
			lease.Release()
			continue
		}
		trace.SetAccount(lease.ID)
		trace.SetUpstream(lease.Model.ID, lease.Model.QuotaGroup(), requestType)
		trace.SetConversation(session.Cascade, step)
		s.touchUsed(lease.ID)
		started := time.Now()
		upstream, exchange, err := call(deadline, current, lease.Model)
		if status(err) == http.StatusUnauthorized {
			trace.AddAttempt(attempt(lease.ID, exchange, started, err, antigravity.Event{}))
			current.source.Expire()
			started = time.Now()
			upstream, exchange, err = call(deadline, current, lease.Model)
		}
		if err == nil {
			return s.relay(ctx, deadline, &upstreamStream{lease: lease, current: current, events: upstream, exchange: exchange, started: started}, nil, request, id, session.Cascade, tier), nil
		}
		trace.AddAttempt(attempt(lease.ID, exchange, started, err, antigravity.Event{}))
		lease.Release()
		var local *Error
		if errors.As(err, &local) {
			deadline.stop()
			return nil, err
		}
		switched := s.fail(ctx, current, lease.Model, err, tier)
		if switched && waitRateLimit(deadline, lease.ID, err, waited) {
			delete(tried, lease.ID)
			attempts--
			continue
		}
		if switched && connectionFailure(err) {
			reconnect = lease.ID
		}
		if !switched || attempts >= accountLimit(err) || deadline.Err() != nil || budget.spend(err) {
			deadline.stop()
			return nil, deadline.failure(err)
		}
		last = err
		budget.failed(lease.ID)
	}
}
