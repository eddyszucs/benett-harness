package agent

import (
	"context"
	"encoding/base64"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/eddyszucs/benett-harness/internal/permission"
	"github.com/eddyszucs/benett-harness/internal/provider"
	"github.com/eddyszucs/benett-harness/internal/session"
	"github.com/eddyszucs/benett-harness/internal/tools"
)

// writeAttachmentFile writes a file into a throwaway directory.
func writeAttachmentFile(t *testing.T, dir, name string, data []byte) {
	t.Helper()
	full := filepath.Join(dir, filepath.FromSlash(name))
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(full, data, 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestParseReferences(t *testing.T) {
	tests := []struct {
		name   string
		prompt string
		want   []Reference
	}{
		{
			name:   "plain text has no references",
			prompt: "explain the parser",
			want:   nil,
		},
		{
			name:   "a file reference",
			prompt: "look at @a.go please",
			want: []Reference{
				{Ref: "@a.go", Path: "a.go"},
			},
		},
		{
			name:   "an email is not a reference",
			prompt: "mail user@example.com about it",
			want:   nil,
		},
		{
			name:   "a lone at sign is not a reference",
			prompt: "ping @ here",
			want:   nil,
		},
		{
			name:   "a closed range",
			prompt: "@src/auth.ts#20-45",
			want: []Reference{
				{Ref: "@src/auth.ts#20-45", Path: "src/auth.ts", HasRange: true, LineStart: 20, LineEnd: 45},
			},
		},
		{
			name:   "a single line",
			prompt: "@a.go#7",
			want: []Reference{
				{Ref: "@a.go#7", Path: "a.go", HasRange: true, LineStart: 7, LineEnd: 7},
			},
		},
		{
			name:   "an open range",
			prompt: "@a.go#9-",
			want: []Reference{
				{Ref: "@a.go#9-", Path: "a.go", HasRange: true, LineStart: 9, OpenEnd: true},
			},
		},
		{
			name:   "a trailing hash is part of the path",
			prompt: "@a.go#",
			want: []Reference{
				{Ref: "@a.go#", Path: "a.go#"},
			},
		},
		{
			name:   "a range that starts at zero is invalid",
			prompt: "@a.go#0-2",
			want: []Reference{
				{Ref: "@a.go#0-2", Path: "a.go", HasRange: true, BadRange: true},
			},
		},
		{
			name:   "a reversed range is invalid",
			prompt: "@a.go#5-2",
			want: []Reference{
				{Ref: "@a.go#5-2", Path: "a.go", HasRange: true, BadRange: true},
			},
		},
		{
			name:   "a range with two dashes is invalid",
			prompt: "@a.go#1-2-3",
			want: []Reference{
				{Ref: "@a.go#1-2-3", Path: "a.go", HasRange: true, BadRange: true},
			},
		},
		{
			name:   "a range without digits is invalid",
			prompt: "@a.go#x",
			want: []Reference{
				{Ref: "@a.go#x", Path: "a.go", HasRange: true, BadRange: true},
			},
		},
		{
			name:   "a trailing period is not part of the path",
			prompt: "Look at @shot.png. What color is it?",
			want: []Reference{
				{Ref: "@shot.png.", Path: "shot.png"},
			},
		},
		{
			name:   "a mid-sentence comma is not part of the path",
			prompt: "@notes.txt, and then @a.txt",
			want: []Reference{
				{Ref: "@notes.txt,", Path: "notes.txt"},
				{Ref: "@a.txt", Path: "a.txt"},
			},
		},
		{
			name:   "a range followed by a period still parses",
			prompt: "see @x.go#20-45.",
			want: []Reference{
				{Ref: "@x.go#20-45.", Path: "x.go", HasRange: true, LineStart: 20, LineEnd: 45},
			},
		},
		{
			name:   "a single line followed by a period still parses",
			prompt: "@x.go#20.",
			want: []Reference{
				{Ref: "@x.go#20.", Path: "x.go", HasRange: true, LineStart: 20, LineEnd: 20},
			},
		},
		{
			name:   "repeated punctuation is stripped",
			prompt: "@a.txt!!",
			want: []Reference{
				{Ref: "@a.txt!!", Path: "a.txt"},
			},
		},
		{
			name:   "a token of punctuation only is not a reference",
			prompt: "see @. and @... here",
			want:   nil,
		},
		{
			name:   "a closing parenthesis is not stripped",
			prompt: "see @x.go)",
			want: []Reference{
				{Ref: "@x.go)", Path: "x.go)"},
			},
		},
		{
			name:   "a wrapped reference is not a reference",
			prompt: "(@x.go)",
			want:   nil,
		},
		{
			name:   "several references keep their order",
			prompt: "fix @src/a.ts#1-2 and @b.txt\n@dir",
			want: []Reference{
				{Ref: "@src/a.ts#1-2", Path: "src/a.ts", HasRange: true, LineStart: 1, LineEnd: 2},
				{Ref: "@b.txt", Path: "b.txt"},
				{Ref: "@dir", Path: "dir"},
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := ParseReferences(tc.prompt)
			if len(got) != len(tc.want) {
				t.Fatalf("got %d references %+v, want %d", len(got), got, len(tc.want))
			}
			for i, want := range tc.want {
				g := got[i]
				if g.Ref != want.Ref || g.Path != want.Path || g.HasRange != want.HasRange ||
					g.BadRange != want.BadRange || g.LineStart != want.LineStart ||
					g.LineEnd != want.LineEnd || g.OpenEnd != want.OpenEnd {
					t.Errorf("reference %d = %+v, want %+v", i, g, want)
				}
			}
		})
	}
}

func TestParseReferencesRecordsPositions(t *testing.T) {
	refs := ParseReferences("fix @a.go#2 now")
	if len(refs) != 1 {
		t.Fatalf("got %d references, want 1", len(refs))
	}
	if refs[0].Start != 4 || refs[0].End != 11 {
		t.Errorf("positions = %d..%d, want 4..11", refs[0].Start, refs[0].End)
	}
}

func TestExpandAttachmentsText(t *testing.T) {
	dir := t.TempDir()
	writeAttachmentFile(t, dir, "a.txt", []byte("l1\nl2\nl3\nl4\nl5\n"))

	tests := []struct {
		name     string
		ref      string
		wantText string
		wantProb string
	}{
		{
			name:     "the whole file",
			ref:      "@a.txt",
			wantText: "<file path=\"a.txt\">\nl1\nl2\nl3\nl4\nl5\n</file>",
		},
		{
			name:     "a closed range",
			ref:      "@a.txt#2-4",
			wantText: "<file path=\"a.txt\" lines=\"2-4\">\nl2\nl3\nl4\n</file>",
		},
		{
			name:     "a single line",
			ref:      "@a.txt#3",
			wantText: "<file path=\"a.txt\" lines=\"3-3\">\nl3\n</file>",
		},
		{
			name:     "an open range",
			ref:      "@a.txt#4-",
			wantText: "<file path=\"a.txt\" lines=\"4-5\">\nl4\nl5\n</file>",
		},
		{
			name:     "a range past the end is clamped",
			ref:      "@a.txt#9-99",
			wantText: "<file path=\"a.txt\" lines=\"5-5\">\nl5\n</file>",
			wantProb: "clamped",
		},
		{
			name:     "an invalid range attaches nothing",
			ref:      "@a.txt#bad",
			wantProb: "invalid line range",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			blocks, reports, err := ExpandAttachments(context.Background(), dir, "read "+tc.ref, nil)
			if err != nil {
				t.Fatalf("ExpandAttachments: %v", err)
			}
			if len(reports) != 1 {
				t.Fatalf("got %d reports, want 1: %+v", len(reports), reports)
			}
			if tc.wantProb != "" && !strings.Contains(reports[0].Problem, tc.wantProb) {
				t.Errorf("problem = %q, want it to contain %q", reports[0].Problem, tc.wantProb)
			}
			if tc.wantProb == "" && reports[0].Problem != "" {
				t.Errorf("problem = %q, want none", reports[0].Problem)
			}
			if tc.wantText == "" {
				if len(blocks) != 0 {
					t.Fatalf("got %d blocks, want none", len(blocks))
				}
				return
			}
			if len(blocks) != 1 || blocks[0].Type != provider.BlockText {
				t.Fatalf("blocks = %+v, want one text block", blocks)
			}
			if blocks[0].Text != tc.wantText {
				t.Errorf("block = %q, want %q", blocks[0].Text, tc.wantText)
			}
		})
	}
}

func TestExpandAttachmentsStripsTrailingPunctuation(t *testing.T) {
	dir := t.TempDir()
	png := []byte{0x89, 'P', 'N', 'G'}
	writeAttachmentFile(t, dir, "shot.png", png)
	writeAttachmentFile(t, dir, "notes.txt", []byte("a note\n"))
	writeAttachmentFile(t, dir, "x.go", []byte("one\ntwo\nthree\n"))

	prompt := "Look at @shot.png. See @notes.txt, and @x.go#2-3."
	blocks, reports, err := ExpandAttachments(context.Background(), dir, prompt, nil)
	if err != nil {
		t.Fatalf("ExpandAttachments: %v", err)
	}
	if len(blocks) != 3 {
		t.Fatalf("got %d blocks, want 3: %+v", len(blocks), reports)
	}
	if blocks[0].Type != provider.BlockImage || blocks[0].Text != "shot.png" {
		t.Errorf("the image block = %+v, want shot.png", blocks[0])
	}
	if blocks[1].Type != provider.BlockText || blocks[1].Text != "<file path=\"notes.txt\">\na note\n</file>" {
		t.Errorf("the text block = %+v, want notes.txt", blocks[1])
	}
	if blocks[2].Type != provider.BlockText || blocks[2].Text != "<file path=\"x.go\" lines=\"2-3\">\ntwo\nthree\n</file>" {
		t.Errorf("the ranged block = %+v, want x.go lines 2-3", blocks[2])
	}
	wantPaths := []string{"shot.png", "notes.txt", "x.go"}
	for i, want := range wantPaths {
		if reports[i].Path != want {
			t.Errorf("report %d path = %q, want the stripped path %q", i, reports[i].Path, want)
		}
		if reports[i].Problem != "" {
			t.Errorf("report %d problem = %q, want none", i, reports[i].Problem)
		}
	}
}

func TestExpandAttachmentsMissingAndBinary(t *testing.T) {
	dir := t.TempDir()
	writeAttachmentFile(t, dir, "bin.dat", []byte("abc\x00def"))

	blocks, reports, err := ExpandAttachments(context.Background(), dir, "@missing.txt and @bin.dat", nil)
	if err != nil {
		t.Fatalf("ExpandAttachments: %v", err)
	}
	if len(blocks) != 0 {
		t.Fatalf("got %d blocks, want none", len(blocks))
	}
	if len(reports) != 2 {
		t.Fatalf("got %d reports, want 2", len(reports))
	}
	if reports[0].Problem != "not found" {
		t.Errorf("the missing problem = %q, want not found", reports[0].Problem)
	}
	if !strings.Contains(reports[1].Problem, "binary file") {
		t.Errorf("the binary problem = %q, want a binary-file problem", reports[1].Problem)
	}
}

func TestExpandAttachmentsTruncatesAtALineBoundary(t *testing.T) {
	dir := t.TempDir()
	var b strings.Builder
	for i := 0; i < 500; i++ {
		fmt.Fprintf(&b, "line %03d %s\n", i, strings.Repeat("x", 80))
	}
	writeAttachmentFile(t, dir, "big.txt", []byte(b.String()))

	blocks, reports, err := ExpandAttachments(context.Background(), dir, "@big.txt", nil)
	if err != nil {
		t.Fatalf("ExpandAttachments: %v", err)
	}
	if len(blocks) != 1 {
		t.Fatalf("got %d blocks, want 1", len(blocks))
	}
	text := blocks[0].Text
	if !strings.Contains(text, "… (truncated)") {
		t.Errorf("the block has no truncation marker: %.120q", text)
	}
	if !strings.Contains(text, `<file path="big.txt" lines="1-`) {
		t.Errorf("the block has no lines attribute: %.120q", text)
	}
	// The content before the marker is the capped lines only.
	content := strings.TrimSuffix(strings.TrimPrefix(text, `<file path="big.txt" lines="`), "</file>")
	if len(content) > MaxAttachmentFileBytes+256 {
		t.Errorf("the block is %d bytes, want about the %d byte cap", len(content), MaxAttachmentFileBytes)
	}
	if reports[0].Lines == "" {
		t.Error("the report has no lines label for a truncated file")
	}
}

func TestExpandAttachmentsDirectoryListing(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "pkg", "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeAttachmentFile(t, dir, "pkg/b.txt", []byte("b"))
	writeAttachmentFile(t, dir, "pkg/a.txt", []byte("a"))

	blocks, _, err := ExpandAttachments(context.Background(), dir, "@pkg", nil)
	if err != nil {
		t.Fatalf("ExpandAttachments: %v", err)
	}
	if len(blocks) != 1 {
		t.Fatalf("got %d blocks, want 1", len(blocks))
	}
	want := "<file path=\"pkg\" type=\"directory\">\nsub/\na.txt\nb.txt\n</file>"
	if blocks[0].Text != want {
		t.Errorf("block = %q, want %q", blocks[0].Text, want)
	}

	many := filepath.Join(dir, "many")
	if err := os.MkdirAll(many, 0o755); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < maxDirectoryEntries+5; i++ {
		writeAttachmentFile(t, dir, fmt.Sprintf("many/f%03d.txt", i), []byte("x"))
	}
	blocks, _, err = ExpandAttachments(context.Background(), dir, "@many", nil)
	if err != nil {
		t.Fatalf("ExpandAttachments: %v", err)
	}
	if len(blocks) != 1 {
		t.Fatalf("got %d blocks, want 1", len(blocks))
	}
	if !strings.Contains(blocks[0].Text, "… (5 more entries)") {
		t.Errorf("the listing has no truncation marker:\n%s", blocks[0].Text)
	}
}

func TestExpandAttachmentsImages(t *testing.T) {
	dir := t.TempDir()
	png := []byte{0x89, 'P', 'N', 'G', 0x0d, 0x0a, 0x1a, 0x0a}
	writeAttachmentFile(t, dir, "shot.png", png)
	writeAttachmentFile(t, dir, "PIC.JPEG", []byte("jpeg"))
	writeAttachmentFile(t, dir, "anim.gif", []byte("gif"))
	writeAttachmentFile(t, dir, "pic.webp", []byte("webp"))

	blocks, reports, err := ExpandAttachments(context.Background(), dir, "@shot.png", nil)
	if err != nil {
		t.Fatalf("ExpandAttachments: %v", err)
	}
	if len(blocks) != 1 || blocks[0].Type != provider.BlockImage {
		t.Fatalf("blocks = %+v, want one image block", blocks)
	}
	if blocks[0].MediaType != "image/png" {
		t.Errorf("media type = %q, want image/png", blocks[0].MediaType)
	}
	if string(blocks[0].Data) != string(png) {
		t.Errorf("data = %v, want the file bytes", blocks[0].Data)
	}
	if blocks[0].Text != "shot.png" {
		t.Errorf("the block path = %q, want shot.png", blocks[0].Text)
	}
	if !reports[0].Image || reports[0].Bytes != len(png) {
		t.Errorf("report = %+v, want an image of %d bytes", reports[0], len(png))
	}

	cases := map[string]string{
		"@PIC.JPEG": "image/jpeg",
		"@anim.gif": "image/gif",
		"@pic.webp": "image/webp",
	}
	for ref, want := range cases {
		blocks, _, err := ExpandAttachments(context.Background(), dir, ref, nil)
		if err != nil {
			t.Fatalf("ExpandAttachments(%s): %v", ref, err)
		}
		if len(blocks) != 1 || blocks[0].MediaType != want {
			t.Errorf("%s: blocks = %+v, want media type %s", ref, blocks, want)
		}
	}
}

func TestExpandAttachmentsDeniesASensitivePath(t *testing.T) {
	dir := t.TempDir()
	writeAttachmentFile(t, dir, "id_rsa", []byte("private credential material\n"))

	var asked []string
	deny := func(path string) bool {
		asked = append(asked, path)
		return strings.HasSuffix(path, "id_rsa")
	}
	blocks, reports, err := ExpandAttachments(context.Background(), dir, "read @id_rsa", deny)
	if err != nil {
		t.Fatalf("ExpandAttachments: %v", err)
	}
	if len(blocks) != 0 {
		t.Fatalf("got %d blocks, want none for a sensitive path", len(blocks))
	}
	if len(reports) != 1 {
		t.Fatalf("got %d reports, want 1", len(reports))
	}
	if reports[0].Problem != "sensitive path" {
		t.Errorf("problem = %q, want sensitive path", reports[0].Problem)
	}
	if len(asked) != 1 || !strings.HasSuffix(asked[0], "id_rsa") {
		t.Errorf("denySensitive was asked with %v, want the resolved path", asked)
	}
}

func TestExpandAttachmentsRejectsAnOversizedTextFile(t *testing.T) {
	dir := t.TempDir()
	full := filepath.Join(dir, "huge.txt")
	f, err := os.Create(full)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Truncate(maxAttachmentReadBytes + 1); err != nil {
		f.Close()
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}

	blocks, reports, err := ExpandAttachments(context.Background(), dir, "@huge.txt", nil)
	if err != nil {
		t.Fatalf("ExpandAttachments: %v", err)
	}
	if len(blocks) != 0 {
		t.Fatalf("got %d blocks, want none", len(blocks))
	}
	if len(reports) != 1 {
		t.Fatalf("got %d reports, want 1", len(reports))
	}
	if !strings.Contains(reports[0].Problem, "file too large") || !strings.Contains(reports[0].Problem, "cap 16 MiB") {
		t.Errorf("problem = %q, want the text size cap problem", reports[0].Problem)
	}
}

func TestExpandAttachmentsRejectsAnOversizedImage(t *testing.T) {
	dir := t.TempDir()
	full := filepath.Join(dir, "huge.png")
	f, err := os.Create(full)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Truncate(MaxImageBytes + 1); err != nil {
		f.Close()
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}

	blocks, reports, err := ExpandAttachments(context.Background(), dir, "@huge.png", nil)
	if err != nil {
		t.Fatalf("ExpandAttachments: %v", err)
	}
	if len(blocks) != 0 {
		t.Fatalf("got %d blocks, want none", len(blocks))
	}
	if !strings.Contains(reports[0].Problem, "image too large") || !strings.Contains(reports[0].Problem, "cap 10 MiB") {
		t.Errorf("problem = %q, want the image cap problem", reports[0].Problem)
	}
}

func TestExpandAttachmentsTotalBudget(t *testing.T) {
	dir := t.TempDir()
	content := []byte(strings.Repeat("a", 30000))
	names := []string{"one.txt", "two.txt", "three.txt", "four.txt", "five.txt", "six.txt"}
	for _, name := range names {
		writeAttachmentFile(t, dir, name, content)
	}

	prompt := ""
	for _, name := range names {
		prompt += "@" + name + " "
	}
	blocks, reports, err := ExpandAttachments(context.Background(), dir, prompt, nil)
	if err != nil {
		t.Fatalf("ExpandAttachments: %v", err)
	}
	if len(blocks) != 4 {
		t.Fatalf("got %d blocks, want 4 before the budget is spent", len(blocks))
	}
	for i := 4; i < len(reports); i++ {
		if reports[i].Problem != "attachment budget exceeded" {
			t.Errorf("report %d problem = %q, want the budget problem", i, reports[i].Problem)
		}
	}
}

func TestExpandAttachmentsRedactsCredentials(t *testing.T) {
	dir := t.TempDir()
	// The credential shape is assembled at run time: a test fixture never
	// spells one out.
	secret := "sk-" + "proj-" + strings.Repeat("Ab3", 8)
	writeAttachmentFile(t, dir, "config.txt", []byte("key="+secret+"\nname=demo\n"))

	blocks, _, err := ExpandAttachments(context.Background(), dir, "@config.txt", nil)
	if err != nil {
		t.Fatalf("ExpandAttachments: %v", err)
	}
	if len(blocks) != 1 {
		t.Fatalf("got %d blocks, want 1", len(blocks))
	}
	if strings.Contains(blocks[0].Text, secret) {
		t.Error("the attachment block carries the credential")
	}
	if !strings.Contains(blocks[0].Text, session.Redacted) {
		t.Errorf("the attachment block = %q, want the redaction marker", blocks[0].Text)
	}
}

func TestResolveReferencePath(t *testing.T) {
	home := func() (string, error) { return "/home/tester", nil }

	tests := []struct {
		name    string
		workDir string
		path    string
		want    string
	}{
		{
			name:    "a relative path resolves under the working directory",
			workDir: filepath.Join("work", "project"),
			path:    "src/auth.ts",
			want:    filepath.Join("work", "project", "src", "auth.ts"),
		},
		{
			name:    "a home path expands",
			workDir: filepath.Join("work", "project"),
			path:    "~/notes/todo.txt",
			want:    filepath.Join("/home/tester", "notes", "todo.txt"),
		},
		{
			name:    "a bare tilde is the home directory",
			workDir: filepath.Join("work", "project"),
			path:    "~",
			want:    filepath.Join("/home/tester"),
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := resolveReferencePath(tc.workDir, tc.path, home); got != tc.want {
				t.Errorf("resolved = %q, want %q", got, tc.want)
			}
		})
	}

	abs := filepath.Join(t.TempDir(), "outside.txt")
	if got := resolveReferencePath(t.TempDir(), abs, home); got != abs {
		t.Errorf("an absolute path = %q, want it kept as typed %q", got, abs)
	}
}

