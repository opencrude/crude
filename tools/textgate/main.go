// Command textgate checks the words Crude shows to users in notices, failure
// dialogs, confirmations and status notifications. The rules come from
// docs/reference/user-language.md (ASD-STE100):
//
//   - raw-error: a headline shows raw error text. Write what failed and use
//     usertext.Failure or usertext.Reason; put err.Error() in the detail.
//   - internal-word: a headline uses an internal word (epoch, receipt, ...).
//   - semicolon, em-dash: write one topic in each sentence.
//   - filler: a phrase that tells the user nothing (Review the error above).
//   - long-sentence: a sentence has more than 25 words.
//
// The gate is syntactic. It reads calls to the known message sinks and the
// text fields of the known message types. Text that reaches a user through
// another path is not checked; add that sink here when you find one.
//
//	go run ./tools/textgate          # check
//	go run ./tools/textgate -list    # inventory known sinks, including computed text
package main

import (
	"flag"
	"fmt"
	"go/ast"
	"go/format"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

var skipped = []string{"third_party", "site", "docs", ".git", ".claude", "dist", "tools", "testdata", "scripts"}

// sinks lists arguments read first. Detail arguments may hold raw error text.
var sinks = map[string][]int{
	"NotifyInfo":           {0},
	"NotifyError":          {0},
	"NotifyErrorDetail":    {0},
	"NotifyFailure":        {0},
	"NotifyAgentTransient": {1},
	"showOperationFailure": {0, 1},
	"showOperationError":   {0},
	"notifyStatus":         {2},
	"reportCLIFailure":     {1},
}

var panelSinks = map[string][]int{
	"SetError":       {0},
	"SetErrorText":   {0},
	"SetNotice":      {0},
	"SetEmptyText":   {0},
	"SetStatus":      {0},
	"SetRemoteError": {0},
	"SetHint":        {0},
}

// Other display paths can carry user files, diagnostic text, or structured
// output. List them for manual review instead of treating them as headlines.
var displaySinks = map[string]int{
	"NewLabel":       1,
	"SetMessage":     0,
	"SetPlaceholder": 0,
	"SetText":        0,
	"SetTitle":       0,
	"SetValue":       0,
	"WriteString":    2, // cell buffer text; strings.Builder has only one argument
}

var displayFields = map[string]map[string]bool{
	"ActionBarButton": {"Label": true},
	"FormOption":      {"Label": true, "Detail": true},
	"FieldState":      {"Label": true, "Description": true, "Placeholder": true},
}

// fields names composite literal types whose fields are user text. Detail
// fields hold technical text and may carry raw errors.
var fields = map[string]map[string]bool{
	"OperationIssue":     {"Title": true, "Summary": true, "Guidance": true},
	"NotificationRecord": {"Summary": true},
	"IssueSnapshot":      {"Summary": true},
	"ConfirmFrameSpec":   {"Title": true, "Question": true, "Detail": true},
}

var internalWords = []string{
	"pending", "unverified", "epoch", "admission", "admitted", "admit", "publication",
	"generation", "acknowledged", "unacknowledged", "retained", "legacy", "projection",
	"receipt", "ingress", "replica", "lease", "sentinel", "payload", "nil", "fenced",
	"actor", "resync", "resynchronization", "rpc", "ipc", "struct", "goroutine",
	"invalidated", "hydrate", "hydrated", "hydration",
}

var fillers = []string{
	"review the error above", "try the operation again", "no retry runs automatically",
	"is still available", "successfully", "please ", "an error occurred", "something went wrong",
	"unexpected error", "the operation could not finish",
	"your text stays in the composer.", "your changes stay in the editor.",
}

var (
	internalPattern = regexp.MustCompile(`(?i)\b(` + strings.Join(internalWords, "|") + `)\b`)
	sentenceEnd     = regexp.MustCompile(`[.!?](\s|$)`)
	formatVerb      = regexp.MustCompile(`%[-+# 0-9.]*[a-zA-Z]`)
)

type finding struct {
	path, rule, text string
	line             int
}

func main() {
	list := flag.Bool("list", false, "inventory known message sinks instead of checking their text")
	flag.Parse()
	var texts []finding
	err := filepath.WalkDir(".", func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		slash := filepath.ToSlash(path)
		if d.IsDir() {
			for _, skip := range skipped {
				if slash == skip || strings.HasPrefix(slash, skip+"/") || strings.HasSuffix(slash, "/"+skip) {
					return filepath.SkipDir
				}
			}
			return nil
		}
		if !strings.HasSuffix(slash, ".go") || strings.HasSuffix(slash, "_test.go") {
			return nil
		}
		found, err := checkSource(slash, nil)
		texts = append(texts, found...)
		return err
	})
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	sort.Slice(texts, func(i, j int) bool {
		if texts[i].path != texts[j].path {
			return texts[i].path < texts[j].path
		}
		return texts[i].line < texts[j].line
	})
	if *list {
		for _, t := range texts {
			fmt.Printf("%s:%d\t%s\t%q\n", t.path, t.line, t.rule, t.text)
		}
		return
	}
	failed := 0
	for _, t := range texts {
		if t.rule == "text" || t.rule == "computed" || t.rule == "display" {
			continue
		}
		failed++
		fmt.Printf("%s:%d: %s: %s\n", t.path, t.line, t.rule, t.text)
	}
	if failed > 0 {
		fmt.Printf("textgate: %d problems. Rules: docs/reference/user-language.md\n", failed)
		os.Exit(1)
	}
	fmt.Println("textgate: OK")
}

