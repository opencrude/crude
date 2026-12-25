package jsonrepair

import (
	"bytes"
	"fmt"
	"strings"

	"encoding/json"
)

func Repair(text string) (string, error) {
	if len(text) == 0 {
		return "", newUnexpectedEndError(0)
	}

	runes := []rune(text)
	i := 0
	var output outputBuffer

	parseMarkdownCodeBlock(&runes, &i, []string{"```", "[```", "{```"}, &output)

	for i < len(runes) && runes[i] == codeComma {
		i++
	}

	success, err := parseValue(&runes, &i, &output)
	if err != nil {
		return "", err
	}
	if !success {
		for i < len(runes) && (runes[i] == codeClosingBrace || runes[i] == codeClosingBracket) {
			i++
		}
		parseWhitespaceAndSkipComments(&runes, &i, &output, true)
		if i >= len(runes) && hasNonWhitespaceContent(runes) {
			return "null", nil
		}
		return "", newUnexpectedEndError(len(runes))
	}

	parseMarkdownCodeBlock(&runes, &i, []string{"```", "```]", "```}"}, &output)

	processedComma := parseCharacter(&runes, &i, &output, codeComma)
	if processedComma {
		parseWhitespaceAndSkipComments(&runes, &i, &output, true)
	}

	if i < len(runes) && isStartOfValue(runes[i]) && endsWithCommaOrNewline(output.String()) {
		if !processedComma {
			output.insertBeforeLastWhitespace(",")
		}
		parseNewlineDelimitedJSON(&runes, &i, &output)
	} else if processedComma {
		output.stripLast(',')
	}

	for i < len(runes) && (runes[i] == codeClosingBrace || runes[i] == codeClosingBracket) {
		i++
		parseWhitespaceAndSkipComments(&runes, &i, &output, true)
	}

	parseWhitespaceAndSkipComments(&runes, &i, &output, true)

	startedWithSlash := len(runes) > 0 && runes[0] == codeSlash
	var ignored outputBuffer
	for i < len(runes) {
		if runes[i] == codeSemicolon {
			i++
			startedWithSlash = true
			parseWhitespaceAndSkipComments(&runes, &i, &ignored, true)
			continue
		}
		if startedWithSlash && (isStartOfValue(runes[i]) || runes[i] == codeSlash) {
			ignored.Reset()
			if parsed, _ := parseValue(&runes, &i, &ignored); parsed {
				continue
			}
		}
		if !startedWithSlash && runes[i] == codeSlash {
			ignored.Reset()
			if parsed, _ := parseValue(&runes, &i, &ignored); parsed {
				continue
			}
		}
		break
	}

	if i >= len(runes) {
		return output.String(), nil
	}

	message := fmt.Sprintf("unexpected character %q", string(runes[i]))
	return "", newUnexpectedCharacterError(message, i)
}

// parseValue determines the type of the next value and parses it.
// Returns (success, error) where error is non-nil for non-repairable issues.
func parseValue(text *[]rune, i *int, output *outputBuffer) (bool, error) {
	if output.depth >= maxNesting {
		return false, newTooDeepError(*i)
	}
	output.depth++
	defer func() { output.depth-- }()

	parseWhitespaceAndSkipComments(text, i, output, true)

	processedObj, err := parseObject(text, i, output)
	if err != nil {
		return false, err
	}
	if processedObj {
		parseWhitespaceAndSkipComments(text, i, output, true)
		return true, nil
	}

	processed, err := parseArray(text, i, output)
	if err != nil {
		return false, err
	}
	if processed {
		parseWhitespaceAndSkipComments(text, i, output, true)
		return true, nil
	}

	stringProcessed, err := parseString(text, i, output, false, -1)
	if err != nil {
		return false, err
	}
	processed = stringProcessed ||
		parseNumber(text, i, output) ||
		parseKeywords(text, i, output) ||
		parseUnquotedStringWithMode(text, i, output, false) ||
		parseRegex(text, i, output)

	parseWhitespaceAndSkipComments(text, i, output, true)
	return processed, nil
}

