package provider

import (
	"context"
	"time"

	"crude/internal/network"
	"crude/types/accounting"
)

// ProgramPlan connects the saved slot to the current program. Only Quota
// performs I/O. Session and TakeUpdate read reported facts without starting a
// program, opening a session or running an agent prompt.
type ProgramPlan struct {
	Quota      func(context.Context) (accounting.PlanUsage, error)
	TakeUpdate func() *accounting.PlanUsage
	Session    func() accounting.PlanUsage
	proxy      network.Proxy
}

// BindProgramPlan makes the most recently attached session of this account
// the source for session-only figures. Replacing the account retires the slot.
func (p *Provider) BindProgramPlan(source ProgramPlan) {
	b := p.boundAccount()
	if b == nil || !p.IsExternalAgent() || b.check() != nil {
		return
	}
	source.proxy = p.Route().Proxy()
	b.slot.plan.program.Store(&source)
}

func (p *Provider) readProgramUsage(ctx context.Context, s *planReads, fresh time.Duration) (accounting.PlanUsage, error) {
	const missing = PlanUsageError("This program does not report usage. See the page of the account.")
	source := s.program.Load()
	if source == nil || source.proxy != p.Route().Proxy() {
		return accounting.PlanUsage{}, missing
	}
	// A notification is a complete replacement, including an empty list. Never
	// hold up the notification handler behind an in-flight quota/status RPC.
	take := func() {
		if source.TakeUpdate != nil {
			if u := source.TakeUpdate(); u != nil {
				s.usage = *u
				s.problem = nil
				s.recheck = time.Time{}
			}
		}
	}
	take()
	now := time.Now()
	if change := s.usage.NextChange(); !change.IsZero() && !now.Before(change) {
		fresh = accounting.PlanReadFloor
	}
	if source.Quota != nil && !now.Before(s.recheck) && now.Sub(s.usage.ReadAt) >= fresh {
		u, err := source.Quota(ctx)
		if ctx.Err() != nil {
			return accounting.PlanUsage{}, ctx.Err()
		}
		if s.program.Load() != source || p.boundAccount().check() != nil || source.proxy != p.Route().Proxy() {
			return accounting.PlanUsage{}, missing
		}
		if err != nil {
			s.problem = missing
			s.recheck = time.Now().Add(accounting.PlanFreshFor)
		} else {
			s.usage = u
			s.problem = nil
		}
		take()
	}
	u := clonePlanUsage(s.usage)
	if s.problem != nil || source.Quota == nil {
		u = accounting.PlanUsage{}
	}
	if source.Session != nil {
		session := source.Session()
		if len(session.Meters) > 0 {
			if len(u.Meters) == 0 {
				u.ReadAt = session.ReadAt
				u.Notice = "The program reports session usage only; check its account page for the balance."
			}
			u.Meters = append(u.Meters, session.Meters...)
		}
	}
	if len(u.Meters) == 0 {
		return accounting.PlanUsage{}, missing
	}
	return u, nil
}