func checkSource(path string, source any) ([]finding, error) {
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, path, source, parser.SkipObjectResolution)
	if err != nil {
		return nil, err
	}
	var out []finding
	add := func(expr ast.Expr, displayOnly bool) {
		text, raw := render(expr)
		line := fset.Position(expr.Pos()).Line
		if displayOnly {
			if strings.TrimSpace(text) != "" {
				if text == "{}" {
					text = expressionSource(fset, expr)
				}
				out = append(out, finding{path: path, line: line, rule: "display", text: text})
			}
			return
		}
		if strings.TrimSpace(strings.ReplaceAll(text, "{}", "")) == "" && !raw {
			if strings.Contains(text, "{}") {
				out = append(out, finding{path: path, line: line, rule: "computed", text: expressionSource(fset, expr)})
			}
			return
		}
		out = append(out, finding{path: path, line: line, rule: "text", text: text})
		for _, rule := range check(text, raw) {
			out = append(out, finding{path: path, line: line, rule: rule, text: text})
		}
	}
	ast.Inspect(file, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.CallExpr:
			name := calleeName(n.Fun)
			indexes := sinks[name]
			inTUI := strings.HasPrefix(path, "tui/")
			if indexes == nil && inTUI {
				indexes = panelSinks[name]
			}
			for _, i := range indexes {
				if i < len(n.Args) {
					add(n.Args[i], false)
				}
			}
			if inTUI {
				if i, ok := displaySinks[name]; ok && i < len(n.Args) {
					add(n.Args[i], true)
				}
			}
			if strings.HasPrefix(path, "core/") && name == "Fault" && isPackageCall(n.Fun, "rpccall") && len(n.Args) == 3 {
				add(n.Args[2], true)
			}
			if strings.HasPrefix(path, "app/") && isPackageCall(n.Fun, "fmt") {
				switch name {
				case "Print", "Println", "Printf":
					for _, arg := range n.Args {
						add(arg, true)
					}
				case "Fprint", "Fprintln", "Fprintf":
					if len(n.Args) > 1 {
						if dest, ok := n.Args[0].(*ast.SelectorExpr); ok &&
							(dest.Sel.Name == "Stdout" || dest.Sel.Name == "Stderr") {
							for _, arg := range n.Args[1:] {
								add(arg, true)
							}
						}
					}
				}
			}
		case *ast.CompositeLit:
			kind := typeName(n.Type)
			names := fields[kind]
			displayOnly := false
			if names == nil && strings.HasPrefix(path, "tui/") {
				names, displayOnly = displayFields[kind], true
			}
			if names == nil {
				return true
			}
			for _, elt := range n.Elts {
				kv, ok := elt.(*ast.KeyValueExpr)
				if !ok {
					continue
				}
				if key, ok := kv.Key.(*ast.Ident); ok && names[key.Name] {
					add(kv.Value, displayOnly)
				}
			}
		}
		return true
	})
	return out, nil
}

