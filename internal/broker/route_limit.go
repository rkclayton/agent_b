package broker

import (
	"encoding/base64"
	"errors"

	"harness/internal/direct"
)

// ErrOverPeerLimit is a unit too large for the phone on the pinned direct route: it is
// refused before it is sealed (item 35s). The sender splits units by UnitBudget.
var ErrOverPeerLimit = errors.New("broker: a unit is larger than the phone accepts on the direct route")

// ciphertextHeaderMax bounds a CIPHERTEXT payload's JSON without its ciphertext: five
// 32-hex ids, the session id, three numbers and the keys come to under 400 bytes.
const ciphertextHeaderMax = 512

// frameWireBytes is one CIPHERTEXT message on the wire: the 6-byte frame header, the JSON
// header and the base64 of the plaintext with its 16-byte tag.
func frameWireBytes(headerJSON, plaintext int) int {
	return 6 + headerJSON + base64.RawURLEncoding.EncodedLen(plaintext+16)
}

// plaintextBudget is the largest unit whose CIPHERTEXT message fits limit.
func plaintextBudget(limit int) int {
	return (limit-6-ciphertextHeaderMax)/4*3 - 16
}

// UnitBudget is the largest unit, in plaintext bytes, to send to this phone as one
// message, or zero when no direct limit applies (item 35s). Once a direct route has been
// pinned it is the phone's stated limit, on either path, so a unit sized on the relay
// still fits when the route turns direct. A unit that waits for a direct route (waits)
// is sized for an unstated phone until one has been pinned.
func (c *Client) UnitBudget(waits bool) int {
	c.mu.Lock()
	limit := c.directMax
	c.mu.Unlock()
	if limit == 0 {
		if !waits {
			return 0
		}
		limit = direct.UnstatedMaxMessage
	}
	return plaintextBudget(limit)
}
