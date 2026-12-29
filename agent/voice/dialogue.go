package voice

import (
	"context"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"crude/internal/audio"
	"crude/types/voicelink"
)

// Talk is the selected agent’s ears and mouth. The caller owns the turn.
// Transcripts run independently of both speakers and the tool channel. Keep
// their order of onset, even if the speakers finish in the opposite order.
type utterance struct {
	voicelink.Line
	id         string
	final      bool
	background bool   // context only, never a new command
	active     bool   // explicit service onset without its stop or final
	settled    bool   // ready for the chat writer, not for input admission
	cut        bool   // the person spoke before the end of this reply
	aside      bool   // the shell knows that the live model answers it
	address    string // bound to this caller group, not to the next pause
	recording  *audio.Clip
	recovered  time.Time // last speech restored for this item, not the next one
}

type dialogue struct {
	pending *pendingSpeech
	turns   []utterance
	bytes   int
	// Only one snapshot may be awaiting a prompt receipt. Speech keeps flowing.
	offered  string
	cut      int
	skip     int    // preserve earlier context on a successful chat-only write
	waiting  string // delegation arrived before the first caption
	answered bool   // no unclaimed words since the last reply
	serial   uint64
	seen     map[string]bool
	recent   []string
	oldest   int
	// taken are the words of the open service turn that were handed over
	// before its final caption, see take.
	taken string
}

const (
	// Stay inside the steering journal's 64 KiB body and 1 MiB context bounds.
	maxDialogue = 60 << 10
	// Duplicate transport events can arrive after their transcript is saved.
	// Bound the replay window, not the length of the conversation.
	recentIDs = 16384
	// A live call may ask before its final transcript (or never send a final).
	// Wait only on an unfinished item; the microphone and speaker never wait.
	transcriptGrace = 4 * time.Second
	// The last captions of an utterance come up to half a second after it.
	captionPause = 700 * time.Millisecond
)

func (d *dialogue) add(e Event) error {
	assistant := e.Kind == EventSaid
	if len(e.ItemID) > 512 {
		return errDialogueFull
	}
	if e.ItemID != "" && d.seen["item:"+e.ItemID] {
		return nil
	}
	i := slices.IndexFunc(d.turns, func(t utterance) bool { return !t.final && t.Assistant == assistant && t.id == e.ItemID })
	if i < 0 {
		if e.Text == "" && e.Kind != EventSpeechStarted && e.ItemID == "" {
			return nil
		}
		d.forget(func() bool { return len(d.turns) >= 2048 })
		if len(d.turns) >= 2048 {
			return errDialogueFull
		}
		// A different item after an answer identifies a speaker change.
		// A continuation of the open item takes the update path instead.
		if !assistant && len(d.turns) > d.cut && d.turns[len(d.turns)-1].Assistant {
			d.answer(true)
		}
		i = len(d.turns)
		d.turns = append(d.turns, utterance{Assistant: assistant, id: e.ItemID})
	}
	t := &d.turns[i]
	if !assistant {
		if d.waiting != "" {
			t.address, d.waiting = d.waiting, ""
		}
		if !t.settled {
			d.answered = false
		}
	}
	d.bytes -= len(t.Text)
	switch {
	case e.Kind == EventSpeechStarted:
		t.active = true
	case e.Final && e.Text == "": // a final marker alone does not erase the deltas
	case e.Replace:
		// With no item IDs, a final can cover only a part of the already
		// received text. Retain the rest, not a shorter echo.
		if !e.Final || e.ItemID != "" || !partOf(e.Text, t.Text) {
			t.Text = e.Text
		}
	default:
		t.Text += e.Text
	}
	t.final = e.Final
	if t.final {
		if !assistant && strings.TrimSpace(t.Text) != "" {
			t.recovered = d.pending.acknowledge()
		}
		t.active = false
	} else if !assistant && e.ItemID == "" && t.Text != "" {
		// A continuous transcript has no independent end-of-speech
		// indication. A quiet interval cannot prove its final was lost.
		t.active = true
	}
	if t.final && e.ItemID != "" {
		d.remember("item:" + e.ItemID)
	}
	// Noise can produce a long run of empty VAD items. Only an outstanding
	// call still needs its empty slot to return an incomplete answer.
	if t.final && t.address == "" && strings.TrimSpace(t.Text) == "" {
		d.turns = slices.Delete(d.turns, i, i+1)
		return nil
	}
	d.bytes += len(t.Text)
	d.forget(func() bool { return d.bytes > maxDialogue })
	if d.bytes > maxDialogue {
		return errDialogueFull
	}
	return nil
}

