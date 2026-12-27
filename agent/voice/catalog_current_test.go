package voice

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"
)

// Automatic promises the best current model of each voice job, and models
// change every few weeks. These tests compare services.json with what the
// providers publish and fail when a new model waits for a decision, a listed
// model ends, or nobody looked for too long. docs/reference/voice.md lists the
// steps. They skip with -short or without a network, because they test the
// catalog and not the network.

// checkedWithin is how long an offer stands without a new look. It covers the
// providers that publish no list to compare with.
const checkedWithin = 120 * 24 * time.Hour

// newerGrace gives a new model time to settle before it must be judged.
const newerGrace = 21 * 24 * time.Hour

// notOffered are current voice models that Crude does not offer, and why.
var notOffered = map[string]string{
	"gpt-live-1":             "retires, replaced by gpt-live-1.2",
	"gpt-live-1.1":           "replaced by gpt-live-1.2",
	"gpt-live-1.2":           "the Live API needs an API key to test; ChatGPT sign-in uses it already",
	"gpt-live-transcribe":    "works only inside a Realtime session; gpt-transcribe is the accurate one",
	"gpt-realtime-whisper":   "works only inside a Realtime session",
	"gpt-realtime-translate": "translates, and Crude has no such job",
	"gpt-audio-1.5":          "a chat model; the realtime models speak and listen better",
}

func published(t *testing.T, url string) string {
	t.Helper()
	if testing.Short() {
		t.Skip("-short: compares with the providers")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		t.Fatal(err)
	}
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Skipf("%s is not reachable: %v", url, err)
	}
	defer response.Body.Close()
	body, err := io.ReadAll(io.LimitReader(response.Body, 32<<20))
	if err != nil || response.StatusCode != http.StatusOK {
		t.Skipf("%s is not reachable: %s, %v", url, response.Status, err)
	}
	return string(body)
}

func offerOf(t *testing.T, id string) Offer {
	t.Helper()
	i := slices.IndexFunc(catalog, func(o Offer) bool { return o.ID == id })
	if i < 0 {
		t.Fatalf("the catalog has no %s", id)
	}
	return catalog[i]
}

func offeredModels(o Offer) map[string]Model {
	out := map[string]Model{}
	for _, kind := range Kinds {
		if s := o.Service(kind); s != nil {
			for _, m := range s.Models {
				out[m.ID] = m
			}
		}
	}
	return out
}

func TestVoiceCatalogWasCheckedLately(t *testing.T) {
	for _, offer := range catalog {
		if day, err := time.Parse(time.DateOnly, offer.Checked); err != nil || time.Since(day) > checkedWithin {
			t.Errorf("%s: last checked %s. Compare its models and voices with the provider's documentation, then set \"checked\"", offer.ID, offer.Checked)
		}
	}
}

func TestOpenAIVoiceModelsAreCurrent(t *testing.T) {
	offered := offeredModels(offerOf(t, "openai"))
	list := published(t, "https://developers.openai.com/api/docs/models/all.md")
	ending := map[string]string{}
	name := regexp.MustCompile("`([a-z0-9.-]+)`")
	for line := range strings.Lines(published(t, "https://developers.openai.com/api/docs/deprecations.md")) {
		cells := strings.Split(line, "|")
		if len(cells) < 4 {
			continue
		}
		day, err := time.Parse("Jan 2, 2006", strings.Trim(cells[1], " *"))
		if err != nil {
			continue
		}
		for _, found := range name.FindAllStringSubmatch(cells[2], -1) {
			ending[found[1]] = day.Format(time.DateOnly)
		}
	}
	models := regexp.MustCompile(`/models/((?:gpt-(?:live|realtime|audio)|gpt-[a-z0-9.-]*(?:transcribe|tts))[a-z0-9.-]*?)(?:\.md)?[)\s"]`).FindAllStringSubmatch(list, -1)
	if len(models) == 0 || len(ending) == 0 {
		t.Skip("the OpenAI pages changed their form. Update this test")
	}
	for _, found := range models {
		id := found[1]
		if _, ok := offered[id]; !ok && notOffered[id] == "" && ending[id] == "" {
			t.Errorf("OpenAI has %s. Add it to services.json, or say in notOffered why not", id)
		}
	}
	for id, m := range offered {
		if ending[id] != m.Retires {
			t.Errorf("%s: OpenAI ends it on %q, the catalog says %q", id, ending[id], m.Retires)
		}
	}
}

func TestOpenRouterVoiceModelsAreCurrent(t *testing.T) {
	type entry struct {
		ID           string   `json:"id"`
		Created      int64    `json:"created"`
		Expires      string   `json:"expiration_date"`
		Voices       []string `json:"supported_voices"`
		Architecture struct {
			Out []string `json:"output_modalities"`
		} `json:"architecture"`
	}
	var list struct {
		Data []entry `json:"data"`
	}
	if err := json.Unmarshal([]byte(published(t, "https://openrouter.ai/api/v1/models?output_modalities=all")), &list); err != nil {
		t.Skipf("the OpenRouter list changed its form: %v", err)
	}
	byID := map[string]entry{}
	for _, m := range list.Data {
		byID[m.ID] = m
	}
	offer := offerOf(t, "openrouter")
	for kind, output := range map[Kind]string{Speech: "speech", Transcription: "transcription"} {
		service := offer.Service(kind)
		for _, m := range service.Models {
			live, ok := byID[m.ID]
			if !ok || live.Expires != m.Retires {
				t.Errorf("%s %s: OpenRouter lists it: %v, ends %q; the catalog says %q", kind, m.ID, ok, live.Expires, m.Retires)
			}
			for _, voice := range m.Voices {
				if ok && len(live.Voices) > 0 && !slices.Contains(live.Voices, voice) {
					t.Errorf("%s has no voice %s", m.ID, voice)
				}
			}
		}
		maker, _, _ := strings.Cut(service.DefaultModel, "/")
		used := byID[service.DefaultModel]
		for _, m := range list.Data {
			from, _, _ := strings.Cut(m.ID, "/")
			if from != maker || !slices.Contains(m.Architecture.Out, output) || strings.Contains(m.ID, ":") || m.Created <= used.Created || time.Since(time.Unix(m.Created, 0)) < newerGrace {
				continue
			}
			if !slices.ContainsFunc(service.Models, func(known Model) bool { return known.ID == m.ID }) && !strings.Contains(m.ID, "2.5") {
				t.Errorf("%s uses %s, and %s is newer. Add it, or judge it", kind, service.DefaultModel, m.ID)
			}
		}
	}
}
