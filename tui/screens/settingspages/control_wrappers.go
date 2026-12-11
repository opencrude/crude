package settingspages

import (
	"crude/tui/ui"
	"fmt"
)

func (f *agentCatalogFilter) HandleControl(ctx ui.EventContext, op ui.ControlOperation) (ui.EventResult, error) {
	if f.owner == nil || f.owner.model == nil || f.owner.model.locked() {
		return ui.EventResult{}, fmt.Errorf("agents owner unavailable")
	}
	res, err := f.FilterField.HandleControl(ctx, op)
	if err == nil {
		f.owner.refreshRows()
		res.Action = nil
		res.Invalidate |= ui.InvalidateLayout | ui.InvalidatePaint
	}
	return res, err
}

func (f *lspCatalogFilter) HandleControl(ctx ui.EventContext, op ui.ControlOperation) (ui.EventResult, error) {
	if f.owner == nil || f.owner.owner.model == nil || f.owner.owner.model.locked() {
		return ui.EventResult{}, fmt.Errorf("language server owner unavailable")
	}
	res, err := f.FilterField.HandleControl(ctx, op)
	if err == nil {
		f.owner.refreshRows()
		res.Action = nil
		res.Invalidate |= ui.InvalidateLayout | ui.InvalidatePaint
	}
	return res, err
}
