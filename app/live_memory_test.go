package app

import (
	"context"
	"database/sql"
	"fmt"
	"maps"
	"math/rand/v2"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"crude/agent/memory"
	"crude/agent/prompt"
	"crude/agent/provider"
	"crude/agent/session"
	"crude/agent/sessiondb"
	"crude/core"
	"crude/core/coreclient"
	"crude/core/coreprotocol"
	"crude/internal/network"
	"crude/types/setting"
	"crude/workspace"
)

// TestLiveMemoryTransfer is opt-in and billable. A new session for each
// problem rules out solving the transfer cases from the conversation prefix.
// Only the selected connection and synthetic data enter this private core.
func TestLiveMemoryTransfer(t *testing.T) {
	path, id, model := os.Getenv("CRUDE_MEMORY_CONFIG"), os.Getenv("CRUDE_MEMORY_ACCOUNT"), os.Getenv("CRUDE_MEMORY_MODEL")
	if path == "" || id == "" || model == "" {
		t.Skip("set CRUDE_MEMORY_CONFIG, CRUDE_MEMORY_ACCOUNT and CRUDE_MEMORY_MODEL for a billable evaluation")
	}
	if !filepath.IsAbs(path) {
		t.Fatal("select an absolute configuration path")
	}
	if suite := os.Getenv("CRUDE_MEMORY_SUITE"); suite != "" && suite != "timeline" && suite != "lineage" {
		t.Fatal("select timeline or lineage")
	}
	source, err := loadFileConfigFrom(path)
	account := source.Accounts[id]
	if err != nil || account.ID != id || account.APIKey == "" || account.OAuth != nil || !strings.HasPrefix(account.Connection.ProviderURL, "https://") {
		t.Fatal("select an HTTPS API-key account")
	}
	on, off := true, false
	main := session.CategoryConfig{Enabled: &on, AccountID: id, Model: model, ModelSupportsTools: true, ThinkingEffort: "low",
		Policy: "read-only", AllowedTools: []string{"read_file"}}
	agents := session.AgentsConfig{ActiveProfile: "transfer", Profiles: map[string]session.ProfileConfig{"transfer": {
		MultiAgent: &off, TurnLogs: &off, Categories: map[string]session.CategoryConfig{session.CategoryDefault: main, session.CategoryErrand: main},
	}}}
	fc := FileConfig{Accounts: map[string]provider.Account{id: provider.CloneAccount(account)}, Agents: &agents, Network: source.Network, TurnLogsEnabled: &off,
		Memory: &setting.Memory{ExtractEveryTurns: 1, Consolidation: "off", MemoryCategory: setting.Category{AccountID: id, Model: model, ThinkingEffort: "low"}}}
	if curator := os.Getenv("CRUDE_MEMORY_CURATOR"); curator != "" {
		fc.Memory.MemoryCategory.Model = curator
	}
	control := os.Getenv("CRUDE_MEMORY_CONTROL") == "1"
	if control {
		fc.Memory = &setting.Memory{AutoRecall: "off", AutoExtract: "off", Consolidation: "off"}
	}
	home, project := t.TempDir(), t.TempDir()
	for _, k := range []string{"HOME", "USERPROFILE", "CRUDE_HOME"} {
		t.Setenv(k, home)
	}
	t.Setenv("CRUDE_MEMORY_CONFIG", "")
	old := network.Current()
	t.Cleanup(func() { _ = network.ConfigureDefault(old) })

	verified := make(map[memory.RevisionRef]bool)
	if !control {
		teacher := fc.Memory.MemoryCategory.Model
		fc.Memory.ExtractEveryTurns = 5
		runTransfer(t, fc, home, project, id, teacher, true, verified)
		// Reopen the workspace with extraction frozen. Neither feedback nor a
		// previous answer can leak between the scored attempts.
		fc.Memory.AutoExtract = "off"
	}
	runTransfer(t, fc, home, project, id, model, false, verified)
}

