//go:build !js

package sessionimport

import (
	"bufio"
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/klauspost/compress/zstd"
	"github.com/tidwall/gjson"
	"go.kenn.io/agentsview/parser"
)

const indexHeadBytes = 128 << 10

// codexHeadBytes is larger: Codex writes its tools and instructions before the
// first prompt, and the scan ends at that prompt.
const codexHeadBytes = 1 << 20

func shortTitle(text string) string {
	text = title(text)
	if len(text) > 1024 {
		text = text[:1024]
		for !utf8.ValidString(text) && len(text) > 0 {
			text = text[:len(text)-1]
		}
	}
	return text
}

// metadataPrompt is shared by the whole reader and the bounded scan. It
// affects the index only. Never remove source messages from saved history.
func metadataPrompt(reader, text string) string {
	text = strings.TrimSpace(text)
	switch reader {
	case "claude":
		if parser.IsSkippablePreviewCommand(text) || strings.HasPrefix(text, "Caveat: The messages below were generated") || strings.HasPrefix(text, "<command-name>") || strings.HasPrefix(text, "<local-command-") || strings.HasPrefix(text, "<command-message>") {
			return ""
		}
	case "codex":
		for _, prefix := range []string{"# AGENTS.md", "<environment_context>", "<INSTRUCTIONS>", "<skill>", "<turn_aborted>", "<subagent_notification>", "<recommended_plugins>"} {
			if strings.HasPrefix(text, prefix) {
				return ""
			}
		}
	}
	return shortTitle(text)
}

// A pasted image can make the very first record many megabytes long. Use
// only fields complete in the bounded prefix. Do not decode image data or
// need a closing brace after the last useful field.
func headerPrompt(line []byte, field string) string {
	if gjson.GetBytes(line, field+".role").Str != "user" {
		return ""
	}
	content := gjson.GetBytes(line, field+".content")
	if content.Type == gjson.String {
		return content.Str
	}
	var text string
	content.ForEach(func(_, part gjson.Result) bool {
		kind := part.Get("type").Str
		if kind == "text" || kind == "input_text" {
			text = part.Get("text").Str
			return text == ""
		}
		return true
	})
	return text
}

func (f indexFile) head(e *Entry, buf []byte) error {
	file, err := os.Open(f.path)
	if err != nil {
		return err
	}
	defer file.Close()
	var rd io.Reader = file
	if strings.HasSuffix(f.path, ".zst") {
		z, err := zstd.NewReader(file, zstd.WithDecoderConcurrency(1), zstd.WithDecoderMaxMemory(64<<20))
		if err != nil {
			return err
		}
		defer z.Close()
		rd = z
	}
	reader := f.root.spec.Reader
	var custom, ai string
	asked := false // a person wrote in it
	readTitle := func(line []byte, kind string) {
		switch kind {
		case "custom-title":
			custom = firstNonEmpty(shortTitle(gjson.GetBytes(line, "customTitle").Str), custom)
		case "ai-title":
			ai = firstNonEmpty(shortTitle(gjson.GetBytes(line, "aiTitle").Str), ai)
		}
	}
	// Allow one byte of headroom so the last prefix is yielded, even on a
	// truncated line. The buffer starts at one block for ordinary sessions.
	limit := indexHeadBytes
	if reader == "codex" {
		limit = codexHeadBytes
	}
	scanner := bufio.NewScanner(io.LimitReader(rd, int64(limit)))
	scanner.Buffer(buf[:0], limit+1)
	for scanner.Scan() {
		line := scanner.Bytes()
		kind := gjson.GetBytes(line, "type").Str
		switch reader {
		case "pi":
			if kind == "session" {
				e.ID = gjson.GetBytes(line, "id").Str
				e.Workspace = gjson.GetBytes(line, "cwd").Str
			}
			if kind == "message" && e.Title == "" {
				e.Title = shortTitle(headerPrompt(line, "message"))
				asked = asked || gjson.GetBytes(line, "message.role").Str == "user"
			}
		case "claude":
			if e.ID == "" {
				e.ID = gjson.GetBytes(line, "sessionId").Str
			}
			if e.Workspace == "" {
				e.Workspace = gjson.GetBytes(line, "cwd").Str
			}
			readTitle(line, kind)
			if kind == "user" && !gjson.GetBytes(line, "isMeta").Bool() && e.Title == "" {
				text := headerPrompt(line, "message")
				e.Title = metadataPrompt(reader, text)
				asked = asked || text == "" || e.Title != ""
			}
		case "codex":
			if kind == "session_meta" {
				e.ID = firstNonEmpty(gjson.GetBytes(line, "payload.session_id").Str, gjson.GetBytes(line, "payload.id").Str)
				e.Workspace = gjson.GetBytes(line, "payload.cwd").Str
				if agent := gjson.GetBytes(line, "payload.source.subagent"); agent.Exists() {
					e.Parent = firstNonEmpty(agent.Get("thread_spawn.parent_thread_id").Str, gjson.GetBytes(line, "payload.parent_thread_id").Str)
				}
			}
			if kind == "event_msg" && gjson.GetBytes(line, "payload.type").Str == "user_message" {
				asked = true
				if prompt := metadataPrompt(reader, gjson.GetBytes(line, "payload.message").Str); prompt != "" && e.ID != "" {
					e.Title = prompt
					return nil
				}
			}
			if e.Title == "" && kind == "response_item" && gjson.GetBytes(line, "payload.type").Str == "message" {
				text := headerPrompt(line, "payload")
				e.Title = metadataPrompt(reader, text)
				asked = asked || gjson.GetBytes(line, "payload.role").Str == "user" && (text == "" || e.Title != "")
			}
		}
		if reader == "pi" && e.Title != "" && e.ID != "" {
			break
		}
	}
	if err := scanner.Err(); err != nil && e.ID == "" {
		return err
	}
	if reader == "claude" {
		// Claude repeats the latest rename at the end of the file.
		if f.size > indexHeadBytes {
			tail := make([]byte, 32<<10)
			n, err := file.ReadAt(tail, f.size-int64(len(tail)))
			if err == nil {
				_, rest, _ := bytes.Cut(tail[:n], []byte{'\n'})
				for line := range bytes.Lines(rest) {
					readTitle(line, gjson.GetBytes(line, "type").Str)
				}
			}
		}
		e.Title = firstNonEmpty(custom, ai, e.Title)
		if e.ID == "" && f.size >= indexHeadBytes {
			e.ID = strings.TrimSuffix(filepath.Base(f.path), ".jsonl")
		}
	}
	if e.ID == "" {
		if f.size == 0 || reader == "pi" && f.size < indexHeadBytes {
			return errNoMessages
		}
		return errHeader
	}
	if !asked && e.Title == "" && f.size < int64(limit) && !strings.HasSuffix(f.path, ".zst") {
		return errNoMessages // the program opened it, and nobody wrote in it
	}
	return nil
}

var errHeader = errors.New("the file has no readable session header")
