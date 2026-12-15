package browserext

import "strings"

// Script is how a script is sent to the extension. Form "body" says it can
// only be a function body; otherwise the extension tries it as one expression
// first. Trying costs the page a syntax error in its "error" event, so aos
// looks before it asks.
type Script struct {
	Code string
	Form string
}

// statements start something that cannot be an expression.
var statements = map[string]bool{
	"const": true, "let": true, "var": true, "if": true, "for": true, "while": true, "do": true, "switch": true,
	"try": true, "throw": true, "return": true, "function": true, "class": true, "break": true, "continue": true, "debugger": true,
}

// ParseScript drops what may follow an expression (semicolons, space) and
// decides the form.
func ParseScript(code string) Script {
	end, first, separated := scan(code)
	s := Script{Code: code}
	if statements[first] || separated {
		s.Form = "body"
		return s
	}
	// Only a ";" with nothing but space and comments after it goes.
	if end >= 0 {
		s.Code = code[:end] + strings.ReplaceAll(code[end:], ";", " ")
	}
	return s
}

// scan walks the script once, outside strings, templates, regular expressions
// and comments. It returns where the last top-level ";" with nothing after it
// is (or -1), the first word, and whether a top-level ";" has code after it.
func scan(code string) (trailing int, first string, separated bool) {
	trailing = -1
	depth := 0
	started := false
	last := byte(0)     // the last character that is code
	var templates []int // brace depths at which a template goes on
	isWord := func(c byte) bool {
		return c == '_' || c == '$' || c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= 0x80
	}
	template := func(i int) int { // from the character after ` or }
		for ; i < len(code); i++ {
			switch {
			case code[i] == '\\':
				i++
			case code[i] == '`':
				return i
			case code[i] == '$' && i+1 < len(code) && code[i+1] == '{':
				templates = append(templates, depth)
				depth++
				return i + 1
			}
		}
		return i
	}
	for i := 0; i < len(code); i++ {
		c := code[i]
		if c == ' ' || c == '\t' || c == '\n' || c == '\r' {
			continue
		}
		if c == '/' && i+1 < len(code) && code[i+1] == '/' {
			n := strings.IndexByte(code[i:], '\n')
			if n < 0 {
				break
			}
			i += n
			continue
		}
		if c == '/' && i+1 < len(code) && code[i+1] == '*' {
			n := strings.Index(code[i+2:], "*/")
			if n < 0 {
				break
			}
			i += n + 3
			continue
		}
		if c == ';' && depth == 0 {
			if trailing < 0 {
				trailing = i
			}
			continue
		}
		if trailing >= 0 {
			return -1, first, true
		}
		if !started {
			started = true
			j := i
			for j < len(code) && isWord(code[j]) {
				j++
			}
			first = code[i:j]
		}
		switch c {
		case '(', '[', '{':
			depth++
		case ')', ']':
			depth--
		case '}':
			depth--
			if n := len(templates); n > 0 && templates[n-1] == depth {
				templates = templates[:n-1]
				i = template(i + 1)
				c = '`'
			}
		case '"', '\'':
			for i++; i < len(code) && code[i] != c && code[i] != '\n'; i++ {
				if code[i] == '\\' {
					i++
				}
			}
		case '`':
			i = template(i + 1)
		case '/':
			// After a value it divides; anywhere else it starts a pattern.
			if last == 0 || !isWord(last) && !strings.ContainsRune(")]}\"'`", rune(last)) {
				class := false
				for i++; i < len(code) && code[i] != '\n' && (class || code[i] != '/'); i++ {
					switch code[i] {
					case '\\':
						i++
					case '[':
						class = true
					case ']':
						class = false
					}
				}
				c = ')' // a value ended
			}
		}
		last = c
	}
	return trailing, first, false
}
