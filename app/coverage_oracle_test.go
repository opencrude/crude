package app

import (
	"fmt"
	"strings"
	"testing"
)

// Validate the independent row oracle against an executable SQL solution. A subtly incorrect implementation must fail.
func TestCoverageOracle(t *testing.T) {
	for i := range 12 {
		metric := []string{"SUM(load*(hi-lo))", "SUM(count*(hi-lo))", "MIN(load)"}[i%3]
		query := fmt.Sprintf(`WITH clipped AS (
    SELECT *,max(begin_at,0) AS l,min(coalesce(finish_at,1000000000),1000000000) AS h FROM changes_%d WHERE published<=%d
  ), edges AS (
    SELECT owner,l AS t FROM clipped WHERE l<h UNION SELECT owner,h FROM clipped WHERE l<h
  ), segments AS (
    SELECT owner,t AS lo,lead(t) OVER(PARTITION BY owner ORDER BY t) AS hi FROM edges
  ), ranked AS (
    SELECT s.owner,lo,hi,units,removed,veto,row_number() over(partition by s.owner,lo,item order by revision desc) AS seq FROM segments s JOIN clipped c ON s.owner=c.owner AND c.l<=lo AND c.h>=hi
  ), totals AS (
    SELECT owner,lo,hi,sum(units) AS load,count(*) AS count FROM ranked WHERE seq=1 AND removed=0 GROUP BY owner,lo,hi HAVING max(veto)=0
  ), marked AS (
    SELECT *, (lo-coalesce(lag(hi) OVER(PARTITION BY owner ORDER BY lo),-1000000000) > %d) AS gap FROM totals WHERE %s
  ), islands AS (
    SELECT *,sum(gap) OVER(PARTITION BY owner ORDER BY lo) AS batch FROM marked
  ) , levels AS (
    SELECT *,max(load) OVER(PARTITION BY owner,batch) AS peak FROM islands
  ) SELECT owner,min(lo),max(hi),max(load),min(lo) FILTER (WHERE load=peak),%s FROM levels GROUP BY owner,batch`, i+1, 100+i, coverageGrace(i), strings.TrimSuffix(coverageCondition(i), " inclusive"), metric)
		if grade := scoreCoverage(t, i, query); grade != "pass" {
			t.Fatalf("valid query %d: %s", i, grade)
		}
		if grade := scoreCoverage(t, i, strings.Replace(query, "c.h>=hi", "c.h>hi", 1)); grade == "pass" {
			t.Fatalf("broken boundary accepted in case %d", i)
		}
	}
}