func TestExpandAttachmentsExpandsHome(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	writeAttachmentFile(t, home, "note.txt", []byte("from home\n"))

	work := t.TempDir()
	blocks, reports, err := ExpandAttachments(context.Background(), work, "@~/note.txt", nil)
	if err != nil {
		t.Fatalf("ExpandAttachments: %v", err)
	}
	if len(blocks) != 1 {
		t.Fatalf("got %d blocks, want 1: %+v", len(blocks), reports)
	}
	if !strings.Contains(blocks[0].Text, "from home") {
		t.Errorf("block = %q, want the content of the home file", blocks[0].Text)
	}
	if !strings.Contains(blocks[0].Text, `<file path="~/note.txt">`) {
		t.Errorf("block = %q, want the typed path in the attribute", blocks[0].Text)
	}
}

// attachmentLoop returns a loop over a throwaway working directory with a
// text file and an image in it.
func attachmentLoop(t *testing.T, prov provider.Provider, recorder Recorder) (*Loop, string, []byte) {
	t.Helper()

	dir := t.TempDir()
	writeAttachmentFile(t, dir, "a.txt", []byte("one\ntwo\nthree\nfour\n"))
	png := []byte{0x89, 'P', 'N', 'G', 0x0d, 0x0a, 0x1a, 0x0a}
	writeAttachmentFile(t, dir, "shot.png", png)

	loop := New(Options{
		Provider:   prov,
		Tools:      tools.NewRegistry(),
		Permission: fixedManager{decision: permission.Allow},
		WorkDir:    dir,
		Recorder:   recorder,
	})
	return loop, dir, png
}

