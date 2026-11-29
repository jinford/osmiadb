package main

import (
	"bytes"
	"html"
	"regexp"
	"strconv"
	"strings"
	"unicode"

	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/extension"
)

// markdown parses and renders GitHub Flavored Markdown. Raw HTML is rendered
// as a comment, so every "<" in the output starts a tag or a comment.
var markdown = goldmark.New(goldmark.WithExtensions(extension.GFM))

var tag = regexp.MustCompile(`<[^>]*>`)

// headingText returns the text content of the rendered heading. This is the
// text that GitHub makes the anchor from. It holds the text of code spans,
// emphasis, and links, and it leaves out images and raw HTML tags.
func headingText(src []byte, h *ast.Heading) (string, error) {
	var b bytes.Buffer
	if err := markdown.Renderer().Render(&b, src, h); err != nil {
		return "", err
	}
	return html.UnescapeString(tag.ReplaceAllString(b.String(), "")), nil
}

// slug returns the anchor that GitHub makes from the text of a heading. It
// lowercases the text, removes every character that is not a letter, a mark,
// a decimal digit, a connector punctuation such as "_", a hyphen, or a space,
// and replaces each space with a hyphen.
func slug(s string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(s) {
		switch {
		case r == ' ':
			b.WriteByte('-')
		case r == '-' || unicode.In(r, unicode.L, unicode.Nl, unicode.Other_Alphabetic, unicode.M, unicode.Nd, unicode.Pc):
			b.WriteRune(r)
		}
	}
	return b.String()
}

// addAnchor adds the anchor of the next heading. When an earlier heading
// already has the anchor, it adds the first free one of "-1", "-2", and so on.
func (d *doc) addAnchor(base string) {
	a := base
	for n := 1; d.anchors[a]; n++ {
		a = base + "-" + strconv.Itoa(n)
	}
	d.anchors[a] = true
}
