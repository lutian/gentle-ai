package trust

import (
	"reflect"
	"strings"
	"testing"
)

func v(path, rule string, line int) Violation {
	return Violation{Path: path, Line: line, Rule: rule, Message: "m"}
}

func TestBaselineRoundTripIsSortedAndLineFree(t *testing.T) {
	b := BaselineFrom([]Violation{
		v("web/b.ts", RuleReactNoUseEffect, 9),
		v("web/a.ts", RuleNoCodeComments, 3),
		v("web/a.ts", RuleNoCodeComments, 7),
	})

	text := string(b.Format())

	want := "# gentle-ai guardrails baseline v1: existing violations only; it may only shrink\n" +
		"web/a.ts\tno-code-comments\t2\n" +
		"web/b.ts\treact-no-use-effect\t1\n"
	if text != want {
		t.Fatalf("Format() = %q, want %q", text, want)
	}
	parsed, err := ParseBaseline([]byte(text))
	if err != nil || !reflect.DeepEqual(parsed, b) {
		t.Fatalf("ParseBaseline() = %v, %v; want %v", parsed, err, b)
	}
}

func TestParseBaselineRejectsMalformedLines(t *testing.T) {
	for name, text := range map[string]string{
		"missing count":  "a.ts\tno-code-comments\n",
		"zero count":     "a.ts\tno-code-comments\t0\n",
		"negative count": "a.ts\tno-code-comments\t-1\n",
		"unknown rule":   "a.ts\tno-tabs\t1\n",
		"duplicate key":  "a.ts\tno-code-comments\t1\na.ts\tno-code-comments\t2\n",
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := ParseBaseline([]byte(text)); err == nil {
				t.Fatalf("ParseBaseline(%q) = nil error", text)
			}
		})
	}
}

func TestApplyBaselineBlocksOnlyKeysAboveTheirCount(t *testing.T) {
	baseline := BaselineFrom([]Violation{
		v("a.ts", RuleNoCodeComments, 1),
		v("a.ts", RuleNoCodeComments, 2),
		v("b.ts", RuleReactNoUseEffect, 1),
	})
	current := []Violation{
		v("a.ts", RuleNoCodeComments, 4),
		v("a.ts", RuleNoCodeComments, 8),
		v("b.ts", RuleReactNoUseEffect, 1),
		v("b.ts", RuleReactNoUseEffect, 5),
		v("c.ts", RuleNoCodeComments, 2),
	}

	result := ApplyBaseline(current, baseline)

	wantBlocking := []Violation{
		v("b.ts", RuleReactNoUseEffect, 1),
		v("b.ts", RuleReactNoUseEffect, 5),
		v("c.ts", RuleNoCodeComments, 2),
	}
	if !reflect.DeepEqual(result.Blocking, wantBlocking) {
		t.Fatalf("Blocking = %v, want %v", result.Blocking, wantBlocking)
	}
	if result.Baselined != 2 {
		t.Fatalf("Baselined = %d, want 2", result.Baselined)
	}
	if result.Tightenable != 0 {
		t.Fatalf("Tightenable = %d, want 0", result.Tightenable)
	}
}

func TestApplyBaselineReportsTightenableEntries(t *testing.T) {
	baseline := BaselineFrom([]Violation{
		v("a.ts", RuleNoCodeComments, 1),
		v("a.ts", RuleNoCodeComments, 2),
		v("gone.ts", RuleNoCodeComments, 1),
	})

	result := ApplyBaseline([]Violation{v("a.ts", RuleNoCodeComments, 1)}, baseline)

	if len(result.Blocking) != 0 || result.Baselined != 1 || result.Tightenable != 2 {
		t.Fatalf("result = %+v, want no blocking, 1 baselined, 2 tightenable", result)
	}
}

