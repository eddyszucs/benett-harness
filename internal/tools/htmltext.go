// The readable part of an HTML page.
//
// A page is markup and a model cannot use markup: it reads the text. The
// extraction keeps the title, the readable text and the links, and it drops
// the scripts, the styles and the navigation, which are the parts of a page
// that are not about what the page says.
//
// The parser is golang.org/x/net/html, the one the Go team maintains. The
// standard library has no HTML parser, and a regular expression over
// markup breaks on the first page that is not well formed.

package tools

import (
	"bytes"
	"regexp"
	"strings"

	"golang.org/x/net/html"
)

// droppedTags are the elements whose content is not part of the readable
// text of a page.
//
// The scripts and the styles are not text at all, and the navigation, the
// sidebar and the footer are the parts of a page that repeat on every page
// of a site: they crowd out the text the page is about.
//
// The head is not dropped: the title is in it, and the title is what says
// what the page is about.
var droppedTags = map[string]bool{
	"script":   true,
	"style":    true,
	"noscript": true,
	"template": true,
	"svg":      true,
	"canvas":   true,
	"iframe":   true,
	"nav":      true,
	"aside":    true,
	"footer":   true,
}

// blockTags are the elements that end a line of the readable text.
//
// Without them the text of a page arrives as one long line, and a model
// reads a line of ten thousand characters far worse than the same text in
// paragraphs.
var blockTags = map[string]bool{
	"address":    true,
	"article":    true,
	"blockquote": true,
	"br":         true,
	"dd":         true,
	"div":        true,
	"dl":         true,
	"dt":         true,
	"fieldset":   true,
	"figcaption": true,
	"figure":     true,
	"form":       true,
	"h1":         true,
	"h2":         true,
	"h3":         true,
	"h4":         true,
	"h5":         true,
	"h6":         true,
	"header":     true,
	"hr":         true,
	"li":         true,
	"main":       true,
	"ol":         true,
	"p":          true,
	"pre":        true,
	"section":    true,
	"table":      true,
	"tbody":      true,
	"td":         true,
	"tfoot":      true,
	"th":         true,
	"thead":      true,
	"tr":         true,
	"ul":         true,
}

// maxLinks is how many links of a page are returned.
//
// A page of a site with a navigation of a hundred entries has a hundred
// links, and the model reads the text of the page: the links are the
// navigation of the site, not the content of the page.
const maxLinks = 100

// htmlPage is the readable part of an HTML page.
type htmlPage struct {
	// Title is the title of the page.
	Title string

	// Text is the readable text of the page.
	Text string

	// Links are the links of the page, in the order they appear.
	Links []htmlLink
}

// htmlLink is one link of a page.
type htmlLink struct {
	// Text is the text of the link.
	Text string

	// Href is the target of the link.
	Href string
}

// parseHTML reads the readable part of an HTML page.
//
// The parser is forgiving: it reads a broken page as far as it can, and a
// page it cannot read at all is returned as it came, because a model can
// still use the text of a page it cannot parse.
func parseHTML(body []byte) htmlPage {
	doc, err := html.Parse(bytes.NewReader(body))
	if err != nil {
		return htmlPage{Text: normalizeText(string(body))}
	}

	var (
		page  htmlPage
		text  strings.Builder
		limit = maxLinks
	)

	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.ElementNode {
			name := strings.ToLower(n.Data)

			// The title is read before the head is dropped: it is the
			// one thing of the head that says what the page is about.
			if name == "title" {
				page.Title = normalizeSpace(nodeText(n))
				return
			}

			if droppedTags[name] {
				return
			}

			if name == "a" && limit > 0 {
				page.Links = append(page.Links, htmlLink{
					Text: normalizeSpace(nodeText(n)),
					Href: attribute(n, "href"),
				})
				limit--
			}

			if blockTags[name] {
				text.WriteByte('\n')
			}
			for child := n.FirstChild; child != nil; child = child.NextSibling {
				walk(child)
			}
			if blockTags[name] {
				text.WriteByte('\n')
			}
			return
		}

		if n.Type == html.TextNode {
			text.WriteString(n.Data)
			return
		}

		for child := n.FirstChild; child != nil; child = child.NextSibling {
			walk(child)
		}
	}
	walk(doc)

	page.Text = normalizeText(text.String())
	return page
}

// nodeText returns the text of a node and of its children.
func nodeText(n *html.Node) string {
	var b strings.Builder

	var walk func(*html.Node)
	walk = func(node *html.Node) {
		if node.Type == html.TextNode {
			b.WriteString(node.Data)
			return
		}
		if node.Type == html.ElementNode && droppedTags[strings.ToLower(node.Data)] {
			return
		}
		for child := node.FirstChild; child != nil; child = child.NextSibling {
			walk(child)
		}
	}
	walk(n)

	return b.String()
}

// attribute returns the value of an attribute of an element.
func attribute(n *html.Node, name string) string {
	for _, attr := range n.Attr {
		if strings.EqualFold(attr.Key, name) {
			return attr.Val
		}
	}
	return ""
}

// normalizeText turns the text of a page into lines.
//
// The runs of spaces become one space, the empty lines are dropped and the
// lines that are left are joined with a newline: the text of a page is read
// line by line, and a page with a hundred empty lines in it is a page that
// costs context for nothing.
func normalizeText(text string) string {
	lines := strings.Split(text, "\n")

	out := make([]string, 0, len(lines))
	for _, line := range lines {
		line = normalizeSpace(line)
		if line == "" {
			continue
		}
		out = append(out, line)
	}

	return strings.Join(out, "\n")
}

// normalizeSpace collapses the whitespace of a string into single spaces.
func normalizeSpace(text string) string {
	return strings.Join(strings.Fields(text), " ")
}

// The markers of the harness.
//
// The text of a page and the result of a search are written by a third
// party, and the model reads them. They arrive inside a marker of the
// harness, so that the model can tell the content of a third party from
// the instructions of the session. A third party may write the marker
// that closes the fence, to write what follows as if the harness had
// written it.

// NeutralizeFence stops a text of a third party from closing a marker of
// the harness.
//
// The harness closes the marker and never the text inside it, so a text
// that carries the closing marker is neutralized before it is written:
// the "<" becomes "&lt;" and the marker stays text. The case does not
// matter, because the model reads a marker as a marker and not as a tag
// of a document.
func NeutralizeFence(text string, markers ...string) string {
	for _, marker := range markers {
		if marker == "" {
			continue
		}

		pattern := regexp.MustCompile("(?i)" + regexp.QuoteMeta(marker))
		text = pattern.ReplaceAllLiteralString(text, "&lt;"+strings.TrimPrefix(marker, "<"))
	}

	return text
}
