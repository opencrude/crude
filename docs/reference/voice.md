# Voice

> Status: Current reference for spoken conversations, dictation, reading
> aloud, the agent voice tools, the voice catalog and the voice stream.

Crude listens and speaks with the accounts the person already connected. A
person who adds a ChatGPT sign-in, an OpenAI, Gemini, Mistral, OpenRouter,
xAI, Groq, Alibaba, MiniMax, DeepSeek, Xiaomi, Z.AI or Ollama account, or any
OpenAI-compatible endpoint that serves audio, gets voice with no other setup.
Anthropic has no voice service, so an Anthropic account adds none.

## What the person can do

| Action | Where | What happens |
|---|---|---|
| **Talk** | The composer's button when the draft is empty; Ctrl+Alt+V; palette | A spoken conversation with the agent of the active tab. |
| **Send**, **Talk** | The same button, and Enter, during push to talk | Sends the spoken turn, or takes the turn back while the agent speaks. |
| **End** | The voice panel, or **Stop voice** in the footer; Esc in chat | Closes the microphone and stops speech. The agent goes on. |
| **Use push to talk**, **Use hands-free** | The voice panel or the footer | Changes how turns work in the middle of a conversation and keeps the choice. |
| **Dictate** | Palette | Each spoken turn is written into the composer at the caret. |
| **Read**, **Copy** | Beside the time of each message, in the full and the compact view. **Copy** is last, so a message without **Read** has no gap | Copies the message, or reads the reply and then each later one until the person stops. |
| **Read replies aloud** | Settings → Voice | Reads each finished reply of the agent you look at. |

**The composer has one button.** A draft always makes it **Send**, so typing
and talking never compete, and a voice action never consumes a draft. In a
conversation the empty composer is the voice panel: a wave that follows the
sound, the last words in quiet text with the newest ones bright, and whose turn
it is. At every size the person can reach the next step and the end; what the
panel has no room for is in the footer (`shellinput.VoiceControls`). Enter never
opens or closes a microphone.

On a phone the words have the whole row and a small wave stands after the state.
Copy and Read are wide targets at the end of the row, at the same place in
every message (`chatprojection.SetMessageActions`).

**Read** goes on after the last reply: it waits, shows that it waits, and reads
the next reply when its text is whole, also while the agent still works. Stop,
another agent, another project or a conversation ends it. Text is whole when its
`reply` call closed or when other content follows it
(`transcript.Conversation.TextComplete`), so a cancelled command after it changes
nothing. A reply that a lost connection cut off is marked and not read.

**Talk to Another Agent** searches open agents by name, including active
children. The selection opens that exact chat. A spoken request uses the
normal message owner: it starts an idle agent or steers a running turn. A switch
of agent or project stops the old activity rather than retargeting the
microphone. **Configure Voice** opens the application page.

Only one voice activity runs at a time; a new one ends the old one. While one
runs without the panel, the footer shows a pill with its state and the last
words heard or said. A click on the pill stops it.

A push-to-talk turn ends after 10 minutes: it is sent, or the conversation stops
when nobody spoke. The shell sends sound and the end of the turn in one order,
so no last word is lost, and it drops the rest of a reply that the person
interrupted, however late it arrives. A new push-to-talk turn waits for
queued speech, not trailing silence. The shell checks when audio was captured,
not when the echo filter returned it. Samples from the reply cannot enter the
new turn. If the agent speaks before **Send**, Crude pauses recording and
keeps the words already recorded. Residual sound below the speech floor
alone cannot send a turn.

Speech can be interrupted: in a hands-free conversation the person talks
over a reply and it stops at once. For models that support it, Crude
reports how much of the reply the person heard.

## Engines

A conversation runs one of two ways (Settings → Voice → Conversation):

A ChatGPT sign-in alone covers every job: live conversation, speech and
listening. Automatic uses it with no other choice.

- **Live speech model** (`realtime`): a streaming speech model hears and
  answers the person. Work that needs the project goes to the agent through
  the hand-off tool `ask_agent` (`agent/prompt/voice.go`). Crude builds the request from the caller’s transcript, not the tool argument.
  The shell submits it to the agent, sends quiet progress if the
  protocol accepts it, and answers the hand-off with the agent's
  last reply. The model then speaks the answer.
- **Agent's own model** (`relay`): Crude detects each turn of the person
  (`internal/audio` voice activity detection), transcribes it, submits it to
  the agent with a note that it is speech (`prompt.VoiceInputNote`), and reads
  the agent's reply aloud sentence by sentence as it streams. The agent works
  exactly as with a typed prompt. When the agent's model can hear, the message
  also carries the recorded turn as an attachment (`Session.VoiceForAgent`,
  `prompt.VoiceHeardNote`), so it understands names and tone that a transcript
  loses. **Send your voice** turns that off.

