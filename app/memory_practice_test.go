package app

import (
	"context"
	"database/sql"
	"strings"
	"testing"
	"time"
)

// Each drill exercises a different subproblem. The practice model writes the
// SQL. Only a query that executes and gives exactly the expected rows can
// enter the simulated user's acceptance message. No deployment data is used.
type timelineDrill struct {
	schema, task, trap, fixture string
	want                        []coverageRow
}

var coveragePractice = []timelineDrill{
	{
		schema: "CREATE TABLE rates(shop,sku,ver,stamp,l,h,price,deleted)",
		task:   `As of stamp<=20, clip half-open price ranges to [0,90) with NULL h meaning forever. At every instant per shop and sku only the highest covering version counts. A deletion temporarily hides that sku. Split at every distinct clipped nonempty endpoint for each shop. Per nonempty segment with live prices return (shop,a,b,total,n,maximum price) where total and n are sum and number of live prices. Reject any segment containing a live negative price. Do not expand time.`,
		trap:   `A previous attempt put WHERE b IS NOT NULL beside the LEAD defining b. Another removed deletions and negative prices before ranking. Explain the two failures, including how to isolate each window result from any filter using it.`,
		fixture: `INSERT INTO rates VALUES
			(1,1,1,2,-1,NULL,10,0),(1,1,2,4,3,7,0,1),(1,1,3,5,5,6,40,0),
			(1,2,1,10,2,11,6,0),(1,2,2,20,7,9,-1,0),(1,2,3,21,0,21,900,0),
			(2,1,1,1,2,5,8,0),(2,2,1,1,2,5,2,0),(2,2,2,5,4,4,3,0)`,
		want: []coverageRow{{1, 0, 2, 10, 1, 10}, {1, 2, 3, 16, 2, 10}, {1, 3, 5, 6, 1, 6}, {1, 5, 6, 46, 2, 40},
			{1, 6, 7, 6, 1, 6}, {1, 9, 11, 16, 2, 10}, {1, 11, 90, 10, 1, 10}, {2, 2, 5, 10, 2, 8}},
	},
	{
		schema: "CREATE TABLE readings(host,a,b,total,n)",
		task:   `Disjoint half-open measurements per host. Only total>0 and n>=2 qualify. Group consecutive qualifying measurements if the gap is at most 2, chaining transitively. Return (host,first start,last end,highest total,earliest start attaining that high,total qualifying duration). Ignore nonqualifying measurements even in gaps.`,
		trap:   `A previous attempt nested LAG in SUM and used MAX inside grouped MIN. It also kept invalid segments for the gap computation. Explain the failures and how to stage the windows.`,
		fixture: `INSERT INTO readings VALUES
			(1,5,7,10,3),(1,0,3,10,4),(1,3,5,18,1),(1,7,9,7,2),(1,9,12,0,2),
			(1,12,13,9,2),(1,14,17,14,2),(2,1,3,2,3),(2,4,9,3,1),(3,2,3,-2,3)`,
		want: []coverageRow{{1, 0, 9, 10, 0, 7}, {1, 12, 17, 14, 14, 4}, {2, 1, 3, 2, 1, 2}},
	},
}

func (d timelineDrill) train(t *testing.T, ask func(string) string) string {
	t.Helper()
	ask("SQLite timeline reconciliation: " + d.schema + ". " + d.task + " First design the algorithm and two boundary tests. No SQL yet.")
	first := extractSelect(ask("Implement the algorithm in one SQLite SELECT using CTEs. Return only SQL."))
	grade := d.check(t, first)
	t.Logf("practice draft: %s", grade)
	ask("The practice verifier reports: " + grade + ". Review your draft. " + d.trap)
	final := extractSelect(ask("Produce the final reusable SQLite query as a compact reference, under 720 ASCII characters. Short aliases, one line per CTE, no comments, SQL only. Preserve every requirement."))
	// Whitespace is compacted before verification, never after it.
	final = strings.Join(strings.Fields(final), " ")
	if grade := d.check(t, final); grade != "pass" || len(final) > 810 {
		t.Fatalf("practice invalid: %s (%d bytes)", grade, len(final))
	}
	return final
}

func (d timelineDrill) check(t *testing.T, query string) string {
	t.Helper()
	if query == "" {
		return "missing query"
	}
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	for _, stmt := range []string{"PRAGMA trusted_schema=OFF", d.schema, d.fixture, "PRAGMA query_only=ON"} {
		if _, err := db.Exec(stmt); err != nil {
			t.Fatal(err)
		}
	}
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	want := make(map[coverageRow]bool)
	for _, row := range d.want {
		want[row] = true
	}
	return checkTimeline(t, ctx, db, query, want)
}
