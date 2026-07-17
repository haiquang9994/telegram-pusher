package main

import (
	"io"
	"net/http"
	"strings"
	"time"
)

// Get performs a GET request with the given timeout and returns the raw response body.
func httpGet(url string, timeout time.Duration) ([]byte, error) {
	client := &http.Client{Timeout: timeout}
	resp, err := client.Get(url)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	return io.ReadAll(resp.Body)
}

// PrepareHTMLLines is a Go port of the PHP prepare_html_lines()/prepare_html_line()
// pair, applied line by line. It keeps well-formed <tag>text</tag> pairs untouched
// (so Telegram HTML parse_mode formatting keeps working) and escapes any other '<'
// to '&lt;' so a stray/unbalanced tag never breaks the Telegram API call.
//
// The original PHP uses a regex backreference (`<\/\1>`) to require the closing tag
// to match the same name as the opening tag. Go's RE2-based regexp engine has no
// backreferences, so this is implemented as a manual scanner instead: the tag name
// is captured once and the closing tag is checked with a plain string comparison,
// which is functionally identical to the backreference.
func PrepareHTMLLines(input string) string {
	lines := strings.Split(input, "\n")
	for i, line := range lines {
		lines[i] = prepareHTMLLine(line)
	}
	return strings.Join(lines, "\n")
}

func prepareHTMLLine(input string) string {
	var out strings.Builder
	n := len(input)
	i := 0
	for i < n {
		if input[i] != '<' {
			out.WriteByte(input[i])
			i++
			continue
		}
		if end, ok := matchTagPair(input, i); ok {
			out.WriteString(input[i:end])
			i = end
			continue
		}
		out.WriteString("&lt;")
		i++
	}
	return out.String()
}

func isAlpha(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z')
}

func isAlnum(b byte) bool {
	return isAlpha(b) || (b >= '0' && b <= '9')
}

// matchTagPair tries to match ^<TAG[^>]*>[^<]*</TAG> starting at position i (which
// must point at '<'). On success it returns the exclusive end index of the whole
// matched span. Mirrors: /^<([a-zA-Z][a-zA-Z0-9]*)\b[^>]*>([^<]*)<\/\1>/
func matchTagPair(s string, i int) (int, bool) {
	n := len(s)
	j := i + 1
	if j >= n || !isAlpha(s[j]) {
		return 0, false
	}
	tagStart := j
	j++
	for j < n && isAlnum(s[j]) {
		j++
	}
	tagName := s[tagStart:j]

	// \b word boundary: since tagName already consumed every [A-Za-z0-9] char,
	// the only way the boundary assertion can fail here is if the next byte is
	// '_' (also a \w char in PCRE, but not part of the tag-name charclass).
	if j < n && (isAlnum(s[j]) || s[j] == '_') {
		return 0, false
	}

	gtRel := strings.IndexByte(s[j:], '>')
	if gtRel < 0 {
		return 0, false
	}
	openEnd := j + gtRel + 1

	ltRel := strings.IndexByte(s[openEnd:], '<')
	if ltRel < 0 {
		return 0, false
	}
	bodyEnd := openEnd + ltRel

	closeTag := "</" + tagName + ">"
	if !strings.HasPrefix(s[bodyEnd:], closeTag) {
		return 0, false
	}
	return bodyEnd + len(closeTag), true
}
