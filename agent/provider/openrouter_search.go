package provider

const openRouterSearchTool = "openrouter:web_search"

// openRouterSearchCodec speaks the server tools API at the account's
// Responses endpoint, regardless of which protocol it uses for chat.
// https://openrouter.ai/docs/guides/features/server-tools/web-search
type openRouterSearchCodec struct{}

func (openRouterSearchCodec) EncodeWebSearch(model, query string, limit int) map[string]any {
	return map[string]any{
		"model": model, "input": query, "store": false,
		"tools": []map[string]any{{
			"type": openRouterSearchTool,
			"parameters": map[string]any{
				"max_results": limit, "max_total_results": limit, "max_uses": 1,
			},
		}},
		"tool_choice":       "required",
		"include":           []string{"web_search_call.action.sources"},
		"max_tool_calls":    1,
		"max_output_tokens": 1024,
	}
}

func (openRouterSearchCodec) DecodeWebSearch(body []byte, limit int) ([]WebSearchSource, error) {
	return decodeResponsesWebSearch(body, limit, true)
}