// forget drops the oldest finished lines while full. Lines that no chat takes
// stay here as context only, and a long call must not end because of them.
func (d *dialogue) forget(full func() bool) {
	for d.offered == "" && full() && len(d.turns) > 1 && (d.turns[0].settled || d.turns[0].background) {
		d.bytes -= len(d.turns[0].Text)
		d.turns = d.turns[1:]
	}
}

const errDialogueFull = PlainError("Crude could not collect the whole request. Send it in shorter parts.")

func (d *dialogue) remember(key string) {
	if d.seen == nil {
		d.seen = make(map[string]bool)
	}
	if d.seen[key] {
		return
	}
	if len(d.recent) < recentIDs {
		d.recent = append(d.recent, key)
	} else {
		delete(d.seen, d.recent[d.oldest])
		d.recent[d.oldest] = key
		d.oldest = (d.oldest + 1) % recentIDs
	}
	d.seen[key] = true
}

// take ends a request whose final caption is still missing. A live service
// sends that caption when its own turn starts. After "stop" it stays silent,
// so its call for work, a quiet microphone and no more captions must be enough.
func (d *dialogue) take() bool {
	first, end := d.span()
	if first == end || d.turns[first].address == "" {
		return false
	}
	for _, t := range d.turns[first:end] {
		if !t.final && t.id != "" {
			return false // captions with an ID have their own final
		}
	}
	for i := first; i < end; i++ {
		if t := &d.turns[i]; !t.final {
			t.final, t.active = true, false
			d.taken += t.Text
			t.recovered = d.pending.acknowledge()
		}
	}
	return d.ready()
}

// cutSpoken returns the text after the words of prefix, whatever the space
// between them.
func cutSpoken(text, prefix string) (string, bool) {
	rest := text
	for word := range strings.FieldsSeq(prefix) {
		after, ok := strings.CutPrefix(strings.TrimSpace(rest), word)
		if !ok {
			return "", false
		}
		rest = after
	}
	return strings.TrimSpace(rest), true
}

// span selects the oldest unresolved group, never the interruption after
// an answer. A delegation belongs to the group it observed even if more
// captions arrive while the final transcript or a receipt is outstanding.
func (d *dialogue) span() (first, end int) {
	first = d.cut
	for first < len(d.turns) && !d.turns[first].input() {
		first++
	}
	end = first
	for end < len(d.turns) && d.turns[end].input() {
		end++
	}
	return first, end
}

// write adds t to the lines of an exchange. The words that one speaker says in
// a row are one line, also when the service or a pause cut them in pieces. A
// reply that the person cut ends with "…".
func write(lines []voicelink.Line, t utterance) []voicelink.Line {
	t.Text = voicelink.Tidy(t.Text)
	if text := strings.TrimRight(t.Text, " ,—–-"); t.cut && worded(text) && !strings.ContainsAny(text[len(text)-1:], ".?!:;") {
		t.Text = text + "…"
	}
	if n := len(lines) - 1; n >= 0 && lines[n].Assistant == t.Assistant {
		lines[n].Text = strings.TrimSuffix(lines[n].Text, "…") + " " + t.Text
		return lines
	}
	return append(lines, t.Line)
}

func (t utterance) input() bool { return !t.Assistant && !t.background && !t.settled }

func (d *dialogue) address() string {
	first, end := d.span()
	if first == end {
		return d.waiting
	}
	return d.turns[first].address
}

// latest returns the last open group. Speech from the live model can
// interrupt a single human sentence without ending it.
func (d *dialogue) latest() (first, end int) {
	end = len(d.turns)
	for end > d.cut && d.turns[end-1].Assistant {
		end--
	}
	first = end
	for first > d.cut && d.turns[first-1].input() {
		first--
	}
	return first, end
}

