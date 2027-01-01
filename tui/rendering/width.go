package rendering

import (
	"github.com/charmbracelet/x/ansi"

	"crude/tui/fileicons"
)

// WidthMethod is the one display-width algorithm used by Crude layout,
// surface packing, and ultraviolet through Bubble Tea. See
// ../../docs/reference/terminal-width.md.
//
// The initial guess is Unicode-16 grapheme width. Patched Bubble Tea then
// asynchronously CPR-measures the effective terminal or multiplexer and
// publishes runtime corrections inside this same x/ansi method. Measured
// legacy clusters may exceed two cells.
//
// Vendored x/ansi applies correctClusterWidth inside FirstGraphemeCluster so
// layout and UV always share one number. Never mix bare runewidth or uniseg
// for layout columns.
var WidthMethod = ansi.GraphemeWidth

// WidthProfileGeneration changes whenever the effective terminal profile is
// published. Width-derived caches must include it in their source key.
func WidthProfileGeneration() uint64 { return ansi.TerminalWidthGeneration() }

// TerminalWidthProbeCorpus lists product chrome graphemes whose measured width
// must be learned from the effective terminal or multiplexer. Bubble Tea adds
// language/emoji representatives and deduplicates this list.
func TerminalWidthProbeCorpus() []string {
	corpus := []string{
		// Bubble Tea already probes ○, · and ☰ in its default corpus.
		"●", "│", "─", "┌", "┐", "└", "┘", "╭", "╮", "╰", "╯",
		"├", "┤", "┬", "┴", "┼", "╷", "╵", "▌", "▏", "▤", "▥", "▣",
		// Chart blocks (Performance dashboard bars and share meters).
		"▁", "▂", "▃", "▄", "▅", "▆", "▇", "█", "▎", "▍", "▋", "▊", "▉",
		"◆", "◇", "⚡", "⚠", "✓", "✕", "✎", "…", "↑", "↓", "←", "→",
		"⇄", "⇡", "⇣", "⊕", "✂", "⌕", "⌘", "▸", "▾", "❯", "⚙", "☆", "✦", "♻",
		"✅", "⭐", "📎", "🔒", "🔓",
		// Measure bare symbols separately from explicit text and emoji forms.
		// A one-cell mismatch can leave old text in the scrollbar column.
		"🛡", "🛡︎", "🛡️",
		"⌚", "⌛", "⏩", "⏪", "⏫", "⏬", "⏰", "⏳", "⏸", "⏹", "⏺",
		"▪", "▫", "▶", "◀", "◻", "◼", "◽", "◾", "⎿",
		"☔", "☕", "♿", "⚓", "⚪", "⚫", "⚽", "⚾", "⛄", "⛅", "⛎", "⛔",
		"⛪", "⛲", "⛳", "⛵", "⛺", "⛽", "⬅", "⬆", "⬇", "⬛", "⬜", "⭕", "㊗", "㊙",
		"♈", "♉", "♊", "♋", "♌", "♍", "♎", "♏", "♐", "♑", "♒", "♓",
		"⏺︎", "⏺️", "▶︎", "▶️", "⚠︎", "⚠️", "©︎", "©️", "™︎", "™️",
		"#️⃣", "*️⃣", "0️⃣",
		"e\u0301", "n\u0303", "a\u0308", "o\u0304", "a\u0323\u0301",
		"界", "中", "文", "あ", "한", "Ａ",
		"😀", "🙂", "👩", "👨", "🧑", "💻",
		"👩‍💻", "👨‍💻", "🧑‍💻", "👩‍🔬", "👨‍🚀", "🧑‍⚕️",
		"👍🏻", "👍🏼", "👍🏽", "👍🏾", "👍🏿", "👩🏽‍💻", "👨🏿‍🚀", "🧑🏻‍⚕️",
		"👨‍👩‍👧‍👦", "👩‍👩‍👦", "👨‍👨‍👧", "👩‍❤️‍👨", "👩‍❤️‍💋‍👩",
		"🇺🇸", "🇨🇦", "🇺🇳", "🏴‍☠️", "🏳️‍⚧️", "🏴\U000e0067\U000e0062\U000e0065\U000e006e\U000e0067\U000e007f",
		"1️⃣", "9️⃣", "1⃣", "2⃣",
		"❤", "❤️", "♥", "♥️", "☺", "☺️", "☀", "☀️", "✈", "✈️",
		"क्ष", "कि", "நி",
		// Joined Arabic presentation forms Crude paints for right-to-left
		// text (tui/bidi), and a letter with a mark.
		"بِ", "\ufeb3", "\ufb58",
		// Crude's fixed Nerd Font chrome. Dynamic file icons share the same PUA
		// cell policy, while these representatives protect every persistent rail.
		"\U000f06a9", "\U000f018d", "\uf418", fileicons.Folder, fileicons.SettingsGear,
	}
	return corpus
}

// FirstGrapheme returns a borrowed first cluster and its cell width. Strings and
// source bytes use the same calibrated iterator, without a whole-line copy.
func FirstGrapheme[T string | []byte](s T) (cluster T, width int) {
	return ansi.FirstGraphemeCluster(s, WidthMethod)
}

// PlainWidth is VisibleWidth for strings with no ANSI escapes.
func PlainWidth(s string) int {
	return WidthMethod.StringWidth(s)
}