func TestLoopExpandsAttachmentsIntoTheUserMessage(t *testing.T) {
	prov := &fakeProvider{responses: []*provider.Response{textResponse("done")}}
	loop, _, png := attachmentLoop(t, prov, nil)
	prompt := "look at @a.txt#2-3 and @shot.png"

	if _, err := loop.Run(context.Background(), prompt); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(prov.requests) != 1 {
		t.Fatalf("the model was called %d times, want once", len(prov.requests))
	}

	content := prov.requests[0].Messages[0].Content
	if len(content) != 3 {
		t.Fatalf("the user message has %d blocks, want 3: %+v", len(content), content)
	}
	if content[0].Type != provider.BlockText || content[0].Text != prompt {
		t.Errorf("the first block = %+v, want the prompt intact", content[0])
	}
	if content[1].Type != provider.BlockText || content[1].Text != "<file path=\"a.txt\" lines=\"2-3\">\ntwo\nthree\n</file>" {
		t.Errorf("the file block = %+v, want lines 2-3 of a.txt", content[1])
	}
	if content[2].Type != provider.BlockImage || content[2].MediaType != "image/png" || string(content[2].Data) != string(png) {
		t.Errorf("the image block = %+v, want the png bytes", content[2])
	}
}

func TestLoopAttachesAnImageReferenceAtTheEndOfASentence(t *testing.T) {
	prov := &fakeProvider{responses: []*provider.Response{textResponse("blue")}}
	loop, _, png := attachmentLoop(t, prov, nil)
	prompt := "Look at @shot.png. What color is it?"

	if _, err := loop.Run(context.Background(), prompt); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(prov.requests) != 1 {
		t.Fatalf("the model was called %d times, want once", len(prov.requests))
	}

	content := prov.requests[0].Messages[0].Content
	if len(content) != 2 {
		t.Fatalf("the user message has %d blocks, want the prompt and the image: %+v", len(content), content)
	}
	if content[0].Type != provider.BlockText || content[0].Text != prompt {
		t.Errorf("the first block = %+v, want the prompt as typed", content[0])
	}
	if content[1].Type != provider.BlockImage || content[1].MediaType != "image/png" || string(content[1].Data) != string(png) {
		t.Errorf("the second block = %+v, want the image block", content[1])
	}
}

