package turnloop

import (
	"context"
	"fmt"
	"runtime"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"crude/agent/provider"
	"crude/agent/tools"
	"crude/types/conversation"
	"crude/types/toolresult"
)

func TestClosedApprovalChannelCancelsPendingQuestion(t *testing.T) {
	a := newTestAgent(t, provider.FromPreset("openai", "key", ""), "gpt-test")
	a.configureModelTools()
	responses := make(chan conversation.BlockResponse, 1)
	responses <- conversation.BlockResponse{RequestID: "previous", Value: "allow"}
	close(responses)
	call := provider.ToolCall{ID: "question", Function: provider.FunctionCall{
		Name: "question", Arguments: `{"questions":[{"header":"Build","question":"Which target?"}]}`,
	}}
	select {
	case result := <-a.executeToolCalls(t.Context(), []provider.ToolCall{call}, func(AgentEvent) {}, responses, 1):
		if !result.toolError || result.result.Outcome.State != toolresult.Cancelled {
			t.Fatalf("closed response channel did not interrupt the question: %+v", result)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("question stalled on a closed response channel")
	}
}

func TestParallelWaitsDoNotBlockCommandStop(t *testing.T) {
	a := newTestAgent(t, provider.FromPreset("openai", "key", ""), "gpt-test")
	a.configureModelTools()
	a.FilteredTools = append(a.FilteredTools, tools.CollaborationTools...)
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		count := 2 * max(2, runtime.GOMAXPROCS(0))
		calls := make([]provider.ToolCall, count+1)
		for i := range count {
			call := provider.FunctionCall{Name: "wait", Arguments: `{"seconds":60}`}
			if i%2 != 0 {
				call = provider.FunctionCall{Name: "agent_wait", Arguments: `{}`}
			}
			calls[i] = provider.ToolCall{ID: fmt.Sprint(i), Function: call}
		}
		calls[count] = provider.ToolCall{ID: "stop", Function: provider.FunctionCall{Name: "kill_async_command", Arguments: `{"handle":"build"}`}}
		started := make(chan struct{}, count)
		a.ToolFn = func(ctx context.Context, name string, _ map[string]any) (tools.ToolResult, error) {
			if name == "wait" || name == "agent_wait" {
				started <- struct{}{}
				<-ctx.Done()
				return tools.ToolResult{}, ctx.Err()
			}
			return tools.ToolResult{Content: "stopped"}, nil
		}
		results := a.executeToolCalls(ctx, calls, func(AgentEvent) {}, nil, 1)
		synctest.Wait()
		select {
		case result := <-results:
			if result.id != "stop" || result.toolError || result.result.Content != "stopped" {
				t.Fatalf("wrong first result: %+v", result)
			}
		default:
			t.Fatal("parallel waits prevented the command stop from running")
		}
		active := len(started)
		cancel()
		for range count {
			if result := <-results; !result.toolError || result.name != calls[result.index].Function.Name {
				t.Fatalf("wait did not cancel: %+v", result)
			}
		}
		if active < 2 || active == count || len(started) != active {
			t.Fatalf("started %d of %d waits before cancellation, %d total", active, count, len(started))
		}
	})
}

func TestToolBurstBackpressureAndCancel(t *testing.T) {
	a := newTestAgent(t, provider.FromPreset("openai", "key", ""), "gpt-test")
	a.configureModelTools()
	count := max(128, runtime.GOMAXPROCS(0)+1)
	calls := make([]provider.ToolCall, count)
	for i := range calls {
		calls[i] = provider.ToolCall{ID: fmt.Sprint(i), Function: provider.FunctionCall{Name: "read_file", Arguments: fmt.Sprintf(`{"path":"file-%d"}`, i)}}
	}
	synctest.Test(t, func(t *testing.T) {
		started := make(chan struct{}, count)
		ctx, cancel := context.WithCancel(t.Context())
		a.ToolFn = func(ctx context.Context, _ string, _ map[string]any) (tools.ToolResult, error) {
			started <- struct{}{}
			<-ctx.Done()
			return tools.ToolResult{}, ctx.Err()
		}
		results := a.executeToolCalls(ctx, calls, func(AgentEvent) {}, nil, 1)
		synctest.Wait()
		inFlight := len(started)
		cancel()
		seen := make(map[int]bool)
		for range calls {
			r := <-results
			if seen[r.index] || !r.toolError || r.id != calls[r.index].ID {
				t.Fatalf("lost cancellation outcome for call %s", r.id)
			}
			seen[r.index] = true
		}
		if inFlight < 2 || inFlight == count || len(started) != inFlight {
			t.Fatalf("burst of %d blocked reads started %d before cancellation, %d total", count, inFlight, len(started))
		}
	})
}

func streamedArguments() string {
	var a Agent
	calls := make(map[int]*toolCallAccumulator)
	a.accumulateToolCall(calls, provider.ToolCallDelta{Name: "apply_patch"}, nil, nil)
	for range 4096 {
		a.accumulateToolCall(calls, provider.ToolCallDelta{Arguments: "some code here!\n"}, nil, nil)
	}
	return finalizeToolCalls(calls)[0].Function.Arguments
}

func TestToolArgumentStreamDoesNotCopyEveryPrefix(t *testing.T) {
	want := strings.Repeat("some code here!\n", 4096)
	allocations := testing.AllocsPerRun(2, func() {
		if got := streamedArguments(); got != want {
			t.Fatal("lost streamed argument bytes")
		}
	})
	if allocations >= 4096 {
		t.Fatalf("4096 deltas allocated %.0f times", allocations)
	}
}

func BenchmarkToolArgumentStream(b *testing.B) {
	b.SetBytes(4096 * 16)
	b.ReportAllocs()
	for b.Loop() {
		streamedArguments()
	}
}

func FuzzToolArgumentSnapshots(f *testing.F) {
	f.Add("first", "part", "replacement", "tail")
	f.Add("", "こんにちは", "", "🚀")
	f.Fuzz(func(t *testing.T, first, part, replacement, tail string) {
		var a Agent
		calls := make(map[int]*toolCallAccumulator)
		var snapshots []string
		callback := func(_, _, _, args string) { snapshots = append(snapshots, args) }
		for i, arg := range []string{first, part, replacement, tail} {
			a.accumulateToolCall(calls, provider.ToolCallDelta{Name: "apply_patch", Arguments: arg, ReplaceArguments: i == 2}, nil, callback)
		}
		if len(snapshots) != 4 || snapshots[0] != first || snapshots[1] != first+part || snapshots[2] != replacement ||
			snapshots[3] != replacement+tail || finalizeToolCalls(calls)[0].Function.Arguments != replacement+tail {
			t.Fatal("argument replacement changed a published snapshot or lost the final call")
		}
	})
}
