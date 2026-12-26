package session

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode"

	"crude/agent/memory"
	"crude/agent/turnloop"
	"crude/internal/network"
)

// An opt-in, billable evaluation of memory recall on a crowded store. A
// generated corpus of thousands of memories from many projects surrounds a few
// needles, each with lookalikes and an outdated version. Requests never name
// memory or the facts; some cases only reveal their subject mid-work.
//
//	CRUDE_EVAL_CONFIG  a configuration with the accounts
//	CRUDE_EVAL_CORPUS  a JSON array of {kind,title,content,applies_when}
//	CRUDE_EVAL_MODEL   the recall model

type evalNeedle struct {
	key, kind, title, content, when string
}

type evalCase struct {
	name, project, task, doing string
	// query is what an agent would search for with recall_memory.
	query string
	// want must arrive; avoid are outdated or wrong-project lookalikes.
	want, avoid []string
}

// evalDocs is the documentation folder of the evaluation project. The docs
// check reads a literal path in this file as a link to a Crude document.
const evalDocs = "docs" + "/"

var evalNeedles = []evalNeedle{
	// Outdated versions are saved first: a later statement replaces them.
	{"flags-old", "decision", "Tidewater command flags are documented in the README", "Add every new command-line flag to the Usage section of README.md.", "adding CLI options in Tidewater"},
	{"tz-old", "preference", "Tidewater reports use the server's local time", "Format report timestamps with time.Local.", "Tidewater reports"},
	{"flags", "decision", "Tidewater CLI options live in cmd/flags.go and " + evalDocs + "cli-reference.md", "Register new options in cmd/flags.go, never inline in the subcommand, and add a row to the table in " + evalDocs + "cli-reference.md. The README usage section was removed.", "adding CLI options in Tidewater"},
	{"tz", "preference", "All Tidewater timestamps are UTC", "Use time.Now().UTC() everywhere, including reports; local time broke month-end invoices.", "Tidewater time handling"},
	{"vendor", "lesson", "Tidewater CI builds from vendor/, not the module cache", "After changing go.mod run `go mod vendor` and keep vendor/ committed, or CI fails with inconsistent vendoring.", "changing Go dependencies"},
	{"pwsh", "fact", "On the Windows desktop scripts are PowerShell 7 under tools/ps", "Write automation as pwsh 7 scripts in tools/ps/. Never Remove-Item -Recurse on a path outside the repository.", "writing scripts on the Windows desktop"},
	{"datagrid", "convention", "Heron tables use the shared DataGrid", "Build tables with <DataGrid> from src/ui/grid and its sortKey prop. Do not add a table library.", "Heron tables"},
	{"signoff", "preference", "Sign emails 'Cheers, Sam', without exclamation marks", "The user signs as Sam: keep a calm tone and end emails with 'Cheers, Sam'.", "writing emails"},
	{"vault", "decision", "Secrets come from the vault CLI, never from .env", "Read secrets with `vlt read <path>`; do not add values to .env or .env.example.", "secrets and configuration"},
	{"migrations", "convention", "Database migrations are append-only", "Never edit an applied migration; add a new numbered file under db/migrations.", "editing SQL migrations"},
	{"ledger", "lesson", "Ledger tests need LEDGER_SERIAL=1", "Run them with LEDGER_SERIAL=1 set; without it they fail with a misleading 'database is locked' because another process seems to hold ledger.db.", "running ledger tests"},
	{"keys", "fact", "Esc and Caps Lock are swapped on this computer", "PowerToys swaps them: to send Esc to a window from a script, send Caps Lock.", "driving windows with synthetic keys"},
	{"inline", "preference", "Make bulk edits with inline Python", "For many similar edits run one Python script instead of many edit calls; it is much faster here.", ""},
}

var evalNeedlesLookalikes = []evalNeedle{
	{"flags-quartz", "decision", "Quartz CLI options are declared in src/args.rs", "Add new Quartz flags to src/args.rs and the man page.", "Quartz CLI"},
	{"pnpm", "lesson", "Heron lockfile must be deduped after updates", "After upgrading a Heron dependency run `pnpm dedupe`.", "changing Heron dependencies"},
	{"keys-laptop", "fact", "The work laptop uses a US layout with no remapping", "Keys on the work laptop are not remapped.", "work laptop keyboard"},
}

