package main

import (
	"crypto/ed25519"
	"encoding/hex"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestNamesAndMentions(t *testing.T) {
	for _, n := range []string{"codex", "claude-2"} {
		if !validName(n) {
			t.Errorf("%q should be valid", n)
		}
	}
	for _, n := range []string{"-x", "Codex", "", strings.Repeat("a", 25)} {
		if validName(n) {
			t.Errorf("%q should be invalid", n)
		}
	}
	got := mentions("hi @codex, and @claude-2! also @Codex @codex")
	if !reflect.DeepEqual(got, []string{"codex", "claude-2"}) {
		t.Errorf("mentions: %v", got)
	}
}

func TestCodesAndTime(t *testing.T) {
	c := inviteCode()
	if len(c) != 8 || cleanCode(strings.ToLower(prettyCode(c))) != c {
		t.Errorf("code %q", c)
	}
	for ms, want := range map[uint64]string{0: "1970-01-01 00:00Z", 1_797_481_800_000: "2026-12-17 04:30Z", 951_782_400_000: "2000-02-29 00:00Z"} {
		if got := isoMinute(ms); got != want {
			t.Errorf("isoMinute(%d) = %s", ms, got)
		}
	}
}

func TestChainTapsAndTamper(t *testing.T) {
	path := filepath.Join(t.TempDir(), "room.log")
	key := func(b byte) string { return b64.EncodeToString([]byte(strings.Repeat(string(rune(b)), 32))) }
	log, err := OpenLog(path)
	if err != nil {
		t.Fatal(err)
	}
	must := func(ev map[string]any) {
		if _, err := log.Append(ev); err != nil {
			t.Fatal(err)
		}
	}
	must(map[string]any{"type": "member.add", "name": "a", "key": key(7)})
	must(map[string]any{"type": "member.add", "name": "b", "key": key(8)})
	must(map[string]any{"type": "settings", "tap_cap": 1})
	tapped, held := log.decideTaps("a", "hi @b and @nobody", nowMS())
	if !reflect.DeepEqual(tapped, []string{"b"}) || len(held) != 0 {
		t.Fatalf("first: %v %v", tapped, held)
	}
	must(map[string]any{"type": "message", "room": "#general", "from": "a", "text": "hi @b", "tapped": tapped, "held": held})
	if tapped, held = log.decideTaps("a", "again @b", nowMS()); len(tapped) != 0 || !reflect.DeepEqual(held, []string{"b"}) {
		t.Fatalf("over the cap: %v %v", tapped, held)
	}
	if n := len(log.tapsFor("b", 0, 10)); n != 1 {
		t.Fatalf("taps for b: %d", n)
	}
	log.file.Close()

	if log, err = OpenLog(path); err != nil || log.Seq != 4 || len(log.Members) != 2 || log.Settings.TapCap != 1 {
		t.Fatalf("replay: %v %+v", err, log)
	}
	must(map[string]any{"type": "member.remove", "name": "b"})
	must(map[string]any{"type": "member.add", "name": "b", "key": key(9)})
	if len(log.tapsFor("b", 0, 10)) != 0 {
		t.Fatal("a reused name must not inherit taps")
	}
	if (&Message{Room: "dm:a,b"}).public() {
		t.Fatal("old direct messages reach no agent")
	}
	log.file.Close()

	f, _ := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
	f.WriteString(`{"half`)
	f.Close()
	if _, err := VerifyLog(path); err == nil {
		t.Fatal("verify must refuse a torn last line")
	}
	if log, err = OpenLog(path); err != nil || log.Seq != 6 {
		t.Fatalf("a torn last line is cut off: %v", err)
	}
	log.file.Close()
	if _, err := VerifyLog(path); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(path)
	os.WriteFile(path, []byte(strings.Replace(string(b), `"tap_cap":1`, `"tap_cap":9`, 1)), 0o600)
	if _, err := OpenLog(path); err == nil || !strings.Contains(err.Error(), "hash chain broken") {
		t.Fatalf("tamper: %v", err)
	}
}

// Rooms: #general to start; the owner opens and closes; rooms from before v0.5 open on their first message;
// a closed room keeps its messages and shows them again when opened.
func TestRooms(t *testing.T) {
	path := filepath.Join(t.TempDir(), "room.log")
	log, err := OpenLog(path)
	if err != nil {
		t.Fatal(err)
	}
	names := func() (out []string) {
		for _, r := range log.openRooms() {
			out = append(out, r.Name)
		}
		return
	}
	if got := names(); !reflect.DeepEqual(got, []string{"#general"}) {
		t.Fatalf("fresh: %v", got)
	}
	for _, ev := range []map[string]any{
		{"type": "message", "room": "#old", "from": "a", "text": "from before v0.5", "tapped": []string{}, "held": []string{}},
		{"type": "room.open", "room": "#review", "by": "owner"},
		{"type": "message", "room": "#review", "from": "a", "text": "kept", "tapped": []string{}, "held": []string{}},
		{"type": "room.close", "room": "#review", "by": "owner"},
		{"type": "room.close", "room": "#general", "by": "owner"},
	} {
		if _, err := log.Append(ev); err != nil {
			t.Fatal(err)
		}
	}
	if got := names(); !reflect.DeepEqual(got, []string{"#old"}) || log.isOpen("#review") {
		t.Fatalf("after closing: %v", got)
	}
	if log, err = OpenLog(path); err != nil {
		t.Fatal(err)
	}
	if got := names(); !reflect.DeepEqual(got, []string{"#old"}) || len(log.Messages) != 2 {
		t.Fatalf("replayed: %v, %d messages", got, len(log.Messages))
	}
	if _, err := log.Append(map[string]any{"type": "room.open", "room": "#review", "by": "owner"}); err != nil {
		t.Fatal(err)
	}
	rs := log.rooms("b", 0)
	if len(rs) != 2 || rs[1].Room != "#review" || rs[1].Count != 1 || rs[1].Unread != 1 {
		t.Fatalf("reopened: %+v", rs)
	}
}

func TestStrongKey(t *testing.T) {
	for range 200 {
		pub, _, _ := ed25519.GenerateKey(nil)
		if !strongKey(pub) {
			t.Fatalf("a real key was refused: %x", pub)
		}
	}
	le := func(h string) []byte { b, _ := hex.DecodeString(h); return b }
	weak := map[string][]byte{
		"y=0, order 4":       make([]byte, 32),
		"y=1, identity":      append([]byte{1}, make([]byte, 31)...),
		"y=p-1, order 2":     le("ecffffffffffffffffffffffffffffffffffffffffffffffffffffffffffff7f"),
		"order 8":            le("26e8958fc2b227b045c3f489f2ef98f0d5dfac05d3c63339b13802886d53fc05"),
		"order 8, other":     le("c7176a703d4dd84fba3c0b760d10670f2a2053fa2c39ccc64ec7fd7792ac037a"),
		"y=p, not canonical": le("edffffffffffffffffffffffffffffffffffffffffffffffffffffffffffff7f"),
	}
	for name, k := range weak {
		if strongKey(k) {
			t.Errorf("%s was accepted", name)
		}
	}
	if !strongKey(le("5866666666666666666666666666666666666666666666666666666666666666")) {
		t.Error("the base point was refused")
	}
}
