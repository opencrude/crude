package session

import (
	"cmp"
	"context"
	"errors"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"golang.org/x/sync/errgroup"

	"crude/agent/memory"
	"crude/agent/prompt"
	"crude/agent/provider"
	"crude/agent/turnloop"
	"crude/types/setting"
	"crude/types/usertext"
)

// The model that picks memories is the Memory Agent's, unless Settings names
// a recall account or model. A decision model judges one memory per question;
// a chat model reads the whole list and answers with numbers.

// errNoRecallModel means that no Memory Agent is set up, so there is no recall.
var errNoRecallModel = errors.New("no model for memory recall")

const (
	// decisionQuestions is the most questions of one decision request.
	decisionQuestions = 64
	// decisionRequests run at once; a list of memories needs a few.
	decisionRequests = 4
	// shardRequests read parts of a large list at once.
	shardRequests = 6
)

// recallModel is the connection that picks memories.
func (s *Session) recallModel(settings setting.Memory) (*provider.Provider, CategoryConfig, error) {
	s.mu.Lock()
	cfg := s.cfg
	s.mu.Unlock()
	if cfg == nil {
		return nil, CategoryConfig{}, errNoRecallModel
	}
	category := cfg.MemoryCategory()
	if category.Enabled != nil && !*category.Enabled {
		return nil, category, errNoRecallModel
	}
	chosen := settings.RecallAccountID != "" || settings.RecallModel != ""
	if chosen {
		account, model := setting.InheritAgentModel(settings.RecallAccountID, settings.RecallModel, category.AccountID, category.Model)
		if model == "" {
			return nil, category, usertext.InputError("Choose a model for memory recall in Settings.")
		}
		if account != category.AccountID || model != category.Model {
			// Speed, limits and prices belong to the Memory Agent's model.
			category.ServiceTier, category.ModelContextWindow, category.ModelMaxOutput, category.ModelModalities = "", 0, 0, nil
			category.ModelInputPrice, category.ModelOutputPrice, category.ModelCachePrice = 0, 0, 0
		}
		category.AccountID, category.Model = account, model
	}
	p, err := cfg.providerForCategory(category)
	if err != nil {
		if !chosen {
			return nil, category, errNoRecallModel
		}
		return nil, category, err
	}
	return p, category, nil
}

// chooseMemories asks the recall model which entries of list the work needs
// and returns the answer that list.Chosen reads.
func (s *Session) chooseMemories(ctx context.Context, settings setting.Memory, list memory.Catalog, has func(memory.Record) bool, prior, task, doing string) (string, error) {
	s.mu.Lock()
	dir := s.workDir
	s.mu.Unlock()
	work := prompt.MemoryWork{Earlier: prior, Request: task, Actions: doing}
	if dir != "" {
		work.Project = filepath.Base(dir)
	}
	connection, category, err := s.recallModel(settings)
	if err != nil {
		return "", err
	}
	kind, err := connection.ResolveModelType(ctx, settings.RecallModelType)
	if err != nil {
		return "", err
	}
	if kind == setting.ModelTypeDecision {
		return decideMemories(ctx, connection, list, list.Numbers(has), prompt.MemoryDecisionState(work))
	}
	connection.SetThinkingEffort(memoryRecallEffort)
	ask := func(ctx context.Context, system, list, user string) (string, error) {
		return turnloop.CompleteOptionalText(ctx, connection, category.Model, system, list, user, category.ModelMaxOutput)
	}
	numbers := list.Numbers(has)
	shards := list.Shards()
	if len(shards) == 1 {
		return ask(ctx, prompt.MemoryChoiceSystem(), prompt.MemoryChoiceList(shards[0]), prompt.MemoryChoiceUser(numbers, work))
	}
	// A large store is read in parts at once, then the likely memories are
	// judged together with their text.
	answers, failed := make([]string, len(shards)), make([]error, len(shards))
	var group errgroup.Group
	group.SetLimit(shardRequests)
	for i, shard := range shards {
		group.Go(func() error {
			answers[i], failed[i] = ask(ctx, prompt.MemoryShardSystem(), prompt.MemoryChoiceList(shard), prompt.MemoryChoiceUser(numbers, work))
			return nil // one part that fails does not lose the others
		})
	}
	_ = group.Wait()
	var records []memory.Record
	var sessions []memory.SessionSummary
	var unread error
	read := 0
	for i, answer := range answers {
		chosen, earlier, err := list.Candidates(answer)
		if failed[i] != nil {
			err = failed[i]
		}
		if err != nil {
			unread = err
			continue
		}
		read++
		records, sessions = append(records, chosen...), append(sessions, earlier...)
	}
	if read == 0 {
		return "", unread
	}
	if read < len(shards) {
		s.logger.Warn("MEMORY", "recall_partial", "read", read, "parts", len(shards), "error", provider.ErrorSummary(unread))
	}
	if len(records)+len(sessions) == 0 {
		return "[]", nil
	}
	return ask(ctx, prompt.MemoryRerankSystem(), "", prompt.MemoryRerankUser(list.Details(records, sessions), list.Given(has), work))
}

// decideMemories asks a decision model about each entry that the agent does
// not have, and answers with the likely ones, the likeliest first.
func decideMemories(ctx context.Context, p *provider.Provider, list memory.Catalog, has []string, state string) (string, error) {
	type candidate struct {
		name, question string
		probability    float64
	}
	var candidates []candidate
	memories, sessions := list.Lines()
	for i, line := range memories {
		if name := strconv.Itoa(i); !slices.Contains(has, name) {
			candidates = append(candidates, candidate{name: name, question: prompt.MemoryDecisionQuestion(line)})
		}
	}
	for i, line := range sessions {
		candidates = append(candidates, candidate{name: `"S` + strconv.Itoa(i) + `"`, question: prompt.SessionDecisionQuestion(line)})
	}
	group, ctx := errgroup.WithContext(ctx)
	group.SetLimit(decisionRequests)
	for batch := range slices.Chunk(candidates, decisionQuestions) {
		group.Go(func() error {
			questions := make(map[string]provider.DecisionQuestion, len(batch))
			for i, c := range batch {
				questions["m"+strconv.Itoa(i)] = provider.DecisionQuestion{Type: "noul", Instructions: c.question}
			}
			answers, err := p.Decide(ctx, state, questions)
			if err != nil {
				return err
			}
			for i := range batch {
				if answer := answers["m"+strconv.Itoa(i)]; !answer.Refused {
					batch[i].probability = answer.Noul
				}
			}
			return nil
		})
	}
	if err := group.Wait(); err != nil {
		return "", err
	}
	candidates = slices.DeleteFunc(candidates, func(c candidate) bool { return c.probability <= 0.5 })
	slices.SortStableFunc(candidates, func(a, b candidate) int { return cmp.Compare(b.probability, a.probability) })
	names := make([]string, len(candidates))
	for i, c := range candidates {
		names[i] = c.name
	}
	return "[" + strings.Join(names, ",") + "]", nil
}
