# Voice

> Status: Current reference for spoken conversations, dictation, reading
> aloud, the agent voice tools, the voice catalog and the voice stream.

**Talk is the agent’s ears and mouth.** It is not a second assistant. The
person speaks directly to the agent in the active tab. The live voice can
answer ordinary conversation from shared context without a coding run.
Work, changes of plan, uncertain facts and tool use belong to the same
agent's normal execution path, with its permissions and receipts. Both
speak as one person. There is no additional send step in hands-free mode.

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
when nobody spoke. Send records the device sample position. It waits for the echo filter to
reach that position before it sends the end marker. Later samples are not
part of this turn. This protects the last word already captured. It cannot
guarantee the speech service recognizes it. A new push-to-talk turn waits for
queued speech, not trailing silence. The shell checks when audio was captured,
not when the echo filter returned it. Samples from the reply cannot enter the
new turn. If the agent speaks before **Send**, Crude pauses recording and
keeps the words already recorded. Residual sound below the speech floor
alone cannot send a turn.

In a hands-free call the microphone can pause the speaker before captions
arrive. Crude holds up to two seconds while it checks for speech. Room
noise alone does not discard the answer. A confirmed interruption stops
playback. The shell reports how much of this reply reached the device,
not the opening cue or the reply before it.

After an interruption, the rest of the cut answer can still arrive. It stays
silent and does not go into the chat. The next answer often starts before the
last caption of the person, so a caption alone does not decide
(`spokenReply.newAnswer`). A pause of 300 ms in the received sound, or a gap of
more than 800 ms on the clock of the service, separates the two. A slow network
does not count as a pause. The final caption of the service can span both
answers. Then the chat keeps only the words that were played. A space in a
caption is no speech and interrupts nothing.

The new answer can also start in the last words of the person, and a caption
comes up to a second before its sound. The start then waits for 300 ms of quiet
(`earlyAnswer`). Without that a real call showed "welcome—goodnight." If the
person speaks on after the first sound, nobody hears that answer. A final
caption can miss the first word of its own captions. Then the captions stay
(`partOf`).

