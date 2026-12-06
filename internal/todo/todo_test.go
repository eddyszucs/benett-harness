package todo

import "testing"

func TestStatusValid(t *testing.T) {
	cases := []struct {
		status Status
		valid  bool
	}{
		{StatusPending, true},
		{StatusInProgress, true},
		{StatusCompleted, true},
		{Status("done"), false},
		{Status(""), false},
		{Status("IN_PROGRESS"), false},
	}

	for _, tc := range cases {
		t.Run(string(tc.status), func(t *testing.T) {
			if got := tc.status.Valid(); got != tc.valid {
				t.Fatalf("Valid() = %v, want %v", got, tc.valid)
			}
		})
	}
}

func TestParseItems(t *testing.T) {
	cases := []struct {
		name  string
		value any
		want  []Item
		ok    bool
	}{
		{
			name: "a list of items",
			value: []any{
				map[string]any{"content": "read the config", "status": "pending"},
				map[string]any{
					"content":    "write the tool",
					"status":     "in_progress",
					"activeForm": "writing the tool",
				},
			},
			want: []Item{
				{Content: "read the config", Status: StatusPending},
				{Content: "write the tool", Status: StatusInProgress, ActiveForm: "writing the tool"},
			},
			ok: true,
		},
		{
			name:  "an empty list",
			value: []any{},
			want:  []Item{},
			ok:    true,
		},
		{
			name:  "not a list",
			value: "todos",
			ok:    false,
		},
		{
			name:  "an item without a content",
			value: []any{map[string]any{"status": "pending"}},
			ok:    false,
		},
		{
			name:  "an item with an empty content",
			value: []any{map[string]any{"content": "", "status": "pending"}},
			ok:    false,
		},
		{
			name:  "an item without a status",
			value: []any{map[string]any{"content": "read the config"}},
			ok:    false,
		},
		{
			name:  "an item with an unknown status",
			value: []any{map[string]any{"content": "read the config", "status": "done"}},
			ok:    false,
		},
		{
			name:  "an item that is not an object",
			value: []any{"read the config"},
			ok:    false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := ParseItems(tc.value)
			if ok != tc.ok {
				t.Fatalf("ParseItems ok = %v, want %v", ok, tc.ok)
			}
			if !ok {
				return
			}
			if len(got) != len(tc.want) {
				t.Fatalf("ParseItems returned %d items, want %d", len(got), len(tc.want))
			}
			for i, item := range got {
				if item != tc.want[i] {
					t.Fatalf("item %d = %+v, want %+v", i, item, tc.want[i])
				}
			}
		})
	}
}

func TestListSetReportsTheChanges(t *testing.T) {
	list := NewList()

	first := list.Set([]Item{
		{Content: "read the config", Status: StatusPending},
		{Content: "write the tool", Status: StatusPending},
	})
	if len(first) != 2 {
		t.Fatalf("the first call reported %d changes, want 2", len(first))
	}
	for _, change := range first {
		if change.Kind != ChangeAdded {
			t.Fatalf("the first call reported %q, want %q", change.Kind, ChangeAdded)
		}
	}

	second := list.Set([]Item{
		{Content: "read the config", Status: StatusCompleted},
		{Content: "write the tool", Status: StatusInProgress},
		{Content: "run the tests", Status: StatusPending},
	})
	if len(second) != 3 {
		t.Fatalf("the second call reported %d changes, want 3", len(second))
	}
	if second[0].Kind != ChangeMoved {
		t.Fatalf("the second call reported %q first, want %q", second[0].Kind, ChangeMoved)
	}
	if second[0].Before != StatusPending || second[0].Item.Status != StatusCompleted {
		t.Fatalf("the second call reported %+v, want a move from pending to completed", second[0])
	}
	if second[2].Kind != ChangeAdded {
		t.Fatalf("the second call reported %q last, want %q", second[2].Kind, ChangeAdded)
	}

	third := list.Set([]Item{
		{Content: "read the config", Status: StatusCompleted},
	})
	if len(third) != 2 {
		t.Fatalf("the third call reported %d changes, want 2", len(third))
	}
	var removed, moved int
	for _, change := range third {
		switch change.Kind {
		case ChangeRemoved:
			removed++
		case ChangeMoved:
			moved++
		}
	}
	if removed != 2 {
		t.Fatalf("the third call reported %d removals, want 2", removed)
	}
	if moved != 0 {
		t.Fatalf("the third call reported %d moves, want none", moved)
	}
}

func TestListSetWithoutAChange(t *testing.T) {
	list := NewList()
	items := []Item{{Content: "read the config", Status: StatusPending}}

	list.Set(items)
	changes := list.Set([]Item{{Content: "read the config", Status: StatusPending}})

	if len(changes) != 0 {
		t.Fatalf("the call reported %d changes, want none", len(changes))
	}
}

func TestListItemsIsACopy(t *testing.T) {
	list := NewList()
	list.Set([]Item{{Content: "read the config", Status: StatusPending}})

	items := list.Items()
	items[0].Content = "something else"

	if list.Items()[0].Content != "read the config" {
		t.Fatal("the list was changed through the copy it returned")
	}
}

func TestRebuild(t *testing.T) {
	cases := []struct {
		name  string
		calls []map[string]any
		want  []Item
	}{
		{
			name: "the last call wins",
			calls: []map[string]any{
				{"todos": []any{map[string]any{"content": "first", "status": "pending"}}},
				{"todos": []any{map[string]any{"content": "second", "status": "completed"}}},
			},
			want: []Item{{Content: "second", Status: StatusCompleted}},
		},
		{
			name: "a call that is not a list is ignored",
			calls: []map[string]any{
				{"todos": "not a list"},
				{"todos": []any{map[string]any{"content": "read the config", "status": "pending"}}},
			},
			want: []Item{{Content: "read the config", Status: StatusPending}},
		},
		{
			name:  "no calls",
			calls: nil,
			want:  nil,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := Rebuild(tc.calls).Items()
			if len(got) != len(tc.want) {
				t.Fatalf("Rebuild returned %d items, want %d", len(got), len(tc.want))
			}
			for i, item := range got {
				if item != tc.want[i] {
					t.Fatalf("item %d = %+v, want %+v", i, item, tc.want[i])
				}
			}
		})
	}
}