func TestLoopRecordsImagesAsPlaceholders(t *testing.T) {
	prov := &fakeProvider{responses: []*provider.Response{textResponse("done")}}
	rec := &recordingRecorder{}
	loop, _, png := attachmentLoop(t, prov, rec)

	if _, err := loop.Run(context.Background(), "see @shot.png and @a.txt"); err != nil {
		t.Fatalf("Run: %v", err)
	}

	var user *session.Event
	for i := range rec.events {
		if rec.events[i].Type == session.EventUserMessage {
			user = &rec.events[i]
			break
		}
	}
	if user == nil || user.Message == nil {
		t.Fatal("the transcript holds no user message")
	}
	if len(user.Message.Blocks) != 3 {
		t.Fatalf("the recorded blocks = %v, want prompt, image placeholder and file block", user.Message.Blocks)
	}
	want := fmt.Sprintf(`<image path="shot.png" media_type="image/png" bytes="%d">`, len(png))
	if user.Message.Blocks[1] != want {
		t.Errorf("the image placeholder = %q, want %q", user.Message.Blocks[1], want)
	}
	encoded := base64.StdEncoding.EncodeToString(png)
	for _, block := range user.Message.Blocks {
		if strings.Contains(block, encoded) {
			t.Errorf("the recorded block carries the image bytes: %q", block)
		}
	}

	// The live conversation keeps the real image block.
	live := loop.Messages()[0].Content
	if len(live) != 3 || live[1].Type != provider.BlockImage {
		t.Errorf("the live user message = %+v, want the image block kept", live)
	}
}