Work reports wait for 700 ms of quiet. After a false interruption, replay
a report cut in its first two seconds. Later, use completed spoken sentences
to find where to resume. New words and **Hush** take precedence. After
**Hush** (`Up.Hush`), a report that still waits stays in the chat only. These
choices adapt [Jarvis §3.3.1](https://arxiv.org/abs/2610.07506) for one
caller. They do not classify short words as listening sounds by spelling.

A remark such as "I stopped" or "I look into it" has a meaning only at once
(`Up.Passing`, `Call.Remark`). When the person speaks on before they hear it,
nobody says it. In a real call the voice said after a stop what they had already
corrected. Crude speaks a remark first and alone, and then its words become a
chat row, because no message of the agent has them.

Four more rules make sure that a report is heard:

- The ChatGPT service can leave the last words of the person open until it
  speaks itself. After two seconds of quiet the report comes anyway, and the
  service then ends those words (`dialogue.unended`). A caption with only a
  space opens nothing.
- The live model can start to speak by itself. Nobody hears that, and a report
  waits until it ends (`spokenReply.unasked`). Otherwise its end would count as
  the end of the report.
- If the service does not start to speak within eight seconds, Crude sends the
  report once more. After that it says that the reply is in the chat.
- A bad network can lose all the sound of an answer, while its words arrive on
  the other connection. Crude then asks the service once to say it again.
- The service can end its turn between two words and say the rest in a new one.
  If a reply stops in the middle of a sentence, its rest is still heard for two
  seconds, and the next report waits (`spokenReply.goesOn`).

## Engines

A conversation runs one of two ways (Settings → Voice → Conversation):

A ChatGPT sign-in alone covers every job: live conversation, speech and
listening. Automatic uses it with no other choice.

- **Live audio** (`realtime`): one full-duplex connection carries speech in
  both directions. The live service can respond immediately. A delegation
  signals work and supplies a return address, not the person's words. Crude
  builds the request from caller transcripts, never from tool arguments.
- **Listen, then reply** (`relay`): Crude detects each turn of the person
  (`internal/audio` voice activity detection), transcribes it, submits it to
  the agent with a note that it is speech (`prompt.VoiceInputNote`), and reads
  the agent's reply aloud sentence by sentence as it streams. The agent works
  exactly as with a typed prompt. When the agent's model can hear, the message
  also carries the recorded turn as an attachment (`Session.VoiceForAgent`,
  `prompt.VoiceHeardNote`), so it understands names and tone that a transcript
  loses. **Include audio in chat** turns that off.

Automatic uses a live speech model when an account offers one (the agent's
account first), and otherwise relays. A relay needs an account that
transcribes; with no account that speaks, replies are shown and not spoken.

Turns are **hands-free** (the speech model or Crude hears when the person
starts and stops) or **push to talk** (the person ends each turn).

### What reaches the agent

A live call to a root agent starts from the session's project instructions
and visible conversation, not just the messages currently on the screen.
The selected live service receives this text even if its account differs
from the coding model's. Private reasoning, tool payloads, and attachment
bytes are not included in that history. A service can impose its own limit
or shorten history. Separate services do not receive this project context.

The session retains the full conversation. ChatGPT sign-in has a smaller
startup view, `Service.startup`:

- **It ignores `instructions`.** The service takes that field of the call, also
  as the Codex client sends it, reports no error, and does not follow it. The
  voice then said "I'm ChatGPT" and knew no rule of this file. A `session.update`
  is refused ("Instructions cannot be updated after initialization"). The first
  messages with the role `developer` work. So the role
  (`prompt.VoiceConversation`) is the first message, before the chat.
- **One limit holds for all first messages.** Crude sends up to 128 items and
  26 KiB. Over about 35 KB of English the service drops *all* of them, again
  without an error. The [public Live
  API](https://developers.openai.com/api/docs/guides/live-conversations)
  documents 128 messages and 8,192 tokens.
- The role goes first, then the chat. If only the item count overflows, Crude
  quotes older lines by speaker in one item. From a larger chat it keeps the
  newest messages and some opening context, in order, and tells the voice to
  check missing facts through a hand-off.
- The system prompt of the agent and the project guidance follow only when each
  still fits as a whole. They need the frame of `prompt.VoiceBackground`: without
  it the voice took their rules for its own and handed over 7 of 63 test
  sentences for nothing, with it 2, and without this background 1.
- Do not add a large context after the start. The model takes it in real time
  with the sound: 46 KB made it deaf for 20 seconds. A note of up to 4 KB while
  the person speaks loses no word.

To check that a service follows its instructions, hide a fact in them and ask
for it. "The person's cat is called Copper" is enough. Other services take all
of it as instructions. OpenRouter refuses an earlier answer as a message, so the
chat goes there as quoted text (`quotes_history`).

A final caption ends recognition for one item. It does not start work.
The service can ask for work before the caller finishes. Crude binds that
signal to the open group of caller items. It does not use generated tool
arguments as speech. A new onset can extend an unfinished request, but a
reply separates the request from the caller's next interruption. An explicit
push-to-talk Send uses the recorded turn. If the service neither answers nor
asks for work, Crude prompts it once and offers recovery. The speech clock
protects unfinished words; steady room noise cannot hold a finished request
indefinitely.

The ChatGPT service sends the final caption of the person together with its
own next words. After "stop" it stays silent, so that caption can come many
seconds late. A request is therefore also complete when the service asked for
work, the microphone was quiet for 700 ms and no more captions came
(`dialogue.take`). Before it checks for an interruption, Crude removes the
words it already sent. A late copy cannot cut off the answer. A correction
can interrupt it and only the new words go to the agent. Without the
service's request a partial caption never starts work.

In a new call the live model can take the history as a request and ask for work
before the person speaks. That request is not for their next words, also when
they begin to speak before its captions could come (`early` in
`agent/voice/handoff.go`). Crude settles it without a notice.

Crude closes a hand-off that needs no spoken result with
`Conversation.Settle`. The model only knows that text. As speakable text it
made the model ask for the same work again every two seconds.

`Session.RecordVoiceDialogue` saves direct exchanges on idle and working
roots. Chat rows and the model context commit in one transaction, by speaker,
without starting a run. A completed exchange need not wait for a later
utterance to finish. A disconnected call can keep final words without a
reply. An unanswered partial is not a final. While a native run works, the
next request reads newly committed lines in their original positions. A
steering event does not carry its own copy of this history.

The voice often answers words that a running agent takes only after its current
step. Such an answer waits (`Session.holdSpeech`) and comes into the chat right
after its request, never above it. It comes at once when the run stops, when the
person takes the words back, or when the session closes. An exchange that starts
with the person does not wait.

The rows read like written text (`write` in `agent/voice/dialogue.go` and `voicelink.Tidy`):

- What one speaker says in a row is one line, also when the service cut it in
  pieces.
- Captions have odd spaces ("a walk .That's a typo , so"). `voicelink.Tidy` repairs the
  spaces and keeps the words. The agent gets the same text.
- A reply that the person cut ends with "…".
- The service writes notes about sounds, such as "[laugh]". Nobody said them, so
  they are not in a caption (`soundTags`).

Work uses normal input admission. The shell acknowledges the exact request
at admission, not playback. A failed save leaves the words available as
quoted context in the call. A rejected request is not resubmitted. A result
that arrives during someone else's speech waits for a pause. A new work
request supersedes the older return address. Playback does not duplicate
an existing answer in chat. Stop closes the microphone without starting
work. Children and services with no history channel do not have the same
context as a connected root.

**Include audio in chat** applies to live and relay calls. With it on, a model and
protocol that accept WAV get a recording of the caller's speech as well. The
recording is a session attachment, not a second transcription request. There
is no recording for Incognito, a text-only model or when the setting is off.
Where the protocol takes Ogg, the recording is Ogg Opus (`audio.OggOpus`), a
seventh of the size of the WAVE file: a request can carry every recording of a
call, and on a slow network 2.6 MB of WAVE held each new sentence up for 40
seconds. The text remains usable if the recording cannot be sent. Use
**Push to talk** to set the exact end of a long request yourself.

Design references: [GPT-Live client delegation](https://developers.openai.com/api/docs/guides/live-delegation?delegation-mode=client),
[Codex's handoff history](https://github.com/openai/codex/blob/main/codex-rs/core/src/realtime_history/handoff.rs),
[Gemini Live events](https://ai.google.dev/api/live), [LiveKit chat context](https://docs.livekit.io/agents/logic/chat-context/)
and [Pipecat turn detection](https://docs.pipecat.ai/pipecat/learn/speech-input).
The ChatGPT sign-in wire below is distinct from the public Live API. In a
scripted WebRTC call a hand-off preceded the final input transcript by 654 ms;
the first output words arrived between those events.

### What the interaction tests measure

[Talk acceptance](../guides/validation.md#talk-timing-recognition-and-intent)
separates the audio, timing and work checks. These are design references,
not head-to-head scores:

- [Orca capture](https://github.com/stablyai/orca/blob/2bad40e9abb97a9fe02395b2da613b1dbb8acd08/mobile/src/dictation/recording/mobile-dictation-finish.ts)
  drains capture before finishing. Crude uses a sample boundary rather than
  adding a fixed recording tail. Orca dictation is different from its
  [community voice add-on](https://github.com/skyshab/orca-voice-mode/blob/bd6479dedd2aaf6cfc21885693beb04dd4605462/helper/src/voiced.py).
- [LiveKit](https://github.com/livekit/agents/blob/a1e3c415fa81fb5f2dee61e68ea5eca2fa58fe61/livekit-agents/livekit/agents/voice/agent_activity.py)
  ties interrupted speech to its owner.
  [Pipecat](https://github.com/pipecat-ai/pipecat/blob/7d96b511273d93a84ba1a1c762a89ea3a70477e1/src/pipecat/pipeline/llm_with_backend/connector.py)
  separates recording a result from speaking it. An interruption can end
  playback without cancelling the task or erasing its result.
- [Hermes](https://github.com/NousResearch/hermes-agent/blob/6035f83cb961440f22166164a3ca879b63b5fd16/speech/voice/live_delegation.py)
  tracks running requests and steering. Crude uses prompt admission receipts,
  not text similarity, to identify work.
- [Full-Duplex-Bench](https://arxiv.org/abs/2604.04847) and the
  [voice evaluation guide](https://developers.openai.com/cookbook/examples/audio/voice_agent_evaluation)
  distinguish completion, interruption and latency. Test a new turn while
  the previous result is still in flight, not just alternating lines.
- Developers describe [triage in short spoken reports](https://news.ycombinator.com/item?id=51035303)
  and [explaining a project at length](https://news.ycombinator.com/item?id=49353488).
  Keep answers easy to interrupt, but preserve long input. Conversation
  research on [timing](https://pmc.ncbi.nlm.nih.gov/articles/PMC2705608/),
  [repair](https://doi.org/10.1371/journal.pone.0136100) and
  [responsive listening](https://doi.org/10.1038/s44271-025-00342-2)
  motivates asking about the missing part, not guessing. It does not
  establish a single correct pause length or prove user satisfaction.
- Incident shapes: [undelivered speech](https://github.com/openai/codex/issues/59635),
  [late answers](https://github.com/openai/codex/issues/67764),
  [cut-off endings](https://github.com/anthropics/claude-code/issues/103080),
  [lost beginnings](https://github.com/anthropics/claude-code/issues/43240),
  [false interruptions](https://github.com/livekit/agents/issues/7063) and
  [phantom partials](https://github.com/livekit/agents/issues/8936).

## Settings

`setting.App.Voice` (`types/setting/voice.go`) is application-owned: a voice,
a microphone habit and a spoken language belong to the person, not to a
project. The workspace edit path refuses `voice`, and the Voice page shows
"Application only" in workspace scope. Every field is an explicit choice;
an empty field is Automatic and follows the connected accounts live. The page
names the account and the model that Automatic uses.

Live conversation, Reading aloud, and Dictation and transcription each have their own account. An automatic choice shows only its Account row. Choose an account to see the
Model, Voice, Style and Speed rows; choose Automatic again to remove these choices.
A job that has a saved choice without an account also shows the rows, so the person
can find and remove it.

The Model row opens a list: the models of the catalog, then the others that the
account serves (`voice.models`, `Client.Models`, `list` in the catalog). A typed ID
works too. A model and a voice belong to one account, so a choice of them without
an account also sets the account.

Automatic also chooses a voice that fits the name of the agent
(`session.NameSounds`, `Service.VoiceFor`): Maryam gets a female voice. Many names
do not tell, such as Sam or Yuki, or a name that the person gave. They get the
standard voice. `sounds` in the catalog says how listeners hear a voice, once for
each voice ID. A chosen voice always stays.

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
the list of the account's models (`list`), audio format, limits (`max_text`, `max_seconds`), models (with retirement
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

A WebRTC call opens, and a lost one is back, only when its media path is
connected. Before that the library accepts sound and sends nothing, so the first
words of the person were lost. The path and the socket open at the same time. A
path that does not connect in five seconds is a network failure. On a real slow
network every third path stayed closed, and the next attempt worked. So the
first connection tries again too (`voice.OpenDurable`), for about 20 seconds.

A call shares the upload with everything else on the network. Crude sent a
packet each 20 ms, also in silence. On one real network speech then waited up to
80 seconds in the upload, and no packet was lost. `uplink` now sends much less:

- One packet holds one Opus frame of 20 ms, at 24 kbit/s. **Never put more
  frames into one packet.** RTP and Opus allow it, and it saves upload, but the
  ChatGPT service then hears badly: of a person's two short sentences it
  understood 0 of 4, and it took Persian for Hebrew and Turkish. With one frame it
  understood all of them, also 48 dB below full scale. The bit rate changes
  nothing between 24 and 64 kbit/s.
- A quiet microphone sends nothing. The time in the packets goes on, and the
  clock of the service too, so the service still hears a pause. Do not send a
  frame now and then to keep the call alive. When packets come late once, the
  service plays them late, and it gets back to real time only in a silence
  without packets. With a frame each 400 ms, and also with sound all the time,
  one stall of three seconds made each later answer 2.5 seconds slower.
- One second of silence follows the last sound, because the service hears the end
  of a turn in it. The 300 ms before a sound go out with it. The first three
  seconds of a call always go out.
- A gap of the network can swallow a sentence while the call stays open. The
  sound of the service has a packet each 20 ms, also in silence, so
  `EventGap` tells of half a second without one. If the person spoke in the gap
  and no caption follows in four seconds, `pendingSpeech.repeat` sends that
  sentence once more. No reply plays in a gap, so the sentence is not an echo.
- `audio.Gate` finds the silence, not `audio.Detector`. The detector must be sure
  of speech and misses a soft voice in a noisy room. The gate must be sure of
  silence: all that is 3 dB above the noise goes out. Noise that changes goes
  out too, which costs only upload.

On the same slow network the upload was then empty soon after each sentence, and
the answer came after 1.5 to 4.3 seconds instead of 5.7 to 18.5. A fast network
answers as before.

### When the network breaks

A live conversation outlives its connection (`voice.Durable`). Three signs tell
of a loss without a word from the network:

- The service sends sound all the time, also silence. When the person speaks
  and nothing at all arrives for two seconds, the call is gone. The longest gap
  in healthy calls was 0.25 seconds.
- A ping has no answer and nothing arrived for six seconds. A late answer alone
  is no loss: on a slow network it took up to 22 seconds while the sound of the
  call went on. A socket that is silent for 30 seconds is gone in any case.
- The ICE limits, for a call in which nobody speaks.

A connection can also live and still be useless. When the upload is too slow, the
sound waits in it. In one real call a "stop" came through after a minute, and the
next connection had the same words in eight seconds. The service tells its clock
with each caption and about every 15 seconds, also in silence (`serviceClock`).
Captions normally come 0.6 to 2.7 seconds after the sound. When the clock stays
more than six seconds behind for two seconds, or does not come at all, Crude opens
the next connection and sends the open words again, at most once a minute. A
reply that plays ends first.

On a bad network some media paths never work, and the next one does. If a call is
not open after three seconds, Crude starts a second one beside it, and the first
that works stays (`voice.dial`). This is true for the first call and for each new
connection.

The conversation then opens a new connection by itself, with the shared retry
rules, for at most two minutes. The microphone stays open, and the shell shows
**Connection lost. Connecting again…**. The voice does not talk about it.

- The connection waits up to five seconds for final words (`Event.Saved`).
  It then reads the project instructions and the current chat again.
- The dialogue and its hand-offs stay the same. The agent goes on with its
  work. A result that arrives during the gap is told on the next connection.
- The person does not repeat anything. `pendingSpeech` keeps up to 30 seconds
  of the sound that the service did not confirm with a final transcript or a
  hand-off, also from the seconds before the loss was known. The next connection
  gets it in order and at normal speed: a faster upload lost words on a real
  call. A request that was handed over does not go out again.
- `Call.Ago` tells how old such words are. Words from before a permission
  request do not answer it. Words after it do, as always. The core measures the
  age and includes any delay the page reports for buffered sound.
- If more than 30 seconds are lost, the voice asks for that part again
  (`prompt.VoiceWordsLost`).
- `voice.Lost` decides. The proof is on permanence: a refused account, a
  policy or a proxy ends the conversation at once with the reason.

A lost browser link is different from a lost service connection. In a hosted
shell the call continues on the computer. Only the original document has the
open microphone and its random call label. In a device shell the core owns
the conversation on the retained client session. A return names that exact
workspace and call, with no new Start, plan or provider connection. Incognito
still ends with its owning carrier. A closed or replaced session cannot return.

Both links number microphone periods and speaker output. The device link
numbers the whole conversation, including turn boundaries, hand-offs and
their answers. A cumulative receipt confirms admission, not a socket write.
`internal/callstream.Window` keeps only outstanding messages in memory and
resends the unconfirmed suffix in order. Duplicate numbers have no effect;
a missing number stops the call instead of submitting a partial instruction.
The limit per direction is 30 seconds of sound, 2,048 messages or 4 MiB.
A gap can last longer than that. Then the speaker direction drops silence and
the oldest sound, never a caption or another message, and the call goes on.
No sound, label or receipt goes to browser storage. The page keeps only a
flag in session storage so it can say that the call ended on a reload.

In the gap the service hears silence and takes half a sentence for a whole one.
In one real call "How many minutes are" started work. The microphone brings a
frame each 20 ms, so `pendingSpeech.cutOff` knows of the gap at once. If the
last words before it had no pause after them, their request waits for the rest.
Both halves are then one request. Without the rest nothing starts. The answer of
the service to the half waits too (`playbackHold.half`). The rest removes it.
Without the rest the person hears it after the return.

The page shows **Connection lost. Connecting again…** with **End call**.
The original microphone can hold 30 seconds. A short cue or the waiting answer signals the return.
The page drains up to two periods per tick. `pendingSpeech` paces live
service input at 1×. Elapsed times travel with the sound and spoken requests,
so words from before a permission question cannot answer it. A longer gap
asks for a repeat. End, leaving the page or a two-minute timeout discards the
buffer. An offline hangup ends only the original call when the link returns.
A hangup has its own stream, so it also ends a call whose sound stream is dead.
Dictation, recording and read-aloud sessions do not opt into this recovery.

### What the voice knows about the work

The shell supplies the work state, what it waits for and the steps of the
plan with their state (`App.tellVoiceWork`, `prompt.VoiceWork`). So the voice
itself can answer "what is still open?". It sends the opening state and
checks for changes on turn transitions and once a second during a live
call. The state always names the open step and the command or edit that runs. How
a request to the model goes is not part of it. A new action goes at most once
every six seconds, and the plan only when it changes. A new connection gets all
of it again. This is context, not a
spoken report. A step that is left out does not count as completed work.

During the whole call, the voice also says each message that the agent writes
(`voiceFeature.unspoken`). A person who hangs up and calls again, or who opens
the first call while the agent works, hears the results without a new question:

- A message is spoken when the service closes its text, while the work goes on
  (`stream_text_end`, `Conversation.EndText`). The next tool call can take ten
  seconds more. Text that the model still adds to the message is spoken after
  it. It goes as `Up.Interim`, so the return address of the request stays open
  for the result. Each message is spoken once. A cut message is not spoken.
- A message can be from before the agent had the person's last words, and its
  plans are then out of date. It goes with `Up.Earlier`, and the voice says only
  what is still right. Without this, the voice took "do that one first" as an
  answer to a sentence that the person never heard.
- The same is true for a later turn, for example after a background command
  or a typed message.
- What the person types during the call goes to the live model as a silent
  note (`Up.Typed`). The agent answers it.
- The voice asks an approval or a question at once, and
  the person answers by voice or on the screen. `prompt.VoiceAnswerSystem`
  lets the Errand model read the words, in any wording and language
  (`Workspace.PrepareVoiceAnswer`). The shell then gives that answer as a
  click does, for each kind of request. The answer belongs to the request
  that was open when the person spoke. If the words do not answer it, the
  voice asks again. A question of a main agent does not block it: the agent goes
  on, also gets the words, and the voice does not ask again.
- The person can ask what a request is for. The agent waits and cannot speak, so
  the same reading answers from the latest talk and the plan
  (`App.requestDetails`, `Answer.Reply`). The agent hears what its voice said
  and does not answer again.
- The agent gets what the person says meanwhile at once, as a note to the
  running work, and reads it after the answer. If they say more before Crude
  read the first words, one reading takes all of them. So a correction wins.

### Stop by voice

A running agent takes new words only between two of its steps. One step can
take a minute and edit files. So while the agent works, the Errand model first
reads the words (`prompt.VoiceStopSystem`, at most eight seconds). If they stop
or hold the work, Crude stops the run at once as the Stop button does, and the
voice says "I stopped", unless the live model said something to the words
already. The words then start a new turn, in which the agent says what is changed
and what is half done, and waits. All other words go to the
running work. The same check runs while an approval or a question waits: a no
refuses only that request, and a stop ends the run.

- The check starts with the first finished sentence of a person who still
  speaks (`App.checkSentence`). `Question.Open` then tells the model that more
  words follow: "stop" stops, and a lone "wait" does not. An unfinished turn
  never starts work.
- "Hold on a second", and then silence: the speech service can wait ten seconds
  for more words. After 1.5 seconds the words count as complete
  (`App.checkPause`), or at once when the voice begins to answer them. "Okay" from
  the voice is no stop: in a test call the work ran on for 14 seconds after it,
  until the next words brought the final caption.
- The Errand model answers in about three seconds, but one answer in twenty takes
  more than eight, and a gap of the network gives none. After four seconds Crude
  asks again and takes the first answer (`retry.Race`, at most three requests;
  also for approvals and questions). When early words still have no answer, the
  next pause reads them again, until the turn ends.
- When they speak on after such an early stop, all the words are read again. If
  together they do not want a stop ("okay, go on", or "wait, which one was
  that?"), the agent goes on with the work at once (`prompt.VoiceGoesOn`), also
  when the live model answered the words by itself. If no answer comes, for
  example in a gap of the network, the agent reads all the words itself and
  decides (`prompt.VoiceStopUnread`).
- The live model answers some words by itself, and those never become a
  request. The core sends them as `Down.Aside` when that answer begins. They get
  the same check, and they can answer an open request. A remark changes nothing,
  and the voice does not ask again. If the live model then hands the words over,
  `Call.Aside` is true and they are not checked twice.
- "No changes" alone can sound like a stop. After "check the count" it is a rule
  for the check. So `Question.Before` holds what the person said just before. If
  they say more while a check still runs, the next check reads both parts and
  only its answer counts (`voiceCheck.merged`).
- `Question.Before` also tells who the words are for. "No, not today, thank you"
  after "Hello? Yes, this is him" is for the phone. The service ends a turn at
  each breath, so the call keeps the last three turns (`Status.Earlier`). With only
  "Hello" before them these words stopped the work in a test call. With all of
  them, 56 of 56 readings of such talk were right.

See `TestVoiceStopsTheWork`, `TestPauseStopsTheWorkUntilTheNextWords`,
`TestAPhoneTalkDoesNotStopTheWork`,
`TestLaterWordsExplainTheEarlierOnes`,
`TestWordsThatTheVoiceAnswersStillCount` and
`TestVoiceStopsWorkThatWaitsForApproval`.

### Goodbye

A person said "wrap it up" and "bye" four times before a call ended: a live
speech model only says goodbye back. So Crude reads the last words for a goodbye
(`App.checkGoodbye`, `Question.Leaving`, `prompt.VoiceLeavingSystem`), in any
wording and language, 250 ms after the caption stands still. In 71 sentences in 11
languages there was no wrong answer. It takes about two seconds, the time in which
the voice says its own goodbye.

- The microphone closes at once (`voicecall.Leave`). The call ends when the
  goodbye of the voice has played, or after 0.9 seconds when it says nothing, and
  never later than after three seconds. The screen says why the call ended.
- More words make the answer void, so "bye" at the start of "by the way" ends
  nothing.
- With running work, "wrap it up" can mean that work. The call then goes on. A
  goodbye does not stop the work.
- The agent does not get the goodbye, also when the voice hands it over. When the
  same words hold work ("commit it, and bye"), the agent gets them first, so that
  the chat shows them before the goodbye of the voice. The call waits at most one
  second for that. The agent gets them also after the end of the call
  (`App.goodbyeWork`).
- The chat keeps the last words, although their final caption never comes
  (`dialogue.hangUp`).

The log of the core has one `VOICE` line when a call opens (account service,
model, voice, time to open) and one when it ends (duration, cause). It never has
the words.

See `TestGoodbyeEndsTheCall`, `TestWordsAfterAGoodbyeKeepTheCall`,
`TestGoodbyeKeepsTheWork` and `TestLeaveEndsAfterTheFarewell`.

### Small talk that the voice hands over

The live model hands about one in ten sums, jokes and goodbyes to the agent. In a
real call it said good night, and 18 seconds later the agent did too. (ChatGPT
ignored its instructions in these tests, see
[What reaches the agent](#what-reaches-the-agent). With them it hands over 1 or 2
of 60.) So a small model reads each
short hand-off of a live call (`App.readNeedlessWork`, `Question.Handed`,
`prompt.VoiceHandedSystem`) while the live model speaks.

- If the words need no agent, Crude returns them (`Up.Declined`,
  `dialogue.decline`). The chat gets the words and the answer of the voice. No work
  starts, and work that runs does not get them.
- A doubt, an error or no answer in four seconds means that the agent gets the
  words. In 167 real hand-offs, read twice, no request was lost.
- If the live model hands the same words over again, the agent gets them.
- Long words, the answer to an open request and a stop are not checked.

See `TestSmallTalkThatTheVoiceHandsOverStartsNoWork`.

### Work that the voice missed

A live speech model likes to explain. In a new chat a person said "I paste two
files and only one arrives", and in 11 of 15 such calls it told what usually
causes that and handed nothing over. It can also promise to look and not do it.

So the Errand model reads each answer that the voice gives alone, also when no
work runs (`App.readMissedWork`, `Question.Missed`, `prompt.VoiceMissedSystem`).
If the words need the agent, it gets them as a note (`prompt.VoiceMissed`), and
the voice says that it looks into them, in the words of the small model. Small
talk starts nothing. In 184 readings of 92 sentences there was no wrong one, in
about three seconds each. Half of them had no word of the voice yet, because the
check starts when the voice does.

- The voice can go on for 15 seconds, so the agent does not wait for its end.
  `voicelink.Up.Agent` makes the words a request at once, as a hand-off of the
  model does (`dialogue.handOver`). The chat shows them before the work, and the
  agent also gets the recording. A later hand-off of the model joins this request.
- The voice gets a note at the same time, like a speaker who reads a teleprompter
  (`prompt.VoiceTakenOver`): what it says is a guess, and the agent checks it. A
  live model hears that while it speaks. In 11 of 11 answers with this note it
  ended its guess and said "I'll check that" in its own words. The long guesses
  ended about 12 seconds after the question and not 19. A model that hears no
  notes while it speaks says the sentence of the small model after its answer.
- When the answer has ended, the chat has the words already. Then the agent gets
  a note, which does not show them again. It waits until the chat has them, at
  most 20 seconds (`App.chatHas`), so the order is right. The chat paints the note
  as a quiet line, never as words of the person (`ChatMessage.IsRuntimeNote`).
- If the live model hands the same words over later, the agent does not get them
  twice.
- A newer request can reach the agent first. The agent still gets the note, which
  says that the newer words win and that finished work needs no word. Without it
  the work would be lost: the agent takes an answered question as settled.
- Words that stop the work, or that answer an open request, are not read again.

See `TestAgentGetsTheWorkThatTheVoiceMissed`.

### Words that the service lost

On a bad network the live service can get only a part of a sentence. "Okay. Go
ahead, then" arrived as "Okay", and the voice said that it waits for the go-ahead.
The recording has all the words. If a caption that the voice answered alone has
fewer than five letters for each second of speech, Crude turns the recording into
text (`TranscriptionOptions.Reread`). The chat then shows all of the words, and the
two checks above read them. In 38 real turns only that one was so short, and its
text came back in 0.7 seconds.

- The recording goes only to the account of the call, or to the transcription
  account that the person chose. Without one of them nothing changes.
- The new text must hold the words of the caption, because noise can become
  invented words. If the person speaks on, the next turn has the words, and the
  new text is not used.
- The chat waits at most four seconds for it, and not at all when the call ends.

See `TestWordsThatTheServiceLostComeFromTheRecording`.

### One voice for several agents

A person talks with one voice at a time:

- `core.voiceFloor`: a new conversation, in any window or on any device,
  takes the floor. The one before ends and says that it moved.
- When another agent needs an approval or has a question during a call, the
  voice on the call tells the person, with the name of that agent. A spoken
  answer decides it. If the words are not an answer, the request stays on the
  screen and the voice does not ask again.
- `voice.say` and `voice.ask` of another agent go through the voice on the
  call (`App.passOn`). The agent on the call sends an answer back with
  `agent_send`. No second voice speaks and no second microphone opens.

OpenAI's REST speech models retire on 2027-01-06, so OpenAI speech uses an
out-of-band response of a realtime session. Long text is split at sentence
ends to fit `max_text`; long recordings are split at their quietest moment to
fit `max_seconds`, and the transcripts are joined.

### Keep the models current

Crude cannot choose the model of a ChatGPT sign-in. The service accepts any name,
also an invented one, and does not say which model answers.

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

An OpenRouter account talks without a choice: Automatic uses **Gemini 4 Live**.
Its key needs access to live audio. When a service refuses a call, or opens it and
refuses the settings, Automatic goes on with the next account that has live audio,
and then with separate services (`voice.ConversationPlans`,
`VoicePlan.openConversation`). It says so on the screen. OpenRouter serves the
OpenAI models through Azure for many keys, and Azure does not write down what the
person says. Such a call ends with an error at its start
(`RefusedError`, `realtime.accepted`); before, it went on without instructions and
tools.

For full duplex, open **Settings → Voice**, choose **Hands-free**, the OpenRouter
conversation account and **Gemini Live Duplex 1**. The account must have access to
[OpenRouter Realtime](https://openrouter.ai/docs/guides/overview/multimodal/realtime#google-gemini-live-duplex-1).
OpenRouter bills this model for connected time as well as tokens.

A model can override the dialect of its service. The `duplex` dialect sends
one setup with low reasoning effort, then microphone sound and hand-off
results only. It does not accept separate prior-turn messages, so Crude quotes the
conversation by role in its setup. It takes no unsolicited progress text. It transcribes the caller and owns replies and interruptions.
The shell drops queued speech when the person interrupts. It does not ask
the service to cancel or truncate. With push to talk, Automatic prefers a
relay; an explicit live call needs hands-free or another model.

To check a specific realtime model with `TestLiveConversation`, set
`CRUDE_VOICE_MODEL` as well as the live account and question below.

### ChatGPT sign-in

The protocol is the one that the Codex client speaks (`openai-alpha:
quicksilver=v2`, `agent/voice/gptlive.go`). ChatGPT refuses other versions. The
call takes its voice, role and history with the offer
([What reaches the agent](#what-reaches-the-agent)). The sideband at
`/v1/live/{call}` then adds context (`session.context.append`,
`delegation.context.append`, at most 500 bytes each) and reports transcripts,
turns and delegations. The model hears turns by itself, so **End turn** sends a
second of silence.

When a [proxy](network.md#addresses-that-must-not-leak) carries media,
`proxyMux` gives Pion only the proxy sockets. The built-in active TCP dialer
would go directly to the peer. Disable it, interface gathering and mDNS.
Send the original offer before gathering, not the local description. Parse
numeric media endpoints from the answer and give ICE virtual datagram
addresses for this call only. ICE checks both paths. UDP has higher priority;
the stream path uses RFC 4571 framing for ICE, DTLS and media. Close the other
path once connected. A broken stream or lost SOCKS association wakes the
reader and lets the existing conversation reopen. A route change blocks
writes on the old path and reopens the call on the new route. Failed ICE
checks, timeouts and temporary proxy errors use the same reconnect budget.
Never treat an outage as permission to connect directly.

There is no speech endpoint. `agent/voice/livespeech.go` reads text aloud over
a call: the model decides when to speak, so each text is a direct request to
read it (`prompt.VoiceReadNow`). A text ends when its last words were said and a
short silence follows, not with the end of the turn about two seconds later.
A text that stays silent is asked once more on a new call. If the model leaves
out the end, Crude asks for the rest, and after three requests it reports the
problem: a short file never counts as complete. An interruption closes the call,
or the model would go on with the old words.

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
and uncompressed. The shell does not receive provider error bodies or transport
URLs. Only an open device conversation can attach a replacement
stream to the same activity after carrier loss.
A normal hangup or provider refusal ends the activity.

1. The shell sends `Open` and a `voicelink.Start` (activity, agent, route
   overrides, push to talk, vocabulary, recent conversation).
2. The workspace actor resolves the plan (`Workspace.PlanVoice`): settings,
   accounts and agent are read on the actor. The services connect off it
   (`VoicePlan.Open`), so a slow handshake never blocks the workspace.
   A person speaks as soon as they start a call, and the services need up to six
   seconds. So the shell opens the microphone at once for a conversation or a
   dictation (`voicecall.openEarly`). Nothing leaves the shell before `Ready`: the
   words wait there, without the silence before them. Then the core gets them
   with their age and sends them at normal speed. The screen shows
   **Connecting… You can speak now.** See `TestWordsBeforeTheConnection`.
3. The core sends `Down.Ready` (engine, account, model, voice), then audio,
   states, transcripts (`Heard`, `Said`), hand-off requests (`Call`),
   `Interrupted` and notices. A `Fault` ends the stream.
4. The shell sends `Up` messages: microphone audio, reply text to speak,
   turn ends, interruptions with how much was heard, and hand-off answers.

Audio on the stream is mono 16-bit PCM at 24 kHz (`audio.LinkRate`) in 20 ms
frames. The core resamples for services at other rates.

On hangup, the core closes the provider socket without waiting for a
WebSocket close reply. It still closes the media connection and joins the
call before it confirms shell detach. A stalled provider cannot use the
[shell cleanup deadline](core-client-protocol.md) for its close handshake.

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
- **Agent voice access** in Settings → Voice limits all of this to speech, or to nothing.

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
