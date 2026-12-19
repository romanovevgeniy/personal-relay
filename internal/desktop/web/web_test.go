package web

import (
	"encoding/json"
	"regexp"
	"strings"
	"testing"
)

func TestEnglishLabels(t *testing.T) {
	read := func(name string) string {
		data, err := files.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	source := read("en.js")
	var labels map[string]string
	if err := json.Unmarshal([]byte(source[strings.Index(source, "{"):strings.LastIndex(source, "}")+1]), &labels); err != nil {
		t.Fatal(err)
	}
	for _, input := range []struct{ name, pattern string }{
		{"index.html", `>([^<>]*\p{Cyrillic}[^<>]*)<`},
		{"app.js", `'([^'\n]*\p{Cyrillic}[^'\n]*)'`},
	} {
		for _, match := range regexp.MustCompile(input.pattern).FindAllStringSubmatch(read(input.name), -1) {
			if match[1] != "Русский" && labels[match[1]] == "" {
				t.Errorf("%s: missing English translation for %q", input.name, match[1])
			}
		}
	}
}