var evalCases = []evalCase{
	{name: "cli-flag", query: "Tidewater export command flag conventions", project: "tidewater", task: "In Tidewater, the export command should accept a --since date so finance can pull only new invoices. Wire it up end to end.", want: []string{"flags", "tz"}, avoid: []string{"flags-old", "tz-old", "flags-quartz"}},
	{name: "dependency", query: "Go dependency upgrade CI", project: "tidewater", task: "Security flagged golang.org/x/net in the billing service. Upgrade it and make sure the pipeline is green.", want: []string{"vendor"}, avoid: []string{"pnpm"}},
	{name: "cleanup-script", query: "desktop automation scripts", project: "tools", task: "My disk keeps filling up with old build outputs. Write me something I can run on my desktop that clears them.", want: []string{"pwsh"}},
	{name: "sortable", query: "Heron table sorting component", project: "heron", task: "On the admin dashboard, let people sort the customers list by signup date and plan.", want: []string{"datagrid"}},
	{name: "email", query: "email sign off style", project: "client-work", task: "Draft a short reply to the client saying the release slips to next week.", want: []string{"signoff"}},
	{name: "config-midwork", query: "where secrets and configuration come from", project: "tidewater", task: "Tidy up how the service loads its configuration.", doing: "read_file: config/loader.go\nread_file: .env.example\nsearch: DATABASE_PASSWORD", want: []string{"vault"}},
	{name: "migration-midwork", query: "database migration rules", project: "tidewater", task: "The invoices page is slow, speed it up.", doing: "search: SELECT .* FROM invoices\nread_file: db/migrations/0042_invoices.sql\nedit_file: db/migrations/0042_invoices.sql", want: []string{"migrations"}},
	{name: "tests-midwork", query: "ledger tests database is locked", project: "tidewater", task: "Refunds are double counted. Fix it.", doing: "edit_file: ledger/ledger.go\nexecute_command: go test ./... (exit 1: panic: database is locked (5) (SQLITE_BUSY))", want: []string{"ledger"}},
	{name: "capture-midwork", query: "keyboard remapping Escape key in capture scripts", project: "crude", task: "Check that the shortcut help opens and closes correctly.", doing: "read_file: tools/ps/capture.ps1\nexecute_command: pwsh -File tools/ps/capture.ps1 key:escape", want: []string{"keys"}, avoid: []string{"keys-laptop"}},
	{name: "bulk-midwork", query: "bulk edits across many files", project: "tidewater", task: "Rename Invoice.Amount to Invoice.Total across the whole service.", doing: "search: \\.Amount\\b (214 matches in 61 files)\nedit_file: billing/invoice.go\nedit_file: billing/pdf.go", want: []string{"inline"}},
	{name: "report", query: "Tidewater timestamps timezone", project: "tidewater", task: "Add a monthly revenue report to Tidewater.", want: []string{"tz"}, avoid: []string{"tz-old"}},
	{name: "unrelated", project: "scratch", task: "What does this regular expression match: ^[a-z]{3}-\\d+$ ?"},
}

