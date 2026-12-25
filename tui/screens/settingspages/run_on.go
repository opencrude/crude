package settingspages

import (
	"fmt"
	"slices"

	"crude/internal/termstream"
	"crude/tui/ui"
)

const (
	fieldRunOn         = "run-on"
	fieldRunOnDownload = "run-on-download"
)

// SetRunOn shows where the browser that views this shell runs it, and lets the
// person choose. The browser keeps the choice, because it is about that device
// and its network, so no setting of this page changes. A viewer that offers no
// choice, such as a terminal, has no row.
func (m *Model) SetRunOn(state termstream.RunOn, choose func(choice string)) {
	form := m.categories[catAppearance].Form
	m.runOn, m.chooseRunOn = state, choose
	if state.Choice == "" {
		return
	}
	if form.Field(fieldRunOn) == nil {
		form = m.addRunOnFields(form)
	}
	field := form.Field(fieldRunOn)
	field.Value = ui.StringValue(state.Choice)
	field.Initial, field.Dirty, field.Disabled = field.Value, false, state.Unsupported
	field.Description = "On this device, Crude stays smooth on a slow network. It needs one download. Automatic uses it as soon as it is here."
	if state.Unsupported {
		field.Description = "This browser can only show the picture from your computer. Update it to run Crude here."
	}
	download := form.Field(fieldRunOnDownload)
	text, progress := RunOnStatus(state)
	download.Value, download.Progress = ui.StringValue(text), progress
	download.Initial = download.Value
}

// SetRunOn shows a new report of the browser on an open page.
func (s *WorkspaceSettingsSurface) SetRunOn(state termstream.RunOn, choose func(choice string)) {
	if s.model.runOn == state {
		return
	}
	s.model.SetRunOn(state, choose)
	if s.model.selected == catAppearance {
		s.refreshForm()
	}
}

func (m *Model) addRunOnFields(form *ui.FormModel) *ui.FormModel {
	choice := ui.SegmentedFieldState(fieldRunOn, "Run Crude on", RunOnOptions(), termstream.RunOnAuto, "")
	download := &ui.FieldState{ID: fieldRunOnDownload, Label: "Now", Type: ui.FieldText, ReadOnly: true}
	rows := slices.Insert(slices.Clone(form.Fields()), 0, ui.SeparatorFieldState("this-device", "This device"), choice, download, ui.SeparatorFieldState("colors", "Colors"))
	m.categories[catAppearance].Form = formModel(rows...)
	m.bindForm(catAppearance)
	return m.categories[catAppearance].Form
}

// RunOnOptions are the places where a browser can run Crude.
func RunOnOptions() []ui.FormOption {
	return []ui.FormOption{
		{ID: termstream.RunOnAuto, Label: "Automatic"},
		{ID: termstream.RunOnDevice, Label: "This device"},
		{ID: termstream.RunOnComputer, Label: "Computer"},
	}
}

// RunOnStatus says where Crude runs now and how far its download is.
func RunOnStatus(state termstream.RunOn) (string, *ui.FieldProgress) {
	switch {
	case state.Moving && state.Now == termstream.RunOnDevice:
		return "Moving to your computer…", nil
	case state.Moving:
		return "Moving to this device…", nil
	case state.Now == termstream.RunOnDevice:
		return "On this device", nil
	case state.Size > 0:
		return fmt.Sprintf("Downloading · %d of %d MB", state.Have>>20, (state.Size+1<<19)>>20), &ui.FieldProgress{Done: state.Have, Total: state.Size}
	}
	return "On your computer", nil
}
