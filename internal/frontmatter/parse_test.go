package frontmatter

import (
	"strings"
	"testing"
)

// TestParseNormalizesCRLF checks that a CRLF file yields an LF body: no
// carriage return survives into the body a loader hands on.
func TestParseNormalizesCRLF(t *testing.T) {
	_, body, err := Parse("---\r\nname: x\r\n---\r\n\r\nfirst\r\nsecond\r\n")
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if strings.Contains(body, "\r") {
		t.Fatalf("the body = %q, want no carriage returns", body)
	}
	if body != "first\nsecond\n" {
		t.Fatalf("the body = %q, want the LF body", body)
	}
}

// TestTheMalformedFrontmatterIsRefused checks the files that are not a
// frontmatter.
//
// A file that does not open with a fence is a file the parser refuses, and
// the error says why: a user who wrote a skill without a fence has to
// learn that the fence is the problem.
func TestTheMalformedFrontmatterIsRefused(t *testing.T) {
	tests := []struct {
		name    string
		text    string
		wantErr string
	}{
		{name: "an empty file", text: "", wantErr: "must start with ---"},
		{name: "a body without a fence", text: "Just a body.\n", wantErr: "must start with ---"},
		{name: "a fence that is not on the first line", text: "a line\n---\nname: x\n---\n", wantErr: "must start with ---"},
		{name: "a fence that is not a fence", text: "----\nname: x\n---\n", wantErr: "must start with ---"},
		{name: "no closing fence", text: "---\nname: x\n", wantErr: "no closing ---"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			fields, body, err := Parse(tt.text)
			if err == nil {
				t.Fatalf("Parse returned no error, want one, and the fields %v", fields)
			}
			if !strings.Contains(err.Error(), tt.wantErr) {
				t.Errorf("error = %q, want it to contain %q", err, tt.wantErr)
			}
			if fields != nil {
				t.Errorf("the fields = %v, want none with an error", fields)
			}
			if body != "" {
				t.Errorf("the body = %q, want it empty with an error", body)
			}
		})
	}
}

// TestAValueMayHoldAColon checks that the first colon of a line separates
// the name of the field from its value.
//
// A description with a colon in it is ordinary: "Review a diff: carefully"
// is one value and not two fields.
func TestAValueMayHoldAColon(t *testing.T) {
	fields, _, err := Parse("---\ndescription: Review a diff: carefully\n---\n")
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}

	if got := fields["description"]; got != "Review a diff: carefully" {
		t.Errorf("the description = %q, want the whole value", got)
	}
	if len(fields) != 1 {
		t.Errorf("the frontmatter holds %d fields, want one: %v", len(fields), fields)
	}
}

// TestAQuotedValueLosesItsQuotes checks the quotes of a value.
func TestAQuotedValueLosesItsQuotes(t *testing.T) {
	tests := []struct {
		name string
		text string
		want string
	}{
		{name: "double quotes", text: "---\ndescription: \"Reviews code\"\n---\n", want: "Reviews code"},
		{name: "single quotes", text: "---\ndescription: 'Reviews code'\n---\n", want: "Reviews code"},
		{name: "no quotes", text: "---\ndescription: Reviews code\n---\n", want: "Reviews code"},
		{name: "quotes that do not match", text: "---\ndescription: \"Reviews code'\n---\n", want: "\"Reviews code'"},
		{name: "one quote", text: "---\ndescription: \"Reviews code\n---\n", want: "\"Reviews code"},
		{name: "a backtick is not a quote", text: "---\ndescription: `Reviews code`\n---\n", want: "`Reviews code`"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			fields, _, err := Parse(tt.text)
			if err != nil {
				t.Fatalf("Parse: %v", err)
			}
			if got := fields["description"]; got != tt.want {
				t.Errorf("the description = %q, want %q", got, tt.want)
			}
		})
	}
}