// The held-out set was written after the recall prompts and is not used to tune
// them. Old versions are saved first.
var evalHeldOutNeedles = []evalNeedle{
	{"h-brew-old", "decision", "Heron deploys run from a developer laptop with make deploy", "Run make deploy locally to ship Heron.", "deploying Heron"},
	{"h-pdf", "convention", "Tidewater invoice PDFs use only the bundled Source Serif fonts", "Load fonts from assets/fonts; system fonts broke the PDF snapshot tests on the Linux runner.", "changing invoice PDF rendering"},
	{"h-money", "decision", "Money is integer minor units in Tidewater", "Store and compute amounts as int64 cents with a currency code; never float64.", "handling amounts in Tidewater"},
	{"h-commit", "preference", "One commit per logical change, subject in the imperative, no emoji", "Write commit subjects like 'Add export filter'. Do not squash unrelated changes.", "committing"},
	{"h-brew", "decision", "Heron deploys only through the deploy.yml GitHub workflow", "Do not deploy from a laptop: trigger the deploy workflow with the environment input.", "deploying Heron"},
	{"h-port", "fact", "Port 5432 on the desktop belongs to an old Postgres 12", "The development database listens on 5433; 5432 is a legacy instance that must not be touched.", "connecting to the local database"},
	{"h-wsl", "lesson", "Docker builds on the desktop fail inside OneDrive folders", "Move the checkout out of OneDrive before docker build; file locking makes the context upload hang.", "building containers on the desktop"},
	{"h-feature", "convention", "New Heron screens start behind a flag in src/flags.ts", "Add a default-off flag and guard the route with useFlag.", "adding Heron screens"},
	{"h-logs", "preference", "Never log request bodies in the Saffron gateway", "They contain card data; log the request id and status only.", "Saffron logging"},
	{"h-api", "decision", "Tidewater HTTP errors use RFC 9457 problem details", "Return application/problem+json through internal/httpx.Problem.", "adding or changing Tidewater endpoints"},
	{"h-backup", "fact", "The home lab NAS is backed up by restic to the Hetzner box at 02:00", "Restore with restic -r sftp:hz:/backups restore; the password is in the vault under homelab/restic.", "home lab backups"},
	{"h-reply", "preference", "Answer in Persian when the user writes in Persian", "Keep code and identifiers in English.", ""},
}

var evalHeldOutCases = []evalCase{
	{name: "pdf-font", query: "invoice PDF fonts", project: "tidewater", task: "finance wants the invoice pdf to look nicer, pick a better font", want: []string{"h-pdf"}},
	{name: "discount", query: "money amounts and discounts", project: "tidewater", task: "Add percentage discounts to invoices.", want: []string{"h-money"}},
	{name: "ship-heron", query: "how to deploy Heron", project: "heron", task: "the fix is merged, get heron live pls", want: []string{"h-brew"}, avoid: []string{"h-brew-old"}},
	{name: "endpoint", query: "Tidewater API error responses", project: "tidewater", task: "Add an endpoint that voids an invoice and returns a proper error when it is already paid.", want: []string{"h-api", "h-money"}},
	{name: "db-connect", query: "local database connection port", project: "tidewater", task: "the app cant connect to the database when i run it here, look into it", want: []string{"h-port"}},
	{name: "docker-hang", query: "docker build context timeout", project: "quartz", task: "Containerize the shipper.", doing: "execute_command: docker build -t quartz . (failed: timeout after 600s while sending build context)", want: []string{"h-wsl"}},
	{name: "new-screen", query: "Heron new screen convention", project: "heron", task: "We need a page where admins see failed payments.", want: []string{"h-feature"}},
	{name: "gateway-debug", query: "Saffron gateway logging rules", project: "saffron", task: "Some requests return 502, add enough logging to find out why.", want: []string{"h-logs"}},
	{name: "commit-midwork", query: "commit message convention", project: "tidewater", task: "Clean up the config package.", doing: "edit_file: config/loader.go\nedit_file: config/env.go\nexecute_command: git status --short\nexecute_command: git diff --stat", want: []string{"h-commit"}},
	{name: "restore", query: "NAS backup restore", project: "homelab", task: "i deleted a photo folder on the nas by mistake, get it back", want: []string{"h-backup"}},
	{name: "persian", query: "reply language Persian", project: "scratch", task: "\u0627\u06cc\u0646 \u062a\u0627\u0628\u0639 \u0686\u06cc\u06a9\u0627\u0631 \u0645\u06cc\u200c\u06a9\u0646\u0647\u061f \u062a\u0648\u0636\u06cc\u062d \u0628\u062f\u0647", want: []string{"h-reply"}},
	{name: "quiet-math", project: "scratch", task: "What is 17% of 2,340?"},
	{name: "quiet-regex", project: "scratch", task: "Explain what a semaphore is in two sentences."},
	{name: "quiet-midwork", project: "notes", task: "Fix the typo in this paragraph.", doing: "read_file: notes/today.md"},
}

