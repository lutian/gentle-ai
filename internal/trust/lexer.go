package trust

import (
	"path"
	"strings"
)

type language int

const (
	langUnknown language = iota
	langKotlin
	langTypeScript
	langPython
)

type commentKind int

const (
	commentLine commentKind = iota + 1
	commentBlock
	commentDoc
)

type comment struct {
	line int
	kind commentKind
	text string
}

type scannedSource struct {
	lines    []string
	code     []string
	comments []comment
}

func languageForPath(p string) language {
	switch strings.ToLower(path.Ext(p)) {
	case ".kt", ".kts":
		return langKotlin
	case ".ts", ".tsx", ".js", ".jsx", ".mjs", ".cjs":
		return langTypeScript
	case ".py":
		return langPython
	default:
		return langUnknown
	}
}

// scanSource splits source into code and comments. In the returned code,
// comment bytes and string contents are replaced by spaces so columns and
// line numbers match the original text.
func scanSource(lang language, src string) scannedSource {
	in := []byte(src)
	out := make([]byte, len(in))
	copy(out, in)
	var comments []comment

	line := 1
	blankRange := func(from, to int) {
		for k := from; k < to; k++ {
			if out[k] != '\n' {
				out[k] = ' '
			}
		}
	}
	countLines := func(from, to int) {
		for k := from; k < to; k++ {
			if in[k] == '\n' {
				line++
			}
		}
	}
	hasPrefix := func(i int, p string) bool { return strings.HasPrefix(src[i:], p) }

	for i := 0; i < len(in); {
		c := in[i]
		switch {
		case c == '\n':
			line++
			i++
		case lang != langPython && lang != langUnknown && hasPrefix(i, "//"):
			end := strings.IndexByte(src[i:], '\n')
			if end < 0 {
				end = len(src) - i
			}
			comments = append(comments, comment{line: line, kind: commentLine, text: src[i : i+end]})
			blankRange(i, i+end)
			i += end
		case lang != langPython && lang != langUnknown && hasPrefix(i, "/*"):
			end := strings.Index(src[i+2:], "*/")
			stop := len(src)
			if end >= 0 {
				stop = i + 2 + end + 2
			}
			kind := commentBlock
			if hasPrefix(i, "/**") && !hasPrefix(i, "/**/") {
				kind = commentDoc
			}
			comments = append(comments, comment{line: line, kind: kind, text: src[i:stop]})
			blankRange(i, stop)
			countLines(i, stop)
			i = stop
		case lang == langPython && c == '#':
			end := strings.IndexByte(src[i:], '\n')
			if end < 0 {
				end = len(src) - i
			}
			comments = append(comments, comment{line: line, kind: commentLine, text: src[i : i+end]})
			blankRange(i, i+end)
			i += end
		case (lang == langKotlin || lang == langPython) && (hasPrefix(i, `"""`) || (lang == langPython && hasPrefix(i, `'''`))):
			delim := src[i : i+3]
			raw := lang == langKotlin
			j := i + 3
			for j < len(in) && !strings.HasPrefix(src[j:], delim) {
				if !raw && in[j] == '\\' && j+1 < len(in) {
					j += 2
					continue
				}
				j++
			}
			blankRange(i+3, j)
			countLines(i+3, j)
			i = j + 3
			if i > len(in) {
				i = len(in)
			}
		case c == '"' || c == '\'' || (lang == langTypeScript && c == '`'):
			if lang == langUnknown {
				i++
				continue
			}
			j := i + 1
			unterminated := false
			for j < len(in) && in[j] != c {
				if in[j] == '\\' && j+1 < len(in) {
					j += 2
					continue
				}
				if in[j] == '\n' && c != '`' {
					unterminated = true
					break
				}
				j++
			}
			blankRange(i+1, j)
			countLines(i+1, j)
			if unterminated {
				i = j
				continue
			}
			i = j + 1
			if i > len(in) {
				i = len(in)
			}
		default:
			i++
		}
	}
	return scannedSource{
		lines:    strings.Split(src, "\n"),
		code:     strings.Split(string(out), "\n"),
		comments: comments,
	}
}
