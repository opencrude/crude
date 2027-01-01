package prompt

import (
	"fmt"
	"strings"
)

// ToolHint is appended only while composing provider input, never display data.
func ToolHint(hint string) string { return "Hint: " + hint }

// ActionRefused tells an agent program why Crude refused its action. The
// refusal itself carries no reason.
func ActionRefused(reason string) string {
	return "<action_refused>Crude refused your last action. " + XMLText(strings.TrimSpace(reason)) + "</action_refused>"
}

// UnavailableInput marks an omitted attachment in its original position.
func UnavailableInput(kind string) string {
	return fmt.Sprintf("Native %s input is unavailable on this connection.", kind)
}

// These notes take the place of one picture in the outgoing request.
const (
	PictureTooLarge   = "This picture is not included because it is too large to make smaller here."
	PictureUnreadable = "This picture is not included because it could not be read or converted."
	PictureOverCount  = "This older picture is not included because the conversation has more pictures than the provider accepts. Read its file again if you need it."
)

// PictureSection introduces one part of a picture that Crude cut to keep its
// text readable.
func PictureSection(number, count int) string {
	return fmt.Sprintf("Section %d of %d of one long picture. Sections overlap a little.", number, count)
}

// VideoOverview identifies the immutable recording behind a sampled preview.
func VideoOverview(id string) string {
	return " Local video_id: " + id + ". The overview is not the full recording."
}

// HintHostedVideo describes a discovered app without granting consent.
const HintHostedVideo = "Codex Video Understanding is available with upload approval."

// HintCrudeDiagnosis applies only to the current investigation of Crude itself.
const HintCrudeDiagnosis = `A build lookup is not a diagnosis. Distinguish the running build from the affected revision. Use web_fetch with find on the recorded file and commit. If a confirmed, unresolved Crude IDE defect needs maintainer action, mention in your answer that you can draft a bug report. Offer once as a statement, not a question. Skip project and dependency bugs, direct edits in Crude's own repository, local fixes and existing reports. Never repeat an offer, even if ignored. Only if the user asks or agrees, open bug.report or give draft text if unavailable. Only the user attaches files or logs and submits the report.`

// Tool hints explain how to recover without changing the recorded result.
const (
	HintControlShape      = `Nothing ran. Put "command" at the top level, not inside "arguments". Example: {"command":"settings.get","arguments":{}}. Use the discovered command ID and its own input fields.`
	HintDenied            = "Do not retry variants to bypass this decision. Use an allowed approach."
	HintReviewBlocked     = "Do not retry variants to get around this block. Use a safer approach. If this exact action is necessary, ask the user for it and say why."
	HintUncertain         = "Inspect authoritative state before another effect. Do not replay an operation that may have committed."
	HintQuestionRequired  = "A missing answer is not approval. Continue only if it is not required; otherwise explain what information is still needed."
	HintQuestionOpen      = "The user sees the question and you do not wait for the answer. Go on with work that does not depend on it. The answer arrives as a message from the user, also after your turn ended. When nothing else is left to do, end your turn. Do not ask again, do not wait or poll, and do not act as if you had the answer. A question that the user closes without an answer is not approval."
	HintPlanMode          = "Explore read-only and put the proposed action in the plan. Only the user can end Plan mode."
	HintForwardedQuestion = "Continue with available information unless the missing answer is required."
	HintWaitNoSnapshot    = "No fresh snapshot was available; retry only if another observation is still required."
	HintWaitDirected      = "The runtime delivers this event at its normal safe boundary; waiting does not consume it. Inspect the exact event and lifecycle state before continuing."
	HintWaitCompaction    = "The user asked to compact the context. It is compacted before your next request. Then continue the same work; wait again only if the condition still matters."
	HintWaitRecovery      = "Address the cause, then agent_control operation continue (or cancel) with the returned recovery_id and recovery_generation."
	HintWaitAvailability  = "Inspect or explicitly resume/reopen the exact agent before waiting again."
	HintWaitTerminal      = "Inspect the terminal outcome and unmet conditions; report publication is separate from run completion."
	HintWaitSnapshot      = "Use the returned exact snapshot to decide whether to wait again or take another action."
)

const (
	HintVerifyEditContent = "use read_file to verify the exact content before retrying. Copy full lines, including indentation and complete middle lines. Add surrounding lines if the match is ambiguous."
	HintNoChangeEdit      = "match the file's current bytes exactly: read_file the section first, and make old_string and new_string differ."
	HintDiscoverNames     = "file not found. Use glob_files or list_directory to discover actual names."
)

// HintEmptyDirectory explains a missing file whose nearest directory is empty.
func HintEmptyDirectory(dir string) string {
	return fmt.Sprintf("file not found; %s is empty.", dir)
}

func HintClosestTool(name string) string {
	return fmt.Sprintf(" The closest available tool is %q. Call it by the exact name in your tool list, including its prefix.", name)
}

func HintWriteScope(privateDir string) string {
	return fmt.Sprintf("Work within your file scope. Use your temporary directory (%s) for scratch files. Coordinate with the owning agent or ask your parent with agent_send to extend scope via agent_update_claims. Nothing changed and your run continues.", privateDir)
}

// HintNearbyEntries names the closest entries of the nearest existing
// directory of a missing file.
func HintNearbyEntries(dir string, entries []string) string {
	return fmt.Sprintf("file not found. Entries in %s (closest first): %s", dir, strings.Join(entries, ", "))
}