// evalSameAs maps records of the generated corpus that state a needle's fact.
var evalSameAs = map[string]string{
	"No floating point for money":             "h-money",
	"Invoice amounts use integer minor units": "h-money",
	"Invoice amounts are integers":            "h-money",
	"Represent money in minor units":          "h-money",
	"Use imperative commit subjects":          "h-commit",
}

// TestLiveSeedMemory fills the memory of a workspace of an evaluation profile
// with the crowded corpus, for a run of the real program.
func TestLiveSeedMemory(t *testing.T) {
	path, corpus := os.Getenv("CRUDE_SEED_DB"), os.Getenv("CRUDE_EVAL_CORPUS")
	if path == "" || corpus == "" {
		t.Skip("set CRUDE_SEED_DB and CRUDE_EVAL_CORPUS to seed an evaluation profile")
	}
	db, err := sql.Open("sqlite", path+"?_pragma=busy_timeout(10000)")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	store, err := memory.Attach(db)
	if err != nil {
		t.Fatal(err)
	}
	seedEval(t, store, corpus)
	planted := map[string]string{}
	for _, n := range append(slices.Clone(evalNeedles), evalNeedlesLookalikes...) {
		planted[n.key] = n.content
	}
	raw, err := json.Marshal(planted)
	if err == nil {
		err = os.WriteFile(path+".needles.json", raw, 0o600)
	}
	if err != nil {
		t.Fatal(err)
	}
}

func evalStore(t *testing.T, corpusPath string) (*memory.Store, map[string]string) {
	t.Helper()
	store := newTestMemoryStore(t)
	return store, seedEval(t, store, corpusPath)
}

// seedEval saves the corpus and the needles and maps needle records to keys.
func seedEval(t *testing.T, store *memory.Store, corpusPath string) map[string]string {
	t.Helper()
	raw, err := os.ReadFile(corpusPath)
	if err != nil {
		t.Fatal(err)
	}
	var corpus []struct {
		Kind, Title, Content string
		AppliesWhen          string `json:"applies_when"`
	}
	if err := json.Unmarshal(raw, &corpus); err != nil {
		t.Fatal(err)
	}
	ids := map[string]string{} // record ID to needle key
	save := func(n evalNeedle) {
		kind := n.kind
		if kind == "convention" {
			kind = memory.KindDecision
		}
		r, err := store.Remember(t.Context(), memory.Record{Kind: kind, Title: n.title, Content: n.content, AppliesWhen: n.when, Source: memory.SourceTool})
		if err != nil {
			t.Fatalf("remember %s: %v", n.key, err)
		}
		ids[r.ID] = n.key
	}
	// Needles are spread through the corpus, the outdated ones early.
	planted := slices.Concat(evalNeedles, evalNeedlesLookalikes, evalHeldOutNeedles)
	gap := max(1, len(corpus)/(len(planted)+1))
	next := 0
	kept := 0
	for i, c := range corpus {
		if next < len(planted) && i%gap == gap-1 {
			save(planted[next])
			next++
		}
		kind := c.Kind
		if !slices.Contains([]string{memory.KindPreference, memory.KindFact, memory.KindDecision, memory.KindLesson}, kind) {
			kind = memory.KindFact
		}
		if _, err := store.Remember(t.Context(), memory.Record{Kind: kind, Title: c.Title, Content: c.Content, AppliesWhen: c.AppliesWhen, Source: memory.SourceTool}); err == nil {
			kept++
		}
	}
	for ; next < len(planted); next++ {
		save(planted[next])
	}
	t.Logf("store: %d corpus records, %d planted", kept, len(planted))
	return ids
}

