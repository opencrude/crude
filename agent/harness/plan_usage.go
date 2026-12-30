package harness

import (
	"context"
	"errors"
	"math"
	"regexp"
	"strconv"
	"strings"
	"time"
	"weak"

	acp "github.com/coder/acp-go-sdk"

	"crude/agent/provider"
	"crude/types/accounting"
)

// A usage read cannot start a process, wake an agent or acquire a different
// account. A program's quota covers the connection; token and cost figures
// describe only the attached session, never its account balance.
func (r *Runner) programPlan(p *process, route *sessionRoute) provider.ProgramPlan {
	program, opened := weak.Make(p), weak.Make(route)
	source := provider.ProgramPlan{Session: func() accounting.PlanUsage {
		if s := opened.Value(); s != nil {
			s.mu.Lock()
			defer s.mu.Unlock()
			return s.reported.snapshot()
		}
		return accounting.PlanUsage{}
	}}
	if p.init.AgentCapabilities.Quota == nil {
		return source
	}
	source.TakeUpdate = func() *accounting.PlanUsage {
		if proc := program.Value(); proc != nil {
			return proc.client.quotaUpdate.Swap(nil)
		}
		return nil
	}
	source.Quota = func(ctx context.Context) (accounting.PlanUsage, error) {
		proc := program.Value()
		r.Pool.mu.Lock()
		if proc == nil || r.Pool.shut || r.Pool.procs[proc.key] != proc || !proc.alive() {
			r.Pool.mu.Unlock()
			return accounting.PlanUsage{}, errors.New("agent disconnected")
		}
		proc.acquire()
		r.Pool.mu.Unlock()
		defer proc.release()
		resp, err := proc.conn.UnstableQuotaStatus(ctx, acp.UnstableQuotaStatusRequest{})
		if err != nil {
			return accounting.PlanUsage{}, err
		}
		return programQuota(resp.Pools), nil
	}
	return source
}

// UnstableQuotaStatusUpdate handles a full replacement, not a delta. Never
// wait on the provider's read gate from an ACP notification callback.
func (c *clientHandler) UnstableQuotaStatusUpdate(_ context.Context, n acp.UnstableQuotaStatusUpdateNotification) error {
	u := programQuota(n.Pools)
	c.quotaUpdate.Store(&u)
	return nil
}

var planUnit = regexp.MustCompile(`^([A-Z]{3}|[a-z]{1,24})$`)
var quotaLabel = regexp.MustCompile(`^[\pL\pN .()%+_-]{1,48}$`)
var quotaPeriod = regexp.MustCompile(`^P[0-9YMWDTHS.]{1,20}$`)

func reportedAmount(v *float64) string {
	if v == nil || math.IsNaN(*v) || math.IsInf(*v, 0) {
		return ""
	}
	return strconv.FormatFloat(*v, 'g', -1, 64)
}

func programQuota(pools []acp.UnstableQuotaPool) accounting.PlanUsage {
	u := accounting.PlanUsage{ReadAt: time.Now()}
	for _, pool := range pools {
		if len(u.Meters) >= 64 {
			u.Notice = "The program reported more than 64 limits; check its usage page for the rest."
			return u
		}
		name := "Allowance"
		if pool.Label != nil && quotaLabel.MatchString(*pool.Label) {
			name = *pool.Label
		}
		state := ""
		if pool.State != nil {
			switch *pool.State {
			case acp.UnstableQuotaPoolStateAvailable, acp.UnstableQuotaPoolStateExhausted:
				state = string(*pool.State)
			default:
				state = "unavailable"
			}
		}
		if len(pool.Meters) == 0 && state != "" {
			u.Meters = append(u.Meters, accounting.PlanMeter{Name: name, State: state})
		}
		for _, m := range pool.Meters {
			if len(u.Meters) >= 64 {
				u.Notice = "The program reported more than 64 limits; check its usage page for the rest."
				return u
			}
			v := accounting.PlanMeter{Name: name, Used: reportedAmount(m.Used), Limit: reportedAmount(m.Limit), Remaining: reportedAmount(m.Remaining), State: state}
			if m.Status != nil && (state == "" || state == "available") {
				switch *m.Status {
				case acp.UnstableQuotaMeterStatusWarning, acp.UnstableQuotaMeterStatusExceeded:
					v.State = string(*m.Status)
				}
			}
			if m.Label != nil && quotaLabel.MatchString(*m.Label) {
				if name == "Allowance" {
					v.Name = *m.Label
				} else {
					v.Name += " · " + *m.Label
				}
			}
			if m.UsedPercent != nil && *m.UsedPercent >= 0 && reportedAmount(m.UsedPercent) != "" {
				v.UsedPercent = new(*m.UsedPercent)
			}
			if m.Unit != nil && planUnit.MatchString(*m.Unit) {
				v.Unit = *m.Unit
			}
			if m.Window != nil && quotaPeriod.MatchString(*m.Window) {
				v.Period = *m.Window
			}
			if m.ResetsAt != nil {
				v.ResetsAt, _ = time.Parse(time.RFC3339, *m.ResetsAt)
			}
			if v.Used != "" || v.Limit != "" || v.Remaining != "" || v.UsedPercent != nil || v.State != "" || !v.ResetsAt.IsZero() {
				u.Meters = append(u.Meters, v)
			}
		}
	}
	return u
}

type sessionUsage struct {
	at                            time.Time
	context, cost, total, request accounting.PlanMeter
}

func (r *sessionRoute) observeUsage(update acp.SessionUpdate) {
	if update.UsageUpdate == nil && update.TokenUsage == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	v := &r.reported
	v.at = time.Now()
	if u := update.UsageUpdate; u != nil {
		v.context = accounting.PlanMeter{Name: "Session context", Unit: "tokens", Used: strconv.FormatUint(u.Used, 10), Limit: strconv.FormatUint(u.Size, 10)}
		if u.Cost != nil {
			v.cost = accounting.PlanMeter{}
			if unit := strings.TrimSpace(u.Cost.Currency); planUnit.MatchString(unit) && reportedAmount(&u.Cost.Amount) != "" {
				v.cost = accounting.PlanMeter{Name: "Session cost", Unit: unit, Used: reportedAmount(&u.Cost.Amount)}
			}
		}
		if c, ok := u.CumulativeUsage.Value(); ok {
			v.total = accounting.PlanMeter{Name: "Session total", Unit: "tokens", Used: strconv.FormatUint(c.TotalTokens, 10)}
		} else if u.CumulativeUsage.IsNull() {
			v.total = accounting.PlanMeter{}
		}
	}
	if m := update.TokenUsage; m != nil {
		v.request = accounting.PlanMeter{Name: "Last request", Unit: "tokens", Used: strconv.FormatUint(m.Usage.TotalTokens, 10)}
	}
}

func (s sessionUsage) snapshot() accounting.PlanUsage {
	u := accounting.PlanUsage{ReadAt: s.at}
	for _, m := range []accounting.PlanMeter{s.context, s.cost, s.total, s.request} {
		if m.Name != "" {
			u.Meters = append(u.Meters, m)
		}
	}
	return u
}
