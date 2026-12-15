package main

import (
	"html"
	"regexp"
	"strings"
)

var htmlToken = regexp.MustCompile(`(?s)<[^>]*>|[^<]+|<`)
var htmlHeading = regexp.MustCompile(`^h([1-6])$`)
var htmlHref = regexp.MustCompile(`(?i)\bhref\s*=\s*(?:"([^"]*)"|'([^']*)'|([^\s>]+))`)

// Deliberately limited converter: no execution, no network and no raw HTML.
// Preserves common headings, paragraphs, lists and links in readable Markdown.
func htmlMarkdown(raw string) string {
	raw = htmlNoise.ReplaceAllString(raw, " ")
	var out strings.Builder
	link := ""
	for _, tok := range htmlToken.FindAllString(raw, -1) {
		if !strings.HasPrefix(tok, "<") || tok == "<" {
			out.WriteString(html.UnescapeString(tok))
			continue
		}
		inner := strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(tok, "<"), ">"))
		closing := strings.HasPrefix(inner, "/")
		name := strings.ToLower(strings.TrimLeft(inner, "/"))
		fields := strings.Fields(name)
		if len(fields) == 0 {
			continue
		}
		name = fields[0]
		name = strings.TrimRight(name, "/")
		if h := htmlHeading.FindStringSubmatch(name); h != nil {
			if closing {
				out.WriteString("\n\n")
			} else {
				out.WriteString("\n\n" + strings.Repeat("#", int(h[1][0]-'0')) + " ")
			}
			continue
		}
		switch name {
		case "p", "div", "section", "article", "blockquote", "ul", "ol", "tr":
			out.WriteString("\n\n")
		case "br":
			out.WriteByte('\n')
		case "li":
			if !closing {
				out.WriteString("\n- ")
			}
		case "strong", "b":
			out.WriteString("**")
		case "em", "i":
			out.WriteString("*")
		case "code":
			out.WriteString("`")
		case "pre":
			out.WriteString("\n```\n")
		case "a":
			if !closing {
				link = ""
				if m := htmlHref.FindStringSubmatch(inner); m != nil {
					for _, v := range m[1:] {
						if v != "" {
							link = html.UnescapeString(v)
							break
						}
					}
				}
				if strings.HasPrefix(link, "https://") || strings.HasPrefix(link, "http://") {
					out.WriteString("[")
				} else {
					link = ""
				}
			} else if link != "" {
				out.WriteString("](" + strings.ReplaceAll(link, ")", "%29") + ")")
				link = ""
			}
		case "td", "th":
			if closing {
				out.WriteString(" | ")
			}
		}
	}
	var lines []string
	for _, line := range strings.Split(out.String(), "\n") {
		line = strings.TrimSpace(line)
		if line == "" && len(lines) > 0 && lines[len(lines)-1] == "" {
			continue
		}
		lines = append(lines, line)
	}
	return strings.TrimSpace(strings.Join(lines, "\n"))
}
