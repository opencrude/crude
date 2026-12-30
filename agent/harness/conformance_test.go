package harness

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/google/jsonschema-go/jsonschema"

	acp "github.com/coder/acp-go-sdk"
)

// clientRequests are the requests that a client sends, with the schema types
// of their params and result.
var clientRequests = map[string][2]string{
	"initialize":                {"InitializeRequest", "InitializeResponse"},
	"authenticate":              {"AuthenticateRequest", "AuthenticateResponse"},
	"logout":                    {"LogoutRequest", "LogoutResponse"},
	"auth/status":               {"AuthStatusRequest", "AuthStatusResponse"},
	"session/new":               {"NewSessionRequest", "NewSessionResponse"},
	"session/load":              {"LoadSessionRequest", "LoadSessionResponse"},
	"session/list":              {"ListSessionsRequest", "ListSessionsResponse"},
	"session/delete":            {"DeleteSessionRequest", "DeleteSessionResponse"},
	"session/options":           {"SessionOptionsRequest", "SessionOptionsResponse"},
	"session/set_title":         {"SetSessionTitleRequest", "SetSessionTitleResponse"},
	"session/resume":            {"ResumeSessionRequest", "ResumeSessionResponse"},
	"session/close":             {"CloseSessionRequest", "CloseSessionResponse"},
	"session/set_mode":          {"SetSessionModeRequest", "SetSessionModeResponse"},
	"session/set_config_option": {"SetSessionConfigOptionRequest", "SetSessionConfigOptionResponse"},
	"session/prompt":            {"PromptRequest", "PromptResponse"},
}

// clientNotifications are the notifications that a client sends.
var clientNotifications = map[string]string{
	"session/cancel":   "CancelNotification",
	"$/cancel_request": "CancelRequestNotification",
}

// agentRequests are the requests that an agent sends to a client, with the
// schema type of the client's result.
var agentRequests = map[string]string{
	"fs/read_text_file":          "ReadTextFileResponse",
	"fs/write_text_file":         "WriteTextFileResponse",
	"session/request_permission": "RequestPermissionResponse",
	"terminal/create":            "CreateTerminalResponse",
	"terminal/output":            "TerminalOutputResponse",
	"terminal/release":           "ReleaseTerminalResponse",
	"terminal/wait_for_exit":     "WaitForTerminalExitResponse",
	"terminal/kill":              "KillTerminalResponse",
	"elicitation/create":         "CreateElicitationResponse",
}

type wireMessage struct {
	ID     json.RawMessage `json:"id"`
	Method string          `json:"method"`
	Params json.RawMessage `json:"params"`
	Result json.RawMessage `json:"result"`
	Error  json.RawMessage `json:"error"`
}