// parseWhitespaceAndSkipComments parses whitespace and removes comments.
func parseWhitespaceAndSkipComments(text *[]rune, i *int, output *outputBuffer, skipNewline bool) bool {
	start := *i
	parseWhitespace(text, i, output, skipNewline)
	for parseComment(text, i) {
		parseWhitespace(text, i, output, skipNewline)
	}
	for *i+1 < len(*text) && (*text)[*i] == codeAsterisk && (*text)[*i+1] == codeSlash {
		*i += 2
		parseWhitespace(text, i, output, skipNewline)
		for parseComment(text, i) {
			parseWhitespace(text, i, output, skipNewline)
		}
	}
	return *i > start
}

// parseWhitespace parses whitespace characters.
func parseWhitespace(text *[]rune, i *int, output *outputBuffer, skipNewline bool) bool {
	start := *i
	isW := isWhitespace
	if !skipNewline {
		isW = isWhitespaceExceptNewline
	}

	for *i < len(*text) && (isW((*text)[*i]) || isSpecialWhitespace((*text)[*i]) || isInvisibleCharacter((*text)[*i])) {
		if isSpecialWhitespace((*text)[*i]) {
			output.writeRune(' ') // repair special whitespace
		} else if isInvisibleCharacter((*text)[*i]) {
			// silently skip invisible characters
		} else {
			output.writeRune((*text)[*i])
		}
		*i++
	}

	return *i > start
}

// parseComment parses both single-line (//) and multi-line (/* */) comments.
func parseComment(text *[]rune, i *int) bool {
	if *i+1 >= len(*text) || (*text)[*i] != codeSlash {
		return false
	}

	switch (*text)[*i+1] {
	case codeAsterisk:
		for *i < len(*text) && (*i+1 >= len(*text) || (*text)[*i] != codeAsterisk || (*text)[*i+1] != codeSlash) {
			*i++
		}
		if *i+2 <= len(*text) {
			*i += 2
		}
		return true
	case codeSlash:
		for *i < len(*text) && (*text)[*i] != codeNewline {
			*i++
		}
		return true
	default:
		return false
	}
}

// parseCharacter parses a specific character and adds it to output if it matches.
func parseCharacter(text *[]rune, i *int, output *outputBuffer, code rune) bool {
	if *i < len(*text) && (*text)[*i] == code {
		output.writeRune((*text)[*i])
		*i++
		return true
	}
	return false
}

// skipCharacter skips a specific character if it matches.
func skipCharacter(text *[]rune, i *int, code rune) bool {
	if *i < len(*text) && (*text)[*i] == code {
		*i++
		return true
	}
	return false
}

// skipEllipsis skips ellipsis (three dots) in arrays or objects.
func skipEllipsis(text *[]rune, i *int, output *outputBuffer) bool {
	parseWhitespaceAndSkipComments(text, i, output, true)

	if *i+2 >= len(*text) || (*text)[*i] != codeDot || (*text)[*i+1] != codeDot || (*text)[*i+2] != codeDot {
		return false
	}

	*i += 3
	parseWhitespaceAndSkipComments(text, i, output, true)
	skipCharacter(text, i, codeComma)
	return true
}