func TestSideQuestionIsNotExpanded(t *testing.T) {
	prov := &fakeProvider{responses: []*provider.Response{textResponse("an aside")}}
	loop, _, _ := attachmentLoop(t, prov, nil)

	if _, err := loop.Run(context.Background(), "/btw what is in @a.txt#1-2"); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(prov.requests) != 1 {
		t.Fatalf("the provider was called %d times, want once", len(prov.requests))
	}

	messages := prov.requests[0].Messages
	if len(messages) != 1 {
		t.Fatalf("the aside carries %d messages, want 1", len(messages))
	}
	content := messages[0].Content
	if len(content) != 1 || content[0].Type != provider.BlockText {
		t.Fatalf("the aside content = %+v, want one text block", content)
	}
	if content[0].Text != "what is in @a.txt#1-2" {
		t.Errorf("the aside text = %q, want the question verbatim", content[0].Text)
	}
	if len(loop.Messages()) != 0 {
		t.Error("the aside joined the conversation")
	}
}

func TestSkillPromptExpandsReferences(t *testing.T) {
	prov := &fakeProvider{responses: []*provider.Response{textResponse("done")}}
	loop, _, _ := attachmentLoop(t, prov, nil)
	loop.skills = skillRegistry(t, "review", "---\nname: review\ndescription: Review a diff\n---\n\nLook at every hunk.\n")

	if _, err := loop.Run(context.Background(), "/review @a.txt#1-2"); err != nil {
		t.Fatalf("Run: %v", err)
	}

	req := prov.requests[0]
	if !strings.Contains(trailingTextOf(req), "<arguments>@a.txt#1-2</arguments>") {
		t.Errorf("the trailing block = %q, want the arguments with the @token", trailingTextOf(req))
	}
	content := req.Messages[0].Content
	if len(content) != 3 {
		t.Fatalf("the user message has %d blocks, want prompt, attachment and the trailing skill block: %+v", len(content), content)
	}
	if content[0].Text != "/review @a.txt#1-2" {
		t.Errorf("the user text = %q, want the prompt as typed", content[0].Text)
	}
	if content[1].Type != provider.BlockText || !strings.Contains(content[1].Text, `<file path="a.txt" lines="1-2">`) {
		t.Errorf("the attachment block = %+v, want lines 1-2 of a.txt", content[1])
	}
}

