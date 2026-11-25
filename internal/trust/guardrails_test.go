package trust

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func writeFiles(t *testing.T, root string, files map[string]string) []string {
	t.Helper()
	paths := make([]string, 0, len(files))
	for rel, body := range files {
		abs := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(abs, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		paths = append(paths, rel)
	}
	return paths
}

func ruleHits(violations []Violation) []string {
	hits := make([]string, 0, len(violations))
	for _, v := range violations {
		hits = append(hits, fmt.Sprintf("%s:%03d %s", v.Path, v.Line, v.Rule))
	}
	return hits
}

func TestCheckNoCodeComments(t *testing.T) {
	root := t.TempDir()
	files := writeFiles(t, root, map[string]string{
		"app/Main.kt": "/** Public API doc. */\nfun main() {\n    // explain the loop\n    val u = \"http://x\"\n}\n",
		"web/a.ts":    "// eslint-disable-next-line no-console\nconst a = 1 /* why */\n",
		"api/m.py":    "#!/usr/bin/env python3\nimport os  # noqa: F401\nx = 1  # because\n",
	})

	got, err := Check(root, Guardrails{}, files)

	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"api/m.py:003 no-code-comments",
		"app/Main.kt:003 no-code-comments",
		"web/a.ts:002 no-code-comments",
	}
	if !reflect.DeepEqual(ruleHits(got), want) {
		t.Fatalf("violations = %v, want %v", ruleHits(got), want)
	}
}

func TestCheckFrameworkEffectRules(t *testing.T) {
	root := t.TempDir()
	files := writeFiles(t, root, map[string]string{
		"web/Panel.tsx":          "import { useEffect } from \"react\"\nconst label = \"useEffect\"\nuseEffect(() => {}, [])\n",
		"app/Screen.kt":          "fun s() {\n    LaunchedEffect(Unit) {}\n    DisposableEffect(Unit) { onDispose {} }\n}\n",
		"app/ScreenViewModel.kt": "val note = \"LaunchedEffect\"\n",
	})

	got, err := Check(root, Guardrails{Disable: []string{"no-code-comments"}}, files)

	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"app/Screen.kt:002 compose-no-side-effects",
		"app/Screen.kt:003 compose-no-side-effects",
		"web/Panel.tsx:001 react-no-use-effect",
		"web/Panel.tsx:003 react-no-use-effect",
	}
	if !reflect.DeepEqual(ruleHits(got), want) {
		t.Fatalf("violations = %v, want %v", ruleHits(got), want)
	}
}

func TestCheckFastAPIRouterDatabaseAccess(t *testing.T) {
	root := t.TempDir()
	files := writeFiles(t, root, map[string]string{
		"app/users/router.py": "from fastapi import APIRouter\nfrom sqlalchemy import select\n\nasync def list_users(session):\n    return await session.execute(select(User))\n",
		"app/users/repo.py":   "from sqlalchemy import select\n\nasync def all(session):\n    return await session.execute(select(User))\n",
		"app/users/api.py":    "from fastapi import APIRouter\nitems = set()\nitems.add(1)\n",
	})

	got, err := Check(root, Guardrails{Disable: []string{"no-code-comments"}}, files)

	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"app/users/router.py:002 fastapi-router-no-db",
		"app/users/router.py:005 fastapi-router-no-db",
	}
	if !reflect.DeepEqual(ruleHits(got), want) {
		t.Fatalf("violations = %v, want %v", ruleHits(got), want)
	}
}

