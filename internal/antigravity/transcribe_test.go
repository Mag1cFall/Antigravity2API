package antigravity

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type fakeTranscribeStream struct {
	ctx       context.Context
	mu        sync.Mutex
	frames    [][]byte
	closedSnd chan struct{}
	closed    chan struct{}
	closeOnce sync.Once
	recvIdx   int
	reply     string
	stall     bool
}

func (s *fakeTranscribeStream) Send(msg []byte) error {
	if err := s.ctx.Err(); err != nil {
		return err
	}
	var chunk []byte
	_ = walkWire(msg, func(field int, value []byte, _ uint64) error {
		if field != 3 {
			return nil
		}
		return walkWire(value, func(field int, value []byte, _ uint64) error {
			if field != 1 {
				return nil
			}
			return walkWire(value, func(field int, value []byte, _ uint64) error {
				if field == 2 {
					chunk = append([]byte(nil), value...)
				}
				return nil
			})
		})
	})
	if chunk != nil {
		s.mu.Lock()
		s.frames = append(s.frames, chunk)
		s.mu.Unlock()
	}
	return nil
}

func (s *fakeTranscribeStream) CloseSend() error {
	select {
	case <-s.closedSnd:
	default:
		close(s.closedSnd)
	}
	return nil
}

func (s *fakeTranscribeStream) Close() {
	s.closeOnce.Do(func() { close(s.closed) })
}

func (s *fakeTranscribeStream) Recv() ([]byte, error) {
	s.recvIdx++
	switch s.recvIdx {
	case 1:
		// setupComplete (field 1 = empty message)
		return appendBytes(nil, 1, nil), nil
	case 2:
		if s.stall {
			select {
			case <-s.ctx.Done():
				return nil, s.ctx.Err()
			case <-s.closed:
				return nil, io.EOF
			}
		}
		select {
		case <-s.closedSnd:
			// serverContent (field 2) -> inputTranscription (field 6) -> text (field 1)
			return appendBytes(nil, 2, appendBytes(nil, 6, appendString(nil, 1, s.reply))), nil
		case <-s.ctx.Done():
			return nil, s.ctx.Err()
		case <-s.closed:
			return nil, io.EOF
		}
	default:
		return nil, io.EOF
	}
}

func newFakeTranscribeStream(ctx context.Context, reply string) *fakeTranscribeStream {
	return &fakeTranscribeStream{
		ctx:       ctx,
		closedSnd: make(chan struct{}),
		closed:    make(chan struct{}),
		reply:     reply,
	}
}

// TestTranscribeSplitsLongAudioIntoOrderedSegments 验证超过单流 4 分钟上限的音频分段发送并按顺序合并转写，三条流依次收到 5、5、2 帧可区分 PCM
func TestTranscribeSplitsLongAudioIntoOrderedSegments(t *testing.T) {
	// 验证默认 4m30s 16 kHz 单声道 PCM（8,640,000 字节）分段大小不超过 4 分钟上限
	segBytes := transcriptionSegmentBytes()
	full4m30s := 270 * VoiceMicRate * 2
	if segBytes <= 0 || segBytes >= int(transcriptionMaxDuration/transcriptionInterval)*VoiceMicFrame {
		t.Fatalf("segment bytes %d not strictly under max stream bytes", segBytes)
	}
	if got := (full4m30s + segBytes - 1) / segBytes; got != 2 {
		t.Fatalf("4m30s splits into %d segments, want 2", got)
	}

	origInterval, origMax, origSeg, origOpen := transcriptionInterval, transcriptionMaxDuration, transcriptionSegmentDuration, openTranscribe
	t.Cleanup(func() {
		transcriptionInterval, transcriptionMaxDuration, transcriptionSegmentDuration, openTranscribe = origInterval, origMax, origSeg, origOpen
	})

	// 缩短节拍与上限模拟 4m30s > 4m00s：每块 4ms，单流上限 32ms，单段 20ms；总音频 48ms（12 帧）
	transcriptionInterval = 4 * time.Millisecond
	transcriptionMaxDuration = 32 * time.Millisecond
	transcriptionSegmentDuration = 20 * time.Millisecond

	var streams []*fakeTranscribeStream
	openTranscribe = func(_ *Client, ctx context.Context) (transcribeStream, error) {
		st := newFakeTranscribeStream(ctx, fmt.Sprintf("part-%d", len(streams)+1))
		streams = append(streams, st)
		return st, nil
	}

	pcm := make([]byte, 12*VoiceMicFrame)
	for i := range 12 {
		fill := bytes.Repeat([]byte{byte(i + 1)}, VoiceMicFrame)
		copy(pcm[i*VoiceMicFrame:(i+1)*VoiceMicFrame], fill)
	}

	res, err := (&Client{}).Transcribe(context.Background(), "models/proactive-observer-v10", pcm, nil)
	if err != nil {
		t.Fatalf("Transcribe failed: %v", err)
	}
	wantCounts := []int{5, 5, 2}
	if len(streams) != len(wantCounts) {
		t.Fatalf("stream calls = %d, want 3 segments (5+5+2 frames)", len(streams))
	}
	frameIdx := 0
	for segIdx, want := range wantCounts {
		got := streams[segIdx].frames
		if len(got) != want {
			t.Fatalf("segment %d received %d frames, want %d", segIdx+1, len(got), want)
		}
		for _, frame := range got {
			expected := pcm[frameIdx*VoiceMicFrame : (frameIdx+1)*VoiceMicFrame]
			if !bytes.Equal(frame, expected) {
				t.Fatalf("segment %d frame %d mismatch: got first byte %d, want %d", segIdx+1, frameIdx, frame[0], expected[0])
			}
			frameIdx++
		}
	}
	if res.Text != "part-1 part-2 part-3" {
		t.Fatalf("Text = %q, want %q", res.Text, "part-1 part-2 part-3")
	}
	if len(res.Messages) != 6 {
		t.Fatalf("Messages = %d, want 6 (2 per segment)", len(res.Messages))
	}
}

