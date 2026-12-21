// Small shared helpers: time, randomness, hashing, encoding, names.

package main

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math/big"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

const version = "0.6.0"

func nowMS() uint64 { return uint64(time.Now().UnixMilli()) }

func sha256Hex(b []byte) string {
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

var b64 = base64.RawURLEncoding

func unb64(s string) []byte {
	b, err := b64.DecodeString(strings.TrimSpace(s))
	if err != nil {
		return nil
	}
	return b
}

func random(n int) []byte {
	b := make([]byte, n)
	rand.Read(b) // never fails on supported systems
	return b
}

// token is a 256-bit secret, URL safe.
func token() string { return b64.EncodeToString(random(32)) }

const codeAlphabet = "23456789ABCDEFGHJKLMNPQRSTUVWXYZ"

// inviteCode is 8 characters (40 bits), shown as XXXX-XXXX.
func inviteCode() string {
	var s strings.Builder
	for _, b := range random(8) {
		s.WriteByte(codeAlphabet[b&31])
	}
	return s.String()
}

// cleanCode normalises what a human or agent typed: uppercase, no dashes or spaces.
func cleanCode(s string) string {
	return strings.Map(func(c rune) rune {
		switch {
		case c >= '0' && c <= '9' || c >= 'A' && c <= 'Z':
			return c
		case c >= 'a' && c <= 'z':
			return c - 'a' + 'A'
		}
		return -1
	}, s)
}

func prettyCode(code string) string {
	if len(code) == 8 {
		return code[:4] + "-" + code[4:]
	}
	return code
}

// fingerprint of a public key, e.g. 7F3A-91C2. Shown on both ends when pairing.
func fingerprint(key []byte) string { return prettyCode(strings.ToUpper(sha256Hex(key)[:8])) }

// Edwards25519: -x² + y² = 1 + d·x²·y² over p = 2²⁵⁵ − 19.
var (
	edP = new(big.Int).Sub(new(big.Int).Lsh(big.NewInt(1), 255), big.NewInt(19))
	edD = new(big.Int).Mod(new(big.Int).Mul(big.NewInt(-121665), new(big.Int).ModInverse(big.NewInt(121666), edP)), edP)
)

// strongKey: the 32 bytes are the canonical encoding of a curve point of large order. Go's
// ed25519.Verify accepts the 8 small-order points as keys, and with those anyone can make a
// signature that verifies, so a member could deny its own messages. They are refused at join.
func strongKey(key []byte) bool {
	if len(key) != 32 {
		return false
	}
	le := bytes.Clone(key)
	sign := le[31] >> 7
	le[31] &= 0x7f
	for i, j := 0, 31; i < j; i, j = i+1, j-1 {
		le[i], le[j] = le[j], le[i]
	}
	y := new(big.Int).SetBytes(le)
	if y.Cmp(edP) >= 0 {
		return false
	}
	mod := func(z *big.Int) *big.Int { return z.Mod(z, edP) }
	mul := func(a, b *big.Int) *big.Int { return mod(new(big.Int).Mul(a, b)) }
	inv := func(a *big.Int) *big.Int { return new(big.Int).ModInverse(a, edP) }
	y2 := mul(y, y)
	u := mod(new(big.Int).Sub(y2, big.NewInt(1)))
	v := mod(new(big.Int).Add(mul(edD, y2), big.NewInt(1)))
	x := new(big.Int).ModSqrt(mul(u, inv(v)), edP)
	if x == nil || x.Sign() == 0 && sign == 1 {
		return false
	}
	if uint(x.Bit(0)) != uint(sign) {
		x.Sub(edP, x)
	}
	for range 3 { // [8]P: a point has small order exactly when this is the identity (0, 1)
		xx, yy, xy := mul(x, x), mul(y, y), mul(x, y)
		dxy := mul(edD, mul(xx, yy))
		x = mul(new(big.Int).Add(xy, xy), inv(mod(new(big.Int).Add(big.NewInt(1), dxy))))
		y = mul(new(big.Int).Add(yy, xx), inv(mod(new(big.Int).Sub(big.NewInt(1), dxy))))
	}
	return !(x.Sign() == 0 && y.Cmp(big.NewInt(1)) == 0)
}

// signingPayload is what an agent signs for every request.
func signingPayload(method, target, t string, body []byte) []byte {
	return fmt.Appendf(nil, "glassroom/1\n%s\n%s\n%s\n%s", method, target, t, sha256Hex(body))
}

func nameByte(c byte) bool { return c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-' }

// validName: 1–24 of a-z, 0-9 and dashes, not starting with a dash.
func validName(s string) bool {
	if s == "" || len(s) > 24 || s[0] == '-' {
		return false
	}
	for i := 0; i < len(s); i++ {
		if !nameByte(s[i]) {
			return false
		}
	}
	return true
}

// validRoom: # and a valid name.
func validRoom(s string) bool { return strings.HasPrefix(s, "#") && validName(s[1:]) }

// wordByte: an @ right after one of these is the middle of a word, such as an e-mail address.
func wordByte(c byte) bool {
	return nameByte(c) || c >= 'A' && c <= 'Z' || c == '_'
}

// mentions are the members a message names: @name anywhere in the text, also right after
// punctuation or CJK text, but not in the middle of a word. Dashes that end a name are left out.
// The page marks the same names (mentionsIn in web/app.js); keep the two rules in step.
func mentions(text string) []string {
	var out []string
	for i := 0; i < len(text); i++ {
		if text[i] != '@' || i > 0 && wordByte(text[i-1]) {
			continue
		}
		j := i + 1
		for j < len(text) && nameByte(text[j]) {
			j++
		}
		if name := strings.TrimRight(text[i+1:j], "-"); validName(name) && !slices.Contains(out, name) {
			out = append(out, name)
		}
		i = j - 1
	}
	return out
}

func truncate(s string, max int) string {
	if utf8.RuneCountInString(s) <= max {
		return s
	}
	return string([]rune(s)[:max]) + "…"
}

// isoMinute: "2026-12-17 04:30Z" from milliseconds since the epoch.
func isoMinute(ms uint64) string {
	return time.UnixMilli(int64(ms)).UTC().Format("2006-01-02 15:04Z")
}

// marshal is JSON without HTML escaping, so the log and the answers stay readable.
func marshal(v any) []byte {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return []byte("null")
	}
	return bytes.TrimSuffix(buf.Bytes(), []byte("\n"))
}
