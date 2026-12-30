package workspace

import (
	"math"
	"sort"
	"strings"
	"time"

	"crude/agent/sessiondb"
	"crude/types/accounting"
	"crude/types/statuscenter"
)

type usageCacheKey struct {
	agentID string
	scope   statuscenter.UsageScope
}

// usageLedger keeps the requests of a session and their totals. A report
// changes only the totals of its own agent, so its cost does not grow with the
// number of earlier requests: it runs on the workspace actor.
type usageLedger struct {
	records   map[string]sessiondb.UsageRecord // by request ID
	agents    map[string]*agentUsage
	summaries map[usageCacheKey]statuscenter.UsageSummary
}

type usageModel struct{ model, provider, account string }

// agentUsage is what one agent used. A model has the same totals for its part.
type agentUsage struct {
	parent string
	all    usageTotals
	models map[usageModel]*usageTotals

	context sessiondb.UsageRecord // the newest request that measured the context
	normal  sessiondb.UsageRecord // the newest request of the conversation itself
}

// put adds a request, or replaces an earlier report of the same request.
func (l *usageLedger) put(record sessiondb.UsageRecord) {
	if l.records == nil {
		l.records = make(map[string]sessiondb.UsageRecord)
		l.agents = make(map[string]*agentUsage)
	}
	old, revised := l.records[record.RequestID]
	l.records[record.RequestID] = record
	clear(l.summaries)
	if revised {
		l.agents[old.AgentID].count(old, -1)
	}
	owner := l.agents[record.AgentID]
	if owner == nil {
		owner = &agentUsage{models: make(map[usageModel]*usageTotals)}
		l.agents[record.AgentID] = owner
	}
	owner.parent = record.ParentAgentID
	owner.count(record, 1)
	if revised {
		l.agents[old.AgentID].forget(old, l.records)
	}
	owner.offer(record)
}

func (a *agentUsage) count(record sessiondb.UsageRecord, n int) {
	a.all.count(record, n)
	key := usageModel{record.ModelID, record.ProviderID, record.AccountID}
	model := a.models[key]
	if model == nil {
		model = new(usageTotals)
		a.models[key] = model
	}
	if model.count(record, n); model.requests == 0 {
		delete(a.models, key)
	}
}

// measuresContext says whether a request shows how full the context of its
// agent is. A summary and a review read other text.
func measuresContext(record sessiondb.UsageRecord) bool {
	return record.RequestKind != "compaction" && record.RequestKind != "permission_review" && record.ContextUsed > 0
}

func normalRequest(record sessiondb.UsageRecord) bool {
	return record.RequestKind == "normal" || record.RequestKind == ""
}

// offer makes a request the newest one when it is. The order is that of the
// first reports, not of a later billing revision.
func (a *agentUsage) offer(record sessiondb.UsageRecord) {
	newer := func(than sessiondb.UsageRecord) bool {
		return than.RequestID == "" || record.CreatedAt > than.CreatedAt || record.CreatedAt == than.CreatedAt && record.RequestID >= than.RequestID
	}
	if measuresContext(record) && newer(a.context) {
		a.context = record
	}
	if normalRequest(record) && newer(a.normal) {
		a.normal = record
	}
}

// forget looks for the newest requests again after one of them was revised.
func (a *agentUsage) forget(old sessiondb.UsageRecord, records map[string]sessiondb.UsageRecord) {
	if old.RequestID != a.context.RequestID && old.RequestID != a.normal.RequestID {
		return
	}
	revised := records[old.RequestID]
	if revised.AgentID == old.AgentID && revised.CreatedAt >= old.CreatedAt && normalRequest(revised) == normalRequest(old) && measuresContext(revised) == measuresContext(old) {
		return // it stays the newest one, and offer brings its new values
	}
	a.context, a.normal = sessiondb.UsageRecord{}, sessiondb.UsageRecord{}
	for _, record := range records {
		if record.AgentID == old.AgentID {
			a.offer(record)
		}
	}
}

// moneyUnits is how many units of usageTotals.cost one dollar has. Whole units
// add up to the same total in any order, live and after a restart.
const moneyUnits = 1e12