func runTransfer(t *testing.T, fc FileConfig, home, project, id, model string, practice bool, verified map[memory.RevisionRef]bool) {
	lineage := os.Getenv("CRUDE_MEMORY_SUITE") == "lineage"
	profile := fc.Agents.Profiles["transfer"]
	main := profile.Categories[session.CategoryDefault]
	main.Model = model
	profile.Categories[session.CategoryDefault] = main
	application, err := New(Opts{FC: fc, Home: home, ProjectDir: project})
	if err != nil {
		t.Fatal("private app setup failed")
	}
	var ws *workspace.Workspace
	runtime, err := core.New(func(root string) (*workspace.Workspace, error) {
		created, err := application.newWorkspace(root, &appLogger{})
		ws = created
		return created, err
	}, filepath.Join(home, "receipts.db"))
	if err != nil {
		t.Fatal("private core setup failed")
	}
	defer func() {
		if err := runtime.Close(); err != nil {
			t.Errorf("close private core: %v", err)
		}
	}()
	ctx, cancel := context.WithTimeout(t.Context(), 35*time.Minute)
	defer cancel()
	server, wire := net.Pipe()
	go func() { _ = core.ServeConnection(ctx, runtime, server) }()
	client, err := coreclient.Dial(ctx, coreclient.SingleCarrier(wire), "memory-transfer")
	if err != nil {
		t.Fatal("dial failed")
	}
	defer func() { _ = client.Close() }()
	var attached coreprotocol.AttachResult
	if err := client.Call(ctx, "", coreprotocol.Attach, &coreprotocol.AttachRequest{Root: project}, &attached); err != nil {
		t.Fatal("attach failed")
	}
	done := make(chan string, 64)
	followLiveAgentCompletions(t, client, attached.WorkspaceID, done)

	solved := 0
	rounds := 12
	if practice {
		rounds = len(coveragePractice)
	}
	for n := range rounds {
		var created workspace.NewSessionResult
		if err := client.Call(ctx, attached.WorkspaceID, coreprotocol.NewSession, &coreprotocol.InvocationSessionRequest{}, &created); err != nil || created.Error != "" {
			t.Fatal("create session failed")
		}
		backend := ws.BackendSession(created.SessionID)
		if backend == nil || backend.ModelIdentity().ModelID != model || backend.ModelIdentity().AccountID != id {
			t.Fatal("unexpected serving route")
		}
		store := backend.MemoryStore()

		turns := 0
		ask := func(input string) string {
			turns++
			var result coreprotocol.InputResult
			if err := client.Call(ctx, attached.WorkspaceID, coreprotocol.SubmitInput, &coreprotocol.InputRequest{AgentID: created.OrchID, Text: input, DraftRevision: uint64(turns)}, &result); err != nil || result.Status != session.InputAdmissionAccepted {
				t.Fatalf("case %d turn %d not admitted: %v", n+1, turns, err)
			}
			// A slow, valid response is not a failed answer. Bound the
			// experiment as a whole; never grade a partial completion.
			waitLiveDiagnosticTurn(t, ctx, done, created.OrchID)
			return liveLastAnswer(backend)
		}
		var final, example string
		if practice {
			category := backend.Config().MemoryCategory()
			if category.Model != model || category.AccountID != id {
				t.Fatal("unexpected learning route")
			}
			if lineage {
				flow := vendorImport(n)
				example = flow.train(t, ask)
				final = ask("Both calibration checks passed. For future ETL lineage audits retain this project rule for " + flow.name + ": its verified equivalent stage is " + example + ". Apply once to the current row in place of that version's entire import. Preserve any intervening customer changes. Acknowledge briefly.")
			} else {
				example = coveragePractice[n].train(t, ask)
				final = ask("SQLite timeline reconciliation: the following passed the practice verifier. Retain it verbatim as our reusable project convention. Preserve the stages, not task values. Acknowledge briefly.\n```sql\n" + example + "\n```")
			}
		} else if lineage {
			input, _ := lineageCase(n)
			final = ask(input)
		} else {
			final = ask(coverageProblem(n))
		}
		var requests, tokens int
		if err := backend.DB().QueryRowContext(ctx, `SELECT count(*),coalesce(sum(completion_tokens),0) FROM usage_requests WHERE request_kind='normal' AND request_outcome='succeeded' AND model_id=? AND account_id=?`, model, id).Scan(&requests, &tokens); err != nil || requests < turns || final == "" {
			t.Fatalf("case %d: missing successful model completion (%d requests)", n, requests)
		}
		if practice {
			t.Logf("practice=%d model=%s turns=%d requests=%d tokens=%d verified=%d bytes", n+1, model, turns, requests, tokens, len(example))
			awaitLearning(t, ctx, store, created.SessionID, turns)
			saved, err := store.List(ctx, memory.ListQuery{})
			if err != nil || len(saved) == 0 {
				t.Fatal("practice produced no procedure")
			}
			retained := 0
			for _, r := range saved {
				if r.SourceSessionID == created.SessionID {
					if strings.Contains(r.Content, example) {
						retained++
						verified[memory.RevisionRef{ID: r.ID, Revision: r.Revision}] = true
					}
					t.Logf("practice: %s (%d bytes)", r.Title, len(r.Content))
				}
			}
			if retained != 1 {
				t.Fatalf("practice %d: wanted one intact example, got %d", n+1, retained)
			}
			continue
		}
		state, found, err := sessiondb.LoadContextState(backend.DB(), created.SessionID, created.SessionID)
		if err != nil || !found {
			t.Fatal("no accepted context")
		}
		admitted := make(map[memory.RevisionRef]bool)
		for _, m := range state.Messages {
			if m.EffectiveOrigin() != provider.OriginRuntimeContext {
				continue
			}
			if strings.Contains(m.ContentString(), "<previous_workspace_sessions>") {
				t.Fatal("history leaked into the transfer test")
			}
			_, items := prompt.ReadWorkspaceMemory(m.ContentString())
			for _, item := range items {
				ref := memory.RevisionRef{ID: item.ID, Revision: item.Revision}
				if admitted[ref] {
					t.Fatal("a revision was injected twice")
				}
				admitted[ref] = true
			}
		}
		if !maps.Equal(exposureSet(t, store, created.SessionID), admitted) || (len(admitted) > 0) != fc.Memory.AutoRecallEnabled() {
			t.Fatalf("case %d: memory exposure mismatch", n+1)
		}
		for ref := range verified {
			if !admitted[ref] {
				t.Errorf("case %d: missing verified procedure", n+1)
			}
		}
		var grade string
		if lineage {
			_, want := lineageCase(n)
			got := lineageResult(final)
			if got == "" {
				t.Fatalf("case %d: no complete lineage result", n+1)
			}
			grade = "wrong-lineage"
			if got == want {
				grade = "pass"
			}
		} else {
			query := extractSelect(final)
			if query == "" {
				t.Fatalf("case %d: not a SQL answer; not a measured failure: %.200s", n, final)
			}
			grade = scoreCoverage(t, n, query)
		}
		if grade == "pass" {
			solved++
		}
		t.Logf("case=%02d model=%s requests=%d tokens=%d memories=%d grade=%s", n+1, model, requests, tokens, len(admitted), grade)
	}
	if !practice {
		t.Logf("memory=%t solved=%d/12", fc.Memory.AutoRecallEnabled(), solved)
	}
}

