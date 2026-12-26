package tools

// The voice tools use the person's voice choices in Settings > Voice: the
// account, model and voice of speech and transcription. An argument
// overrides one choice for one call.
var (
	generateSpeechTool = capabilityTool("generate_speech",
		"Turn text into spoken audio and save it as a file: narration, a voice message, an announcement or an audio sample. "+
			"Uses the person's speech settings unless you name a voice, style, model or speed. "+
			"The style is a direction in words (\"calm and slow\", \"excited sports commentator\") or one of the service's named styles. "+
			"Returns the file's path, length and the account and voice used.",
		`{"type":"object","properties":{`+
			`"text":{"type":"string","minLength":1,"description":"The words to speak, as plain text."},`+
			`"account_id":{"type":"string","description":"Optional connected voice account for this request. See voice.inspect."},`+
			`"path":{"type":"string","description":"Where to save the audio. Its extension chooses the format: .wav, .mp3, .opus, .ogg, .flac or .aac."},`+
			`"voice":{"type":"string","description":"Optional voice ID of the service."},`+
			`"style":{"type":"string","description":"Optional speaking style."},`+
			`"model":{"type":"string","description":"Optional model ID."},`+
			`"speed":{"type":"number","description":"Optional speaking rate; 1 is normal."}`+
			`},"required":["text","path"],"additionalProperties":false}`)
	transcribeAudioTool = capabilityTool("transcribe_audio",
		"Write down the speech in an audio or video file: WAV, MP3, Ogg, Opus, FLAC, M4A, AAC, WebM and others. "+
			"Uses the person's transcription settings. Long recordings are split and joined. Returns the text.",
		`{"type":"object","properties":{`+
			`"account_id":{"type":"string","description":"Optional connected voice account for this request. See voice.inspect."},`+
			`"path":{"type":"string","description":"The audio or video file to transcribe."},`+
			`"model":{"type":"string","description":"Optional transcription model ID."},`+
			`"language":{"type":"string","description":"Optional two-letter language code of the speech, such as en."},`+
			`"vocabulary":{"type":"string","description":"Optional names and terms that occur in the recording."}`+
			`},"required":["path"],"additionalProperties":false}`)
)
