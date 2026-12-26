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
| **Talk with Agent** | Ctrl+Alt+V, palette | A spoken conversation with the agent of the active tab. With push to talk, Ctrl+Alt+V ends each turn. |
| **Dictate** | Palette | Each spoken turn is written into the composer at the caret. |
| **Read aloud** | Below the reply, the chat menu, or **Read Reply Aloud** in the palette | Plays the reply directly, without opening a microphone. |
| **Stop Voice** | Palette, the voice pill in the footer | Closes the microphone and stops speech. |
| **Read replies aloud** | Settings → Voice | Reads each finished reply of the agent you look at. |

**Talk to Another Agent** searches open agents by name, including active
children. The selection opens that exact chat. A spoken request uses the
normal message owner: it starts an idle agent or steers a running turn.
It never consumes a typed draft. A switch of agent or project stops the old
activity rather than retargeting the microphone. In chat, Esc stops voice;
a modal or terminal keeps its normal key ownership. **End turn** is also a
touch action in manual mode. **Configure Voice** opens the application page.

Only one voice activity runs at a time; a new one ends the old one. While one
runs, the footer shows a pill with its state (Listening, Hearing you,
Writing down, Working, Speaking, Reading aloud) and the last words heard or
said. A click on the pill stops it.

Speech can be interrupted: in a hands-free conversation the person talks
over a reply and it stops at once. Crude tells the speech model how much of
the reply the person heard, so the conversation continues from there.

## Engines

A conversation runs one of two ways (Settings → Voice → Conversation):

- **Live speech model** (`realtime`): a full-duplex speech model hears and
  answers the person. Work that needs the project goes to the agent through
  the hand-off tool `ask_agent` (`agent/prompt/voice.go`). The shell submits
  the request to the agent as the person's prompt, tells the model what the
  agent is doing while it works, and answers the hand-off with the agent's
  last reply. The model then speaks the answer.
- **Agent's own model** (`relay`): Crude detects each turn of the person
  (`internal/audio` voice activity detection), transcribes it, submits it to
  the agent with a note that it is speech (`prompt.VoiceInputNote`), and reads
  the agent's reply aloud sentence by sentence as it streams. The agent works
  exactly as with a typed prompt.

Automatic uses a live speech model when an account offers one (the agent's
account first), and otherwise relays. A relay needs an account that
transcribes; with no account that speaks, replies are shown and not spoken.

Turns are **hands-free** (the speech model or Crude hears when the person
starts and stops) or **push to talk** (the person ends each turn).

## Settings

`setting.App.Voice` (`types/setting/voice.go`) is application-owned: a voice,
a microphone habit and a spoken language belong to the person, not to a
project. The workspace edit path refuses `voice`, and the Voice page shows
"Application only" in workspace scope. Every field is an explicit choice;
an empty field is Automatic and follows the connected accounts live.

| Field | Meaning |
|---|---|
| `conversation`, `speech`, `transcription` | A `VoiceRoute` each: `account_id`, `model`, `voice`, `style`, `speed` |
| `engine` | `realtime`, `relay`, or empty (Automatic) |
| `turns` | `hands-free`, `push-to-talk`, or empty (hands-free) |
| `read_replies` | Read finished replies aloud outside a conversation |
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
| `openai-realtime` | Realtime WebSocket; dialects `ga`, `beta`, `grok`, `quicksilver` |
| `gemini-live` | Gemini Live `BidiGenerateContent` |
| `openai-webrtc` | ChatGPT voice: WebRTC call with Opus media and a sideband socket |

OpenAI's REST speech models retire on 2027-01-06, so OpenAI speech uses an
out-of-band response of a realtime session. Long text is split at sentence
ends to fit `max_text`; long recordings are split at their quietest moment to
fit `max_seconds`, and the transcripts are joined.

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

With speakers and a microphone at once, `audio.EchoCanceller` removes the
speakers from the microphone: a partitioned-block frequency-domain adaptive
filter with a foreground and a background filter (the two-path method), so
the person's voice during double talk does not detune the output filter.
A browser's own echo cancellation replaces it there.

## Self-control

`voice.inspect` describes an exact session and agent in the originating shell,
including available services, call ID and active route. It returns no transcript,
connection headers, endpoints or draft. `voice.start` asks the person on that
device to start `converse`, `transcribe` or `speak`. A successful request means
the confirmation opened, not that the microphone opened. Cancel is selected
first. A conversation can override the engine and turn mode for one call.
`voice.stop`, `voice.interrupt` and `voice.end_turn` require the same call ID,
shell revision, open epoch and agent target. They never stop the agent.

Use `settings.fields`, `settings.set` and `settings.reset` in application scope
for `voice.engine`, `voice.turns`, `voice.language`, `voice.read_replies` and
the three routes. For example, choose `relay`, set `voice.transcription.account_id`
and `voice.speech.account_id` independently, then set the two models. These
choices apply on the next start. A compatible endpoint can also be chosen for
live voice with a custom model ID. Crude never probes it automatically.

## Agent tools

| Tool | Effect | Does |
|---|---|---|
| `generate_speech` | write | Saves spoken text as `.wav`, `.mp3`, `.opus`, `.ogg`, `.flac` or `.aac`, with Settings → Voice → Speech unless the call names a voice, style, model or speed |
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
