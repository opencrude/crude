package voicecall

import (
	"context"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"crude/internal/audio"
	"crude/internal/audiodevice"
	"crude/types/voicelink"
)

type pageMic struct {
	step
	returned func(bool)
	events   []bool
	closed   atomic.Int32
	at       time.Time
}

func (p *pageMic) OnReturn(f func(bool))    { p.returned = f }
func (p *pageMic) CapturedAt() time.Time    { return p.at }
func (p *pageMic) SetConnected(online bool) { p.events = append(p.events, online) }
func (p *pageMic) Close() error             { p.closed.Add(1); return nil }

type pageLink struct {
	*fakeLink
	lost    atomic.Bool
	resumed chan *fakeLink
	returns int
}

func (p *pageLink) OpenVoice(context.Context, voicelink.Start) (voicelink.Link, error) { return p, nil }
func (p *pageLink) Stalled() bool                                                      { return false }
func (p *pageLink) CarrierLost() bool                                                  { return p.lost.Load() }
func (p *pageLink) Reopen(ctx context.Context) (voicelink.Link, error) {
	p.returns++
	select {
	case next := <-p.resumed:
		return next, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func TestBrowserCallOutlivesOnlyItsCarrier(t *testing.T) {
	for _, scenario := range []string{"resume", "stop", "timeout", "normal"} {
		t.Run(scenario, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				device := &pageMic{}
				link := &pageLink{fakeLink: &fakeLink{down: make(chan voicelink.Down, 4)}, resumed: make(chan *fakeLink, 1)}
				opened := 0
				call, err := Start(t.Context(), link, Options{Start: voicelink.Start{Activity: voicelink.ActivityConverse, AgentID: "agent-a", PushToTalk: true}, Devices: func(audiodevice.Mode) (audiodevice.Backend, error) { opened++; return device, nil }})
				if err != nil {
					t.Fatal(err)
				}
				defer call.Stop()
				ready := voicelink.Down{Ready: &voicelink.Ready{Engine: voicelink.EngineRealtime, Speaks: true}}
				link.down <- ready
				synctest.Wait()
				link.lost.Store(scenario != "normal")
				close(link.down)
				synctest.Wait()
				if scenario == "normal" {
					if opened != 1 || device.closed.Load() != 1 || len(device.events) != 0 {
						t.Fatal("reopened a completed stream")
					}
					return
				}
				if opened != 1 || device.closed.Load() != 0 || len(device.events) != 1 || device.events[0] || link.returns != 1 {
					t.Fatalf("not waiting for the same call: %d %v", link.returns, device.events)
				}
				if scenario == "stop" {
					call.Cancel()
				}
				if scenario == "timeout" {
					time.Sleep(2*time.Minute + time.Millisecond)
				}
				synctest.Wait()
				next := &fakeLink{down: make(chan voicelink.Down, 4)}
				defer close(next.down)
				link.resumed <- next
				next.down <- ready
				synctest.Wait()
				if scenario != "resume" {
					if device.closed.Load() != 1 || len(device.events) != 1 {
						t.Fatal("a late connection revived the microphone")
					}
					return
				}
				if opened != 1 || len(device.events) != 2 || !device.events[1] {
					t.Fatalf("did not reuse the open device: %v", device.events)
				}
				call.device.Play([]int16{15000})
				pending := call.device.Pending()
				device.returned(false)
				if call.device.Pending() != pending {
					t.Fatal("queued a second signal after an answer")
				}

				device.at = time.Now().Add(-4 * time.Second)
				samples := make([]int16, 2*audio.FrameSamples)
				samples[0] = 110
				samples[audio.FrameSamples] = 120
				device.process(make([]int16, audio.FrameSamples), samples)
				synctest.Wait()
				sent := next.sent()
				if len(sent) != 2 || sent[0].Age != 4*time.Second || sent[1].Age != 4*time.Second-audio.FrameDuration || sent[0].Audio[0] != 110 || sent[1].Audio[0] != 120 {
					t.Fatalf("wrong capture order or age (%d packets)", len(sent))
				}
			})
		})
	}
}