// parseObject parses a JSON object.
// Returns (success, error) where error is non-nil for non-repairable issues.
func parseObject(text *[]rune, i *int, output *outputBuffer) (bool, error) {
	if *i < len(*text) && (*text)[*i] == codeOpeningBrace {
		output.writeRune((*text)[*i])
		*i++
		parseWhitespaceAndSkipComments(text, i, output, true)

		// Repair: skip leading comma like in {, message: "hi"}
		for *i < len(*text) && (*text)[*i] == codeComma {
			*i++
			parseWhitespaceAndSkipComments(text, i, output, true)
		}

		initial := true
		for *i < len(*text) && (*text)[*i] != codeClosingBrace {
			if !initial {
				iBefore := *i
				oBefore := output.Len()
				// parse optional comma
				processedComma := parseCharacter(text, i, output, codeComma)
				if processedComma {
					output.truncate(output.Len() - 1)
					output.insertBeforeLastWhitespace(",")
					output.trimBlankLine()

					for *i < len(*text) && (*text)[*i] == codeComma {
						*i++
						parseWhitespaceAndSkipComments(text, i, output, true)
					}
				} else {
					*i = iBefore
					output.truncate(oBefore)
					output.insertBeforeLastWhitespace(",")
				}
			} else {
				initial = false
			}

			skipEllipsis(text, i, output)

			stringProcessed, err := parseString(text, i, output, false, -1)
			if err != nil {
				return false, err
			}
			processedKey := stringProcessed || parseUnquotedStringWithMode(text, i, output, true)
			if !processedKey {
				if *i >= len(*text) ||
					(*text)[*i] == codeClosingBrace ||
					(*text)[*i] == codeOpeningBrace ||
					(*text)[*i] == codeClosingBracket ||
					(*text)[*i] == codeOpeningBracket ||
					(*text)[*i] == 0 {
					// repair trailing comma
					output.stripLast(',')
				} else {
					return false, newObjectKeyExpectedError(*i)
				}
				break
			}

			parseWhitespaceAndSkipComments(text, i, output, true)
			processedColon := parseCharacter(text, i, output, codeColon)
			truncatedText := *i >= len(*text)
			if !processedColon {
				if (*i < len(*text) && isStartOfValue((*text)[*i])) || truncatedText {
					// repair missing colon
					output.insertBeforeLastWhitespace(":")
				} else {
					return false, newColonExpectedError(*i)
				}
			}
			processedValue, err := parseValue(text, i, output)
			if err != nil {
				return false, err
			}
			if !processedValue {
				if processedColon || truncatedText {
					// repair missing object value
					output.writeString("null")
				} else {
					return false, nil
				}
			}
		}

		if *i < len(*text) && (*text)[*i] == codeClosingBrace {
			output.writeRune((*text)[*i])
			*i++
		} else {
			// repair missing end bracket
			output.insertBeforeLastWhitespace("}")
		}
		return true, nil
	}
	return false, nil
}

// parseArray parses an array from the input text.
// Returns (success, error) where error is non-nil for non-repairable issues.
func parseArray(text *[]rune, i *int, output *outputBuffer) (bool, error) {
	if *i >= len(*text) {
		return false, nil
	}

	if (*text)[*i] == codeOpeningBracket {
		output.writeRune((*text)[*i])
		*i++
		parseWhitespaceAndSkipComments(text, i, output, true)

		for *i < len(*text) && (*text)[*i] == codeComma {
			*i++
			parseWhitespaceAndSkipComments(text, i, output, true)
		}

		initial := true
		for *i < len(*text) && (*text)[*i] != codeClosingBracket {
			if !initial {
				iBefore := *i
				oBefore := output.Len()
				parseWhitespaceAndSkipComments(text, i, output, true)

				processedComma := parseCharacter(text, i, output, codeComma)
				if !processedComma {
					*i = iBefore
					// repair missing comma
					output.truncate(oBefore)
					output.insertBeforeLastWhitespace(",")
				} else {
					for *i < len(*text) && (*text)[*i] == codeComma {
						*i++
						parseWhitespaceAndSkipComments(text, i, output, true)
					}
				}
			} else {
				initial = false
			}

			skipEllipsis(text, i, output)

			processedValue, err := parseValue(text, i, output)
			if err != nil {
				return false, err
			}

			// Clean up a trailing comma that is **inside** a JSON string when
			// it is directly followed by the string's closing quote. This
			// situation typically comes from an input like "hello,world,"2
			// where the comma actually belongs between two array items but
			// ended up inside the first string. We must *not* touch a string
			// that is literally just a comma (",") – that is a valid value
			// in a JSON array.
			if processedValue {
				// We look for ...",\"  (comma just before the closing quote).
				if before, ok := bytes.CutSuffix(output.b, []byte(",\"")); ok {
					// Ensure the string contains more than just that comma:
					// there must be a character between the opening quote of
					// this value and the comma.
					lastQuote := bytes.LastIndexByte(before, '"')
					if lastQuote != -1 && len(before)-lastQuote > 2 {
						output.remove(len(before))
					}
				}
			}

			if !processedValue {
				// repair trailing comma
				output.stripLast(',')
				break
			}
		}

		if *i < len(*text) && (*text)[*i] == codeClosingBracket {
			output.writeRune((*text)[*i])
			*i++
		} else {
			// repair missing closing array bracket
			output.insertBeforeLastWhitespace("]")
		}
		return true, nil
	}
	return false, nil
}