Automatic uses a live speech model when an account offers one (the agent's
account first), and otherwise relays. A relay needs an account that
transcribes; with no account that speaks, replies are shown and not spoken.

Turns are **hands-free** (the speech model or Crude hears when the person
starts and stops) or **push to talk** (the person ends each turn).

### What reaches the agent

In live speech, the voice service signals **when** it needs the agent. It does
not write the person's request. Crude tracks input and output separately, in
order of onset, even when they overlap. It waits for the caller's final words
without pausing the audio. The current spoken request appears in chat. Earlier
exchanges since the last accepted request are quoted by speaker in private turn
context, not replayed as separate requests. An assistant's spoken suggestion is
not a user instruction. A correction can steer an agent that is still working.
The shell acknowledges the exact hand-off at prompt admission, not playback.
Stopping the call discards unsent speech. It does not start work.

**Send your voice** applies to live and relay calls. With it on, a model and
protocol that accept WAV get a recording of the caller's speech as well. The
recording is a session attachment, not a second transcription request. There
is no recording for Incognito, a text-only model or when the setting is off.
The text remains usable if the recording cannot be sent. To bypass the live
model's decision to hand off a request, choose **Agent's own model**. Use
**Push to talk** to set the exact end of a long request yourself.

Design references: [GPT-Live client delegation](https://developers.openai.com/api/docs/guides/live-delegation?delegation-mode=client),
[Codex's handoff history](https://github.com/openai/codex/blob/main/codex-rs/core/src/realtime_history/handoff.rs),
[Gemini Live events](https://ai.google.dev/api/live), [LiveKit chat context](https://docs.livekit.io/agents/logic/chat-context/)
and [Pipecat turn detection](https://docs.pipecat.ai/pipecat/learn/speech-input).
The ChatGPT sign-in wire below is distinct from the public Live API. In a
scripted WebRTC call a hand-off preceded the final input transcript by 654 ms;
the first output words arrived between those events.

## Settings

`setting.App.Voice` (`types/setting/voice.go`) is application-owned: a voice,
a microphone habit and a spoken language belong to the person, not to a
project. The workspace edit path refuses `voice`, and the Voice page shows
"Application only" in workspace scope. Every field is an explicit choice;
an empty field is Automatic and follows the connected accounts live. The page
names the account and the model that Automatic uses.

| Field | Meaning |
|---|---|
| `conversation`, `speech`, `transcription` | A `VoiceRoute` each: `account_id`, `model`, `voice`, `style`, `speed` |
| `engine` | `realtime`, `relay`, or empty (Automatic) |
| `turns` | `hands-free`, `push-to-talk`, or empty (hands-free) |
| `read_replies` | Read finished replies aloud outside a conversation |
| `hear_voice` | Give an agent that can hear the recorded turn; empty is on |
| `agents` | What agents may do by themselves: empty (speak and listen), `speak`, `off` |
| `language` | ISO 639-1 code of the person's speech; empty detects it |

A route never holds credentials or endpoints; the account owner
(`provider.AccountManager`) binds them for each request. A route that names
another account drops the saved model and voice (`voice.Overlay`).

## Catalog

`agent/voice/services.json` is the one description of every provider's
voice services; Go code holds no per-provider branches beyond the wire
families. An offer matches an account by provider template, then host, then
protocol (an OpenAI-compatible endpoint is a probe: the person can choose it,
Automatic never does). Each offer lists up to three services:

| Kind | Job |
|---|---|
| `speech` | Text to speech, streamed as PCM, or saved as a file |
| `transcription` | Speech to text, with partial text where the service streams it |
| `realtime` | A full-duplex conversation |

A service names its wire family, path, request templates, response shape,
audio format, limits (`max_text`, `max_seconds`), models (with retirement
dates; a retired model is never chosen automatically), voices and how it
takes a speaking style (`instructions`, `prompt` or a named `choice`).

The wire families (`agent/voice`):

| Wire | Used for |
|---|---|
| `rest` | JSON speech requests: binary, base64, hex or SSE audio |
| `multipart` | File-upload transcription, with SSE partial text |
| `chat-audio` | Chat Completions with audio input or output |
| `gemini` | Gemini `generateContent` speech and transcription |
| `openai-realtime` | Realtime WebSocket; dialects `ga`, `beta`, `grok`, `duplex` |
| `gemini-live` | Gemini Live `BidiGenerateContent` |
| `openai-webrtc` | ChatGPT voice (dialect `live`): WebRTC call with Opus media and a sideband socket |

A bad network loses, repeats and reorders the packets of a WebRTC call.
`packetOrder` puts them in order and holds later packets for at most about
60 ms, only while one is missing. The Opus decoder then fills the gap from the
sound before it, up to 100 ms. Without a gap no packet waits.

OpenAI's REST speech models retire on 2027-01-06, so OpenAI speech uses an
out-of-band response of a realtime session. Long text is split at sentence
ends to fit `max_text`; long recordings are split at their quietest moment to
fit `max_seconds`, and the transcripts are joined.

### Keep the models current

Automatic promises the best current model of each job. For each service the
catalog lists the best model first in quality, names it `default_model`, and
gives each model's end (`retires`); a retired model is never picked. A choice of
the person in Settings always wins and is never replaced.

New voice models appear every few weeks. `catalog_current_test.go` compares the
catalog with what the providers publish and fails when

- OpenAI or OpenRouter lists a voice model that the catalog neither offers nor
  declines in `notOffered`,
- a listed model ends on another day than the catalog says, or
- nobody compared a service with its documentation for 120 days (`checked`).

It skips with `-short` or without a network. When it fails:

1. Read the provider's model and deprecation pages. Add the new model to
   `services.json`, or say in `notOffered` why Crude does not offer it.
2. With an account at hand, measure before you change a default:
   `go test ./agent/voice -run TestLive -v` prints the transcript, the time to
   the first sound and the length of each answer. Change the default only when
   the new model reads and hears without errors and is not clearly slower. Without
   an account, follow the provider's own recommendation and say so in the commit.
3. Set `checked` to today.

Measured on 2026-12-27 with a ChatGPT sign-in: listening wrote the sample
without an error in 0.8 to 1.6 s; speech read 7 of 7 texts completely, with
the first sound after 1.0 to 1.7 s.

### OpenRouter full duplex

In **Settings → Voice**, choose **Hands-free**, the OpenRouter conversation
account and **Gemini Live Duplex 1**. The account must have access to
[OpenRouter Realtime](https://openrouter.ai/docs/guides/overview/multimodal/realtime#google-gemini-live-duplex-1).
OpenRouter bills this model for connected time as well as tokens. The default
remains GPT Realtime 2.1 mini.

A model can override the dialect of its service. The `duplex` dialect sends
one setup with low reasoning effort, then microphone sound and hand-off
results only. It accepts no prior text turns, progress messages or other
unsolicited text. It transcribes the caller and owns replies and interruptions.
The shell drops queued speech when the person interrupts. It does not ask
the service to cancel or truncate. With push to talk, Automatic prefers a
relay; an explicit live call needs hands-free or another model.

To check a specific realtime model with `TestLiveConversation`, set
`CRUDE_VOICE_MODEL` as well as the live account and question below.

### ChatGPT sign-in

The protocol is the one that the Codex client speaks (`openai-alpha:
quicksilver=v2`, `agent/voice/gptlive.go`). ChatGPT refuses other versions. The
call takes its instructions, voice and history with the offer. The sideband at
`/v1/live/{call}` then adds context (`session.context.append`,
`delegation.context.append`, at most 500 bytes each) and reports transcripts,
turns and delegations. The model hears turns by itself, so **End turn** sends a
second of silence.

There is no speech endpoint. `agent/voice/livespeech.go` reads text aloud over
a call: the model decides when to speak, so each text is a direct request to
read it (`prompt.VoiceReadNow`). A text ends when its last words were said and a
short silence follows, not with the end of the turn about two seconds later.
A text that stays silent is asked once more on a new call. An interruption
closes the call, or the model would go on with the old words.

Dictation posts one file to `/backend-api/transcribe`. It has no model choice.

The Sound plugin of ChatGPT and Codex is not a speech service: it is a hosted
tool that queues each clip for up to minutes.

A fake peer cannot show that the service accepts a protocol. After a change to
these files run the live checks with a real account (`CRUDE_VOICE_CONFIG`,
`CRUDE_VOICE_ACCOUNT`, `CRUDE_VOICE_SAMPLE`, `CRUDE_VOICE_QUESTION`):
`go test ./agent/voice -run TestLive -v`. They never refresh the sign-in.

## Voice stream

The core owns the accounts and runs the voice services; the shell owns the
microphone and speakers. They talk over one live stream (`StreamLive`, topic
`voice`, `core/voice_stream.go`) in the input class: ahead of other traffic
and uncompressed. The shell does not receive provider error bodies or transport URLs. Nothing on it is retained or resumed: a lost carrier ends
the activity.

1. The shell sends `Open` and a `voicelink.Start` (activity, agent, route
   overrides, push to talk, vocabulary, recent conversation).
2. The workspace actor resolves the plan (`Workspace.PlanVoice`): settings,
   accounts and agent are read on the actor. The services connect off it
   (`VoicePlan.Open`), so a slow handshake never blocks the workspace.
3. The core sends `Down.Ready` (engine, account, model, voice), then audio,
   states, transcripts (`Heard`, `Said`), hand-off requests (`Call`),
   `Interrupted` and notices. A `Fault` ends the stream.
4. The shell sends `Up` messages: microphone audio, reply text to speak,
   turn ends, interruptions with how much was heard, and hand-off answers.

Audio on the stream is mono 16-bit PCM at 24 kHz (`audio.LinkRate`) in 20 ms
frames. The core resamples for services at other rates.

## Sound devices

`internal/audiodevice` opens the devices a voice activity needs: speakers to
read aloud, the microphone to dictate, both for a conversation. Backends:

- **This computer**: miniaudio through `github.com/gen2brain/malgo` (cgo).
  A build without cgo has no sound devices and says so.
- **A browser**: the page's Web Audio (`app/internal/webpage/static/audio.js`
  and `audio-worklet.js`), for both the shell on the device and the hosted
  shell. The shell drives it with `KindSound` frames of the terminal stream
  and the page answers each 20 ms period with a `KindAudio` frame; the page's
  audio clock drives the exchange. The page asks the browser for echo
  cancellation, noise suppression and gain control. Its permissions policy
  allows the microphone for the page itself only.

With speakers and a microphone at once, native `audio.EchoCanceller` uses
WebRTC AEC3 (`goaec3`) on the actual playback and capture samples. It tracks
speaker delay and suppresses residual echo from the start of playback.
A half-second playback history also catches delayed copies of short sounds
such as the turn cue. The microphone stays open during a reply so the person
can interrupt. A browser's own echo cancellation replaces it there.

## Self-control

Agents can use the person's speakers and microphone by themselves
(`tui/viewmodel/control_voice.go`, `voice_jobs.go`). The person never sets this
up, and there is no question of its own: the permission mode decides as for any
other command. Commands that open the microphone are `execute`, so Manual asks,
Auto Review reviews and YOLO runs them.

| Command | Does |
|---|---|
| `voice.say` | Speaks to the person now. In an open conversation it speaks there. |
| `voice.ask` | Asks aloud, listens for one answer and returns it as text. |
| `voice.listen` | Hears the room and returns the words, and keeps the sound with `path`. |
| `voice.record` | Records to a new audio file, with a transcript on request. It needs no voice account. |
| `voice.heard` | The next words of a listen or record call that goes on. |
| `voice.play` | Plays an audio or video file to the person. |
| `voice.start` | Opens a conversation or dictation in the shown tab, with first words (`opening`). It answers when the call is open. |
| `voice.turns`, `voice.end_turn`, `voice.interrupt`, `voice.stop` | Change the call that `call_id` names. |
| `voice.inspect` | Services with their voices and styles, what agents may do, and the running activity. No words, no credentials. |

- A command needs no window revision: it has no place in the window, and
  `call_id` names the call that it changes. Words return only to the agent whose
  call heard them.
- An open microphone always shows (**Recording 0:12**, **Waits for your answer**)
  with one control that stops it. The agent then gets what was heard and saved so
  far and reads that the person stopped it.
- The microphone closes after `seconds` (30 minutes at most), after the answer, or
  when the agent's run ends.
- A recording never replaces a file, stays inside the agent's checkout, and is
  still saved when the window closes.
- Speech of several agents waits in order. An agent cannot take the microphone
  from the person or from another agent.
- **Agents can** in Settings → Voice limits all of this to speech, or to nothing.

For example, choose `relay` with `settings.set`, set
`voice.transcription.account_id` and `voice.speech.account_id` independently, then
the two models. These choices apply on the next start. A compatible endpoint can
also be chosen for live voice with a custom model ID. Crude never probes it
automatically.

## Agent tools

| Tool | Effect | Does |
|---|---|---|
| `generate_speech` | write | Saves spoken text as `.wav`, `.mp3`, `.opus`, `.ogg`, `.flac` or `.aac`. `lines` makes one file of a dialogue, each line with its own voice, style and pause |
| `transcribe_audio` | read | Transcribes an audio or video file with Settings → Voice → Listening |

Both tools accept a connected `account_id` and `model` for one request.
They follow the permission mode like other file tools. Generated files use
the editor's checked binary writer and Local History. Generation does not
hold a mutation lease across the network. A later edit to the target wins.
A lost or refused synthesis response is not a reason to synthesize twice. Formats other than
WAVE that the service cannot write are encoded with FFmpeg.

## Rules

- One owner: settings in `setting.Voice`, accounts in the account manager,
  services in the core, devices in the shell. The shell never holds a
  credential.
- The microphone is never open without a visible pill that stops it.
- A Settings choice that names a removed account fails with words that say
  so; Automatic never fails over to an account the person excluded.
- Model instruction text (hand-off, read-aloud, transcription prompts) lives
  in `agent/prompt/voice.go`.