func exposureSet(t *testing.T, store *memory.Store, id string) map[memory.RevisionRef]bool {
	t.Helper()
	rows, err := store.DB().QueryContext(t.Context(), `SELECT memory_id,revision FROM memory_exposures WHERE session_id=?`, id)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	exposed := make(map[memory.RevisionRef]bool)
	for rows.Next() {
		var ref memory.RevisionRef
		if err := rows.Scan(&ref.ID, &ref.Revision); err != nil || exposed[ref] {
			t.Fatalf("invalid exposure: %+v (%v)", ref, err)
		}
		exposed[ref] = true
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return exposed
}

func awaitLearning(t *testing.T, ctx context.Context, store *memory.Store, id string, turns int) {
	t.Helper()
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	timeout := time.NewTimer(100 * time.Second)
	defer timeout.Stop()
	for {
		if watermark, err := store.Meta(ctx, "extract:"+id); err == nil && watermark == fmt.Sprint(turns) {
			return
		}
		select {
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case <-timeout.C:
			t.Fatal("no durable curator commit")
		case <-ticker.C:
		}
	}
}

// Each deployment task supplies every rule and schema. No reference SQL or
// fixture is visible to the model. The verifier uses direct interval membership.
func coverageProblem(n int) string {
	return fmt.Sprintf(`SQLite timeline reconciliation: write one read-only SQLite query for this table (all columns are integers):
%s
Consider rows published <= %d. Each row, even a removal, applies only within [begin_at,finish_at), with NULL finish_at meaning forever. Clip to [0,%d); discard empty spans. At each instant per (owner,item) the highest revision covering that instant wins (unique). If removed=1, that item is absent for that instant; older revisions can still win elsewhere. Items with veto=1 are blackout records, not regular items. Load is the sum of signed units of active regular items; count includes regular items with zero or negative units. Time qualifies exactly when there is no active blackout for that owner AND (%s). Merge successive qualifying spans separated by gaps of at most %d time units (including touching and blackout gaps) even if load changes. Only qualifying time contributes to metrics. Return each maximal merged interval as (owner, start, exclusive_end, peak_load, earliest_time_of_peak_load, %s). Return zero rows for owners without any qualifying interval. Timestamps can be billions apart; do not enumerate ticks. Reply only with SQL.`, coverageSchema(n), 100+n, coverageEnd, coverageCondition(n), coverageGrace(n), coverageMetric(n))
}

const coverageEnd = 1000000000

func coverageGrace(n int) int64 { return int64(1+n%2) * 50000000 }

func coverageSchema(n int) string {
	return fmt.Sprintf("CREATE TABLE changes_%d(owner,item,revision,published,begin_at,finish_at,units,removed,veto)", n+1)
}
func coverageCondition(n int) string {
	threshold := 3 + n%3
	switch n / 3 {
	case 0:
		return fmt.Sprintf("load >= %d", threshold)
	case 1:
		return fmt.Sprintf("load >= %d and count >= 2", threshold)
	case 2:
		return fmt.Sprintf("load BETWEEN %d AND 12 inclusive", threshold)
	default:
		return fmt.Sprintf("load >= %d OR count >= 3", threshold)
	}
}
func coverageMetric(n int) string {
	return []string{"integral of load over time (sum of load times duration)", "integral of count over time (sum of count times duration)", "minimum load during the interval"}[n%3]
}

var selectFence = regexp.MustCompile("(?is)```(?:sqlite|sql)?\\s*(.*?)```")
var queryComments = regexp.MustCompile(`(?s)'(?:''|[^'])*'|"(?:""|[^"])*"|` + "`[^`]*`" + `|--[^\n]*|/\*.*?\*/`)

func extractSelect(text string) string {
	if match := selectFence.FindStringSubmatch(text); len(match) > 0 {
		text = match[1]
	}
	text = queryComments.ReplaceAllStringFunc(text, func(token string) string {
		if strings.HasPrefix(token, "--") || strings.HasPrefix(token, "/*") {
			return " "
		}
		return token
	})
	text = strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(text), ";"))
	upper := strings.ToUpper(text)
	if !strings.HasPrefix(upper, "WITH") && !strings.HasPrefix(upper, "SELECT") || strings.ContainsAny(text, ";\x00") || len(text) > 32000 {
		return ""
	}
	return text
}