// TestClientConformsToACPVersion1 runs every other test of this package with
// each fake agent recording its connection, then checks each message that
// Crude sent against the ACP schema that the SDK is generated from: every
// request and notification of the client, and every answer of the client to
// an agent's request. It reports which methods the run covered and fails
// when a method that Crude uses is not covered.
func TestClientConformsToACPVersion1(t *testing.T) {
	if os.Getenv(fakeWireEnv) != "" {
		t.Skip("this run records the wire")
	}
	if testing.Short() {
		t.Skip("runs the whole package again")
	}
	schemaPath := filepath.Join("..", "..", "third_party", "acp-go-sdk", "schema", "schema.json")
	raw, err := os.ReadFile(schemaPath)
	if err != nil {
		t.Fatal(err)
	}
	var document map[string]json.RawMessage
	if err := json.Unmarshal(raw, &document); err != nil {
		t.Fatal(err)
	}
	validators := map[string]*jsonschema.Resolved{}
	validator := func(name string) *jsonschema.Resolved {
		if v, ok := validators[name]; ok {
			return v
		}
		data, _ := json.Marshal(map[string]json.RawMessage{
			"$schema": document["$schema"],
			"$ref":    json.RawMessage(fmt.Sprintf("%q", "#/$defs/"+name)),
			"$defs":   document["$defs"],
		})
		var schema jsonschema.Schema
		if err := json.Unmarshal(data, &schema); err != nil {
			t.Fatalf("schema %s: %v", name, err)
		}
		resolved, err := schema.Resolve(nil)
		if err != nil {
			t.Fatalf("resolve %s: %v", name, err)
		}
		validators[name] = resolved
		return resolved
	}

	wire := t.TempDir()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(self, "-test.count=1", "-test.skip=^TestClientConformsToACPVersion1$")
	cmd.Env = append(os.Environ(), fakeWireEnv+"="+wire)
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("the recorded run failed: %v\n%s", err, output)
	}

	covered := map[string]int{}
	files, _ := filepath.Glob(filepath.Join(wire, "wire-*.log"))
	if len(files) == 0 {
		t.Fatal("no connection was recorded")
	}
	checked := 0
	for _, path := range files {
		file, err := os.Open(path)
		if err != nil {
			t.Fatal(err)
		}
		// The methods of the agent's requests, by id, to check Crude's answers.
		asked := map[string]string{}
		// An extension is used only after the agent offered it.
		offered := map[string]bool{}
		reader := bufio.NewReader(file)
		for {
			line, err := reader.ReadBytes('\n')
			if len(line) > 2 {
				side, body := string(line[:2]), line[2:]
				var message wireMessage
				if err := json.Unmarshal(body, &message); err != nil {
					t.Errorf("%s: a line that is not JSON: %.200s", side, body)
					continue
				}
				if side == "A " {
					if message.Method != "" && message.ID != nil {
						asked[string(message.ID)] = message.Method
					}
					var offer acp.InitializeResponse
					if json.Unmarshal(orNull(message.Result), &offer) == nil {
						offered[steeringMethod] = offered[steeringMethod] || steersTurns(offer)
						offered[acp.AgentMethodQuotaStatus] = offered[acp.AgentMethodQuotaStatus] || offer.AgentCapabilities.Quota != nil
					}
					continue
				}
				var params, result any
				_ = json.Unmarshal(orNull(message.Params), &params)
				_ = json.Unmarshal(orNull(message.Result), &result)
				switch {
				case message.Method != "" && message.ID != nil:
					if offered[message.Method] {
						covered["extension "+message.Method]++
						continue
					}
					types, ok := clientRequests[message.Method]
					if !ok {
						t.Errorf("Crude sent the request %q, which the client role does not have", message.Method)
						continue
					}
					covered["request "+message.Method]++
					if err := validator(types[0]).Validate(params); err != nil {
						t.Errorf("%s params do not conform: %v\n%.400s", message.Method, err, message.Params)
					}
				case message.Method != "":
					name, ok := clientNotifications[message.Method]
					if !ok {
						t.Errorf("Crude sent the notification %q, which the client role does not have", message.Method)
						continue
					}
					covered["notification "+message.Method]++
					if err := validator(name).Validate(params); err != nil {
						t.Errorf("%s params do not conform: %v", message.Method, err)
					}
				default:
					method := asked[string(message.ID)]
					if method == "" {
						t.Errorf("Crude answered id %s, which the agent did not ask", message.ID)
						continue
					}
					if message.Error != nil {
						var problem struct {
							Code    *int    `json:"code"`
							Message *string `json:"message"`
						}
						if json.Unmarshal(message.Error, &problem) != nil || problem.Code == nil || problem.Message == nil {
							t.Errorf("Crude's error answer to %s is not a JSON-RPC error: %s", method, message.Error)
						}
						covered["error answer "+method]++
						continue
					}
					name, ok := agentRequests[method]
					if !ok {
						t.Errorf("Crude answered %q, which no client handles", method)
						continue
					}
					covered["answer "+method]++
					if err := validator(name).Validate(result); err != nil {
						t.Errorf("Crude's answer to %s does not conform: %v\n%.400s", method, err, message.Result)
					}
				}
				checked++
			}
			if err != nil {
				break
			}
		}
		_ = file.Close()
	}
	var report []string
	for key, n := range covered {
		report = append(report, fmt.Sprintf("%s: %d", key, n))
	}
	sort.Strings(report)
	t.Logf("checked %d messages of Crude in %d connections:\n%s", checked, len(files), strings.Join(report, "\n"))
	for _, want := range []string{
		"request initialize", "request authenticate", "request session/new", "request session/load",
		"request session/resume", "request session/list", "request session/prompt", "request session/close",
		"request session/set_config_option", "notification session/cancel",
		"answer fs/read_text_file", "answer fs/write_text_file", "answer session/request_permission",
		"answer terminal/create", "answer terminal/output", "answer terminal/wait_for_exit", "answer terminal/release",
		"answer elicitation/create",
	} {
		if covered[want] == 0 {
			t.Errorf("the run did not cover %s", want)
		}
	}
}

func orNull(data json.RawMessage) json.RawMessage {
	if len(data) == 0 {
		return json.RawMessage("null")
	}
	return data
}
