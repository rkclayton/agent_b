package memory

import (
	"bufio"
	"io"
	"os"
	"path"
	"strings"
	"unicode"
)

const projectHintReadLimit = 64 << 10

// ProjectGuidance is a bounded read of the current repository's notes, made
// only for a failing target. A verified entry can supersede an ordinary note.
func (m *Manager) ProjectGuidance(workspace, target string, valid func(Prerequisite) bool) (text, evidence string) {
	if !m.cfg().Memory.Enabled || workspace == "" || target == "" {
		return "", ""
	}
	file, err := os.Open(m.folderFile(workspace, RepoRoot(workspace)))
	if err != nil {
		return "", ""
	}
	defer file.Close()
	target = strings.TrimSuffix(strings.ToLower(target), ".exe")
	scanner := bufio.NewScanner(io.LimitReader(file, projectHintReadLimit))
	var candidates [3]*Prerequisite
	next := 0
	for scanner.Scan() {
		plain, record := splitFact(scanner.Text())
		note := parseNote(plain)
		if note.UntrustedInTurn {
			continue
		}
		if proof := record.Verification; proof != nil {
			if exactProjectWord(path.Base(proof.Target), target) {
				candidates[next] = proof
				next = (next + 1) % len(candidates)
			}
			continue
		}
		if exactProjectWord(note.Text, target) && !secretLikeProjectNote(note.Text) {
			line := strings.Join(strings.Fields(note.Text), " ")
			if runes := []rune(line); len(runes) > 180 {
				line = string(runes[:180]) + "…"
			}
			text = "Project note to verify " + line
		}
	}
	for index := range candidates {
		proof := candidates[(next+len(candidates)-1-index)%len(candidates)]
		if proof != nil && valid(*proof) {
			return "Verified project prerequisite " + proof.Target + " at " + proof.Verified, proof.EvidenceReference()
		}
	}
	return text, ""
}

func secretLikeProjectNote(text string) bool {
	text = strings.ToLower(text)
	for _, word := range []string{"password", "credential", "bearer ", "token=", "secret=", "private key"} {
		if strings.Contains(text, word) {
			return true
		}
	}
	return false
}

func exactProjectWord(text, target string) bool {
	for _, word := range strings.FieldsFunc(strings.ToLower(text), func(char rune) bool {
		return !unicode.IsLetter(char) && !unicode.IsNumber(char) && char != '_' && char != '-' && char != '.'
	}) {
		if strings.TrimSuffix(strings.Trim(word, "."), ".exe") == target {
			return true
		}
	}
	return false
}