func expressionSource(fset *token.FileSet, expr ast.Expr) string {
	var out strings.Builder
	if err := format.Node(&out, fset, expr); err != nil {
		return "Trace to its producer"
	}
	return out.String()
}

func check(text string, raw bool) []string {
	var rules []string
	if raw {
		rules = append(rules, "raw-error")
	}
	lower := strings.ToLower(text)
	if m := internalPattern.FindString(text); m != "" {
		rules = append(rules, "internal-word("+strings.ToLower(m)+")")
	}
	if strings.Contains(text, ";") {
		rules = append(rules, "semicolon")
	}
	if strings.Contains(text, "—") {
		rules = append(rules, "em-dash")
	}
	for _, f := range fillers {
		if strings.Contains(lower, f) {
			rules = append(rules, "filler("+strings.TrimSpace(f)+")")
			break
		}
	}
	for _, sentence := range sentenceEnd.Split(text, -1) {
		if len(strings.Fields(sentence)) > 25 {
			rules = append(rules, "long-sentence")
			break
		}
	}
	return rules
}

// render returns the literal text of a message expression with "{}" for
// values, and whether it shows raw error text.
func render(expr ast.Expr) (string, bool) {
	switch e := expr.(type) {
	case *ast.BasicLit:
		if e.Kind == token.STRING {
			s, err := strconv.Unquote(e.Value)
			if err == nil {
				return s, false
			}
		}
		return "{}", false
	case *ast.ParenExpr:
		return render(e.X)
	case *ast.BinaryExpr:
		if e.Op == token.ADD {
			a, ra := render(e.X)
			b, rb := render(e.Y)
			return a + b, ra || rb
		}
		return "{}", false
	case *ast.CallExpr:
		name := calleeName(e.Fun)
		if name == "Error" && len(e.Args) == 0 {
			return "{}", true
		}
		if (name == "Sprintf" || name == "Errorf") && len(e.Args) > 0 {
			format, _ := render(e.Args[0])
			raw := false
			for _, arg := range e.Args[1:] {
				_, r := render(arg)
				raw = raw || r || isErrorValue(arg)
			}
			return formatVerb.ReplaceAllString(format, "{}"), raw
		}
		if name == "New" && isPackageCall(e.Fun, "errors") && len(e.Args) == 1 {
			return render(e.Args[0])
		}
		if isPackageCall(e.Fun, "usertext") {
			switch name {
			case "Join", "Failure", "Sentence", "ReasonOr", "InputError":
				var parts []string
				raw := false
				for i, arg := range e.Args {
					if (name == "Failure" && i > 0) || (name == "ReasonOr" && i == 0) {
						continue
					}
					part, hasRaw := render(arg)
					raw = raw || hasRaw
					parts = append(parts, part)
				}
				return strings.Join(parts, ". "), raw
			}
		}
		return "{}", false
	case *ast.Ident, *ast.SelectorExpr:
		return "{}", false
	}
	return "{}", false
}

func isErrorValue(expr ast.Expr) bool {
	switch e := expr.(type) {
	case *ast.Ident:
		return e.Name == "err" || strings.HasSuffix(e.Name, "Err")
	case *ast.SelectorExpr:
		return e.Sel.Name == "err" || e.Sel.Name == "Err" || strings.HasSuffix(e.Sel.Name, "Err")
	}
	return false
}

func calleeName(fun ast.Expr) string {
	switch f := fun.(type) {
	case *ast.Ident:
		return f.Name
	case *ast.SelectorExpr:
		return f.Sel.Name
	}
	return ""
}

func typeName(expr ast.Expr) string {
	switch t := expr.(type) {
	case *ast.Ident:
		return t.Name
	case *ast.SelectorExpr:
		return t.Sel.Name
	case *ast.StarExpr:
		return typeName(t.X)
	}
	return ""
}

func isPackageCall(fun ast.Expr, name string) bool {
	f, ok := fun.(*ast.SelectorExpr)
	if !ok {
		return false
	}
	id, ok := f.X.(*ast.Ident)
	return ok && id.Name == name
}