// parseNewlineDelimitedJSON parses Newline Delimited JSON (NDJSON) from the input text.
func parseNewlineDelimitedJSON(text *[]rune, i *int, output *outputBuffer) {
	initial := true

	for {
		if !initial {
			if !parseCharacter(text, i, output, codeComma) {
				// repair: add missing comma
				output.insertBeforeLastWhitespace(",")
			}
		} else {
			initial = false
		}

		processedValue, err := parseValue(text, i, output)
		if err != nil || !processedValue {
			output.stripLast(',')
			break
		}
	}

	output.insert(0, "[\n")
	output.writeString("\n]")
}

// parseString parses a string, handling various quote and escape scenarios.
// Returns (success, error) where error is non-nil for non-repairable issues.
func parseString(text *[]rune, i *int, output *outputBuffer, stopAtDelimiter bool, stopAtIndex int) (bool, error) {
	if *i >= len(*text) {
		return false, nil
	}

	skipEscapeChars := (*text)[*i] == codeBackslash
	if skipEscapeChars {
		// repair: remove the first escape character
		*i++
	}

	if *i < len(*text) && isQuote((*text)[*i]) {
		isEndQuote := func(r rune) bool { return r == (*text)[*i] }
		switch {
		case isDoubleQuoteLike((*text)[*i]):
			isEndQuote = isDoubleQuoteLike
		case isSingleQuoteLike((*text)[*i]):
			isEndQuote = isSingleQuoteLike
		}

		iBefore := *i
		oBefore := output.Len()

		mightContainFilePaths := analyzePotentialFilePath(text, *i)

		output.writeByte('"')
		*i++

		for {
			if *i >= len(*text) {
				// end of text, we are missing an end quote
				iPrev := prevNonWhitespaceIndex(*text, *i-1)
				if !stopAtDelimiter && iPrev != -1 && isDelimiter((*text)[iPrev]) {
					// if the text ends with a delimiter, like ["hello],
					// so the missing end quote should be inserted before this delimiter
					// retry parsing the string, stopping at the first next delimiter
					*i = iBefore
					output.truncate(oBefore)
					return parseString(text, i, output, true, -1)
				}

				// repair missing quote
				output.insertBeforeLastWhitespace("\"")
				return true, nil
			}

			if stopAtIndex != -1 && *i == stopAtIndex {
				// use the stop index detected in the first iteration, and repair end quote
				output.insertBeforeLastWhitespace("\"")
				return true, nil
			}

			switch {
			case isEndQuote((*text)[*i]):
				// end quote
				iQuote := *i
				oQuote := output.Len()
				output.writeByte('"')
				*i++

				iAfterWhitespace := *i
				var tempWhitespace outputBuffer
				parseWhitespaceAndSkipComments(text, &iAfterWhitespace, &tempWhitespace, false)

				nextAfterQuote := rune(0)
				if iAfterWhitespace < len(*text) {
					nextAfterQuote = (*text)[iAfterWhitespace]
				}
				isPathSeparatorAfterQuote := mightContainFilePaths &&
					(nextAfterQuote == '/' || nextAfterQuote == '\\')
				isPathContinuationAfterQuote := mightContainFilePaths &&
					!isPathSeparatorAfterQuote &&
					(isValidPathCharacter(nextAfterQuote) || nextAfterQuote == '.' || nextAfterQuote == '-' || nextAfterQuote == '_')

				if stopAtDelimiter ||
					iAfterWhitespace >= len(*text) ||
					(isDelimiter(nextAfterQuote) && !isPathSeparatorAfterQuote && !isPathContinuationAfterQuote) ||
					(isQuote(nextAfterQuote) && (iAfterWhitespace != *i || !isEndQuote(nextAfterQuote))) ||
					isDigit(nextAfterQuote) {
					// The quote is followed by the end of the text, a delimiter,
					// or a next value. So the quote is indeed the end of the string.
					*i = iAfterWhitespace
					output.writeString(tempWhitespace.String())
					parseConcatenatedString(text, i, output)
					return true, nil
				}

				if isPathSeparatorAfterQuote || isPathContinuationAfterQuote {
					// In file path context, a quote followed by a path continuation
					// is a spurious quote in the middle of a path - skip it and continue
					output.truncate(oQuote)
					*i = iAfterWhitespace
					continue
				}

				iPrevChar := prevNonWhitespaceIndex(*text, iQuote-1)
				if iPrevChar != -1 {
					prevChar := (*text)[iPrevChar]
					switch {
					case prevChar == ',':
						*i = iBefore
						output.truncate(oBefore)
						return parseString(text, i, output, false, iPrevChar)
					case isDelimiter(prevChar):
						*i = iBefore
						output.truncate(oBefore)
						return parseString(text, i, output, true, -1)
					}
				}

				// revert to right after the quote but before any whitespace, and continue parsing the string
				output.truncate(oQuote)
				*i = iQuote + 1

				// repair unescaped quote
				output.writeString("\\\"")
			case isQuote((*text)[*i]):
				iAfterWs := *i + 1
				for iAfterWs < len(*text) && (isWhitespace((*text)[iAfterWs]) || isSpecialWhitespace((*text)[iAfterWs]) || isInvisibleCharacter((*text)[iAfterWs])) {
					iAfterWs++
				}

				if stopAtDelimiter || iAfterWs >= len(*text) {
					output.writeRune('"')
					*i++
					*i = iAfterWs
					parseConcatenatedString(text, i, output)
					return true, nil
				}

				nextChar := (*text)[iAfterWs]
				if nextChar == ':' || nextChar == ',' || nextChar == '}' || nextChar == ']' {
					output.writeRune('"')
					*i++
					*i = iAfterWs
					parseConcatenatedString(text, i, output)
					return true, nil
				}

				output.writeRune((*text)[*i])
				*i++
			case stopAtDelimiter && isUnquotedStringDelimiter((*text)[*i]):
				// we're in the mode to stop the string at the first delimiter
				// because there is an end quote missing
				if *i > 0 && (*text)[*i-1] == ':' &&
					regexURLStart.MatchString(string((*text)[iBefore+1:min(*i+2, len(*text))])) {
					for *i < len(*text) && isURLChar((*text)[*i]) {
						output.writeRune((*text)[*i])
						*i++
					}
				}

				// repair missing quote
				output.insertBeforeLastWhitespace("\"")
				parseConcatenatedString(text, i, output)
				return true, nil
			case (*text)[*i] == '\\':
				// handle escaped content like \n or \u2605
				if *i+1 >= len(*text) {
					// repair: incomplete escape sequence at end of string
					// just remove the backslash and end the string
					output.insertBeforeLastWhitespace("\"")
					*i++
					return true, nil
				}

				char := (*text)[*i+1]
				if _, ok := escapeCharacters[char]; ok {
					if mightContainFilePaths {
						// In file path context, escape the backslash as literal
						output.writeString("\\\\")
						*i++
					} else {
						// Valid JSON escape character - keep as is
						output.writeRune((*text)[*i])
						output.writeRune((*text)[*i+1])
						*i += 2
					}

					break
				}

				if char == 'u' {
					// Handle Unicode escape sequences
					const unicodeEscapeLen = 6
					const hexDigits = 4
					j := 2
					hexCount := 0
					// Count valid hex characters
					for j < unicodeEscapeLen && *i+j < len(*text) && isHex((*text)[*i+j]) {
						j++
						hexCount++
					}

					switch {
					case hexCount == hexDigits:
						if mightContainFilePaths {
							// In file path context, escape the backslash as literal
							output.writeString("\\\\")
							*i++
						} else {
							// Valid Unicode escape sequence - keep as is
							output.writeString(string((*text)[*i : *i+unicodeEscapeLen]))
							*i += unicodeEscapeLen
						}
					case *i+j >= len(*text):
						// repair invalid or truncated unicode char at the end of the text
						// by removing the unicode char and ending the string here
						*i = len(*text)
					default:
						// Invalid Unicode escape sequence
						if mightContainFilePaths && hexCount == 0 && *i+2 < len(*text) {
							// In file path context, \u followed by non-hex might be literal backslash
							// For example: \users, \util, etc.
							nextChar := (*text)[*i+2]
							if (nextChar >= 'a' && nextChar <= 'z') || (nextChar >= 'A' && nextChar <= 'Z') {
								// Looks like \users, \util - treat as literal backslash
								output.writeString("\\\\")
								*i++
							} else {
								output.truncate(oBefore)
								return false, invalidUnicodeSequenceError(*text, *i, hexCount, false)
							}
						} else {
							output.truncate(oBefore)
							return false, invalidUnicodeSequenceError(*text, *i, hexCount, true)
						}
					}

					break
				}

				if char == codeNewline {
					output.writeString(`\n`)
					*i += 2
				} else {
					if stopAtIndex != -1 && *i == stopAtIndex-1 && isDelimiter((*text)[stopAtIndex]) {
						// stop before the delimiter that triggered reparsing to avoid infinite recursion
						output.insertBeforeLastWhitespace("\"")
						*i = stopAtIndex
						return true, nil
					}

					if mightContainFilePaths {
						// In file path context, escape the backslash as literal
						output.writeString("\\\\")
						*i++
					} else {
						// Default behavior: remove invalid escape character
						output.writeRune(char)
						*i += 2
					}
				}
			default:
				char := (*text)[*i]
				switch {
				case char == '"' && (*text)[*i-1] != '\\':
					output.writeString("\\\"")
					*i++
				case isControlCharacter(char):
					if replacement, ok := controlCharacters[char]; ok {
						output.writeString(replacement)
					}
					*i++
				default:
					if !isValidStringCharacter(char) {
						message := fmt.Sprintf("invalid character \"\\\\u%04x\"", char)
						output.truncate(oBefore)
						return false, newInvalidCharacterError(message, *i)
					}
					output.writeRune(char)
					*i++
				}
			}

			if skipEscapeChars {
				// repair: skipped escape character (nothing to do)
				skipCharacter(text, i, codeBackslash)
			}
		}
	}

	return false, nil
}