func TestCheckFeatureIsolation(t *testing.T) {
	root := t.TempDir()
	files := writeFiles(t, root, map[string]string{
		"web/src/features/cart/Cart.ts":            "import { price } from \"../catalog\"\nimport { cache } from \"../catalog/internal/cache\"\nimport { util } from \"./helpers/util\"\n",
		"api/app/orders/service.py":                "from app.payments import charge\nfrom app.payments.gateway import client\nimport app.payments.models\nfrom app.orders.repo import save\n",
		"android/src/main/java/dev/x/home/Home.kt": "package dev.x.home\n\nimport dev.x.profile.ProfileScreen\nimport dev.x.profile.data.ProfileRepository\nimport dev.x.home.data.HomeRepository\n",
	})
	cfg := Guardrails{
		Disable:      []string{"no-code-comments"},
		FeatureRoots: []string{"web/src/features", "api/app", "android/src/main/java/dev/x"},
	}

	got, err := Check(root, cfg, files)

	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"android/src/main/java/dev/x/home/Home.kt:004 feature-isolation",
		"api/app/orders/service.py:002 feature-isolation",
		"api/app/orders/service.py:003 feature-isolation",
		"web/src/features/cart/Cart.ts:002 feature-isolation",
	}
	if !reflect.DeepEqual(ruleHits(got), want) {
		t.Fatalf("violations = %v, want %v", ruleHits(got), want)
	}
}

func TestCheckCustomRulesAndDisable(t *testing.T) {
	root := t.TempDir()
	files := writeFiles(t, root, map[string]string{
		"src/a.ts": "console.log(1)\nconst x = 1\n",
		"src/b.py": "print(1)\n",
	})
	cfg := Guardrails{
		Disable: []string{"no-code-comments"},
		Custom: []CustomRule{{
			ID:      "custom-no-console",
			Pattern: `console\.log\(`,
			Paths:   []string{"src/*.ts"},
			Message: "use the logger",
		}},
	}

	got, err := Check(root, cfg, files)

	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Path != "src/a.ts" || got[0].Line != 1 || got[0].Rule != "custom-no-console" || got[0].Message != "use the logger" {
		t.Fatalf("violations = %+v, want one custom-no-console at src/a.ts:1", got)
	}
}

func TestValidateGuardrailsRejectsBadConfig(t *testing.T) {
	for name, cfg := range map[string]Guardrails{
		"unknown disabled rule": {Disable: []string{"no-tabs"}},
		"custom without prefix": {Custom: []CustomRule{{ID: "no-console", Pattern: "x", Message: "m"}}},
		"custom bad pattern":    {Custom: []CustomRule{{ID: "custom-x", Pattern: "(", Message: "m"}}},
		"custom duplicate id":   {Custom: []CustomRule{{ID: "custom-x", Pattern: "a", Message: "m"}, {ID: "custom-x", Pattern: "b", Message: "m"}}},
		"custom no message":     {Custom: []CustomRule{{ID: "custom-x", Pattern: "a"}}},
		"absolute feature root": {FeatureRoots: []string{"/abs"}},
		"escaping feature root": {FeatureRoots: []string{"../out"}},
	} {
		t.Run(name, func(t *testing.T) {
			if err := cfg.Validate(); err == nil {
				t.Fatalf("Validate(%+v) = nil, want error", cfg)
			}
		})
	}
}

func TestLoadParsesGuardrailsSection(t *testing.T) {
	root := t.TempDir()
	writeTrustConfig(t, root, "version: 1\nenabled: true\nguardrails:\n  disable: [react-no-use-effect]\n  feature_roots: [src/features]\n  custom:\n    - id: custom-no-print\n      pattern: 'print\\('\n      paths: ['**/*.py']\n      message: use logging\n")

	cfg, _, err := Load(root)

	if err != nil {
		t.Fatal(err)
	}
	want := Guardrails{
		Disable:      []string{"react-no-use-effect"},
		FeatureRoots: []string{"src/features"},
		Custom:       []CustomRule{{ID: "custom-no-print", Pattern: `print\(`, Paths: []string{"**/*.py"}, Message: "use logging"}},
	}
	if !reflect.DeepEqual(cfg.Guardrails, want) {
		t.Fatalf("Guardrails = %+v, want %+v", cfg.Guardrails, want)
	}

	writeTrustConfig(t, root, "version: 1\nenabled: true\nguardrails:\n  disable: [no-tabs]\n")
	if _, _, err := Load(root); err == nil || !strings.Contains(err.Error(), "no-tabs") {
		t.Fatalf("Load() error = %v, want unknown rule no-tabs", err)
	}
}
