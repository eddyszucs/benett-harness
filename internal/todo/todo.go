// Package todo keeps the task list of the model.
//
// The list is the state of a session and not the output of a call: the
// model writes it with a tool, the interface shows it, and the model reads
// it again in the next turn.
//
// It lives in a package of its own because three packages need it — the tool
// that writes it, the interface that renders it and the session that owns
// it — and none of them may depend on the others.
package todo

import "sync"

// Status is the state of one item of the list.
type Status string

const (
	// StatusPending is an item that has not been started yet.
	StatusPending Status = "pending"

	// StatusInProgress is the item that is being worked on. There is one
	// at a time: the list shows where the work is.
	StatusInProgress Status = "in_progress"

	// StatusCompleted is an item that is done.
	StatusCompleted Status = "completed"
)

// Valid reports whether the status is one of the three the list knows.
//
// A status that is not known is refused instead of being guessed: a list
// that holds "done" and "finished" and "completed" is a list nobody can
// read.
func (s Status) Valid() bool {
	switch s {
	case StatusPending, StatusInProgress, StatusCompleted:
		return true
	default:
		return false
	}
}

// Item is one line of the task list.
//
// The shape is the one of Claude Code, on purpose: the formats of this
// harness are compatible with Claude Code so the skills and the hooks of one
// work with the other.
type Item struct {
	// Content is what the item says.
	Content string `json:"content"`

	// Status is the state of the item.
	Status Status `json:"status"`

	// ActiveForm is the item in the present continuous, for the
	// interface that shows the item that is being worked on.
	ActiveForm string `json:"activeForm,omitempty"`
}

// ChangeKind says what happened to an item.
type ChangeKind string

const (
	// ChangeAdded is an item that the new list holds and the old one
	// did not.
	ChangeAdded ChangeKind = "added"

	// ChangeRemoved is an item that the old list held and the new one
	// does not.
	ChangeRemoved ChangeKind = "removed"

	// ChangeMoved is an item that is in both lists with another status.
	ChangeMoved ChangeKind = "moved"
)

// Change is one step of the difference between two lists.
//
// The difference is what the model is told: a list that is written whole
// says nothing about what changed, and a model that cannot see the change
// cannot tell the user what it just did.
type Change struct {
	// Kind is what happened to the item.
	Kind ChangeKind

	// Item is the item as it is now. A removed item keeps the state it
	// had, because that is all there is to say about it.
	Item Item

	// Before is the status the item had before the change.
	Before Status
}

// List is the task list of a session.
//
// The list is safe for concurrent use: the loop writes it on its own
// goroutine, and the interface reads it while it renders.
type List struct {
	mu    sync.Mutex
	items []Item
}

// NewList returns an empty list.
func NewList() *List {
	return &List{}
}

// Set replaces the list and returns what changed.
//
// The list is replaced whole, because a call of the model carries the whole
// list: a step that is not in the new list is gone, and a step that is in
// it keeps its state.
func (l *List) Set(items []Item) []Change {
	l.mu.Lock()
	defer l.mu.Unlock()

	changes := diff(l.items, items)
	l.items = append([]Item(nil), items...)
	return changes
}

// Items returns a copy of the list.
//
// The copy matters: the interface renders the list while the loop may
// replace it, and a slice that is shared between the two is a race.
func (l *List) Items() []Item {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]Item(nil), l.items...)
}

// Len returns the number of items of the list.
func (l *List) Len() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.items)
}

// ParseItems reads the items of a list out of the argument of a call.
//
// The argument arrives as JSON, so the items are maps and not structs. A
// value that is not a list of items is refused: a list that is guessed is a
// list the model and the user read differently.
func ParseItems(value any) ([]Item, bool) {
	raw, ok := value.([]any)
	if !ok {
		return nil, false
	}

	items := make([]Item, 0, len(raw))
	for _, entry := range raw {
		item, ok := parseItem(entry)
		if !ok {
			return nil, false
		}
		items = append(items, item)
	}

	return items, true
}

// parseItem reads one item out of a JSON value.
func parseItem(value any) (Item, bool) {
	fields, ok := value.(map[string]any)
	if !ok {
		return Item{}, false
	}

	content, ok := fields["content"].(string)
	if !ok || content == "" {
		return Item{}, false
	}

	status, ok := fields["status"].(string)
	if !ok {
		return Item{}, false
	}
	state := Status(status)
	if !state.Valid() {
		return Item{}, false
	}

	item := Item{Content: content, Status: state}
	if active, ok := fields["activeForm"].(string); ok {
		item.ActiveForm = active
	}

	return item, true
}

// Rebuild returns the list of the last recorded call of the tool.
//
// The transcript holds the calls of the tools, and a call of the todo tool
// carries the whole list. A resumed session therefore knows its list: the
// last call wins, because every call replaces the list.
//
// The inputs are the argument maps of the calls, in the order they happened.
// The ones that do not hold a list are ignored: a transcript of an older
// session may hold calls of a tool that did not exist.
func Rebuild(inputs []map[string]any) *List {
	list := NewList()

	for _, input := range inputs {
		items, ok := ParseItems(input["todos"])
		if !ok {
			continue
		}
		list.Set(items)
	}

	return list
}

// diff returns what changed between two lists.
//
// The items are matched by their content, because the model rewrites the
// text of a step as often as it moves it, and a step that is matched by its
// position would report every line as a new one.
func diff(old, updated []Item) []Change {
	before := make(map[string]Item, len(old))
	for _, item := range old {
		before[item.Content] = item
	}

	after := make(map[string]Item, len(updated))
	for _, item := range updated {
		after[item.Content] = item
	}

	var changes []Change

	for _, item := range updated {
		old, existed := before[item.Content]
		switch {
		case !existed:
			changes = append(changes, Change{Kind: ChangeAdded, Item: item})
		case old.Status != item.Status:
			changes = append(changes, Change{Kind: ChangeMoved, Item: item, Before: old.Status})
		}
	}

	for _, item := range old {
		if _, kept := after[item.Content]; !kept {
			changes = append(changes, Change{Kind: ChangeRemoved, Item: item, Before: item.Status})
		}
	}

	return changes
}
