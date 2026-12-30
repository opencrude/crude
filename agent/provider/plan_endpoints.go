package provider

import (
	_ "embed"
	"encoding/json"
	"net/url"
	"strings"
	"time"

	"crude/types/accounting"
)

// A wire format alone (e.g. OpenAI chat) says nothing about billing. Match
// the saved API base exactly, never a preset ID, suffix or borrowed host.
//
//go:embed plan_endpoints.json
var planEndpointData []byte

type planService struct {
	Service        string         `json:"service"`
	Bases          []string       `json:"bases"`
	Resources      []planResource `json:"resources"`
	MinimumSeconds int            `json:"minimum_seconds"`
}

type planResource struct {
	Path  string `json:"path"`
	Shape string `json:"shape"`
	Unit  string `json:"unit"`
}

var planServices = loadPlanServices()

func loadPlanServices() map[string]planService {
	var services []planService
	if err := json.Unmarshal(planEndpointData, &services); err != nil {
		panic(err)
	}
	out := make(map[string]planService)
	for _, s := range services {
		for _, base := range s.Bases {
			if _, duplicate := out[base]; duplicate || !strings.HasPrefix(base, "https://") || len(s.Resources) == 0 || len(s.Resources) > 2 {
				panic("invalid usage catalog")
			}
			out[base] = s
		}
	}
	return out
}

func serviceForPlan(base, auth string) (planService, bool) {
	if auth != AuthProtocol && auth != AuthBearer {
		return planService{}, false
	}
	s, ok := planServices[strings.TrimRight(base, "/")]
	return s, ok
}

// PlanServiceName identifies a known service even for a custom connection.
func PlanServiceName(c Template) string {
	if s, ok := serviceForPlan(c.ProviderURL, c.AuthType); ok {
		return s.Service
	}
	return c.Name
}

func (r planResource) PlanUsageURL(base *url.URL, _ string) *url.URL {
	path, query, _ := strings.Cut(r.Path, "?")
	return &url.URL{Scheme: base.Scheme, Host: base.Host, Path: path, RawQuery: query}
}

func (r planResource) DecodePlanUsage(body []byte, now time.Time) (accounting.PlanUsage, error) {
	var u accounting.PlanUsage
	var err error
	switch r.Shape {
	case "key":
		err = decodeKeyUsage(&u, body, r.Unit)
	case "credits":
		err = decodeCredits(&u, body, r.Unit)
	case "currencies":
		err = decodeBalances(&u, body)
	case "available":
		err = decodeAvailable(&u, body, r.Unit)
	case "allowance":
		err = decodeAllowance(&u, body, r.Unit)
	case "totals":
		err = decodeTotals(&u, body, r.Unit)
	case "percent":
		err = decodePlanPercent(&u, body)
	default:
		err = errPlanUnsupported
	}
	if err != nil {
		return accounting.PlanUsage{}, err
	}
	if len(u.Meters) == 0 && len(u.Windows) == 0 {
		return accounting.PlanUsage{}, errPlanRead
	}
	u.ReadAt = now
	return u, nil
}