func TestCommandPromptDoesNotExpandReferences(t *testing.T) {
	prov := &fakeProvider{responses: []*provider.Response{textResponse("done")}}
	loop, _, _ := attachmentLoop(t, prov, nil)
	loop.commands = commandRegistry(t, "check", "---\nname: check\ndescription: Check\n---\n\ninspect @a.txt#2\n")

	if _, err := loop.Run(context.Background(), "/check"); err != nil {
		t.Fatalf("Run: %v", err)
	}

	// The expanded body of a command is command-internal: its @-references
	// stay plain text and never attach a file.
	content := prov.requests[0].Messages[0].Content
	if len(content) != 1 {
		t.Fatalf("the user message has %d blocks, want 1: %+v", len(content), content)
	}
	if content[0].Type != provider.BlockText || content[0].Text != "inspect @a.txt#2" {
		t.Errorf("the user message = %+v, want the command body as plain text", content[0])
	}
}

// sensitiveManager is a permission manager that also refuses a sensitive
// read path, like the policy of the session.
type sensitiveManager struct {
	fixedManager
	sensitive func(path string) bool
}

func (m sensitiveManager) SensitiveReadPath(path string) bool {
	return m.sensitive != nil && m.sensitive(path)
}

func TestLoopAttachmentExpansionRespectsSensitivePaths(t *testing.T) {
	dir := t.TempDir()
	writeAttachmentFile(t, dir, "secret.txt", []byte("credential material\n"))
	prov := &fakeProvider{responses: []*provider.Response{textResponse("done")}}
	loop := New(Options{
		Provider: prov,
		Tools:    tools.NewRegistry(),
		Permission: sensitiveManager{
			fixedManager: fixedManager{decision: permission.Allow},
			sensitive:    func(path string) bool { return strings.HasSuffix(path, "secret.txt") },
		},
		WorkDir: dir,
	})

	if _, err := loop.Run(context.Background(), "read @secret.txt"); err != nil {
		t.Fatalf("Run: %v", err)
	}
	content := prov.requests[0].Messages[0].Content
	if len(content) != 1 || content[0].Text != "read @secret.txt" {
		t.Fatalf("the user message = %+v, want only the prompt text for a sensitive path", content)
	}
}

