package session

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"crude/agent/memory"
	"crude/agent/prompt"
	"crude/agent/turnloop"
	"crude/internal/network"
)

type recallCase struct {
	session string
	turn    int
	at      int64
	text    string
	want    []string
}

// TestLiveRecallQuality is opt-in and billable. It replays real requests of a
// COPY of a workspace database. A judge that reads each saved memory in full says
// which ones change the work on a request; then each way of recall is compared
// with that. Only memories that existed at the time of the request count.
func TestLiveRecallQuality(t *testing.T) {
	config, copyPath, model := os.Getenv("CRUDE_RECALL_CONFIG"), os.Getenv("CRUDE_RECALL_DB"), os.Getenv("CRUDE_RECALL_MODEL")
	if config == "" || copyPath == "" || model == "" {
		t.Skip("set CRUDE_RECALL_CONFIG, CRUDE_RECALL_DB (a copy) and CRUDE_RECALL_MODEL for a billable evaluation")
	}
	complete := liveMemoryModel(t, config, model)
	db, err := sql.Open("sqlite", copyPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	store, err := memory.Attach(db)
	if err != nil {
		t.Fatal(err)
	}
	listed, err := store.List(t.Context(), memory.ListQuery{Status: memory.StatusActive, Limit: 500})
	if err != nil {
		t.Fatal(err)
	}
	records := make([]memory.Record, len(listed))
	for i := range listed {
		records[i] = listed[i].Record
	}
	slices.SortFunc(records, func(a, b memory.Record) int { return int(a.CreatedAt/1e9 - b.CreatedAt/1e9) })
	cases := recallCases(t, db, 48)
	saved := filepath.Join(filepath.Dir(copyPath), "judged.json")
	answers := map[string][]string{}
	if raw, err := os.ReadFile(saved); err == nil {
		_ = json.Unmarshal(raw, &answers)
	}

	known := func(c recallCase) []memory.Record {
		n := 0
		for n < len(records) && records[n].CreatedAt < c.at {
			n++
		}
		return records[:n]
	}
	number := func(answer string, from []memory.Record) (ids []string) {
		start, end := strings.LastIndexByte(answer, '['), strings.LastIndexByte(answer, ']')
		var picked []int
		if start < 0 || end < start || json.Unmarshal([]byte(answer[start:end+1]), &picked) != nil {
			return nil
		}
		for _, n := range picked {
			if n >= 0 && n < len(from) {
				ids = append(ids, from[n].ID)
			}
		}
		return ids
	}

	var mu sync.Mutex
	var wg sync.WaitGroup
	slots := make(chan struct{}, 6)
	if os.Getenv("CRUDE_RECALL_SERIAL") == "1" {
		slots = make(chan struct{}, 1)
		cases = cases[len(cases)-14:]
	}
	each := func(run func(i int)) {
		for i := range cases {
			wg.Go(func() {
				slots <- struct{}{}
				defer func() { <-slots }()
				run(i)
			})
		}
		wg.Wait()
	}

	each(func(i int) {
		key := fmt.Sprintf("%s/%d", cases[i].session, cases[i].turn)
		mu.Lock()
		want, done := answers[key]
		mu.Unlock()
		if !done {
			var b strings.Builder
			b.WriteString("MEMORIES\n")
			for n, r := range known(cases[i]) {
				fmt.Fprintf(&b, "[%d] %s | when: %s | %s\n", n, r.Title, r.AppliesWhen, r.Content)
			}
			fmt.Fprintf(&b, "\nREQUEST\n%s\n", cases[i].text)
			answer, _, err := complete("high", `You judge which saved memories a coding agent needs for one request of its user. Read each memory in full. Choose a memory only if an agent that does not know it would probably do this request wrong, slower, or in a way the user already rejected. Leave out: memories about another subject, facts that change nothing here, and general working rules that apply to every task (they are delivered separately). Of several that say the same, choose the best one. None is a common and correct answer; more than 6 is rare. Think first, then end with ONLY a JSON array of numbers on the last line.`, b.String())
			if err != nil {
				t.Errorf("judge %s: %v", key, err)
				return
			}
			want = number(answer, known(cases[i]))
			mu.Lock()
			answers[key] = want
			mu.Unlock()
		}
		cases[i].want = want
	})
	if raw, err := json.MarshalIndent(answers, "", " "); err == nil {
		_ = os.WriteFile(saved, raw, 0o600)
	}

	score := func(name string, pick func(recallCase) ([]string, time.Duration)) {
		var hit, wanted, sent, quiet, empty int
		var slow time.Duration
		var times []time.Duration
		got := make([][]string, len(cases))
		each(func(i int) {
			ids, took := pick(cases[i])
			mu.Lock()
			got[i], times = ids, append(times, took)
			slow = max(slow, took)
			mu.Unlock()
		})
		for i, c := range cases {
			wanted += len(c.want)
			sent += len(got[i])
			if len(c.want) == 0 {
				empty++
				if len(got[i]) == 0 {
					quiet++
				}
			}
			for _, id := range got[i] {
				if slices.Contains(c.want, id) {
					hit++
				}
			}
		}
		slices.Sort(times)
		t.Logf("SCORE %-22s found %3d of %d needed (%.0f%%); %d of %d sent were needed (%.0f%%); silent when nothing was needed %d/%d; median %s, slowest %s",
			name, hit, wanted, 100*float64(hit)/float64(max(1, wanted)), hit, sent, 100*float64(hit)/float64(max(1, sent)), quiet, empty,
			times[len(times)/2].Round(10*time.Millisecond), slow.Round(10*time.Millisecond))
	}

	// The code of the product, with the list as it was at the time.
	for _, effort := range []string{"none", "low"} {
		score("list, "+effort, func(c recallCase) ([]string, time.Duration) {
			list, err := store.CatalogAt(t.Context(), c.session, c.at)
			if err != nil {
				t.Error(err)
				return nil, 0
			}
			answer, took, err := complete(effort, prompt.MemoryChoiceSystem(), prompt.MemoryChoiceList(list.Text)+prompt.MemoryChoiceUser(nil, prompt.MemoryWork{Request: c.text}))
			if err != nil {
				t.Errorf("list %s: %v", effort, err)
			}
			chosen, _, _ := list.Chosen(answer)
			var ids []string
			for _, r := range chosen {
				ids = append(ids, r.ID)
			}
			return ids, took
		})
	}
}

type liveCompletion func(effort, system, user string) (string, time.Duration, error)

// liveMemoryModel uses the saved connection of Errand with another model.
func liveMemoryModel(t *testing.T, config, model string) liveCompletion {
	t.Helper()
	var source struct {
		Config
		Network network.Settings
	}
	raw, err := os.ReadFile(config)
	if err != nil || json.Unmarshal(raw, &source) != nil {
		t.Fatal("cannot read the configuration")
	}
	previous := network.Current()
	t.Cleanup(func() { _ = network.ConfigureDefault(previous) })
	if err := network.ConfigureDefault(source.Network); err != nil {
		t.Fatal(err)
	}
	account := source.CategoryConfig(CategoryErrand).AccountID
	return func(effort, system, user string) (string, time.Duration, error) {
		route := source.CategoryConfig(CategoryErrand)
		route.AccountID, route.Model = account, model
		p, err := source.providerForCategory(route)
		if err != nil {
			return "", 0, err
		}
		p.SetThinkingEffort(effort)
		ctx, cancel := context.WithTimeout(t.Context(), 4*time.Minute)
		defer cancel()
		start := time.Now()
		text, err := turnloop.CompleteTextWithMaxOutput(ctx, p, model, system, user, 0)
		return text, time.Since(start), err
	}
}

// TestLiveMemoryCleanup is opt-in and billable. It cleans a COPY of a workspace
// database and prints each decision for a person to judge.
func TestLiveMemoryCleanup(t *testing.T) {
	config, copyPath, model := os.Getenv("CRUDE_RECALL_CONFIG"), os.Getenv("CRUDE_CLEANUP_DB"), os.Getenv("CRUDE_RECALL_MODEL")
	if config == "" || copyPath == "" || model == "" {
		t.Skip("set CRUDE_RECALL_CONFIG, CRUDE_CLEANUP_DB (a copy) and CRUDE_RECALL_MODEL for a billable evaluation")
	}
	ask := liveMemoryModel(t, config, model)
	db, err := sql.Open("sqlite", copyPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	store, err := memory.Attach(db)
	if err != nil {
		t.Fatal(err)
	}
	for pass := range 3 {
		retired, groups, err := cleanMemoryStore(t.Context(), store, func(_ context.Context, system, user string) (string, error) {
			answer, took, err := ask("high", system, user)
			t.Logf("pass %d, %s: %s", pass+1, took.Round(time.Second), answer)
			return answer, err
		}, "cleanup", 0)
		if err != nil {
			t.Fatal(err)
		}
		t.Logf("SCORE pass %d: %d groups, %d retired", pass+1, groups, retired)
	}
	all, err := store.List(t.Context(), memory.ListQuery{Status: memory.StatusSuperseded, Limit: 500})
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range all {
		if kept, err := store.Get(t.Context(), r.SupersededBy); err == nil && r.Actor == memory.ActorConsolidation && time.Since(time.Unix(0, r.UpdatedAt)) < time.Hour {
			t.Logf("RETIRED %s | %s\n     KEPT %s | %s", r.Title, r.Content, kept.Title, kept.Content)
		}
	}
}

// TestLiveStandingChoice is opt-in and billable. It prints the rules that a real
// curator makes from the preferences in a COPY of a workspace database.
func TestLiveStandingChoice(t *testing.T) {
	config, copyPath, model := os.Getenv("CRUDE_RECALL_CONFIG"), os.Getenv("CRUDE_RECALL_DB"), os.Getenv("CRUDE_RECALL_MODEL")
	if config == "" || copyPath == "" || model == "" {
		t.Skip("set CRUDE_RECALL_CONFIG, CRUDE_RECALL_DB (a copy) and CRUDE_RECALL_MODEL for a billable evaluation")
	}
	ask := liveMemoryModel(t, config, model)
	db, err := sql.Open("sqlite", copyPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	store, err := memory.Attach(db)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SetMeta(t.Context(), "standing_rules", ""); err != nil {
		t.Fatal(err)
	}
	review, changed, err := store.ReviewStanding(t.Context())
	if err != nil || !changed {
		t.Fatalf("nothing to choose from: %v", err)
	}
	answer, took, err := ask("high", prompt.MemoryStandingSystem(), prompt.MemoryStandingUser(review.Records))
	if err != nil {
		t.Fatal(err)
	}
	ids, err := store.ChooseStanding(t.Context(), review, answer, "")
	if err != nil {
		t.Fatal(err)
	}
	rules, err := store.Standing(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("SCORE %d of %d records in %s", len(ids), len(review.Records), took.Round(time.Second))
	for _, r := range rules {
		t.Logf("RULE %s\n     from %q (%d statements)", r.Rule, r.Title, memory.Statements(r.Record))
	}
}

// recallCases spreads the sample over the whole history.
func recallCases(t *testing.T, db *sql.DB, count int) []recallCase {
	t.Helper()
	rows, err := db.QueryContext(t.Context(), `SELECT session_id, turn, created_at, user_text FROM memory_history_turns
		WHERE length(user_text) BETWEEN 50 AND 4000 ORDER BY created_at`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var all []recallCase
	for rows.Next() {
		var c recallCase
		if err := rows.Scan(&c.session, &c.turn, &c.at, &c.text); err != nil {
			t.Fatal(err)
		}
		// The turn is mirrored at its end. Knowledge from the turn itself is not
		// knowledge the agent could have had.
		c.at -= int64(30 * time.Minute)
		all = append(all, c)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	all = all[len(all)/3:] // the first memories need some history
	var out []recallCase
	for i := range count {
		out = append(out, all[i*len(all)/count])
	}
	return out
}
