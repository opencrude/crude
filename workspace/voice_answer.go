package workspace

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"

	"crude/agent/prompt"
	"crude/agent/session"
	"crude/internal/retry"
	"crude/types/voicelink"
)

// voiceAnswerTime bounds one reading. The person waits for it on a call.
const voiceAnswerTime = 20 * time.Second

// voiceAnswerAgain is the time after which a second request races a slow one,
// and then a third. Most answers come in three seconds, but one in twenty takes
// longer than a person who says stop can wait.
const voiceAnswerAgain, voiceAnswerMost = 4 * time.Second, 3

// voiceLeaveAgain is that time for a goodbye. The person waits for nothing
// else then.
const voiceLeaveAgain = 1500 * time.Millisecond

// VoiceAnswerReader understands what the person said to a request that waits
// for them, or to the work that runs. PrepareVoiceAnswer runs on the workspace's goroutine; Read only
// makes the model request.
type VoiceAnswerReader struct{ completer session.TextCompleter }

// PrepareVoiceAnswer selects the model that reads a spoken answer.
func (w *Workspace) PrepareVoiceAnswer() (VoiceAnswerReader, error) {
	if w == nil || w.sessionCfg == nil {
		return VoiceAnswerReader{}, errors.New("no model is configured for this workspace")
	}
	completer, err := w.sessionCfg.QuickCompleter()
	return VoiceAnswerReader{completer: completer}, err
}

// Read returns what the words mean. An empty answer means that they do not
// answer the request.
func (r VoiceAnswerReader) Read(ctx context.Context, q voicelink.Question) (voicelink.Answer, error) {
	ctx, cancel := context.WithTimeout(ctx, voiceAnswerTime)
	defer cancel()
	system, again := prompt.VoiceAnswerSystem, voiceAnswerAgain
	switch {
	case q.Leaving:
		system, again = prompt.VoiceLeavingSystem, voiceLeaveAgain
	case q.Missed:
		system = prompt.VoiceMissedSystem
	case q.Handed:
		system = prompt.VoiceHandedSystem
	case q.Work != "":
		system = prompt.VoiceStopSystem
	}
	return retry.Race(ctx, again, voiceAnswerMost, func(ctx context.Context) (voicelink.Answer, error) {
		text, err := r.completer.Complete(ctx, system, prompt.VoiceAnswerRequest(q), nil)
		if err != nil {
			return voicelink.Answer{}, err
		}
		return parseVoiceAnswer(q, text)
	})
}

// parseVoiceAnswer accepts one JSON object, also between other words, and only
// an answer that the request offers.
func parseVoiceAnswer(q voicelink.Question, text string) (voicelink.Answer, error) {
	from, to := strings.IndexByte(text, '{'), strings.LastIndexByte(text, '}')
	var a voicelink.Answer
	if from < 0 || to < from || json.Unmarshal([]byte(text[from:to+1]), &a) != nil {
		return voicelink.Answer{}, errors.New("the model gave no readable answer")
	}
	if q.Handed && !strings.Contains(text, `"agent"`) {
		return voicelink.Answer{}, errors.New("the model did not say if the words need the agent") // a request must not get lost
	}
	a.Reply = strings.TrimSpace(a.Reply)
	switch {
	case q.Leaving:
		return voicelink.Answer{Leave: a.Leave, Agent: a.Leave && a.Agent}, nil
	case q.Missed && a.Agent:
		return voicelink.Answer{Agent: true, Reply: a.Reply}, nil
	case q.Missed:
		return voicelink.Answer{}, nil
	case q.Handed:
		return voicelink.Answer{Agent: a.Agent}, nil
	case q.Work != "":
		return voicelink.Answer{Stop: a.Stop}, nil
	}
	a.Stop, a.Agent = false, false
	if len(q.Items) == 0 {
		a.Items = nil
		if a.Choice != "" && !slices.ContainsFunc(q.Choices, func(c voicelink.Choice) bool { return c.ID == a.Choice }) {
			return voicelink.Answer{}, errors.New("the model chose an answer that the request does not offer")
		}
		return a, nil
	}
	a.Choice = ""
	if !slices.ContainsFunc(a.Items, func(s string) bool { return strings.TrimSpace(s) != "" }) {
		a.Items = nil
	}
	if len(a.Items) > len(q.Items) {
		return voicelink.Answer{}, errors.New("the model gave more answers than questions")
	}
	return a, nil
}
