package kokoro

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

type Dictionary map[string]string

func readDictionary(root string) (Dictionary, error) {
	d := Dictionary{}
	for _, name := range []string{"us_silver.json", "us_gold.json"} {
		raw, err := os.ReadFile(filepath.Join(root, name))
		if err != nil {
			return nil, err
		}
		var entries map[string]any
		if err = json.Unmarshal(raw, &entries); err != nil {
			return nil, err
		}
		for key, v := range entries {
			if forms, ok := v.(map[string]any); ok {
				v = forms["DEFAULT"]
			}
			if sounds, ok := v.(string); ok {
				d[key] = sounds
			}
		}
	}
	return d, nil
}

var letters = strings.Fields("ˈA bˈi sˈi dˈi ˈi ˈɛf ʤˈi ˈAʧ ˈI ʤˈA kˈA ˈɛl ˈɛm ˈɛn ˈO pˈi kjˈu ˈɑɹ ˈɛs tˈi jˈu vˈi dˈʌbəljˌu ˈɛks wˈI zˈi")
var technical = Dictionary{
	"meraki": "məɹˈɑki", "tailnet": "tˈAlnɛt", "config": "kˈɑnfɪɡ", "configure": "kənfˈɪɡjɚ", "configured": "kənfˈɪɡjɚd",
	"cert": "sɚtˈɪfɪkət", "kubectl": "kˈub kəntɹˈOl", "px": "pˈɪksəlz", "isn't": "ˈɪzənt",
	"a": "ə", "the": "ðə", "to": "tə", "of": "əv", "and": "ænd",
}
var initials = map[string]bool{"ssh": true, "tsv": true, "ssl": true, "dns": true, "csv": true, "json": true, "api": true, "html": true, "http": true, "url": true, "cpu": true, "gpu": true}
var identifier = regexp.MustCompile(`[a-z][A-Z]|[A-Z][A-Z][a-z]`)

func (d Dictionary) Sounds(word string) string {
	w := strings.ToLower(word)
	if w == "" {
		return ""
	}
	if identifier.MatchString(word) {
		r := []rune(word)
		start := 0
		var parts []string
		for i := 1; i < len(r); i++ {
			if unicode.IsUpper(r[i]) && (unicode.IsLower(r[i-1]) || i+1 < len(r) && unicode.IsLower(r[i+1])) {
				parts = append(parts, d.Sounds(string(r[start:i])))
				start = i
			}
		}
		return strings.Join(append(parts, d.Sounds(string(r[start:]))), " ")
	}
	if initials[w] || word != w && word == strings.ToUpper(word) && word != "I" {
		var names []string
		for _, c := range w {
			if c >= 'a' && c <= 'z' {
				names = append(names, letters[c-'a'])
			}
		}
		if len(names) > 0 {
			return strings.Join(names, " ")
		}
	}
	if w == "i" {
		return "ˈI"
	}
	if s := technical[w]; s != "" {
		return s
	}
	if s := d[w]; s != "" {
		return s
	}
	if s := d.stem(w); s != "" {
		return s
	}
	// A single known compound boundary, longest prefix first.
	for i := min(len(w)-3, 32); i >= 3; i-- {
		if a, b := d[w[:i]], d[w[i:]]; a != "" && b != "" {
			return a + " " + b
		}
	}
	return pronounce(w)
}

func (d Dictionary) stem(w string) string {
	for _, end := range []string{"'s", "ies", "ied", "ed", "ing", "es", "s"} {
		base, ok := strings.CutSuffix(w, end)
		if !ok || len(base) < 2 {
			continue
		}
		stems := []string{base}
		switch end {
		case "ies", "ied":
			stems = []string{base + "y"}
		case "ed", "ing":
			if base[len(base)-1] == base[len(base)-2] {
				stems = append(stems, base[:len(base)-1])
			}
			stems = append(stems, base+"e")
		}
		for _, stem := range stems {
			s := d[stem]
			if technical[stem] != "" {
				s = technical[stem]
			}
			if s == "" {
				continue
			}
			last, _ := utf8.DecodeLastRuneInString(s)
			switch end {
			case "ing":
				return s + "ɪŋ"
			case "ed", "ied":
				if strings.ContainsRune("td", last) {
					return s + "ɪd"
				}
				if strings.ContainsRune("pkfsʃʧθ", last) {
					return s + "t"
				}
				return s + "d"
			default:
				if strings.ContainsRune("szʃʒʧʤ", last) {
					return s + "ɪz"
				}
				if strings.ContainsRune("ptkfθ", last) {
					return s + "s"
				}
				return s + "z"
			}
		}
	}
	return ""
}

// Original English grapheme rules for unseen names, in longest-match order.
var groups = [][2]string{{"tion", "ʃən"}, {"tch", "ʧ"}, {"igh", "I"}, {"dge", "ʤ"}, {"sh", "ʃ"}, {"ch", "ʧ"}, {"th", "θ"}, {"ph", "f"}, {"ck", "k"}, {"ng", "ŋ"}, {"qu", "kw"}, {"ai", "A"}, {"ay", "A"}, {"ee", "i"}, {"ea", "i"}, {"oo", "u"}, {"oa", "O"}, {"ou", "W"}, {"oi", "Y"}, {"oy", "Y"}, {"ar", "ɑɹ"}, {"er", "ɚ"}, {"ir", "ɚ"}, {"ur", "ɚ"}, {"or", "ɔɹ"}}
var singles = strings.Fields("æ b k d ɛ f ɡ h ɪ ʤ k l m n ɑ p k ɹ s t ʌ v w ks j z")

func pronounce(w string) string {
	var b strings.Builder
	stressed := false
	for len(w) > 0 {
		s := ""
		for _, g := range groups {
			if strings.HasPrefix(w, g[0]) {
				s = g[1]
				w = w[len(g[0]):]
				break
			}
		}
		if s == "" {
			c, n := utf8.DecodeRuneInString(w)
			w = w[n:]
			if c < 'a' || c > 'z' {
				if unicode.IsLetter(c) {
					b.WriteString("ə")
				}
				continue
			}
			s = singles[c-'a']
			if c == 'e' && w == "" && stressed {
				break
			}
			if c == 'y' && w == "" {
				s = "i"
			}
			if len(w) > 0 && strings.ContainsRune("eiy", rune(w[0])) {
				if c == 'c' {
					s = "s"
				} else if c == 'g' {
					s = "ʤ"
				}
			}
			if len(w) > 0 && rune(w[0]) == c && !strings.ContainsRune("aeiou", c) {
				w = w[1:]
			}
		}
		if !stressed && strings.ContainsAny(s, "æɛɪɑʌəɚiuAOIWYɔ") {
			b.WriteString("ˈ")
			stressed = true
		}
		b.WriteString(s)
	}
	return b.String()
}
