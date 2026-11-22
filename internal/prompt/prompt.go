// Package prompt assembles the system prompt and the project instruction
// chain.
//
// The system prompt is a template. It carries the rules that hold in every
// project, and the project instructions of the working directory are
// injected into it — each file in its own tag, so the model can tell where
// a rule came from.
//
// The prompt is split in two: the rules and the project instructions stay
// the same from session to session, and the environment changes with it.
// The split is what lets the provider cache the first part.
package prompt
