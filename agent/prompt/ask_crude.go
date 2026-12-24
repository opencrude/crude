package prompt

import "fmt"

// Ask Crude's prepared prompts are the user's own message: plain requests
// that name the attached code by its chip label. They carry no policy.

// AskExplain asks the agent to explain attached code.
func AskExplain(label string) string {
	return "Explain " + label + "."
}

// AskFix asks the agent to fix one problem that the editor reports in
// attached code.
func AskFix(label, problem string) string {
	return "Fix this problem in " + label + ": " + problem
}

// AskSolve asks the agent to solve what an attached part of a page shows.
func AskSolve(label string) string {
	return "Solve " + label + ". Write the worked solution on the page."
}

// AskSelectedText is the attachment for text that the user selected in a file
// or a window, named by from.
func AskSelectedText(from, text string) string {
	return "Selected in " + from + ".\n\n" + text
}

// AskPageText is the attachment for text that the user selected on a page.
// area is its left, top, right and bottom in points.
func AskPageText(path string, page int, area [4]float64, text string) string {
	where := ""
	if area != [4]float64{} {
		where = fmt.Sprintf(", area %.0f, %.0f, %.0f, %.0f in points from the top left", area[0], area[1], area[2], area[3])
	}
	return fmt.Sprintf("Selected in %s, page %d%s. Equations lose their layout as text; reader.picture shows it.\n\n%s", path, page, where, text)
}