// usageTotals adds up requests. Each doubt is a number of requests, so a
// revision can also take one away.
type usageTotals struct {
	requests, turns, agentTurns                     int
	input, cacheRead, cacheWrite, output, reasoning int64
	cost                                            int64
	unknownOutcome, unknownCost                     int
	unknownRead, unknownWrite, unknownReasoning     int
	estimated, partial, upperBound, estimatedCost   int
	sources                                         map[string]int
	generations                                     map[uint64]int
}

func tally[K comparable](counts *map[K]int, key K, n int) {
	if *counts == nil {
		*counts = make(map[K]int)
	}
	if (*counts)[key] += n; (*counts)[key] == 0 {
		delete(*counts, key)
	}
}

func (t *usageTotals) count(record sessiondb.UsageRecord, n int) {
	when := func(on bool, count *int) {
		if on {
			*count += n
		}
	}
	sum := func(on bool, total *int64, value int) {
		if on {
			*total += int64(n) * int64(value)
		}
	}
	t.requests += n
	when(record.Outcome == accounting.Succeeded, &t.turns)
	when(!record.Outcome.Known(), &t.unknownOutcome)
	if record.TurnGeneration != 0 && normalRequest(record) && record.AgentID != "" && !strings.HasPrefix(record.AgentID, "aux:") {
		tally(&t.generations, record.TurnGeneration, n)
		t.agentTurns = len(t.generations)
	}
	readKnown := cacheReadKnown(record)
	sum(true, &t.input, record.PromptTokens)
	sum(readKnown, &t.cacheRead, record.CachedTokens)
	sum(record.CacheWriteKnown, &t.cacheWrite, record.CacheWriteTokens)
	sum(true, &t.output, record.CompletionTokens)
	sum(true, &t.reasoning, record.ReasoningTokens)
	when(!readKnown, &t.unknownRead)
	when(!record.CacheWriteKnown, &t.unknownWrite)
	when(!record.ReasoningKnown, &t.unknownReasoning)
	if record.CostKnown {
		t.cost += int64(n) * int64(math.Round(record.CostUSD*moneyUnits))
	}
	when(!record.CostKnown, &t.unknownCost)
	when(record.Estimated, &t.estimated)
	when(record.Partial, &t.partial)
	when(record.CostUpperBound, &t.upperBound)
	// Catalog rates and cache writes priced without a write rate are
	// estimates, not invoices.
	when(strings.Contains(record.CostSource, "catalog") || strings.Contains(record.CostSource, "priced as input"), &t.estimatedCost)
	if record.CostSource != "" {
		tally(&t.sources, record.CostSource, n)
	}
}

// add takes in the totals of another agent. Agents never share a turn.
func (t *usageTotals) add(other *usageTotals) {
	t.requests += other.requests
	t.turns += other.turns
	t.agentTurns += other.agentTurns
	t.input += other.input
	t.cacheRead += other.cacheRead
	t.cacheWrite += other.cacheWrite
	t.output += other.output
	t.reasoning += other.reasoning
	t.cost += other.cost
	t.unknownOutcome += other.unknownOutcome
	t.unknownCost += other.unknownCost
	t.unknownRead += other.unknownRead
	t.unknownWrite += other.unknownWrite
	t.unknownReasoning += other.unknownReasoning
	t.estimated += other.estimated
	t.partial += other.partial
	t.upperBound += other.upperBound
	t.estimatedCost += other.estimatedCost
	for source, n := range other.sources {
		tally(&t.sources, source, n)
	}
}

func (t *usageTotals) costValue() statuscenter.CostValue {
	cost := statuscenter.CostValue{USD: float64(t.cost) / moneyUnits, Known: t.unknownCost == 0, Confidence: usageConfidence(t.estimated > 0, t.partial > 0)}
	for source := range t.sources {
		if cost.Source = source; len(t.sources) > 1 {
			cost.Source = "mixed"
		}
		break
	}
	if t.estimatedCost > 0 && cost.Confidence == statuscenter.ConfidenceMeasured {
		cost.Confidence = statuscenter.ConfidenceEstimated
	}
	if !cost.Known {
		cost.Confidence = statuscenter.ConfidencePartial
	} else if t.upperBound > 0 {
		cost.Confidence = statuscenter.ConfidenceUpperBound
	}
	return cost
}

