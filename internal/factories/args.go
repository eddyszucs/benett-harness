package factories

// arg returns the token at an index, or the empty string.
//
// The arguments of a command are optional, and a command that takes one is
// read with whatever the user gave: "/factory status" and "/factory status
// coding" are the same call with another scope.
func arg(tokens []string, index int) string {
	if index < 0 || index >= len(tokens) {
		return ""
	}
	return tokens[index]
}