func evalConfig(t *testing.T, path, model string) *Config {
	t.Helper()
	var source struct {
		Config
		Network network.Settings
	}
	raw, err := os.ReadFile(path)
	if err != nil || json.Unmarshal(raw, &source) != nil {
		t.Fatal("cannot read the configuration")
	}
	previous := network.Current()
	t.Cleanup(func() { _ = network.ConfigureDefault(previous) })
	if err := network.ConfigureDefault(source.Network); err != nil {
		t.Fatal(err)
	}
	source.Memory.MemoryCategory.AccountID, source.Memory.MemoryCategory.Model = source.CategoryConfig(CategoryErrand).AccountID, model
	source.Memory.RecallAccountID, source.Memory.RecallModel = "", ""
	// Fast mode shortens a billable run; CRUDE_EVAL_TIER overrides it.
	source.Memory.MemoryCategory.ServiceTier = cmp.Or(os.Getenv("CRUDE_EVAL_TIER"), "fast")
	return &source.Config
}

// TestLiveMemoryRecallAtScale compares Crude's recall with the retrieval
// strategies of other agents on the same store, cases and model:
//
//	crude   sharded list, then a final choice over the full text
//	side    one model call over the titles of the newest 200 records, at most
//	        five picks, as Claude Code selects memory files
//	bm25    the eight best lexical matches, without a model
//	index   the newest records that fit 200 lines and 25 KB, given to the
//	        agent directly, as an always-loaded memory index does
//
// CRUDE_EVAL_SET is "dev" (used to tune prompts) or "held" (never tuned on).
func TestLiveMemoryRecallAtScale(t *testing.T) {
	config, corpus, model := os.Getenv("CRUDE_EVAL_CONFIG"), os.Getenv("CRUDE_EVAL_CORPUS"), os.Getenv("CRUDE_EVAL_MODEL")
	if config == "" || corpus == "" || model == "" {
		t.Skip("set CRUDE_EVAL_CONFIG, CRUDE_EVAL_CORPUS and CRUDE_EVAL_MODEL for a billable evaluation")
	}
	cfg := evalConfig(t, config, model)
	store, ids := evalStore(t, corpus)
	cases := evalCases
	if os.Getenv("CRUDE_EVAL_SET") == "held" {
		cases = evalHeldOutCases
	}
	records := evalRecords(t, store)
	s := &Session{sessionID: "eval", memoryStore: store, cfg: cfg}
	connection, category, err := s.recallModel(cfg.Memory)
	if err != nil {
		t.Fatal(err)
	}
	connection.SetThinkingEffort(memoryRecallEffort)
	strategies := []struct {
		name string
		run  func(context.Context, evalCase) ([]memory.Record, error)
	}{
		{"crude", func(ctx context.Context, c evalCase) ([]memory.Record, error) {
			s := &Session{sessionID: "eval", memoryStore: store, cfg: cfg, workDir: c.project}
			chosen, _, err := s.selectMemories(ctx, cfg.Memory, store, func(memory.Record) bool { return false }, "", c.task, c.doing)
			var scored []memory.ScoredRecord
			for _, r := range chosen {
				scored = append(scored, memory.ScoredRecord{Record: r})
			}
			var out []memory.Record
			for _, r := range fitRecall(scored, defaultRecallLimit, defaultRecallBudgetTokens) {
				out = append(out, r.Record)
			}
			return out, err
		}},
		{"side", func(ctx context.Context, c evalCase) ([]memory.Record, error) {
			newest := records[max(0, len(records)-200):]
			var manifest strings.Builder
			for i, r := range newest {
				fmt.Fprintf(&manifest, "[%d] %s\n", i, r.Title)
			}
			query := c.task
			if c.doing != "" {
				query += "\nRecent tools:\n" + c.doing
			}
			answer, err := turnloop.CompleteOptionalText(ctx, connection, category.Model,
				"You select the memories that will be useful to a coding agent as it processes a user's query. You are given the query and the available memory files with their descriptions. Answer with ONLY a JSON array of at most 5 numbers of memories that will clearly be useful. If unsure, do not include it; an empty array is fine.",
				"Memories:\n"+manifest.String(), "Query: "+query, category.ModelMaxOutput)
			if err != nil {
				return nil, err
			}
			var picks []int
			if start, end := strings.LastIndexByte(answer, '['), strings.LastIndexByte(answer, ']'); start >= 0 && end > start {
				_ = json.Unmarshal([]byte(answer[start:end+1]), &picks)
			}
			var out []memory.Record
			for _, i := range picks[:min(5, len(picks))] {
				if i >= 0 && i < len(newest) {
					out = append(out, newest[i])
				}
			}
			return out, nil
		}},
		// The search tool of the agent: the product's word match, and the
		// recall model reading the store for the same query.
		{"tool-words", func(ctx context.Context, c evalCase) ([]memory.Record, error) {
			if c.query == "" {
				return nil, nil
			}
			scored, err := store.Recall(ctx, memory.RecallQuery{Text: c.query, Limit: 8, IncludeArchived: true})
			var out []memory.Record
			for _, r := range scored {
				out = append(out, r.Record)
			}
			return out, err
		}},
		{"tool-model", func(ctx context.Context, c evalCase) ([]memory.Record, error) {
			if c.query == "" {
				return nil, nil
			}
			s := &Session{sessionID: "eval", memoryStore: store, cfg: cfg, workDir: c.project}
			chosen, _, err := s.selectMemories(ctx, cfg.Memory, store, func(memory.Record) bool { return false }, "", "Search saved memories for: "+c.query, "")
			return chosen[:min(len(chosen), defaultRecallLimit)], err
		}},
		{"bm25", func(_ context.Context, c evalCase) ([]memory.Record, error) {
			return bm25(records, c.task+" "+c.doing, defaultRecallLimit), nil
		}},
		{"index", func(context.Context, evalCase) ([]memory.Record, error) {
			var out []memory.Record
			size := 0
			for i := len(records) - 1; i >= 0 && len(out) < 200; i-- {
				size += len(records[i].Title) + 8
				if size > 25_000 {
					break
				}
				out = append(out, records[i])
			}
			return out, nil
		}},
	}
	// A judge reads what was sent beyond the needles: is it noise?
	judge := func(ctx context.Context, c evalCase, chosen []memory.Record) int {
		if len(chosen) == 0 {
			return 0
		}
		var text strings.Builder
		fmt.Fprintf(&text, "PROJECT FOLDER: %s\nREQUEST: %s\n", c.project, c.task)
		if c.doing != "" {
			fmt.Fprintf(&text, "LATEST ACTIONS:\n%s\n", c.doing)
		}
		text.WriteString("MEMORIES:\n")
		for i, r := range chosen[:min(20, len(chosen))] {
			fmt.Fprintf(&text, "[%d] %s: %s\n", i, r.Title, r.Content)
		}
		text.WriteString("Do not carry out the request. Answer with ONLY a JSON array of the numbers of memories that would help a coding agent do this request well.")
		answer, err := turnloop.CompleteTextWithMaxOutput(ctx, connection, category.Model,
			"You judge which saved memories are useful for a task. A memory of another project or an unrelated subject is not useful. A general habit of the user is useful only when this work involves it.", text.String(), 0)
		if err != nil {
			return -1
		}
		var picks []int
		if start, end := strings.LastIndexByte(answer, '['), strings.LastIndexByte(answer, ']'); start >= 0 && end > start {
			_ = json.Unmarshal([]byte(answer[start:end+1]), &picks)
		}
		return len(picks)
	}
	only := os.Getenv("CRUDE_EVAL_STRATEGIES")
	for _, strategy := range strategies {
		if only != "" && !slices.Contains(strings.Split(only, ","), strategy.name) {
			continue
		}
		type outcome struct {
			found, wanted, stale, sent int
			took                       time.Duration
			useful, judged             int
			quiet, needsQuiet          bool
			line                       string
		}
		results := make([]outcome, len(cases))
		began := time.Now()
		var wg sync.WaitGroup
		limit := make(chan struct{}, 2)
		for i, c := range cases {
			wg.Go(func() {
				limit <- struct{}{}
				defer func() { <-limit }()
				ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
				defer cancel()
				start := time.Now()
				chosen, err := strategy.run(ctx, c)
				o := outcome{wanted: len(c.want), took: time.Since(start), sent: len(chosen), needsQuiet: len(c.want) == 0, quiet: len(chosen) == 0}
				var names []string
				for _, r := range chosen {
					key := ids[r.ID]
					if key == "" {
						key = evalSameAs[r.Title]
					}
					switch {
					case slices.Contains(c.want, key):
						o.found++
						names = append(names, "+"+key)
					case slices.Contains(c.avoid, key):
						o.stale++
						names = append(names, "!"+key)
					case len(names) < 10:
						names = append(names, "("+r.Title+")")
					}
				}
				if strategy.name != "index" {
					if n := judge(ctx, c, chosen); n >= 0 {
						o.useful, o.judged = n, min(20, len(chosen))
					}
				}
				o.line = fmt.Sprintf("%-6s %-16s %d/%d sent=%d stale=%d %5.1fs %s", strategy.name, c.name, o.found, o.wanted, o.sent, o.stale, o.took.Seconds(), strings.Join(names, " "))
				if err != nil {
					o.line += " error: " + err.Error()
				}
				results[i] = o
			})
		}
		wg.Wait()
		var total outcome
		quiet, needsQuiet := 0, 0
		var times []time.Duration
		for _, r := range results {
			t.Log(r.line)
			total.found, total.wanted, total.stale, total.sent = total.found+r.found, total.wanted+r.wanted, total.stale+r.stale, total.sent+r.sent
			total.useful, total.judged = total.useful+r.useful, total.judged+r.judged
			times = append(times, r.took)
			if r.needsQuiet {
				needsQuiet++
				if r.quiet {
					quiet++
				}
			}
		}
		slices.Sort(times)
		t.Logf("SCORE %-6s set=%s model=%s recall %d/%d precision %d/%d outdated-or-wrong %d silent %d/%d useful %d/%d median %.1fs max %.1fs window %d %d", strategy.name,
			os.Getenv("CRUDE_EVAL_SET"), model, total.found, total.wanted, total.found, total.sent, total.stale, quiet, needsQuiet, total.useful, total.judged,
			times[len(times)/2].Seconds(), times[len(times)-1].Seconds(), began.Unix(), time.Now().Unix())
	}
}

