package frontmatter

import (
	"strings"
	"testing"
)

func TestParse(t *testing.T) {
	tests := []struct {
		name    string
		text    string
		fields  map[string]string
		body    string
		wantErr string
	}{
		{
			name: "a full frontmatter",
			text: "---\nname: reviewer\ndescription: Reviews code\n---\n\nThe body.\n",
			fields: map[string]string{
				"name":        "reviewer",
				"description": "Reviews code",
			},
			body: "The body.\n",
		},
		{
			name:   "a field the build does not know",
			text:   "---\nname: reviewer\ncolor: green\n---\nbody\n",
			fields: map[string]string{"name": "reviewer", "color": "green"},
			body:   "body\n",
		},
		{
			name:   "a quoted value",
			text:   "---\ndescription: \"Reviews code, carefully\"\n---\n",
			fields: map[string]string{"description": "Reviews code, carefully"},
			body:   "",
		},
		{
			name:   "a continued value",
			text:   "---\ndescription: Reviews code\n  and reports\n---\n",
			fields: map[string]string{"description": "Reviews code and reports"},
			body:   "",
		},
		{
			name:   "a lowercased key",
			text:   "---\nUser-Invocable: true\n---\n",
			fields: map[string]string{"user-invocable": "true"},
			body:   "",
		},
		{
			name:   "an empty frontmatter",
			text:   "---\n---\nbody\n",
			fields: map[string]string{},
			body:   "body\n",
		},
		{
			name:    "no frontmatter",
			text:    "just a body\n",
			wantErr: "must start with ---",
		},
		{
			name:    "no closing marker",
			text:    "---\nname: reviewer\n",
			wantErr: "no closing ---",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			fields, body, err := Parse(tt.text)

			if tt.wantErr != "" {
				if err == nil {
					t.Fatalf("Parse returned no error, want one")
				}
				if !strings.Contains(err.Error(), tt.wantErr) {
					t.Errorf("error = %q, want it to contain %q", err, tt.wantErr)
				}
				return
			}

			if err != nil {
				t.Fatalf("Parse: %v", err)
			}
			for key, want := range tt.fields {
				if got := fields[key]; got != want {
					t.Errorf("field %q = %q, want %q", key, got, want)
				}
			}
			if len(fields) != len(tt.fields) {
				t.Errorf("the frontmatter holds %d fields, want %d: %v", len(fields), len(tt.fields), fields)
			}
			if body != tt.body {
				t.Errorf("body = %q, want %q", body, tt.body)
			}
		})
	}
}

func TestBool(t *testing.T) {
	tests := []struct {
		name   string
		fields map[string]string
		def    bool
		want   bool
	}{
		{
			name:   "a field that is not there",
			fields: map[string]string{},
			def:    true,
			want:   true,
		},
		{
			name:   "an explicit false",
			fields: map[string]string{"user-invocable": "false"},
			def:    true,
			want:   false,
		},
		{
			name:   "an explicit false in another spelling",
			fields: map[string]string{"user-invocable": "off"},
			def:    true,
			want:   false,
		},
		{
			name:   "an explicit true",
			fields: map[string]string{"user-invocable": "yes"},
			def:    false,
			want:   true,
		},
		{
			name:   "a broken value takes the default",
			fields: map[string]string{"user-invocable": "maybe"},
			def:    true,
			want:   true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := Bool(tt.fields, tt.def, "user-invocable"); got != tt.want {
				t.Errorf("Bool = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestList(t *testing.T) {
	tests := []struct {
		name  string
		value string
		want  []string
	}{
		{name: "an empty field", value: "", want: nil},
		{name: "one item", value: "read_file", want: []string{"read_file"}},
		{
			name:  "a comma separated list",
			value: "read_file, grep, shell",
			want:  []string{"read_file", "grep", "shell"},
		},
		{
			name:  "a bracketed list",
			value: "[read_file, grep, shell]",
			want:  []string{"read_file", "grep", "shell"},
		},
		{
			name:  "a quoted item",
			value: `"read_file", grep`,
			want:  []string{"read_file", "grep"},
		},
		{
			name:  "a trailing comma",
			value: "read_file,",
			want:  []string{"read_file"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := List(tt.value)
			if len(got) != len(tt.want) {
				t.Fatalf("List = %v, want %v", got, tt.want)
			}
			for i := range got {
				if got[i] != tt.want[i] {
					t.Errorf("item %d = %q, want %q", i, got[i], tt.want[i])
				}
			}
		})
	}
}

func TestTrimByteOrderMark(t *testing.T) {
	withMark := append([]byte("\xef\xbb\xbf"), []byte("---\nname: x\n---\n")...)
	if got := TrimByteOrderMark(withMark); string(got[:3]) != "---" {
		t.Errorf("TrimByteOrderMark = %q, want the mark gone", got)
	}

	without := []byte("---\nname: x\n---\n")
	if got := TrimByteOrderMark(without); string(got) != string(without) {
		t.Errorf("TrimByteOrderMark = %q, want it unchanged", got)
	}

	if got := TrimByteOrderMarkString("\ufeff---\nname: x\n---\n"); got[:3] != "---" {
		t.Errorf("TrimByteOrderMarkString = %q, want the mark gone", got)
	}
	if got := TrimByteOrderMarkString("---\nname: x\n---\n"); got != "---\nname: x\n---\n" {
		t.Errorf("TrimByteOrderMarkString = %q, want it unchanged", got)
	}
}
