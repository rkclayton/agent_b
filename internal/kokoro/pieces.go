package kokoro

import (
	"regexp"
	"strings"
	"unicode/utf8"
)

const sampleRate = 24000
const (
	breath      = 120
	comma       = 150
	sentence    = 500
	paragraph   = 700
	row         = 350
	normalSpeed = 1.0
	shortSpeed  = 0.9
)

type Piece struct {
	Phones string
	Speed  float32
	Pause  int // milliseconds after speech
}

var tokens = regexp.MustCompile(`[\pL]+(?:'[\pL]+)*|[.!?,;:]`)

func (d Dictionary) Pieces(text, end string) []Piece {
	var pieces []Piece
	var words []string
	continued := false
	flush := func(punct string, pause int) {
		if len(words) == 0 {
			return
		}
		speed := float32(normalSpeed)
		if !continued && len(words) <= 3 && pause != comma {
			speed = shortSpeed
		}
		var sounds []string
		for _, word := range words {
			phones := d.Sounds(word)
			if utf8.RuneCountInString(phones) <= 24 && phones != "" {
				sounds = append(sounds, phones)
				continue
			}
			for _, sound := range strings.Fields(phones) {
				r := []rune(sound)
				for len(r) > 24 {
					sounds = append(sounds, string(r[:24]))
					r = r[24:]
				}
				sounds = append(sounds, string(r))
			}
		}
		for len(sounds) > 0 {
			budget := 42
			if len(pieces) == 0 {
				budget = 30
			}
			count, size := 0, 0
			for count < len(sounds) && count < 9 {
				n := utf8.RuneCountInString(sounds[count]) + 1
				if size+n > budget {
					break
				}
				count++
				size += n
			}
			if count < len(sounds) && count > 2 {
				for i := count; i >= count/2+1; i-- {
					if sounds[i] == "bəkˈʌz" || sounds[i] == "bɪkˈʌz" || sounds[i] == "ænd" || sounds[i] == "ɔɹ" || sounds[i] == "bˌʌt" {
						count = i
						break
					}
				}
				if count > 2 && len(sounds)-count == 1 {
					count--
				}
				if count > 2 && (sounds[count-1] == "ðə" || sounds[count-1] == "ə") {
					count--
				}
			}
			p := Piece{Phones: strings.Join(sounds[:count], " "), Speed: speed, Pause: breath}
			sounds = sounds[count:]
			if len(sounds) == 0 {
				p.Phones += punct
				p.Pause = pause
			}
			pieces = append(pieces, p)
		}
		words = nil
	}
	for _, token := range tokens.FindAllString(text, -1) {
		switch token {
		case ".", "!", "?":
			flush(token, sentence)
			continued = false
		case ",", ";", ":":
			flush(",", comma)
			continued = true
		default:
			words = append(words, token)
		}
	}
	flush("", breath)
	if len(pieces) > 0 {
		last := &pieces[len(pieces)-1]
		switch end {
		case "paragraph":
			last.Pause = paragraph
		case "row":
			last.Pause = row
		}
	}
	return pieces
}

// Keep even weak consonants. Only remove consecutive quiet 5 ms frames.
// Commas are separate pieces, so all internal gaps are unpunctuated.
func Shape(audio []float32, pause int) []float32 {
	const frame = sampleRate / 200
	const fade = frame
	const maxGap = breath * sampleRate / 1000
	var out []float32
	last := -1
	for start := 0; start < len(audio); start += frame {
		end := min(len(audio), start+frame)
		sound := false
		for _, x := range audio[start:end] {
			if x > 0.001 || x < -0.001 {
				sound = true
				break
			}
		}
		if !sound {
			continue
		}
		if last < 0 || start-last > maxGap {
			if last >= 0 {
				for i, x := range audio[last : last+fade] {
					out = append(out, x*float32(fade-i)/fade)
				}
				out = append(out, make([]float32, maxGap-2*fade)...)
			}
			for i, x := range audio[max(0, start-fade):start] {
				out = append(out, x*float32(i)/fade)
			}
		} else {
			out = append(out, audio[last:start]...)
		}
		out = append(out, audio[start:end]...)
		last = end
	}
	if last >= 0 {
		for i, x := range audio[last:min(last+fade, len(audio))] {
			out = append(out, x*float32(fade-i)/fade)
		}
	}
	return append(out, make([]float32, pause*sampleRate/1000)...)
}
