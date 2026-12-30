package view

import (
	"reflect"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
)

func render(text string, width int) []string {
	lineList := RenderMarkdown(text, width)
	for i := range lineList {
		lineList[i] = strings.TrimRight(ansi.Strip(lineList[i]), " ")
	}
	return lineList
}

func TestRenderMarkdown(t *testing.T) {
	got := render("### Title\n\n**bold** and `a ** b` at \\~5\n    raw **x**\n- one two three four\n```\n# code\n```", 14)
	want := []string{"Title", "", "bold and a **", "b at ~5", "    raw **x**", "- one two", "  three four", "# code"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %q", got)
	}
}

func TestRenderTable(t *testing.T) {
	got := render("| 항목 | A |\n|---|---|\n| `x|y` | **좋다** |", 80)
	want := []string{"항목 │ A", "─────┼─────", "x|y  │ 좋다"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %q", got)
	}

	cell := strings.Repeat("아주 긴 설명입니다 ", 8)
	got = render("| 구분 | 선택 A | 선택 B |\n|:--|---|--:|\n| 좋은 점 | "+cell+" | "+cell+" |", 80)
	if len(got) < 4 {
		t.Fatalf("cells not wrapped: %q", got)
	}
	column := ansi.StringWidth(got[0][:strings.Index(got[0], "│")])
	for _, line := range got {
		if ansi.StringWidth(line) > 80 {
			t.Errorf("too wide: %q", line)
		}
		if i := strings.IndexAny(line, "│┼"); i < 0 || ansi.StringWidth(line[:i]) != column {
			t.Errorf("column not aligned: %q", line)
		}
	}
	if strings.Count(strings.Join(got, ""), "설명입니다") < 12 {
		t.Errorf("cell text lost: %q", got)
	}
}

func TestPlainText(t *testing.T) {
	for in, want := range map[string]string{
		"## **Keep** `a_b` or \\~c?": "Keep a_b or ~c?",
		"- __init__ stays":           "__init__ stays",
	} {
		if got := PlainText(in); got != want {
			t.Errorf("PlainText(%q) = %q", in, got)
		}
	}
}