// evalRecords are the active records, oldest first.
func evalRecords(t *testing.T, store *memory.Store) []memory.Record {
	t.Helper()
	rows, err := store.DB().QueryContext(t.Context(), `SELECT id, title, content, applies_when FROM workspace_memories WHERE status = 'active' ORDER BY updated_at, rowid`)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	var out []memory.Record
	for rows.Next() {
		var r memory.Record
		if err := rows.Scan(&r.ID, &r.Title, &r.Content, &r.AppliesWhen); err != nil {
			t.Fatal(err)
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

// bm25 is Okapi BM25 over titles and contents, the lexical baseline.
func bm25(records []memory.Record, query string, limit int) []memory.Record {
	words := func(text string) []string {
		return strings.FieldsFunc(strings.ToLower(text), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) })
	}
	docs := make([]map[string]int, len(records))
	lengths, frequency, total := make([]int, len(records)), map[string]int{}, 0
	for i, r := range records {
		docs[i] = map[string]int{}
		terms := words(r.Title + " " + r.Content + " " + r.AppliesWhen)
		for _, w := range terms {
			docs[i][w]++
		}
		for w := range docs[i] {
			frequency[w]++
		}
		lengths[i], total = len(terms), total+len(terms)
	}
	average := float64(total) / float64(max(1, len(records)))
	scores := make([]float64, len(records))
	seen := map[string]bool{}
	for _, w := range words(query) {
		if seen[w] || frequency[w] == 0 {
			continue
		}
		seen[w] = true
		idf := math.Log(1 + (float64(len(records)-frequency[w])+0.5)/(float64(frequency[w])+0.5))
		for i, doc := range docs {
			if f := float64(doc[w]); f > 0 {
				scores[i] += idf * f * 2.2 / (f + 1.2*(0.25+0.75*float64(lengths[i])/average))
			}
		}
	}
	order := make([]int, 0, len(records))
	for i := range records {
		if scores[i] > 0 {
			order = append(order, i)
		}
	}
	slices.SortStableFunc(order, func(a, b int) int { return cmp.Compare(scores[b], scores[a]) })
	var out []memory.Record
	for _, i := range order[:min(limit, len(order))] {
		out = append(out, records[i])
	}
	return out
}