// TestTranscribeProgressRefreshesWatchdog 验证长录音分段转写通过上游消息与每段完成刷新请求 watchdog，同时保留单段上限与客户端取消
func TestTranscribeProgressRefreshesWatchdog(t *testing.T) {
	origInterval, origMax, origSeg, origOpen := transcriptionInterval, transcriptionMaxDuration, transcriptionSegmentDuration, openTranscribe
	t.Cleanup(func() {
		transcriptionInterval, transcriptionMaxDuration, transcriptionSegmentDuration, openTranscribe = origInterval, origMax, origSeg, origOpen
	})

	// 每帧 6ms，单段 30ms（5 帧），单流上限 90ms；12 帧拆为 3 段（约 72ms），请求 watchdog 50ms（短于总时长、长于单段）
	transcriptionInterval = 6 * time.Millisecond
	transcriptionMaxDuration = 90 * time.Millisecond
	transcriptionSegmentDuration = 30 * time.Millisecond
	const watchdogTimeout = 50 * time.Millisecond

	pcm := make([]byte, 12*VoiceMicFrame)

	t.Run("without-progress-times-out", func(t *testing.T) {
		var calls int
		openTranscribe = func(_ *Client, ctx context.Context) (transcribeStream, error) {
			calls++
			return newFakeTranscribeStream(ctx, fmt.Sprintf("part-%d", calls)), nil
		}
		ctx, cancel := context.WithTimeout(context.Background(), watchdogTimeout)
		defer cancel()
		if _, err := (&Client{}).Transcribe(ctx, "models/proactive-observer-v10", pcm, nil); !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("err = %v, want DeadlineExceeded without watchdog refresh", err)
		}
	})

	t.Run("progress-refreshes-watchdog", func(t *testing.T) {
		var calls int
		openTranscribe = func(_ *Client, ctx context.Context) (transcribeStream, error) {
			calls++
			return newFakeTranscribeStream(ctx, fmt.Sprintf("part-%d", calls)), nil
		}
		ctx, cancel := context.WithCancelCause(context.Background())
		defer cancel(nil)
		timer := time.AfterFunc(watchdogTimeout, func() { cancel(context.DeadlineExceeded) })
		defer timer.Stop()
		var ticks atomic.Int64
		res, err := (&Client{}).Transcribe(ctx, "models/proactive-observer-v10", pcm, func() {
			ticks.Add(1)
			timer.Reset(watchdogTimeout)
		})
		if err != nil {
			t.Fatalf("Transcribe failed with progress refresh: %v", err)
		}
		if res.Text != "part-1 part-2 part-3" {
			t.Fatalf("Text = %q, want %q", res.Text, "part-1 part-2 part-3")
		}
		if ticks.Load() < 9 {
			t.Fatalf("progress ticks = %d, want >= 9 (2 server messages + 1 segment completion per segment)", ticks.Load())
		}
	})

	t.Run("single-segment-cap-preserved", func(t *testing.T) {
		openTranscribe = func(_ *Client, ctx context.Context) (transcribeStream, error) {
			st := newFakeTranscribeStream(ctx, "never")
			st.stall = true
			return st, nil
		}
		if _, err := (&Client{}).Transcribe(context.Background(), "models/proactive-observer-v10", pcm[:VoiceMicFrame], func() {}); !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("stalled segment err = %v, want DeadlineExceeded from transcriptionMaxDuration", err)
		}
	})

	t.Run("client-cancel-preserved", func(t *testing.T) {
		openTranscribe = func(_ *Client, ctx context.Context) (transcribeStream, error) {
			return newFakeTranscribeStream(ctx, "part-1"), nil
		}
		ctx, cancel := context.WithCancel(context.Background())
		time.AfterFunc(15*time.Millisecond, cancel)
		if _, err := (&Client{}).Transcribe(ctx, "models/proactive-observer-v10", pcm, func() {}); !errors.Is(err, context.Canceled) {
			t.Fatalf("canceled err = %v, want context.Canceled", err)
		}
	})
}