func (d *dialogue) bind(address string) bool {
	first, end := d.latest()
	if first < end {
		if d.turns[first].address != "" {
			return false
		}
		d.turns[first].address = address
		return true
	}
	// Only the very first signal can precede all transcript evidence.
	// Do not let a late function call arm an unrelated future turn.
	if d.answered || d.waiting != "" || d.offered != "" || d.serial != 0 || len(d.turns) != 0 {
		return false
	}
	d.waiting = address
	return true
}

// ownRequest is the address of words that Crude handed over, not the service.
const ownRequest = "crude"

// handOver makes a request of the last words of the person, which the live
// model answers by itself. It is false when these are not the words said, or
// when the answer has ended.
func (d *dialogue) handOver(said string) bool {
	first, end := d.latest()
	if first == end || d.turns[first].address != "" || slices.ContainsFunc(d.turns[first:end], func(t utterance) bool { return !t.final }) {
		return false
	}
	if last := voicelink.Tidy(d.turns[end-1].Text); last == "" || !strings.HasSuffix(said, last) {
		return false
	}
	d.turns[first].address = ownRequest
	return true
}

// A listening sound does not answer an unfinished request. A later
// distinct caller item can close the preceding exchange, but the writer
// still has to wait for every caller final before it may save the lines.
func (d *dialogue) answer(nextItem bool) {
	first, end := d.latest()
	if first == end || d.turns[first].address != "" {
		return
	}
	if !nextItem && slices.ContainsFunc(d.turns[first:end], func(t utterance) bool { return !t.final }) {
		return
	}
	for i := first; i < end; i++ {
		d.turns[i].settled = true
	}
	d.answered = true
}

func (d *dialogue) ready() bool {
	first, end := d.span()
	for _, earlier := range d.turns[d.cut:first] {
		if !earlier.Assistant && !earlier.final {
			return false
		}
	}
	found := false
	for _, t := range d.turns[first:end] {
		if !t.final {
			return false
		}
		found = found || strings.TrimSpace(t.Text) != ""
	}
	return found
}

// Only the person's words can become a prompt. Failed saves and rejected
// requests are context, not permission to repeat an action.
func (d *dialogue) reserve() *voicelink.Call {
	if d.offered != "" || !d.ready() {
		return nil
	}
	first, end := d.span()
	var text []string
	aside := true
	for _, t := range d.turns[first:end] {
		if line := voicelink.Tidy(t.Text); line != "" {
			text, aside = append(text, line), aside && t.aside
		}
	}
	d.serial++
	c := &voicelink.Call{CallID: strconv.FormatUint(d.serial, 10), Request: strings.Join(text, "\n"), Aside: aside}
	for _, t := range d.turns[:first] {
		if worded(t.Text) {
			c.History = append(c.History, t.Line)
		}
	}
	d.cut, d.offered = end, c.CallID
	d.answered = true
	return c
}

func (d *dialogue) settle(id string, accepted bool) {
	if id == "" || d.offered != id {
		return
	}
	if accepted {
		for _, t := range d.turns[d.skip:d.cut] {
			d.bytes -= len(t.Text)
		}
		d.turns = slices.Delete(d.turns, d.skip, d.cut)
	} else {
		for i := d.skip; i < d.cut; i++ {
			d.turns[i].background = true
			d.turns[i].recording = nil
		}
	}
	d.offered, d.cut, d.skip = "", 0, 0
}

// decline takes a hand-off back. The chat gets the words, and the live model
// answers them itself or stays silent.
func (d *dialogue) decline(id string) bool {
	if id == "" || d.offered != id {
		return false
	}
	for i := d.skip; i < d.cut; i++ {
		if t := &d.turns[i]; t.input() {
			t.address, t.settled = "", true
		}
	}
	d.offered, d.cut, d.skip = "", 0, 0
	return true
}

func (d *dialogue) hasInput() bool {
	return slices.ContainsFunc(d.turns[d.cut:], func(t utterance) bool { return t.input() && (!t.final || strings.TrimSpace(t.Text) != "") })
}

// unended reports words of the person that only the service can end. A live
// service does that when it speaks itself, and it can stay silent after them.
func (d *dialogue) unended() bool {
	open := false
	for _, t := range d.turns[d.cut:] {
		if !t.input() {
			continue
		}
		if t.address != "" || !t.final && t.id != "" {
			return false
		}
		open = open || !t.final
	}
	return open && d.waiting == ""
}