func invalidUnicodeSequenceError(text []rune, start, hexCount int, quoteIncomplete bool) *Error {
	const unicodeEscapeLen = 6

	end := 2
	for end < unicodeEscapeLen && start+end < len(text) {
		nextChar := text[start+end]
		if nextChar == '"' || nextChar == '\'' || isWhitespace(nextChar) {
			break
		}
		end++
	}

	chars := string(text[start : start+end])
	escapedChars := strings.ReplaceAll(chars, "\\", "\\\\")
	if quoteIncomplete && hexCount < 4 && end == 2+hexCount {
		return newInvalidUnicodeError(fmt.Sprintf("invalid unicode character \"%s\"\"", escapedChars), start)
	}
	return newInvalidUnicodeError(fmt.Sprintf("invalid unicode character \"%s\"", escapedChars), start)
}

// parseConcatenatedString parses concatenated strings (e.g., "hello" + "world").
func parseConcatenatedString(text *[]rune, i *int, output *outputBuffer) bool {
	if output.depth >= maxNesting {
		return false
	}
	output.depth++ // each string reads the one after it; at the limit, the loop below does
	defer func() { output.depth-- }()

	processed := false

	iBeforeWhitespace := *i
	oBeforeWhitespace := output.Len()
	parseWhitespaceAndSkipComments(text, i, output, true)

	for *i < len(*text) && (*text)[*i] == '+' {
		processed = true
		*i++
		parseWhitespaceAndSkipComments(text, i, output, true)

		// repair: remove the end quote of the first string
		output.truncateLast('"')
		start := output.Len()

		stringProcessed, err := parseString(text, i, output, false, -1)
		if err != nil {
			// For concatenated strings, errors are not critical - just stop processing
			stringProcessed = false
		}
		if stringProcessed {
			// repair: remove the start quote of the second string
			if output.Len() > start {
				output.remove(start)
			}
		} else {
			// repair: remove the + because it is not followed by a string
			output.insertBeforeLastWhitespace("\"")
		}
	}

	if !processed {
		// revert parsing whitespace
		*i = iBeforeWhitespace
		output.truncate(oBeforeWhitespace)
	}

	return processed
}

