package control

func openRouterCatalog() []Descriptor {
	const account = `"id":{"type":"string","description":"Exact account ID from openrouter.inspect."},"model":{"type":"string","description":"Exact OpenRouter model ID, including any suffix."}`
	const revision = `,"expected_revision":{"type":"string","description":"Copy the account's revision from openrouter.inspect."}`
	const rule = `,"rule":{"type":"object","additionalProperties":false,"description":"One complete rule. Use provider slugs. Sort by price, latency or throughput; sort_partition is model or none. Use p50, p75, p90 and/or p99 for throughput (tokens/s) and latency (seconds). Token price caps are USD per million tokens; request and image caps are USD per item.","properties":{
		"only":{"type":"array","items":{"type":"string"}},"ignore":{"type":"array","items":{"type":"string"}},"order":{"type":"array","items":{"type":"string"}},
		"allow_fallbacks":{"type":"boolean"},"require_parameters":{"type":"boolean"},"data_collection":{"type":"string"},
		"zdr":{"type":"boolean"},"enforce_distillable_text":{"type":"boolean"},"quantizations":{"type":"array","items":{"type":"string"}},"sort":{"type":"string"},"sort_partition":{"type":"string"},
		"preferred_min_throughput":{"type":"object","additionalProperties":{"type":"number"}},"preferred_max_latency":{"type":"object","additionalProperties":{"type":"number"}},
		"max_input_price":{"type":"number"},"max_output_price":{"type":"number"},"max_request_price":{"type":"number"},"max_image_price":{"type":"number"}
	}}`
	return []Descriptor{
		catalogCommand("openrouter.inspect", Domain, Read, "List OpenRouter accounts without credentials. Use id to read the saved rules for one account. Add model to read its saved rule and effective routing limits.", `{`+account+`,"providers":{"type":"boolean","description":"Look up provider IDs at the account gateway (public directory without id). With model, include endpoint tags, USD per token and recent uptime. Check stale or directory_error before relying on results. Suggestions do not guarantee eligibility."}}`),
		catalogCommand("openrouter.save_rule", Domain, Write, "Replace one OpenRouter provider routing rule. Omit model for the account default. Provide only the rule to save; other rules and connection settings stay the same.", `{`+account+revision+rule+`}`, "id", "expected_revision", "rule"),
		catalogCommand("openrouter.remove_rule", Domain, Delete, "Remove one OpenRouter provider routing rule. Omit model to remove the account default. The account and other rules stay the same.", `{`+account+revision+`}`, "id", "expected_revision"),
	}
}