func TestDelegatedLoopDoesNotExpandAttachments(t *testing.T) {
	dir := t.TempDir()
	writeAttachmentFile(t, dir, "a.txt", []byte("child-readable\n"))
	prov := &fakeProvider{responses: []*provider.Response{textResponse("done")}}
	loop := New(Options{
		Provider:   prov,
		Tools:      tools.NewRegistry(),
		Permission: fixedManager{decision: permission.Allow},
		WorkDir:    dir,
		Delegated:  true,
	})

	if _, err := loop.Run(context.Background(), "read @a.txt"); err != nil {
		t.Fatalf("Run: %v", err)
	}
	content := prov.requests[0].Messages[0].Content
	if len(content) != 1 || content[0].Type != provider.BlockText || content[0].Text != "read @a.txt" {
		t.Fatalf("the child brief = %+v, want plain text without attachments", content)
	}
}

func TestScheduledRunDoesNotExpandAttachments(t *testing.T) {
	dir := t.TempDir()
	writeAttachmentFile(t, dir, "a.txt", []byte("scheduled-readable\n"))
	now := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)
	prov := &fakeProvider{responses: []*provider.Response{textResponse("done")}}
	sched := newManualScheduler(&now)
	New(Options{
		Provider:   prov,
		Tools:      tools.NewRegistry(),
		Permission: fixedManager{decision: permission.Allow},
		WorkDir:    dir,
		Scheduler:  sched,
	})
	if _, err := sched.CreateSchedule(tools.ScheduleSpec{
		Kind:     "interval",
		Prompt:   "look at @a.txt",
		Interval: 5 * time.Minute,
	}); err != nil {
		t.Fatalf("CreateSchedule: %v", err)
	}

	now = now.Add(5 * time.Minute)
	sched.tick()
	sched.Stop()

	if len(prov.requests) != 1 {
		t.Fatalf("the provider was called %d times, want 1", len(prov.requests))
	}
	content := prov.requests[0].Messages[0].Content
	if len(content) != 1 || content[0].Type != provider.BlockText || content[0].Text != "[scheduled 1] look at @a.txt" {
		t.Fatalf("the scheduled prompt = %+v, want plain text without attachments", content)
	}
}