// discard makes no request of the words that wait for an answer, also not of a
// late final of them. They stay in the chat. It returns the call of the model
// for them, or nothing.
func (d *dialogue) discard() (address string) {
	if address = d.address(); address == ownRequest {
		address = ""
	}
	first, end := d.span()
	for i := first; i < end; i++ {
		t := &d.turns[i]
		if !t.final && t.id != "" {
			d.remember("item:" + t.id)
		}
		t.final, t.active, t.settled, t.aside, t.address, t.recording = true, false, true, true, "", nil
	}
	d.waiting, d.answered = "", true
	return address
}

func (d *dialogue) active() bool {
	return slices.ContainsFunc(d.turns[d.cut:], func(t utterance) bool { return t.active })
}

// Never expire an open microphone just because the service has asked for
// work. Once paused, a missing partial invalidates the request but not the
// surrounding history. A sound without words is not a request.
func (d *dialogue) expire() (lost bool) {
	for _, t := range d.turns[d.cut:] {
		if !t.Assistant && !t.final && strings.TrimSpace(t.Text) != "" {
			lost = true
			break
		}
	}
	d.turns = append(d.turns[:d.cut], slices.DeleteFunc(d.turns[d.cut:], func(t utterance) bool {
		if t.Assistant || t.background || t.final && strings.TrimSpace(t.Text) != "" {
			return false
		}
		d.bytes -= len(t.Text)
		if t.id != "" {
			d.remember("item:" + t.id)
		}
		return true
	})...)
	if lost {
		for i := d.cut; i < len(d.turns); i++ {
			if !d.turns[i].Assistant {
				d.turns[i].settled = true
			}
		}
	}
	return lost
}

// saying returns the words of the reply that plays now.
func (d *dialogue) saying(r *spokenReply) string {
	if r.report {
		return r.playing.text
	}
	start := len(d.turns)
	for start > d.cut && d.turns[start-1].Assistant && !d.turns[start-1].settled && !d.turns[start-1].background {
		start--
	}
	var words strings.Builder
	for _, t := range d.turns[start:] {
		words.WriteString(t.Text)
	}
	return strings.TrimSpace(words.String())
}

// finishReply closes exactly the spoken prefix. Caller finals can still
// replace their own deltas. Never promote the following interruption to work.
func (d *dialogue) finishReply(r *spokenReply, interrupted bool, keep bool) {
	end := len(d.turns)
	start := end
	for start > d.cut && d.turns[start-1].Assistant && !d.turns[start-1].settled && !d.turns[start-1].background {
		start--
		t := &d.turns[start]
		if !t.final {
			if t.id != "" {
				d.remember("item:" + t.id)
			} else if interrupted {
				r.interrupted = strings.TrimSpace(t.Text)
			}
			if interrupted && !r.audible && keep {
				d.bytes -= len(t.Text)
				t.Text = ""
			}
			t.final, t.cut = true, interrupted
		}
		t.settled = true
	}
	if start == end && !r.audible {
		return
	}
	d.answer(false)
}

// Detach a recording at the speaker change, not when a slow database or
// prompt receipt finally releases the preceding group.
func (d *dialogue) capture(a *callerAudio) {
	if a == nil {
		return
	}
	i, end := d.latest()
	if i < end && d.turns[i].recording == nil && !slices.ContainsFunc(d.turns[i:end], func(t utterance) bool { return !t.final }) {
		clip := a.take()
		d.turns[i].recording = &clip
	}
}

func (d *dialogue) clip(first, end int) audio.Clip {
	for i := first; i < end; i++ {
		if c := d.turns[i].recording; c != nil {
			d.turns[i].recording = nil
			return *c
		}
	}
	return audio.Clip{}
}

// A chat write owns a contiguous settled prefix, not every buffered line.
// Its receipt must not remove failed context or a newer caller's words.
func (d *dialogue) exchange() ([]voicelink.Line, audio.Clip) {
	if d.offered != "" {
		return nil, audio.Clip{}
	}
	start := 0
	for start < len(d.turns) && d.turns[start].background {
		start++
	}
	var lines []voicelink.Line
	end := start
	for end < len(d.turns) {
		t := d.turns[end]
		if !t.final || !t.settled || t.recording != nil && len(lines) > 0 {
			break
		}
		if worded(t.Text) {
			lines = write(lines, t)
		}
		end++
	}
	if end == start {
		return nil, audio.Clip{}
	}
	d.skip, d.cut, d.offered = start, end, "conversation"
	return lines, d.clip(start, end)
}