func parseNumber(text *[]rune, i *int, output *outputBuffer) bool {
	start := *i

	if *i >= len(*text) || (!isDigit((*text)[*i]) && (*text)[*i] != codeMinus) {
		return false
	}

	if *i < len(*text) && (*text)[*i] == codeMinus {
		*i++
		if *i < len(*text) && isWhitespace((*text)[*i]) {
			*i = start
			return false
		}
		if atEndOfNumber(text, i) {
			repairNumberEndingWithNumericSymbol(text, start, i, output)
			return true
		}
		if !isDigit((*text)[*i]) {
			if (*text)[*i] == codeDot {
				nextI := *i + 1
				if nextI >= len(*text) || isDelimiter((*text)[nextI]) || isWhitespace((*text)[nextI]) {
					output.writeString("-0")
					*i = nextI
					return true
				}
			}
			*i = start
			return false
		}
	}

	for *i < len(*text) && isDigit((*text)[*i]) {
		*i++
	}

	if *i < len(*text) && (*text)[*i] == codeDot {
		*i++
		if atEndOfNumber(text, i) {
			repairNumberEndingWithNumericSymbol(text, start, i, output)
			return true
		}
		if !isDigit((*text)[*i]) {
			if (*text)[*i] != codeLowercaseE && (*text)[*i] != codeUppercaseE {
				*i = start
				return false
			}
		} else {
			for *i < len(*text) && isDigit((*text)[*i]) {
				*i++
			}
		}
	}

	if *i < len(*text) && ((*text)[*i] == codeLowercaseE || (*text)[*i] == codeUppercaseE) {
		*i++
		if *i < len(*text) && ((*text)[*i] == codeMinus || (*text)[*i] == codePlus) {
			*i++
		}
		if atEndOfNumber(text, i) {
			repairNumberEndingWithNumericSymbol(text, start, i, output)
			return true
		}
		if !isDigit((*text)[*i]) {
			*i = start
			return false
		}
		for *i < len(*text) && isDigit((*text)[*i]) {
			*i++
		}
	}

	if !atEndOfNumber(text, i) || (*i < len(*text) && (*text)[*i] == codeColon) {
		*i = start
		return false
	}

	if *i > start {
		num := string((*text)[start:*i])
		numForZeroCheck := num
		if len(numForZeroCheck) > 0 && numForZeroCheck[0] == '-' {
			numForZeroCheck = numForZeroCheck[1:]
		}
		hasInvalidLeadingZero := leadingZeroRe.MatchString(numForZeroCheck)
		if hasInvalidLeadingZero {
			output.writeByte('"')
			output.writeString(num)
			output.writeByte('"')
		} else {
			output.writeString(num)
		}
		return true
	}
	return false
}

