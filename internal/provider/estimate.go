package provider

import "encoding/json"

// EstimateTokens estimates the number of tokens the tool definitions cost in
// a request, as the number of bytes of the JSON encoding divided by four.
// It is an estimate, not a tokenizer: the real count belongs to the model.
// Zero is returned for no definitions or a definition that cannot be encoded.
func EstimateTokens(defs []ToolDefinition) int {
	if len(defs) == 0 {
		return 0
	}
	data, err := json.Marshal(defs)
	if err != nil {
		return 0
	}
	return len(data) / 4
}