// TestALineThatIsNotAFieldIsIgnored checks a line of the frontmatter that
// is not a field.
//
// A file may carry fields this build does not know, and a line that is
// broken is not a field that is unknown: it is ignored, and the file is
// still a file.
func TestALineThatIsNotAFieldIsIgnored(t *testing.T) {
	fields, _, err := Parse("---\nname: reviewer\nthis line is not a field\ndescription: Reviews code\n---\n")
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}

	if len(fields) != 2 {
		t.Fatalf("the frontmatter holds %d fields, want two: %v", len(fields), fields)
	}
	if fields["name"] != "reviewer" {
		t.Errorf("the name = %q, want %q", fields["name"], "reviewer")
	}
	if fields["description"] != "Reviews code" {
		t.Errorf("the description = %q, want %q", fields["description"], "Reviews code")
	}
}

// TestAFieldWithoutANameIsIgnored checks that a line without a name is not
// a field.
//
// A file may carry fields this build does not know, and a line that is
// broken is not a field that is unknown.
func TestAFieldWithoutANameIsIgnored(t *testing.T) {
	fields, _, err := Parse("---\n: a value without a name\nname: reviewer\n---\n")
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}

	if len(fields) != 1 {
		t.Fatalf("the frontmatter holds %d fields, want one: %v", len(fields), fields)
	}
	if fields["name"] != "reviewer" {
		t.Errorf("the name = %q, want %q", fields["name"], "reviewer")
	}
}

// TestAnIndentedLineContinuesTheValueAboveIt checks the continuation of a
// value.
//
// A description that does not fit on one line is written on two, and the
// parser joins them: the model sees one description.
func TestAnIndentedLineContinuesTheValueAboveIt(t *testing.T) {
	t.Run("a value that is there", func(t *testing.T) {
		fields, _, err := Parse("---\ndescription: Reviews code\n  and reports\n---\n")
		if err != nil {
			t.Fatalf("Parse: %v", err)
		}
		if got := fields["description"]; got != "Reviews code and reports" {
			t.Errorf("the description = %q, want the two lines joined", got)
		}
	})

	t.Run("a value that is empty", func(t *testing.T) {
		fields, _, err := Parse("---\ndescription:\n  Reviews code\n---\n")
		if err != nil {
			t.Fatalf("Parse: %v", err)
		}
		if got := fields["description"]; got != "Reviews code" {
			t.Errorf("the description = %q, want the continuation", got)
		}
	})

	t.Run("an indented line without a field above it", func(t *testing.T) {
		fields, _, err := Parse("---\n  an orphan line\nname: reviewer\n---\n")
		if err != nil {
			t.Fatalf("Parse: %v", err)
		}
		if len(fields) != 1 {
			t.Fatalf("the frontmatter holds %d fields, want one: %v", len(fields), fields)
		}
	})
}

// TestBoolTriesEverySpelling checks that a field is looked for under every
// name it may carry.
//
// A skill may write "user-invocable" and another "user_invocable": both
// are the same field.
func TestBoolTriesEverySpelling(t *testing.T) {
	fields := map[string]string{"user_invocable": "false"}

	if Bool(fields, true, "user-invocable", "user_invocable") {
		t.Error("the field was read as true, want it read under its second name")
	}
	if Bool(map[string]string{}, true, "user-invocable", "user_invocable") != true {
		t.Error("a field that is not there did not take the default")
	}
}

// TestTheListSkipsTheEmptyItems checks that an empty item is not a tool.
func TestTheListSkipsTheEmptyItems(t *testing.T) {
	got := List("read_file, , grep,")

	if len(got) != 2 {
		t.Fatalf("the list = %v, want two items", got)
	}
	if got[0] != "read_file" || got[1] != "grep" {
		t.Errorf("the list = %v, want [read_file grep]", got)
	}
}

// TestUnquote checks the removal of the quotes of a value.
func TestUnquote(t *testing.T) {
	tests := []struct {
		name  string
		value string
		want  string
	}{
		{name: "double quotes", value: `"a"`, want: "a"},
		{name: "single quotes", value: `'a'`, want: "a"},
		{name: "no quotes", value: "a", want: "a"},
		{name: "an empty value", value: "", want: ""},
		{name: "one quote", value: `"`, want: `"`},
		{name: "quotes that do not match", value: `"a'`, want: `"a'`},
		{name: "a backtick is not a quote", value: "`a`", want: "`a`"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := Unquote(tt.value); got != tt.want {
				t.Errorf("Unquote(%q) = %q, want %q", tt.value, got, tt.want)
			}
		})
	}
}