func TestTightenNeverAddsOrRaises(t *testing.T) {
	old := BaselineFrom([]Violation{
		v("a.ts", RuleNoCodeComments, 1),
		v("a.ts", RuleNoCodeComments, 2),
		v("b.ts", RuleReactNoUseEffect, 1),
	})
	current := []Violation{
		v("a.ts", RuleNoCodeComments, 1),
		v("b.ts", RuleReactNoUseEffect, 1),
		v("b.ts", RuleReactNoUseEffect, 2),
		v("new.ts", RuleNoCodeComments, 1),
	}

	got := Tighten(old, current)

	want := BaselineFrom([]Violation{
		v("a.ts", RuleNoCodeComments, 1),
		v("b.ts", RuleReactNoUseEffect, 1),
	})
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("Tighten() = %v, want %v", got, want)
	}
}

func TestBaselineGrowthAgainstBase(t *testing.T) {
	base := BaselineFrom([]Violation{v("a.ts", RuleNoCodeComments, 1)})
	current := BaselineFrom([]Violation{
		v("a.ts", RuleNoCodeComments, 1),
		v("a.ts", RuleNoCodeComments, 2),
		v("b.ts", RuleReactNoUseEffect, 1),
	})

	got := BaselineGrowth(base, current)

	if len(got) != 2 {
		t.Fatalf("BaselineGrowth() = %v, want 2 entries", got)
	}
	for _, g := range got {
		if g.Path != BaselineRelPath || g.Rule != RuleBaselineGrowth {
			t.Fatalf("growth violation = %+v, want rule %s on %s", g, RuleBaselineGrowth, BaselineRelPath)
		}
	}
	if !strings.Contains(got[0].Message, "a.ts no-code-comments grew from 1 to 2") ||
		!strings.Contains(got[1].Message, "b.ts react-no-use-effect added with 1") {
		t.Fatalf("messages = %q / %q", got[0].Message, got[1].Message)
	}
	if shrink := BaselineGrowth(current, base); len(shrink) != 0 {
		t.Fatalf("shrinking reported growth: %v", shrink)
	}
}

func TestConfigWeakeningAgainstBase(t *testing.T) {
	base := Config{Version: 1, Enabled: true, Guardrails: Guardrails{
		Disable:      []string{RuleReactNoUseEffect},
		FeatureRoots: []string{"src/features", "api/app"},
		Custom:       []CustomRule{{ID: "custom-a", Pattern: "a", Message: "m"}},
	}}

	weaker := base
	weaker.Enabled = false
	weaker.Guardrails = Guardrails{
		Disable:      []string{RuleReactNoUseEffect, RuleNoCodeComments},
		FeatureRoots: []string{"src/features"},
		Custom:       []CustomRule{{ID: "custom-a", Pattern: "b", Message: "m"}},
	}

	got := ConfigWeakening(base, weaker)

	var messages []string
	for _, g := range got {
		if g.Path != ConfigRelPath || g.Rule != RuleGuardrailsWeakened {
			t.Fatalf("weakening violation = %+v", g)
		}
		messages = append(messages, g.Message)
	}
	want := []string{
		"trust layer disabled (enabled: false)",
		"rule no-code-comments disabled",
		"feature root api/app removed",
		"custom rule custom-a changed",
	}
	if !reflect.DeepEqual(messages, want) {
		t.Fatalf("messages = %q, want %q", messages, want)
	}

	stronger := base
	stronger.Guardrails = Guardrails{
		FeatureRoots: []string{"src/features", "api/app", "web/src"},
		Custom:       []CustomRule{{ID: "custom-a", Pattern: "a", Message: "m"}, {ID: "custom-b", Pattern: "b", Message: "m"}},
	}
	if got := ConfigWeakening(base, stronger); len(got) != 0 {
		t.Fatalf("strengthening reported weakening: %v", got)
	}
}

func TestConfigWeakeningTreatsEquivalentFeatureRootsAsKept(t *testing.T) {
	base := Config{Version: 1, Enabled: true, Guardrails: Guardrails{FeatureRoots: []string{"api/app", "src/features/"}}}
	current := Config{Version: 1, Enabled: true, Guardrails: Guardrails{FeatureRoots: []string{"./api/app/", "src/features"}}}

	if got := ConfigWeakening(base, current); len(got) != 0 {
		t.Fatalf("ConfigWeakening = %v, want none for equivalent roots", got)
	}
}
