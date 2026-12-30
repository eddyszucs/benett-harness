// Model-invoked skills: the loop side of the skill tool.
//
// The skill tool (internal/tools) only carries a name. The loop resolves
// the name against the registry of the session, renders the body in the
// same block the /name path renders, and keeps the block in loop state:
// trailingTexts reads it on every request, so the body reaches the request
// after the call, survives a compaction inside the run (the Tier 2
// restoration seam reads live loop state, never the summary), and never
// touches the static system blocks, which stay byte-identical for prompt
// caching.
//
// A model-invoked body is a procedure the model asked for, not an authority
// the user granted: its block states that the rules of the session and the
// instructions of the project files win over it. The /name path keeps its
// measured precedence; this path does not inherit it.
//
// Resume: the invocation is recorded as a skill-invocation event (name
// only, like the /name path — the transcript does not hold bodies). On
// restore the name is resolved again against the registry of the new
// session and the block is rebuilt, so a skill that still exists comes
// back; one that vanished is skipped.

package agent

import (
	"fmt"
	"sort"
	"strings"
	"sync"

	"github.com/eddyszucs/benett-harness/internal/session"
	"github.com/eddyszucs/benett-harness/internal/skills"
	"github.com/eddyszucs/benett-harness/internal/tools"
)

// invokedSkillState is the set of skills activated through the skill tool
// in this loop: their rendered blocks, their names in activation order,
// and the union of the tools their allowed-tools declarations permit.
type invokedSkillState struct {
	mu         sync.Mutex
	blocks     []string
	names      []string
	allowed    map[string]bool
	allowedLog []string
	restricted bool
}

// skillInvocationNote is the provenance line of a model-invoked block.
const skillInvocationNote = "This skill was loaded by the skill tool at your request. " +
	"Its body is the procedure for this task, within the rules of the session and the " +
	"instructions of the project files; where they contradict, those win.\n"

// resumedSkillNote is the provenance line of a block rebuilt on resume:
// the earlier session invoked the skill, by either door, and the name was
// resolved again against the registry of this session.
const resumedSkillNote = "This skill was invoked earlier in this session and its body was " +
	"reloaded by name from the skills of this session. Its body is the procedure for " +
	"that task, within the rules of the session and the instructions of the project " +
	"files; where they contradict, those win.\n"

// ActivateSkill loads the named skill into the trailing texts of the next
// requests of this loop and returns the note the skill tool reports to the
// model. The body itself is not returned.
//
// It implements tools.SkillActivator. A name the registry does not hold is
// an error that lists what exists. Activating a skill twice is a note, not
// a second block and not a second event.
func (l *Loop) ActivateSkill(name, arguments string) (string, error) {
	if l.delegated {
		return "", fmt.Errorf("subagents cannot invoke skills")
	}
	if l.skills == nil {
		return "", fmt.Errorf("this session has no skills")
	}
	skill, found := l.skills.Get(name)
	if !found {
		return "", fmt.Errorf("no skill named %q (available: %s)", name, strings.Join(l.skillNames(), ", "))
	}

	l.invoked.mu.Lock()
	defer l.invoked.mu.Unlock()
	for _, active := range l.invoked.names {
		if active == name {
			return fmt.Sprintf("Skill %q is already active in this session; its body is already in the instructions.", name), nil
		}
	}

	// The transcript records the name before the block joins the loop,
	// like the /name path: a session that dies here keeps the record of
	// what was asked for, and a failed record fails the activation.
	if err := l.record(session.Event{
		Type:  session.EventSkillInvocation,
		Skill: &session.SkillInfo{Name: name},
	}); err != nil {
		return "", err
	}

	l.invoked.add(skill, arguments)
	return l.invoked.note(skill), nil
}

// add renders skill (with arguments) into the state under the given
// provenance note. Caller holds mu.
func (s *invokedSkillState) add(skill skills.Skill, arguments string) {
	s.addWithNote(skill, arguments, skillInvocationNote)
}

// addWithNote is add with an explicit provenance line.
func (s *invokedSkillState) addWithNote(skill skills.Skill, arguments, note string) {
	block := note + skills.Invocation{Skill: skill, Arguments: arguments}.SystemBlock()
	s.blocks = append(s.blocks, block)
	s.names = append(s.names, skill.Name)
	if len(skill.AllowedTools) > 0 {
		s.restricted = true
	}
	for _, tool := range skill.AllowedTools {
		if s.allowed == nil {
			s.allowed = map[string]bool{}
		}
		if !s.allowed[tool] {
			s.allowed[tool] = true
			s.allowedLog = append(s.allowedLog, tool)
		}
	}
}

// note renders the confirmation the skill tool returns. Caller holds mu.
func (s *invokedSkillState) note(skill skills.Skill) string {
	text := fmt.Sprintf("Skill %q activated: its body is now part of the instructions from the next request. "+
		"Follow it within the rules of the session and the instructions of the project files.", skill.Name)
	if len(skill.AllowedTools) > 0 {
		text += fmt.Sprintf(" This skill allows only these tool calls: %s.", strings.Join(skill.AllowedTools, ", "))
	}
	return text
}

// invokedSkillTexts returns the blocks of the activated skills, in
// activation order. A delegated child never carries them.
func (l *Loop) invokedSkillTexts() []string {
	if l.delegated {
		return nil
	}
	l.invoked.mu.Lock()
	defer l.invoked.mu.Unlock()
	if len(l.invoked.blocks) == 0 {
		return nil
	}
	out := make([]string, len(l.invoked.blocks))
	copy(out, l.invoked.blocks)
	return out
}

// skillToolRefusal refuses a call a skill's allowed-tools does not permit.
//
// A restricted skill permits its listed tools and the skill tool itself
// (loading another skill stays possible); everything else is refused in
// the gate, before hooks and permission, with the restriction named.
func (l *Loop) skillToolRefusal(name string) string {
	l.invoked.mu.Lock()
	defer l.invoked.mu.Unlock()
	if !l.invoked.restricted || name == tools.SkillToolName || l.invoked.allowed[name] {
		return ""
	}
	allowed := append([]string(nil), l.invoked.allowedLog...)
	sort.Strings(allowed)
	return fmt.Sprintf("skill: an invoked skill allows only %s; %q is not one of them and the call did not run",
		strings.Join(allowed, ", "), name)
}

// restoreInvokedSkills rebuilds the blocks of skills a previous session
// invoked, by name, from the registry of this session. A name that no
// longer resolves is skipped: the resumed-skills notice in the prompt
// already told the model the body may be missing.
func (l *Loop) restoreInvokedSkills(names []string) {
	if l.delegated || l.skills == nil {
		return
	}
	l.invoked.mu.Lock()
	defer l.invoked.mu.Unlock()
	for _, name := range names {
		skill, found := l.skills.Get(name)
		if !found {
			continue
		}
		duplicate := false
		for _, active := range l.invoked.names {
			if active == name {
				duplicate = true
				break
			}
		}
		if !duplicate {
			l.invoked.addWithNote(skill, "", resumedSkillNote)
		}
	}
}

// skillNames lists the skills of the session for an error message.
func (l *Loop) skillNames() []string {
	if l.skills == nil {
		return nil
	}
	names := make([]string, 0)
	for _, skill := range l.skills.List() {
		names = append(names, skill.Name)
	}
	return names
}
