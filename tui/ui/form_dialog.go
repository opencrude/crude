package ui

import (
	"crude/tui/cell"
	"crude/tui/surface"
	"crude/tui/theme"
)

// FormDialogSpec names the parts of a dialog that edits several fields
// together.
type FormDialogSpec struct {
	ID, FormID, BarID, ErrorID ComponentID
	// Title says what the dialog is for. It is the first line of the body, as
	// the question of a confirmation is (WindowFrame.SetTitleInBody).
	Title string
	Model *FormModel
	// Commit runs on the commit chord; Cancel runs on Esc in the form or bar.
	Commit, Cancel string
	Buttons        []ActionBarButton
	// HideDescriptions keeps one row per field for short, self-evident
	// fields; otherwise each field shows its help.
	HideDescriptions bool
	// Stacked gives multiline drafts full-width editors with a row between fields.
	Stacked bool
}

// formDialogHead is the title and the blank row below it.
const formDialogHead = 2

// FormDialog is the body of such a dialog: the shared form, one line for a
// validation message and a decision bar. The bar stays visible when the
// form scrolls, and Tab moves between the form and the bar.
type FormDialog struct {
	Base
	form   *Form
	bar    *ActionBar
	title  *Label
	error  *Label
	cancel string
	loose  bool // a blank row between the fields when the screen has them
	focus  func(ComponentID) bool
}

// NewFormDialog builds the body from spec.
func NewFormDialog(th *theme.Theme, spec FormDialogSpec) *FormDialog {
	tokens := NewTokenSet(th)
	form := NewForm(spec.FormID, spec.Model, "", "", tokens)
	form.SetHideDescriptions(spec.HideDescriptions)
	form.SetFillWidth(true)
	form.SetStackBelow(44)
	if spec.Stacked {
		form.SetStackBelow(1 << 16)
		form.SetFieldGap(1)
		form.SetHideModified(true)
	}
	if spec.Commit != "" {
		form.SetChordAction(CommitChord, spec.Commit)
	}
	bar := NewActionBar(spec.BarID, tokens)
	bar.SetAlignEnd(true)
	bar.SetWrap(true)
	bar.SetCancelAction(spec.Cancel)
	bar.SetExitActions("form.enter.first", "form.enter.last")
	bar.SetButtons(spec.Buttons...)
	err := NewLabel(spec.ErrorID, "", th)
	err.SetColorRole(ColorError)
	title := NewLabel(NewID(spec.ID, "title"), spec.Title, th)
	title.SetStyle(tokens.Color(ColorFg), cell.NoColor, cell.AttrBold)
	return &FormDialog{Base: NewBase(spec.ID), form: form, bar: bar, title: title, error: err, cancel: spec.Cancel, loose: !spec.Stacked}
}

// SetError keeps the draft open with the reason it cannot be used.
func (d *FormDialog) SetError(message string) { d.error.SetText(message) }

// FocusField starts the dialog on one field instead of the first.
func (d *FormDialog) FocusField(id string) { d.form.FocusField(id) }

// SetFocusHandler installs the dialog host's focus request.
func (d *FormDialog) SetFocusHandler(focus func(ComponentID) bool) { d.focus = focus }

// Actions owns the dialog's buttons, labels and menu anchors.
func (d *FormDialog) Actions() *ActionBar { return d.bar }

// Children returns the form, validation message and decision bar.
func (d *FormDialog) Children() []Component {
	return []Component{d.title, d.form, d.error, d.bar}
}

// Measure fits the draft, a validation row and the wrapped action bar.
func (d *FormDialog) Measure(ctx LayoutContext, cs Constraints) Size {
	rest := d.head(ctx, cs.MaxH) + 1 + d.bar.HeightAt(ctx, cs.MaxW, cs.MaxH)
	h := d.formHeight(cs.MaxW, cs.MaxH-rest) + rest
	return cs.ClampSize(Size{W: cs.MaxW, H: h})
}

// head is the rows of the title. The sheet of a phone shows it above the body,
// and a short window gives its rows to the fields.
func (d *FormDialog) head(ctx LayoutContext, height int) int {
	if d.title.Text() == "" || ctx.Touch || height < 10 {
		return 0
	}
	return formDialogHead
}

// formHeight spreads the fields when room has the rows, and returns their height.
func (d *FormDialog) formHeight(width, room int) int {
	if d.loose {
		d.form.SetFieldGap(1)
		if d.form.PreferredHeightAtWidth(width, room+1) > room {
			d.form.SetFieldGap(0)
		}
	}
	return d.form.PreferredHeightAtWidth(width, max(0, room))
}

// Layout keeps the action bar visible when the form must scroll.
func (d *FormDialog) Layout(ctx LayoutContext, r Rect) {
	d.SetBounds(r)
	footerH := min(d.bar.HeightAt(ctx, r.W, r.H), r.H)
	head := d.head(ctx, max(r.H, 10))
	if head > 0 && r.H < 10 && d.formHeight(r.W, 1<<10)+footerH+head+1 > r.H {
		head = 0 // the fields need the rows
	}
	d.title.Layout(ctx, Rect{W: r.W, H: min(head, 1)})
	room := r.H - footerH - head
	formH := max(0, room-1)
	if !ctx.Touch && d.formHeight(r.W, formH) >= formH && d.error.Text() == "" && d.form.PreferredHeightAtWidth(r.W, room) > formH {
		formH = room
	}
	d.form.Layout(ctx, Rect{Y: head, W: r.W, H: formH})
	d.error.Layout(ctx, Rect{Y: head + formH, W: r.W, H: room - formH})
	d.bar.Layout(ctx, Rect{Y: r.H - footerH, W: r.W, H: footerH})
}

// Paint leaves the background to the frame and the content to the controls.
func (d *FormDialog) Paint(*surface.CellBuffer, int, int, PaintContext) {}

// HandleAction moves focus between the form and the decision bar.
func (d *FormDialog) HandleAction(_ EventContext, action Action) EventResult {
	switch action.ID {
	case "form.cancel":
		return EventResult{Handled: true, Action: &Action{ID: d.cancel}}
	case "form.exit.forward", "form.exit.backward":
		if d.focus != nil {
			d.focus(d.bar.ID())
		}
		if action.ID == "form.exit.backward" {
			d.bar.FocusLast()
		} else {
			d.bar.FocusFirst()
		}
	case "form.enter.first", "form.enter.last":
		if d.focus != nil {
			d.focus(d.form.ID())
		}
		if action.ID == "form.enter.last" {
			d.form.FocusLast()
		} else {
			d.form.FocusFirst()
		}
	default:
		return EventResult{Action: &action}
	}
	return EventResult{Handled: true, Invalidate: InvalidateFocus | InvalidatePaint}
}