func (t *usageTotals) summary(scope statuscenter.UsageScope) statuscenter.UsageSummary {
	confidence, used := usageConfidence(t.estimated > 0, t.partial > 0), t.requests > 0
	summary := statuscenter.UsageSummary{
		Scope: scope, Requests: t.requests, Turns: t.turns, TurnsKnown: t.unknownOutcome == 0, AgentTurns: t.agentTurns,
		InputTotal: usageValue(t.input, used, confidence),
		Output:     usageValue(t.output, used, confidence),
		CacheRead:  usageValue(t.cacheRead, used && t.unknownRead == 0, confidence),
		CacheWrite: usageValue(t.cacheWrite, used && t.unknownWrite == 0, confidence),
		Reasoning:  usageValue(t.reasoning, used && t.unknownReasoning == 0, confidence),
		Cost:       t.costValue(),
	}
	if summary.CacheRead.Known {
		summary.UncachedInput = usageValue(t.input-t.cacheRead, true, confidence)
	}
	return summary
}

// inScope says whether the requests of owner belong to a scope of agentID.
func (l *usageLedger) inScope(owner, agentID string, scope statuscenter.UsageScope) bool {
	switch scope {
	case statuscenter.UsageSession:
		return true
	case statuscenter.UsageAuxiliary:
		return owner == "" || strings.HasPrefix(owner, "aux:")
	case statuscenter.UsageSubtree:
		seen := make(map[string]bool)
		for id := owner; id != "" && !seen[id]; {
			if id == agentID {
				return true
			}
			seen[id] = true
			parent := l.agents[id]
			if parent == nil {
				return false
			}
			id = parent.parent
		}
		return false
	}
	return owner == agentID
}

func (l *usageLedger) summary(agentID string, scope statuscenter.UsageScope) statuscenter.UsageSummary {
	key := usageCacheKey{agentID: agentID, scope: scope}
	if kept, ok := l.summaries[key]; ok {
		return kept
	}
	var total usageTotals
	models := make(map[usageModel]*usageTotals)
	for owner, usage := range l.agents {
		if !l.inScope(owner, agentID, scope) {
			continue
		}
		total.add(&usage.all)
		for key, part := range usage.models {
			if models[key] == nil {
				models[key] = new(usageTotals)
			}
			models[key].add(part)
		}
	}
	summary := total.summary(scope)
	for key, model := range models {
		summary.Models = append(summary.Models, statuscenter.ModelUsage{ModelID: key.model, ProviderID: key.provider, AccountID: key.account, Turns: model.turns, TurnsKnown: model.unknownOutcome == 0, AgentTurns: model.agentTurns, Requests: model.requests, Cost: model.costValue()})
	}
	sort.Slice(summary.Models, func(i, j int) bool {
		a, b := summary.Models[i], summary.Models[j]
		if a.ProviderID != b.ProviderID {
			return a.ProviderID < b.ProviderID
		}
		if a.ModelID != b.ModelID {
			return a.ModelID < b.ModelID
		}
		return a.AccountID < b.AccountID
	})
	// The context and the last request are those of the agent itself, also in a
	// total over several agents.
	if self := l.agents[agentID]; self != nil && l.inScope(agentID, agentID, scope) {
		self.describe(&summary)
	}
	if l.summaries == nil {
		l.summaries = make(map[usageCacheKey]statuscenter.UsageSummary)
	}
	l.summaries[key] = summary
	return summary
}

func (a *agentUsage) describe(summary *statuscenter.UsageSummary) {
	if last := a.context; last.RequestID != "" {
		summary.ContextUsed = knownUsage(int64(last.ContextUsed), true, last.Estimated)
		summary.ContextLimit = knownUsage(int64(last.ContextWindow), last.ContextWindow > 0, false)
		summary.ModelID, summary.ProviderID, summary.AccountID = last.ModelID, last.ProviderID, last.AccountID
		summary.MeasuredAt = time.Unix(0, last.CreatedAt)
		summary.ReasoningInOut = last.ReasoningInOutput
	}
	if last := a.normal; last.RequestID != "" {
		confidence := usageConfidence(last.Estimated, last.Partial)
		summary.LatestCache = statuscenter.RequestCacheUsage{
			Present:    true,
			InputTotal: usageValue(int64(last.PromptTokens), true, confidence),
			Read:       usageValue(int64(last.CachedTokens), cacheReadKnown(last), confidence),
		}
	}
}
