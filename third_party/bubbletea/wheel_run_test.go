package tea

import (
	"bytes"
	"fmt"
	"strings"
	"testing"
	"time"
)

type wheelRunModel struct {
	steps, views int
	order        *strings.Builder
}

func (m *wheelRunModel) Init() Cmd { return nil }

func (m *wheelRunModel) Update(msg Msg) (Model, Cmd) {
	switch msg := msg.(type) {
	case MouseWheelMsg:
		if m.steps == 0 {
			time.Sleep(100 * time.Millisecond) // the rest of the flick arrives now
		}
		m.steps++
		fmt.Fprint(m.order, "w")
	case KeyPressMsg:
		fmt.Fprintf(m.order, "%s@%d ", msg.String(), m.steps)
		if msg.String() == "q" {
			return m, Quit
		}
	}
	return m, nil
}

func (m *wheelRunModel) View() View {
	m.views++
	return NewView(fmt.Sprint(m.steps))
}

// A flick sends one wheel step for each row. Every step is applied, in order
// with the keys around it, but the loop does not draw a picture for each.
func TestWheelStepsApplyInOrderAndDrawOnce(t *testing.T) {
	const steps = 200
	input := "a" + strings.Repeat("\x1b[<65;1;1M", steps) + "b" + strings.Repeat("\x1b[<64;1;1M", 3) + "q"
	model := &wheelRunModel{order: &strings.Builder{}}
	program := NewProgram(model, WithInput(strings.NewReader(input)), WithOutput(&bytes.Buffer{}), WithWindowSize(20, 5), WithContext(t.Context()))
	if _, err := program.Run(); err != nil {
		t.Fatal(err)
	}
	want := "a@0 " + strings.Repeat("w", steps) + fmt.Sprintf("b@%d www", steps) + fmt.Sprintf("q@%d ", steps+3)
	if got := model.order.String(); got != want {
		t.Fatalf("input order changed:\n got %q\nwant %q", got, want)
	}
	if model.views > steps/2 {
		t.Fatalf("%d wheel steps drew %d pictures", steps, model.views)
	}
}
