package session

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"crude/agent/sessiondb"
)

// openQuestionsKey persists the questions that wait for the person. A question
// belongs to the session, not to the turn that asked it, so it is still there
// after a restart. A fork does not take it.
const openQuestionsKey = "open_questions"

// openQuestionLimit bounds the questions of one session that wait at a time.
const openQuestionLimit = 8

// questionReference marks steering that answers an open question.
const questionReference = "question"

// OpenQuestion is one call of the question tool that the person did not answer
// yet. The agent that asked goes on with other work.
type OpenQuestion struct {
	ID        string    `json:"id"`
	Questions string    `json:"questions"` // the normalized request
	AskedAt   time.Time `json:"asked_at"`
}

// OpenQuestions returns the questions of the session that wait for an answer,
// the oldest first.
func (s *Session) OpenQuestions() []OpenQuestion {
	if s == nil {
		return nil
	}
	s.questionMu.Lock()
	defer s.questionMu.Unlock()
	return slices.Clone(s.questions)
}

// openQuestion lets a main agent ask and go on. A subagent has no later turn in
// which an answer could reach it, so it waits for the answer.
func (s *Session) openQuestion(id, questions string) error {
	s.questionMu.Lock()
	if len(s.questions) >= openQuestionLimit {
		s.questionMu.Unlock()
		return fmt.Errorf("%d questions already wait for the user", openQuestionLimit)
	}
	if slices.ContainsFunc(s.questions, func(q OpenQuestion) bool { return q.ID == id }) {
		s.questionMu.Unlock()
		return errors.New("this question is open already")
	}
	s.questions = append(s.questions, OpenQuestion{ID: id, Questions: questions, AskedAt: time.Now()})
	err := s.saveQuestionsLocked()
	if err != nil {
		s.questions = s.questions[:len(s.questions)-1]
	}
	s.questionMu.Unlock()
	if err != nil {
		return fmt.Errorf("the question could not be saved: %w", err)
	}
	s.publishQuestions("")
	return nil
}

// CloseQuestion removes an answered or withdrawn question and reports whether it
// was open. It saves in the background, for the workspace owner calls it.
func (s *Session) CloseQuestion(id string) bool {
	if s == nil {
		return false
	}
	s.questionMu.Lock()
	at := slices.IndexFunc(s.questions, func(q OpenQuestion) bool { return q.ID == id })
	if at < 0 || s.closing.Load() != 0 {
		s.questionMu.Unlock()
		return false
	}
	s.questions = slices.Delete(slices.Clone(s.questions), at, at+1)
	s.questionWg.Add(1)
	s.questionMu.Unlock()
	go func() {
		defer s.questionWg.Done()
		s.questionMu.Lock()
		defer s.questionMu.Unlock()
		if err := s.saveQuestionsLocked(); err != nil && s.logger != nil {
			s.logger.Warn("SESSION", "save_questions_failed", "error", err.Error())
		}
	}()
	s.publishQuestions(id)
	return true
}

func (s *Session) saveQuestionsLocked() error {
	if s.db == nil {
		return nil
	}
	if len(s.questions) == 0 {
		return sessiondb.DeleteRuntimeState(context.Background(), s.db, openQuestionsKey)
	}
	raw, err := json.Marshal(s.questions)
	if err != nil {
		return err
	}
	return sessiondb.SaveRuntimeState(context.Background(), s.db, openQuestionsKey, raw)
}

func (s *Session) loadQuestions() error {
	raw, err := sessiondb.LoadRuntimeState(context.Background(), s.db, openQuestionsKey)
	if err != nil || len(raw) == 0 {
		return err
	}
	var questions []OpenQuestion
	if err := json.Unmarshal(raw, &questions); err != nil {
		return fmt.Errorf("restore open questions: %w", err)
	}
	s.questionMu.Lock()
	s.questions = questions
	s.questionMu.Unlock()
	return nil
}

// publishQuestions tells every shell that the open questions changed. closed is
// the one that is no longer open.
func (s *Session) publishQuestions(closed string) {
	if o := s.liveOrchestrator(); o != nil && o.sender != nil {
		o.sender.SendAgentEventWithID("session_questions", map[string]string{"closed": closed}, o.ID)
	}
}