// jsonKeywords maps JSON and Python keyword names to their JSON equivalents.
var jsonKeywords = []struct{ name, value string }{
	{"true", "true"}, {"false", "false"}, {"null", "null"},
	{"True", "true"}, {"False", "false"}, {"None", "null"},
}

// parseKeywords parses JSON keywords (true, false, null) and Python keywords (True, False, None).
func parseKeywords(text *[]rune, i *int, output *outputBuffer) bool {
	for _, kw := range jsonKeywords {
		if parseKeyword(text, i, output, kw.name, kw.value) {
			return true
		}
	}
	return false
}

// parseKeyword parses a specific keyword from the input text.
func parseKeyword(text *[]rune, i *int, output *outputBuffer, name, value string) bool {
	if len(*text)-*i >= len(name) && string((*text)[*i:*i+len(name)]) == name {
		output.writeString(value)
		*i += len(name)
		return true
	}
	return false
}

// parseUnquotedStringWithMode parses unquoted strings with a mode parameter to control URL parsing.
func parseUnquotedStringWithMode(text *[]rune, i *int, output *outputBuffer, isKey bool) bool {
	start := *i

	if *i >= len(*text) {
		return false
	}

	// Check for function name start (MongoDB/JSONP function calls)
	if isFunctionNameCharStart((*text)[*i]) {
		for *i < len(*text) && isFunctionNameChar((*text)[*i]) {
			*i++
		}

		j := *i
		for j < len(*text) && isWhitespace((*text)[j]) {
			j++
		}

		if j < len(*text) && (*text)[j] == codeOpenParenthesis {
			*i = j + 1
			_, _ = parseValue(text, i, output)

			if *i < len(*text) && (*text)[*i] == codeCloseParenthesis {
				*i++
				if *i < len(*text) && (*text)[*i] == codeSemicolon {
					*i++
				}
			}
			return true
		}
	}

	// Check if this starts with a URL pattern (only when not parsing a key)
	isURL := !isKey && ((start+8 <= len(*text) && string((*text)[start:start+8]) == "https://") ||
		(start+7 <= len(*text) && string((*text)[start:start+7]) == "http://") ||
		(start+6 <= len(*text) && string((*text)[start:start+6]) == "ftp://"))

	if isURL {
		for *i < len(*text) && isURLChar((*text)[*i]) {
			*i++
		}
	} else {
		for *i < len(*text) && !isUnquotedStringDelimiter((*text)[*i]) && !isQuote((*text)[*i]) {
			if isKey && ((*text)[*i] == codeColon || isWhitespace((*text)[*i])) {
				break
			}
			*i++
		}
	}

	if *i <= start {
		return false
	}

	for *i > start && isWhitespace((*text)[*i-1]) {
		*i--
	}

	symbol := string((*text)[start:*i])

	if symbol == "undefined" {
		output.writeString("null")
	} else {
		output.writeByte('"')
		for _, char := range symbol {
			if isSingleQuoteLike(char) || isDoubleQuoteLike(char) {
				output.writeRune('"')
			} else {
				output.writeRune(char)
			}
		}
		output.writeByte('"')
	}

	if *i < len(*text) && isQuote((*text)[*i]) {
		*i++
	}

	return true
}

