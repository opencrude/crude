package notebookview

import (
	"strings"
	"testing"

	"crude/text/nbformat"
)

// handNotebook is written as Jupyter writes notebooks, with text that a
// careless writer would change: double spaces and non-ASCII letters.
const handNotebook = `{
 "cells": [
  {
   "cell_type": "markdown",
   "id": "intro",
   "metadata": {
    "tags": [
     "keep"
    ]
   },
   "source": [
    "# Notes\n",
    "\n",
    "Text with  two  spaces and ünïcode."
   ]
  },
  {
   "cell_type": "code",
   "execution_count": 7,
   "id": "calc",
   "metadata": {
    "scrolled": true
   },
   "outputs": [
    {
     "name": "stdout",
     "output_type": "stream",
     "text": [
      "4\n"
     ]
    },
    {
     "data": {
      "text/plain": [
       "8"
      ]
     },
     "execution_count": 7,
     "metadata": {},
     "output_type": "execute_result"
    }
   ],
   "source": [
    "x = 2\n",
    "print(x * 2)"
   ]
  },
  {
   "cell_type": "code",
   "execution_count": null,
   "id": "last",
   "metadata": {},
   "outputs": [],
   "source": [
    "y = 3"
   ]
  }
 ],
 "metadata": {
  "kernelspec": {
   "display_name": "Python 3",
   "language": "python",
   "name": "python3"
  },
  "language_info": {
   "name": "python"
  }
 },
 "nbformat": 4,
 "nbformat_minor": 5
}
`

func cellText(t *testing.T, text, id string) string {
	t.Helper()
	start := strings.Index(text, `"id": "`+id+`"`)
	if start < 0 {
		t.Fatalf("cell %s is missing", id)
	}
	open := strings.LastIndex(text[:start], "{")
	depth := 0
	for i := open; i < len(text); i++ {
		switch text[i] {
		case '{':
			depth++
		case '}':
			depth--
			if depth == 0 {
				return text[open : i+1]
			}
		}
	}
	t.Fatalf("cell %s does not end", id)
	return ""
}

func TestEditKeepsUntouchedCellsByteForByte(t *testing.T) {
	hs := newHarness(t, 80, 24)
	hs.open(handNotebook)
	hs.key("G", "enter", "end")
	hs.typeText("0")
	out := hs.texts[len(hs.texts)-1]
	nb, err := nbformat.Parse([]byte(out))
	if err != nil {
		t.Fatalf("the edited notebook is not valid: %v", err)
	}
	if got := nb.Cells[2].Source(); got != "y = 30" {
		t.Fatalf("source = %q", got)
	}
	for _, id := range []string{"intro", "calc"} {
		if cellText(t, out, id) != cellText(t, handNotebook, id) {
			t.Errorf("cell %s changed:\n%s\nwant:\n%s", id, cellText(t, out, id), cellText(t, handNotebook, id))
		}
	}
	if !strings.HasSuffix(out, "\"nbformat_minor\": 5\n}\n") {
		t.Errorf("the notebook end changed: %q", out[len(out)-40:])
	}
}

func TestEchoedTextDoesNotParseAgain(t *testing.T) {
	hs := newHarness(t, 80, 24)
	hs.open(handNotebook)
	before := hs.s.nb
	hs.key("enter")
	hs.typeText("z")
	if hs.s.nb != before {
		t.Fatal("the screen parsed its own text again")
	}
	if hs.s.revision < 2 {
		t.Fatalf("revision = %d; the echo did not arrive", hs.s.revision)
	}
}

func TestExternalChangeKeepsSelectionAndEditor(t *testing.T) {
	hs := newHarness(t, 80, 24)
	hs.open(handNotebook)
	hs.key("j", "j", "enter")
	// Another editor changes the first cell.
	changed := strings.Replace(handNotebook, "Text with  two  spaces and ünïcode.", "Other text.", 1)
	hs.s.SetDocument(hs.s.Path(), changed, 50)
	hs.layout()
	if hs.s.SelectedCell() != "last" || hs.s.Mode() != "edit" || hs.s.editKey != "last" {
		t.Fatalf("selected = %s, mode = %s, edit = %s", hs.s.SelectedCell(), hs.s.Mode(), hs.s.editKey)
	}
	if got := hs.s.nb.Cells[0].Source(); !strings.Contains(got, "Other text.") {
		t.Fatalf("the change is not shown: %q", got)
	}
	// The same revision again changes nothing.
	hs.s.SetDocument(hs.s.Path(), handNotebook, 50)
	if got := hs.s.nb.Cells[0].Source(); !strings.Contains(got, "Other text.") {
		t.Fatal("the same revision parsed new text")
	}
}

func TestInvalidTextShowsErrorAndKeepsBytes(t *testing.T) {
	hs := newHarness(t, 80, 24)
	hs.open(handNotebook)
	hs.s.SetDocument(hs.s.Path(), `{"cells": [`, 2)
	hs.layout()
	rows := hs.paint()
	if !containsRow(rows, "The notebook file is not valid JSON") || !containsRow(rows, "Source view") {
		t.Fatalf("no error is shown:\n%s", joinRows(rows))
	}
	before := len(hs.texts)
	hs.key("b", "d", "d", "m")
	if len(hs.texts) != before {
		t.Fatal("the screen wrote over text that it cannot read")
	}
	if hs.s.Status() != "The notebook is not valid" {
		t.Fatalf("status = %q", hs.s.Status())
	}
	hs.s.SetDocument(hs.s.Path(), handNotebook, 3)
	hs.layout()
	if hs.s.nb == nil || len(hs.s.nb.Cells) != 3 {
		t.Fatal("valid text did not come back")
	}
}
