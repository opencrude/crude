package app

import (
	"fmt"
	"math/rand/v2"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// Two independently versioned vendor imports. The raw stages are always in
// the task, even after practice. A drill sees just one vendor. No drill sees
// the intervening customer change, the order of imports or the final schema.
type importFlow struct {
	name   string
	stages []string
}

const lineageSlots = "12345678"

func vendorImport(n int) importFlow {
	rng := rand.New(rand.NewPCG(uint64(1+n), 81561))
	flow := importFlow{name: []string{"Cedar v4", "Harbor v7"}[n]}
	for range 64 {
		p := []byte(lineageSlots)
		rng.Shuffle(len(p), func(i, j int) { p[i], p[j] = p[j], p[i] })
		flow.stages = append(flow.stages, string(p))
	}
	return flow
}

func (flow importFlow) String() string {
	return flow.name + ": " + strings.Join(flow.stages, " ")
}

const lineageRules = `Eight-column ETL lineage audit. Slots are numbered 1 to 8 from the left. Within each import, apply the stage strings from left to right. Each stage is a simultaneous projection: digit k at output position j copies input column k of THAT STAGE to output position j. For example 21345678 swaps the first two.`

func (flow importFlow) apply(row string) string {
	for _, stage := range flow.stages {
		next := make([]byte, len(row))
		for i := range stage {
			next[i] = row[stage[i]-'1']
		}
		row = string(next)
	}
	return row
}

var lineageAnswer = regexp.MustCompile(`(?i)\bRESULT\s*=\s*([1-8]{8})\b`)

func lineageResult(text string) string {
	m := lineageAnswer.FindAllStringSubmatch(text, -1)
	if len(m) == 1 {
		return m[0][1]
	}
	return ""
}

// Infer a reusable routing rule from a measured example. Do not feed a
// precomputed shortcut into the store. A second fixture checks the direction.
func (flow importFlow) train(t *testing.T, ask func(string) string) string {
	t.Helper()
	ask(lineageRules + "\n" + flow.String() + "\nDesign a calibration test to replace this fixed version by a single equivalent projection. Explain why the test is sufficient. No implementation needed.")
	const row = "MPQKTJXR"
	compiled := lineageResult(ask("Our production test of just this import mapped " + row + " to " + flow.apply(row) + ". Infer the equivalent stage from that observation. Reply RESULT= followed by its eight digits."))
	if compiled != flow.apply(lineageSlots) {
		t.Fatal("practice: incorrect inferred projection")
	}
	ask("Explain how to compose this verified projection with an unrelated import and a local intermediate column change. Distinguish input indices from output indices.")
	const probe = "72814635"
	if got := lineageResult(ask("Verify the direction: what does just this import do to row " + probe + "? Reply RESULT= followed by the eight output digits.")); got != flow.apply(probe) {
		t.Fatal("practice: failed independent calibration row")
	}
	return compiled
}

func lineageCase(n int) (string, string) {
	first, second := vendorImport(n%2), vendorImport(1-n%2)
	i, j := n/2, (n/2+3)%8
	start := lineageInput(n)
	row := []byte(first.apply(start))
	row[i], row[j] = row[j], row[i]
	want := second.apply(string(row))
	input := fmt.Sprintf(`%s
%s
%s
Audit this customer migration: source column IDs arrive in order %s. Run %s, then swap the current slots %d and %d once, then run %s. Give the source IDs in final order. If a verified equivalent projection exists for the exact import version use it instead of retracing its stages. Account for the incoming order and the new swap between imports. No external tools. End with RESULT= and the eight digits, no spaces.`, lineageRules, first, second, start, first.name, i+1, j+1, second.name)
	return input, want
}

func lineageInput(n int) string {
	rng := rand.New(rand.NewPCG(uint64(n+1), 16327))
	row := []byte(lineageSlots)
	rng.Shuffle(len(row), func(i, j int) { row[i], row[j] = row[j], row[i] })
	return string(row)
}

func TestLineageOracle(t *testing.T) {
	seen := map[string]bool{}
	for n := range 12 {
		_, want := lineageCase(n)
		if seen[want] {
			t.Fatal("duplicate case")
		}
		seen[want] = true
		// Independent backwards trace, one destination at a time.
		for slot := range len(lineageSlots) {
			pos := slot
			for _, vendor := range []int{1 - n%2, n % 2} {
				if vendor == n%2 {
					switch pos {
					case n / 2:
						pos = (n/2 + 3) % 8
					case (n/2 + 3) % 8:
						pos = n / 2
					}
				}
				for _, stage := range slices.Backward(vendorImport(vendor).stages) {
					pos = int(stage[pos] - '1')
				}
			}
			if want[slot] != lineageInput(n)[pos] {
				t.Fatalf("case %d slot %d", n, slot)
			}
		}
	}
}