// parseRegex parses a regex literal like /pattern/flags and wraps it in quotes.
func parseRegex(text *[]rune, i *int, output *outputBuffer) bool {
	if *i >= len(*text) || (*text)[*i] != codeSlash {
		return false
	}

	start := *i

	if *i+1 < len(*text) && isFunctionNameCharStart((*text)[*i+1]) {
		remaining := string((*text)[*i:min(*i+20, len(*text))])
		lowerRemaining := strings.ToLower(remaining)
		isUnixPath := false
		for _, prefix := range unixPathPrefixes {
			if strings.HasPrefix(lowerRemaining, prefix) {
				isUnixPath = true
				break
			}
		}
		if isUnixPath {
			for *i < len(*text) {
				c := (*text)[*i]
				if c == codeSlash {
					*i++
					continue
				}
				if isUnquotedStringDelimiter(c) || isWhitespace(c) || isQuote(c) {
					break
				}
				*i++
			}
			for *i > start && isWhitespace((*text)[*i-1]) {
				*i--
			}
			pathContent := string((*text)[start:*i])
			jsonBytes, _ := json.Marshal(pathContent)
			output.writeString(string(jsonBytes))
			return true
		}
	}

	*i++

	for *i < len(*text) && ((*text)[*i] != codeSlash || (*text)[*i-1] == codeBackslash) {
		*i++
	}

	if *i < len(*text) && (*text)[*i] == codeSlash {
		*i++
	}

	regexContent := string((*text)[start:*i])
	jsonBytes, _ := json.Marshal(regexContent)
	output.writeString(string(jsonBytes))
	return true
}

// parseMarkdownCodeBlock parses and skips Markdown fenced code blocks like ``` or ```json.
func parseMarkdownCodeBlock(text *[]rune, i *int, blocks []string, output *outputBuffer) bool {
	if !skipMarkdownCodeBlock(text, i, blocks, output) {
		return false
	}

	if *i < len(*text) && isFunctionNameCharStart((*text)[*i]) {
		// Strip the optional language specifier like "json"
		for *i < len(*text) && isFunctionNameChar((*text)[*i]) {
			*i++
		}
	}

	parseWhitespace(text, i, output, true)

	return true
}

// skipMarkdownCodeBlock checks if we're at a Markdown code block marker and skips it.
func skipMarkdownCodeBlock(text *[]rune, i *int, blocks []string, output *outputBuffer) bool {
	parseWhitespace(text, i, output, true)

	for _, block := range blocks {
		end := *i + len(block)
		if end > len(*text) {
			continue
		}
		if string((*text)[*i:end]) == block {
			*i = end
			return true
		}
	}
	return false
}
