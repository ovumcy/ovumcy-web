package staticassets

import (
	"os"
	"regexp"
	"strings"
	"testing"
)

// Every keyboard focus indicator paints with the --focus-ring token (or the
// chip's alias of it), which is solid and measured against the theme surfaces.
// Component rules used to restate translucent literals — 0.35 to 0.58 alpha —
// that fell far under the 3:1 a non-text indicator needs, and two controls
// showed focus only through a faint box-shadow, which forced-colors mode drops.
//
// The walk reads the source stylesheet, so a failure names the rule as written.
// It fails closed: too few focus rules walked, or the skip link's rule missing,
// means the parser stopped seeing the stylesheet, not that the stylesheet is
// clean.
func TestEveryFocusOutlinePaintsWithTheFocusRingToken(t *testing.T) {
	t.Parallel()

	raw, err := os.ReadFile("src/css/input.css")
	if err != nil {
		t.Fatalf("read the source stylesheet: %v", err)
	}
	rules := focusOutlineRules(t, string(raw))

	const minRules = 20
	if len(rules) < minRules {
		t.Fatalf("walked %d focus rules that set an outline, want at least %d; the parser no longer sees the stylesheet", len(rules), minRules)
	}

	tokenGroups := map[string]bool{}
	for _, r := range rules {
		if r.token {
			tokenGroups[r.group] = true
		}
	}
	if !tokenGroups["@utility skip-link"] {
		t.Error("the skip link's :focus-visible rule was not walked with a token outline; it is the first focus stop on every page")
	}

	for _, r := range rules {
		switch {
		case r.bad != "":
			t.Errorf("%s { %s } paints focus with %q; use var(--focus-ring), var(--chip-focus-ring) or a system colour", r.selector, r.decl, r.bad)
		case r.none && !tokenGroups[r.group]:
			t.Errorf("%s { %s } removes the outline and no focus rule in %q restores it with the token", r.selector, r.decl, r.group)
		}
	}
	t.Logf("walked %d focus outline rules across %d groups with a token outline", len(rules), len(tokenGroups))
}

type focusOutlineRule struct {
	group, selector, decl string
	token, none           bool
	bad                   string
}

var (
	cssComment     = regexp.MustCompile(`(?s)/\*.*?\*/`)
	focusSelector  = regexp.MustCompile(`:focus(-visible)?([^-a-z]|$)`)
	outlineWidth   = regexp.MustCompile(`^([\d.]+(px|rem|em)?|thin|medium|thick)$`)
	outlineStyles  = map[string]bool{"solid": true, "dotted": true, "dashed": true, "double": true, "groove": true, "ridge": true, "inset": true, "outset": true, "auto": true}
	focusRingToken = map[string]bool{"var(--focus-ring)": true, "var(--chip-focus-ring)": true}
	systemColours  = map[string]bool{
		"canvas": true, "canvastext": true, "highlight": true, "highlighttext": true,
		"buttonface": true, "buttontext": true, "buttonborder": true, "linktext": true,
		"visitedtext": true, "activetext": true, "field": true, "fieldtext": true,
		"graytext": true, "mark": true, "marktext": true, "accentcolor": true,
		"accentcolortext": true, "selecteditem": true, "selecteditemtext": true,
	}
)

// focusOutlineRules walks the nested blocks of css and returns each
// outline/outline-color declaration whose block selector chain targets
// :focus or :focus-visible. A rule's group is the outermost block that is not
// a bare @layer/@media wrapper — the @utility, or the plain selector.
func focusOutlineRules(t *testing.T, css string) []focusOutlineRule {
	t.Helper()
	css = cssComment.ReplaceAllString(css, "")

	var (
		out   []focusOutlineRule
		stack []string
		decls []string
		start int
	)
	flush := func(text string) {
		if len(stack) == 0 {
			return
		}
		decls[len(decls)-1] += text
	}
	for i := 0; i < len(css); i++ {
		switch css[i] {
		case '{':
			// The prelude is the text since the last declaration end.
			chunk := css[start:i]
			cut := strings.LastIndex(chunk, ";")
			flush(chunk[:cut+1])
			stack = append(stack, strings.TrimSpace(chunk[cut+1:]))
			decls = append(decls, "")
			start = i + 1
		case '}':
			if len(stack) == 0 {
				t.Fatalf("unbalanced '}' at byte %d of the stylesheet", i)
			}
			flush(css[start:i])
			body := decls[len(decls)-1]
			out = append(out, classifyFocusBlock(stack, body)...)
			stack = stack[:len(stack)-1]
			decls = decls[:len(decls)-1]
			start = i + 1
		}
	}
	if len(stack) != 0 {
		t.Fatalf("stylesheet ends inside %d open blocks", len(stack))
	}
	return out
}

func classifyFocusBlock(stack []string, body string) []focusOutlineRule {
	focused := false
	for _, sel := range stack {
		if focusSelector.MatchString(sel) {
			focused = true
		}
	}
	if !focused {
		return nil
	}
	group := ""
	for _, sel := range stack {
		if strings.HasPrefix(sel, "@layer") || strings.HasPrefix(sel, "@media") {
			continue
		}
		group = sel
		break
	}
	selector := strings.Join(stack, " > ")

	var out []focusOutlineRule
	for _, d := range strings.Split(body, ";") {
		name, value, ok := strings.Cut(strings.TrimSpace(d), ":")
		if !ok {
			continue
		}
		name, value = strings.TrimSpace(name), strings.TrimSpace(value)
		if name != "outline" && name != "outline-color" {
			continue
		}
		r := focusOutlineRule{group: group, selector: selector, decl: name + ": " + value}
		if value == "none" || value == "0" {
			r.none = true
			out = append(out, r)
			continue
		}
		parts := strings.Fields(value)
		for name == "outline" && len(parts) > 0 && (outlineWidth.MatchString(parts[0]) || outlineStyles[parts[0]]) {
			parts = parts[1:]
		}
		colour := strings.Join(parts, " ")
		switch {
		case focusRingToken[colour]:
			r.token = true
		case systemColours[strings.ToLower(colour)]:
		case colour == "":
			r.bad = "currentColor (no colour given)"
		default:
			r.bad = colour
		}
		out = append(out, r)
	}
	return out
}
