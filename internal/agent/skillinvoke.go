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
)

// invokedBlock is one rendered skill block with the name it belongs to, so
// trailingTexts can drop it when the same skill already rides in the
// per-run /name block of the same request.
type invokedBlock struct {
	name string
	text string
}

// invokedSkillState is the set of skills carried in the trailing texts of
// this loop: their rendered blocks in activation order, and the
// intersection of the allowed-tools lists of the restricting skills. The
// intersection never widens: loading a second restricted skill can only
// narrow what the model may still call.
type invokedSkillState struct {
	mu         sync.Mutex
	blocks     []invokedBlock
	names      []string
	allowed    map[string]bool
	restricted bool
}

// skillInvocationNote is the provenance line of a model-invoked block.
const skillInvocationNote = "This skill was loaded by the skill tool at your request. " +
	"Its body is the procedure for this task, within the rules of the session and the " +
	"instructions of the project files; where they contradict, those win.\n"

// resumedSkillNote is the provenance line of a block rebuilt on resume
// for a skill the earlier session loaded through the skill tool: the name
// was resolved again against the registry of this session.
const resumedSkillNote = "This skill was loaded by the skill tool earlier in this session and " +
	"its body was reloaded by name from the skills of this session. Its body is the " +
	"procedure for that task, within the rules of the session and the instructions " +
	"of the project files; where they contradict, those win.\n"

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
		Skill: &session.SkillInfo{Name: name, Via: "tool"},
	}); err != nil {
		return "", err
	}

	l.invoked.add(skill, arguments, skillInvocationNote, true)
	return l.invoked.note(skill), nil
}

// add renders skill (with arguments) into the state under the given
// provenance note. restricts reports whether the skill's allowed-tools
// bind from now on: true for a skill loaded through the skill tool (live
// or resumed), false for a /name invocation rebuilt on resume, whose
// door never imposed a restriction. Caller holds mu.
func (s *invokedSkillState) add(skill skills.Skill, arguments, note string, restricts bool) {
	// The leading newline is the separator trailingTexts relies on:
	// every other part carries its own, and the state block before this
	// one ends without a trailing newline.
	block := "\n" + note + skills.Invocation{Skill: skill, Arguments: arguments}.SystemBlock()
	s.blocks = append(s.blocks, invokedBlock{name: skill.Name, text: block})
	s.names = append(s.names, skill.Name)
	if restricts && len(skill.AllowedTools) > 0 {
		s.restrict(skill.AllowedTools)
	}
}

// restrict narrows the permitted tool calls to the intersection of the
// current set with allowed. Caller holds mu.
func (s *invokedSkillState) restrict(allowed []string) {
	set := make(map[string]bool, len(allowed))
	for _, tool := range allowed {
		set[tool] = true
	}
	if !s.restricted {
		s.allowed = set
		s.restricted = true
		return
	}
	for tool := range s.allowed {
		if !set[tool] {
			delete(s.allowed, tool)
		}
	}
}

// reset clears every invoked skill: a rewind to before an invocation must
// not leave its body or its restriction behind.
func (s *invokedSkillState) reset() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.blocks = nil
	s.names = nil
	s.allowed = nil
	s.restricted = false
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

// invokedSkillTexts returns the blocks of the invoked skills, in
// activation order, except a block whose skill already rides in the
// per-run /name block of this request. A delegated child never carries
// them.
func (l *Loop) invokedSkillTexts(skillBlock string) []string {
	if l.delegated {
		return nil
	}
	l.invoked.mu.Lock()
	defer l.invoked.mu.Unlock()
	var out []string
	for _, block := range l.invoked.blocks {
		if skillBlock != "" && strings.Contains(skillBlock, "<skill name=\""+block.name+"\"") {
			continue
		}
		out = append(out, block.text)
	}
	return out
}

// skillToolRefusal refuses a call outside the intersection of the
// allowed-tools of the active restricting skills. No tool is exempt —
// not even the skill tool itself, unless an active skill lists it: a
// restricted skill must not be widened, or replaced, from inside its own
// restriction. The refusal happens in the gate, before hooks and
// permission.
func (l *Loop) skillToolRefusal(name string) string {
	l.invoked.mu.Lock()
	defer l.invoked.mu.Unlock()
	if !l.invoked.restricted || l.invoked.allowed[name] {
		return ""
	}
	allowed := make([]string, 0, len(l.invoked.allowed))
	for tool := range l.invoked.allowed {
		allowed = append(allowed, tool)
	}
	sort.Strings(allowed)
	if len(allowed) == 0 {
		return fmt.Sprintf("skill: the invoked skills allow no tool calls; %q is not permitted and the call did not run", name)
	}
	return fmt.Sprintf("skill: an invoked skill allows only %s; %q is not one of them and the call did not run",
		strings.Join(allowed, ", "), name)
}

// InvokedSkill is one skill a previous session invoked, with the door
// that invoked it ("name", "tool", or empty for an older transcript).
type InvokedSkill struct {
	Name string
	Via  string
}

// restoreInvokedSkills rebuilds the blocks of skills a previous session
// invoked, by name, from the registry of this session. A name that no
// longer resolves is skipped: the resumed-skills notice in the prompt
// already told the model the body may be missing. The door decides the
// terms: a tool invocation comes back with its provenance note and its
// allowed-tools restriction; a /name invocation (or an unrecorded door)
// comes back as the plain /name block, with no restriction the live
// /name path never imposed.
func (l *Loop) restoreInvokedSkills(invoked []InvokedSkill) {
	if l.delegated || l.skills == nil {
		return
	}
	l.invoked.mu.Lock()
	defer l.invoked.mu.Unlock()
	for _, entry := range invoked {
		skill, found := l.skills.Get(entry.Name)
		if !found {
			continue
		}
		duplicate := false
		for _, active := range l.invoked.names {
			if active == entry.Name {
				duplicate = true
				break
			}
		}
		if duplicate {
			continue
		}
		if entry.Via == "tool" {
			l.invoked.add(skill, "", resumedSkillNote, true)
		} else {
			l.invoked.add(skill, "", "", false)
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