func TestCompactionHandlesImageBlocks(t *testing.T) {
	prov := &scriptedProvider{responses: []*provider.Response{
		withUsage(finalResponse("the first answer"), 600, 10),
		withUsage(finalResponse(headedSummary("THE SUMMARY")), 100, 20),
		withUsage(finalResponse("the second answer"), 200, 10),
	}}

	dir := t.TempDir()
	png := []byte{0x89, 'P', 'N', 'G'}
	writeAttachmentFile(t, dir, "shot.png", png)

	loop := New(Options{
		Provider:            prov,
		Permission:          allowAll{},
		Model:               "test-model",
		ContextWindow:       1000,
		CompactionThreshold: 0.5,
		KeepTail:            1,
		WorkDir:             dir,
	})

	if _, err := loop.Run(context.Background(), "look at @shot.png"); err != nil {
		t.Fatalf("the first Run: %v", err)
	}
	if _, err := loop.Run(context.Background(), "next question"); err != nil {
		t.Fatalf("the second Run: %v", err)
	}

	calls := summaryCalls(prov.requests)
	if len(calls) != 1 {
		t.Fatalf("got %d summary calls, want 1", len(calls))
	}
	// The summarization call is a fork of the parent request, so the
	// image block travels structured, with its placeholder text, to the
	// same model — it is not flattened into the rendered transcript any
	// more. The placeholder is what a text rendering of the block shows.
	want := fmt.Sprintf(`<image path="shot.png" media_type="image/png" bytes="%d">`, len(png))
	found := false
	for _, msg := range calls[0].Messages {
		for _, block := range msg.Content {
			if block.Type == provider.BlockImage && imagePlaceholder(block) == want {
				found = true
			}
		}
	}
	if !found {
		t.Errorf("the summarizer input carries no image block with placeholder %q", want)
	}
}
