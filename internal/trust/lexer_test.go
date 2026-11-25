package trust

import (
	"reflect"
	"strings"
	"testing"
)

func TestScanSourceSeparatesCommentsFromCodeOutsideStrings(t *testing.T) {
	blank := func(n int) string { return strings.Repeat(" ", n) }
	tests := []struct {
		name         string
		lang         language
		src          string
		wantComments []comment
		wantCode     []string
	}{
		{
			name: "kotlin line comment and url string",
			lang: langKotlin,
			src:  "val url = \"http://x\" // explain\nval y = 1\n",
			wantComments: []comment{
				{line: 1, kind: commentLine, text: "// explain"},
			},
			wantCode: []string{"val url = \"" + blank(8) + "\"", "val y = 1", ""},
		},
		{
			name: "kotlin doc comment and raw string",
			lang: langKotlin,
			src:  "/** Public doc. */\nval s = \"\"\"a // b\"\"\"\n",
			wantComments: []comment{
				{line: 1, kind: commentDoc, text: "/** Public doc. */"},
			},
			wantCode: []string{"", "val s = \"\"\"" + blank(6) + "\"\"\"", ""},
		},
		{
			name: "typescript template and block comment",
			lang: langTypeScript,
			src:  "const a = `/* no */`\n/* why\nbecause */\nuseEffect()\n",
			wantComments: []comment{
				{line: 2, kind: commentBlock, text: "/* why\nbecause */"},
			},
			wantCode: []string{"const a = `" + blank(8) + "`", "", "", "useEffect()", ""},
		},
		{
			name: "python hash in string and docstring",
			lang: langPython,
			src:  "x = \"#notcomment\"  # real\n\"\"\"doc # inside\"\"\"\n",
			wantComments: []comment{
				{line: 1, kind: commentLine, text: "# real"},
			},
			wantCode: []string{"x = \"" + blank(11) + "\"", "\"\"\"" + blank(12) + "\"\"\"", ""},
		},
		{
			name:     "escaped quote does not end string",
			lang:     langTypeScript,
			src:      "const q = \"a\\\"// still string\"\n",
			wantCode: []string{"const q = \"" + blank(18) + "\"", ""},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := scanSource(tt.lang, tt.src)

			if !reflect.DeepEqual(got.comments, tt.wantComments) {
				t.Fatalf("comments = %#v, want %#v", got.comments, tt.wantComments)
			}
			trimmed := make([]string, len(got.code))
			for i, line := range got.code {
				trimmed[i] = strings.TrimRight(line, " ")
			}
			if !reflect.DeepEqual(trimmed, tt.wantCode) {
				t.Fatalf("code = %q, want %q", trimmed, tt.wantCode)
			}
		})
	}
}

func TestScanSourceKeepsLineNumbersAfterUnterminatedStrings(t *testing.T) {
	src := "const t = <p>Don't stop</p>\nconst u = \"open\nconst v = 1 // first\n// second\n"

	got := scanSource(langTypeScript, src)

	want := []comment{
		{line: 3, kind: commentLine, text: "// first"},
		{line: 4, kind: commentLine, text: "// second"},
	}
	if !reflect.DeepEqual(got.comments, want) {
		t.Fatalf("comments = %#v, want %#v", got.comments, want)
	}
	if len(got.code) != 5 || strings.TrimRight(got.code[2], " ") != "const v = 1" {
		t.Fatalf("code = %q, want 5 lines with code intact on line 3", got.code)
	}
}

func TestScanSourcePreservesColumns(t *testing.T) {
	src := "/* a */ import x from \"y\"\n"

	got := scanSource(langTypeScript, src)

	if got.code[0][8:14] != "import" {
		t.Fatalf("code line = %q, want import at column 8", got.code[0])
	}
}

func TestLanguageForPath(t *testing.T) {
	for path, want := range map[string]language{
		"a/B.kt":      langKotlin,
		"a/b.kts":     langKotlin,
		"a/b.ts":      langTypeScript,
		"a/b.tsx":     langTypeScript,
		"a/b.js":      langTypeScript,
		"a/b.jsx":     langTypeScript,
		"a/b.py":      langPython,
		"a/b.go":      langUnknown,
		"a/README.md": langUnknown,
	} {
		if got := languageForPath(path); got != want {
			t.Errorf("languageForPath(%q) = %v, want %v", path, got, want)
		}
	}
}
