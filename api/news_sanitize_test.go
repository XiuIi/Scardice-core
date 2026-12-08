package api

import (
	"strings"
	"testing"
)

func TestSanitizeNewsHTMLRemovesScriptsAndEventHandlers(t *testing.T) {
	input := `<div><script>alert(1)</script><p onclick="alert(2)">hello <strong>world</strong></p></div>`
	got, err := sanitizeNewsHTML(input)
	if err != nil {
		t.Fatalf("sanitizeNewsHTML() error = %v", err)
	}
	for _, bad := range []string{"<script", "onclick", "alert(1)", "alert(2)"} {
		if strings.Contains(strings.ToLower(got), bad) {
			t.Fatalf("sanitized HTML still contains %q: %s", bad, got)
		}
	}
	if !strings.Contains(got, "hello") || !strings.Contains(got, "<strong>world</strong>") {
		t.Fatalf("safe content was lost: %s", got)
	}
}

func TestSanitizeNewsHTMLRemovesDangerousURLsAndStyles(t *testing.T) {
	input := `<a href="javascript:alert(1)" target="_blank">x</a>` +
		`<img src="x" onerror="alert(2)">` +
		`<span style="color: red; background-image: url(javascript:alert(3)); position: fixed">y</span>` +
		`<iframe src="https://example.com"></iframe>`
	got, err := sanitizeNewsHTML(input)
	if err != nil {
		t.Fatalf("sanitizeNewsHTML() error = %v", err)
	}
	for _, bad := range []string{"javascript:", "onerror", "<iframe", "background-image", "position"} {
		if strings.Contains(strings.ToLower(got), bad) {
			t.Fatalf("sanitized HTML still contains %q: %s", bad, got)
		}
	}
	if !strings.Contains(got, "color: red") {
		t.Fatalf("safe style was lost: %s", got)
	}
	if !strings.Contains(got, "rel=\"noopener noreferrer\"") {
		t.Fatalf("blank link should get rel=noopener noreferrer: %s", got)
	}
}

func TestSanitizeNewsHTMLKeepsSafeTable(t *testing.T) {
	input := `<table border="1"><tr><td colspan="2">a</td></tr></table>`
	got, err := sanitizeNewsHTML(input)
	if err != nil {
		t.Fatalf("sanitizeNewsHTML() error = %v", err)
	}
	if !strings.Contains(got, "<table") || !strings.Contains(got, "colspan=\"2\"") {
		t.Fatalf("safe table was lost: %s", got)
	}
}