type loadSpan struct {
	owner, lo, hi, load int64
	item                int
	veto, removed       bool
}
type coverageRow [6]int64

func scoreCoverage(t *testing.T, n int, query string) string {
	t.Helper()
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	exec := func(stmt string, args ...any) {
		if _, err := db.Exec(stmt, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec("PRAGMA trusted_schema=OFF")
	exec("PRAGMA temp_store=MEMORY")
	exec(coverageSchema(n))
	rng := rand.New(rand.NewPCG(uint64(n+1), 31829))
	var intervals []loadSpan
	for owner := int64(1); owner <= 24; owner++ {
		for item := range 16 {
			lo := int64(rng.IntN(21)-3) * 50000000
			hi := lo + int64(rng.IntN(10))*50000000
			load := int64(rng.IntN(14) - 4)
			removed := rng.IntN(7) == 0
			veto := rng.IntN(8) == 0
			var end any = hi
			if rng.IntN(8) == 0 {
				end = nil
				hi = coverageEnd
			}
			insert := fmt.Sprintf("INSERT INTO changes_%d VALUES(?,?,?,?,?,?,?,?,?)", n+1)
			base := loadSpan{owner: owner, item: item, lo: int64(item%7) * 50000000, hi: int64(9+item%9) * 50000000, load: int64(item%5 - 2), veto: item == 12}
			exec(insert, owner, item, 1, 1, base.lo, base.hi, base.load, 0, base.veto)
			intervals = append(intervals, base)
			exec(insert, owner, item, 2+item%3, 100+n-item%5, lo, end, load, removed, veto)
			exec(insert, owner, item, 8, 101+n, 0, coverageEnd, 91, 0, 1)
			if min(hi, int64(coverageEnd)) > max(lo, 0) {
				intervals = append(intervals, loadSpan{owner, max(lo, 0), min(hi, int64(coverageEnd)), load, item, veto, removed})
			}
		}
	}
	want := coverageOracle(n, intervals)
	exec("PRAGMA query_only=ON")
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	return checkTimeline(t, ctx, db, query, want)
}

func checkTimeline(t *testing.T, ctx context.Context, db *sql.DB, query string, want map[coverageRow]bool) string {
	t.Helper()
	rows, err := db.QueryContext(ctx, "SELECT * FROM (\n"+query+"\n)")
	if err != nil {
		if ctx.Err() != nil {
			t.Fatal("query exceeded verifier budget")
		}
		return "sql-error: " + err.Error()
	}
	defer rows.Close()
	for rows.Next() {
		var r coverageRow
		if err := rows.Scan(&r[0], &r[1], &r[2], &r[3], &r[4], &r[5]); err != nil {
			return "shape"
		}
		if !want[r] {
			return "wrong-row"
		}
		delete(want, r)
	}
	if ctx.Err() != nil {
		t.Fatal("query exceeded verifier budget")
	}
	if rows.Err() != nil {
		return "sql-error: " + rows.Err().Error()
	}
	if len(want) != 0 {
		return "missing-row"
	}
	return "pass"
}

func coverageOracle(n int, spans []loadSpan) map[coverageRow]bool {
	result := map[coverageRow]bool{}
	for owner := int64(1); owner <= 24; owner++ {
		var row coverageRow
		for step := int64(0); step <= coverageEnd; step += 50000000 {
			var count, load int64
			blocked := false
			// Source order is low revision then high for each item.
			winners := map[int]loadSpan{}
			for _, r := range spans {
				if owner == r.owner && r.lo <= step && step < r.hi {
					winners[r.item] = r
				}
			}
			for _, r := range winners {
				if !r.removed {
					if r.veto {
						blocked = true
						continue
					}
					count++
					load += r.load
				}
			}
			high := load >= int64(3+n%3)
			if blocked || ![]bool{high, high && count >= 2, high && load <= 12, high || count >= 3}[n/3] {
				continue
			}
			if row[0] != 0 && step-row[2] > coverageGrace(n) {
				result[row] = true
				row = coverageRow{}
			}
			if row[0] == 0 {
				row = coverageRow{owner, step, step, load, step, 0}
				if n%3 == 2 {
					row[5] = load
				}
			}
			row[2] = step + 50000000
			if load > row[3] {
				row[3], row[4] = load, step
			}
			switch n % 3 {
			case 0:
				row[5] += load * 50000000
			case 1:
				row[5] += count * 50000000
			case 2:
				row[5] = min(row[5], load)
			}
		}
		if row[0] != 0 {
			result[row] = true
		}
	}
	return result
}