// A spokenAside keeps the original time of the oldest restored turn.
// A direct reply can reach the shell before a hand-off of the same words.
type spokenAside struct {
	words string
	at    time.Time
}

func (a spokenAside) message() voicelink.Down {
	m := voicelink.Down{Aside: a.words}
	if !a.at.IsZero() {
		m.AsideAgo = time.Since(a.at)
	}
	return m
}

// answering returns the finished words that the live model answers by itself.
// It is empty until its reply begins, and then again after the first time.
func (d *dialogue) answering() spokenAside {
	first, end := d.latest()
	if first == end || end == len(d.turns) || d.turns[first].address != "" ||
		slices.ContainsFunc(d.turns[first:end], func(t utterance) bool { return !t.final }) {
		return spokenAside{}
	}
	return d.asides(first, end)
}

// asides returns, once, what the person said in the turns from first to end.
func (d *dialogue) asides(first, end int) spokenAside {
	var words []string
	var at time.Time
	for i := first; i < end; i++ {
		if t := &d.turns[i]; !t.Assistant && !t.aside && worded(t.Text) {
			t.aside = true
			words = append(words, voicelink.Tidy(t.Text))
			if !t.recovered.IsZero() && (at.IsZero() || t.recovered.Before(at)) {
				at = t.recovered
			}
		}
	}
	return spokenAside{words: strings.Join(words, "\n"), at: at}
}

// worded reports if a line has words. A live model that stops at once can leave
// a lone dash, which is no row for the chat.
func worded(text string) bool {
	return strings.ContainsFunc(text, func(r rune) bool { return unicode.IsLetter(r) || unicode.IsNumber(r) })
}

func (o TranscriptionOptions) record(ctx context.Context, lines []voicelink.Line, clip audio.Clip) error {
	if len(lines) == 0 {
		return nil
	}
	// Hangup stops listening, not a save that already owns final words.
	saveCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), transcriptGrace)
	defer cancel()
	var ref string
	if len(clip.Samples) > 0 && o.Keep != nil {
		ref = o.Keep(saveCtx, clip)
	}
	return o.Record(saveCtx, lines, ref)
}

// hangUp ends all captions when the person ends the call. The chat gets what was
// heard so far: the last word of a call is often a goodbye.
func (d *dialogue) hangUp() {
	for i := d.cut; i < len(d.turns); i++ {
		if t := &d.turns[i]; !t.Assistant && strings.TrimSpace(t.Text) != "" {
			t.final, t.active = true, false
		}
	}
}

// No more captions can arrive for this connection. Leave any outstanding
// prompt to its exact receipt. A transport loss must never replay it.
func (d *dialogue) disconnect(ctx context.Context, o TranscriptionOptions, a *callerAudio) error {
	if a != nil && !o.PushToTalk && !d.active() {
		d.capture(a)
	}
	if a != nil {
		a.take()
	}
	var lines []voicelink.Line
	var clip audio.Clip
	for i := d.cut; i < len(d.turns); i++ {
		t := &d.turns[i]
		if !t.final || t.background && o.Record != nil || strings.TrimSpace(t.Text) == "" || o.PushToTalk && !t.settled {
			continue
		}
		lines = write(lines, *t)
		if t.recording != nil {
			clip.Samples = append(clip.Samples, t.recording.Samples...)
			clip.Rate = t.recording.Rate
		}
	}
	d.waiting, d.answered, d.seen, d.taken = "", false, nil, ""
	d.recent, d.oldest = nil, 0
	if o.Record != nil {
		if err := o.record(ctx, lines, clip); err != nil {
			return err
		}
	}
	for _, t := range d.turns[d.cut:] {
		d.bytes -= len(t.Text)
	}
	d.turns = slices.Delete(d.turns, d.cut, len(d.turns))
	if o.Record == nil {
		// No durable writer: retain only the completed lines as quoted context.
		for _, line := range lines {
			d.turns = append(d.turns, utterance{Line: line, final: true, background: true})
			d.bytes += len(line.Text)
		}
	}
	return nil
}
