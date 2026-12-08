package api

import (
	"fmt"
	"net/url"
	"strings"

	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"
)

var newsAllowedTags = map[string]bool{
	"a": true, "b": true, "big": true, "blockquote": true, "br": true,
	"caption": true, "center": true, "code": true, "col": true, "colgroup": true,
	"del": true, "div": true, "em": true, "font": true, "h1": true, "h2": true,
	"h3": true, "h4": true, "h5": true, "h6": true, "hr": true, "i": true,
	"img": true, "ins": true, "li": true, "mark": true, "ol": true, "p": true,
	"pre": true, "s": true, "small": true, "span": true, "strike": true,
	"strong": true, "sub": true, "sup": true, "table": true, "tbody": true,
	"td": true, "tfoot": true, "th": true, "thead": true, "tr": true, "u": true,
	"ul": true,
}

var newsDroppedTags = map[string]bool{
	"applet": true, "base": true, "button": true, "embed": true, "form": true,
	"frame": true, "frameset": true, "iframe": true, "input": true, "link": true,
	"math": true, "meta": true, "noscript": true, "object": true, "option": true,
	"script": true, "select": true, "style": true, "svg": true, "template": true,
	"textarea": true, "title": true,
}

var newsGlobalAttrs = map[string]bool{
	"title": true, "style": true,
}

var newsTagAttrs = map[string]map[string]bool{
	"a":     {"href": true, "target": true, "rel": true},
	"img":   {"src": true, "alt": true, "width": true, "height": true},
	"td":    {"colspan": true, "rowspan": true, "align": true, "valign": true, "width": true},
	"th":    {"colspan": true, "rowspan": true, "align": true, "valign": true, "width": true},
	"table": {"border": true, "cellpadding": true, "cellspacing": true, "width": true},
	"ol":    {"start": true, "type": true},
	"li":    {"value": true},
	"font":  {"color": true, "size": true, "face": true},
}

var newsAllowedStyles = map[string]bool{
	"color": true, "background-color": true, "text-align": true,
	"font-weight": true, "font-style": true, "font-size": true,
	"font-family": true, "text-decoration": true, "line-height": true,
	"margin": true, "margin-top": true, "margin-right": true,
	"margin-bottom": true, "margin-left": true,
	"padding": true, "padding-top": true, "padding-right": true,
	"padding-bottom": true, "padding-left": true,
	"border": true, "border-top": true, "border-right": true,
	"border-bottom": true, "border-left": true,
	"width": true, "max-width": true, "height": true, "vertical-align": true,
	"white-space": true, "word-break": true, "overflow-wrap": true,
}

// sanitizeNewsHTML 只保留新闻展示需要的标签和属性，去掉脚本、事件处理器和危险 URL。
func sanitizeNewsHTML(input string) (string, error) {
	context := &html.Node{Type: html.ElementNode, Data: "div", DataAtom: atom.Div}
	nodes, err := html.ParseFragment(strings.NewReader(input), context)
	if err != nil {
		return "", fmt.Errorf("解析新闻 HTML 失败: %w", err)
	}

	root := &html.Node{Type: html.ElementNode, Data: "div"}
	for _, node := range nodes {
		root.AppendChild(node)
	}
	sanitizeNewsChildren(root)

	var out strings.Builder
	for child := root.FirstChild; child != nil; child = child.NextSibling {
		if err := html.Render(&out, child); err != nil {
			return "", fmt.Errorf("输出新闻 HTML 失败: %w", err)
		}
	}
	return out.String(), nil
}

func sanitizeNewsNode(n *html.Node) {
	switch n.Type {
	case html.CommentNode:
		if n.Parent != nil {
			n.Parent.RemoveChild(n)
		}
		return
	case html.TextNode:
		return
	case html.ElementNode:
	default:
		return
	}

	tag := strings.ToLower(n.Data)
	if newsDroppedTags[tag] {
		if n.Parent != nil {
			n.Parent.RemoveChild(n)
		}
		return
	}
	if !newsAllowedTags[tag] {
		sanitizeNewsChildren(n)
		unwrapNewsNode(n)
		return
	}

	sanitizeNewsAttrs(n, tag)
	sanitizeNewsChildren(n)
}

func sanitizeNewsChildren(n *html.Node) {
	child := n.FirstChild
	for child != nil {
		next := child.NextSibling
		sanitizeNewsNode(child)
		child = next
	}
}

func unwrapNewsNode(n *html.Node) {
	parent := n.Parent
	if parent == nil {
		return
	}
	for n.FirstChild != nil {
		child := n.FirstChild
		n.RemoveChild(child)
		parent.InsertBefore(child, n)
	}
	parent.RemoveChild(n)
}

func sanitizeNewsAttrs(n *html.Node, tag string) {
	attrs := n.Attr[:0]
	for _, attr := range n.Attr {
		key := strings.ToLower(attr.Key)
		if attr.Namespace != "" || strings.HasPrefix(key, "on") {
			continue
		}
		if !newsGlobalAttrs[key] && !newsTagAttrs[tag][key] {
			continue
		}
		switch key {
		case "href":
			if !newsSafeURL(attr.Val, false) {
				continue
			}
		case "src":
			if !newsSafeURL(attr.Val, true) {
				continue
			}
		case "style":
			attr.Val = sanitizeNewsStyle(attr.Val)
			if attr.Val == "" {
				continue
			}
		case "target":
			if attr.Val != "_blank" && attr.Val != "_self" {
				continue
			}
		}
		attrs = append(attrs, attr)
	}
	n.Attr = attrs
	if tag == "a" {
		for _, attr := range n.Attr {
			if strings.EqualFold(attr.Key, "target") && attr.Val == "_blank" {
				n.Attr = append(n.Attr, html.Attribute{Key: "rel", Val: "noopener noreferrer"})
				break
			}
		}
	}
}

func newsSafeURL(raw string, image bool) bool {
	clean := strings.Map(func(r rune) rune {
		if r <= 0x20 || r == 0x7f {
			return -1
		}
		return r
	}, raw)
	if clean == "" {
		return false
	}
	u, err := url.Parse(clean)
	if err != nil {
		return false
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme == "" {
		return true
	}
	if image {
		if scheme == "http" || scheme == "https" {
			return true
		}
		if scheme == "data" {
			lower := strings.ToLower(clean)
			return strings.HasPrefix(lower, "data:image/png;") ||
				strings.HasPrefix(lower, "data:image/jpeg;") ||
				strings.HasPrefix(lower, "data:image/gif;") ||
				strings.HasPrefix(lower, "data:image/webp;")
		}
		return false
	}
	return scheme == "http" || scheme == "https" || scheme == "mailto"
}

func sanitizeNewsStyle(raw string) string {
	parts := strings.Split(raw, ";")
	safe := make([]string, 0, len(parts))
	for _, part := range parts {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		prop, value, ok := strings.Cut(part, ":")
		if !ok {
			continue
		}
		prop = strings.ToLower(strings.TrimSpace(prop))
		value = strings.TrimSpace(value)
		if !newsAllowedStyles[prop] || value == "" {
			continue
		}
		lower := strings.ToLower(value)
		if strings.Contains(lower, "url(") ||
			strings.Contains(lower, "expression") ||
			strings.Contains(lower, "@import") ||
			strings.Contains(lower, "javascript:") ||
			strings.Contains(lower, "behavior") ||
			strings.Contains(lower, "-moz-binding") ||
			strings.Contains(value, "\\") ||
			strings.ContainsAny(value, "<>") {
			continue
		}
		safe = append(safe, prop+": "+value)
	}
	return strings.Join(safe, "; ")
}
