package main

import (
	"crypto/ed25519"
	"encoding/hex"
	"encoding/json"
	"net/url"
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
	for text, want := range map[string][]string{
		"hi @codex, and @claude-2! also @Codex @codex": {"codex", "claude-2"},
		"收到。@bob 请查看":                                  {"bob"},
		"（见上）@bob，还有@carol":                            {"bob", "carol"},
		"(@bob) done.@carol \"@dave\" @erin-":          {"bob", "carol", "dave", "erin"},
		"mail a@b.com, a_@bob, x-@bob, A@bob, 9@bob":   nil,
		"@ @- @-x @" + strings.Repeat("a", 25):         nil,
		"@a@b @c":                                      {"a", "c"},
	} {
		if got := mentions(text); !reflect.DeepEqual(got, want) {
			t.Errorf("mentions(%q) = %v, want %v", text, got, want)
		}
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
	must(map[string]any{"type": "member.add", "name": "c", "key": key(10)})
	must(map[string]any{"type": "room.add", "room": "#general", "name": "a"})
	must(map[string]any{"type": "room.add", "room": "#general", "name": "b"})
	must(map[string]any{"type": "settings", "tap_cap": 1})
	tapped, held, outside := log.decideTaps("a", "#general", "hi @b, @c and @nobody", nowMS())
	if !reflect.DeepEqual(tapped, []string{"b"}) || len(held) != 0 || !reflect.DeepEqual(outside, []string{"c"}) {
		t.Fatalf("first: %v %v %v", tapped, held, outside)
	}
	must(map[string]any{"type": "message", "room": "#general", "from": "a", "text": "hi @b", "tapped": tapped, "held": held})
	if tapped, held, _ = log.decideTaps("a", "#general", "again @b", nowMS()); len(tapped) != 0 || !reflect.DeepEqual(held, []string{"b"}) {
		t.Fatalf("over the cap: %v %v", tapped, held)
	}
	if n := len(log.tapsFor("b", 0, 10)); n != 1 {
		t.Fatalf("taps for b: %d", n)
	}
	log.file.Close()

	if log, err = OpenLog(path); err != nil || log.Seq != 7 || len(log.Members) != 3 || log.Settings.TapCap != 1 || !log.inRoom("b", "#general") {
		t.Fatalf("replay: %v %+v", err, log)
	}
	must(map[string]any{"type": "member.remove", "name": "b"})
	must(map[string]any{"type": "member.add", "name": "b", "key": key(9)})
	if len(log.tapsFor("b", 0, 10)) != 0 || log.inRoom("b", "#general") {
		t.Fatal("a reused name must not inherit taps or rooms")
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
	if log, err = OpenLog(path); err != nil || log.Seq != 9 {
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
	for _, ev := range []map[string]any{
		{"type": "member.add", "name": "b", "key": b64.EncodeToString([]byte(strings.Repeat("b", 32)))},
		{"type": "room.add", "room": "#old", "name": "b"},
		{"type": "room.add", "room": "#review", "name": "b"},
	} {
		if _, err := log.Append(ev); err != nil {
			t.Fatal(err)
		}
	}
	rs := log.rooms("b", func(string) uint64 { return 0 })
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

// Seeing a room with history counts as reading it; read then skips what history already showed.
func TestHistoryMarksRead(t *testing.T) {
	dir := t.TempDir()
	log, err := OpenLog(filepath.Join(dir, "room.log"))
	if err != nil {
		t.Fatal(err)
	}
	key := func(b byte) string { return b64.EncodeToString([]byte(strings.Repeat(string(rune(b)), 32))) }
	for _, ev := range []map[string]any{
		{"type": "member.add", "name": "a", "key": key(1)},
		{"type": "member.add", "name": "b", "key": key(2)},
		{"type": "room.open", "room": "#ops", "by": "owner"},
		{"type": "room.add", "room": "#general", "name": "a"},
		{"type": "room.add", "room": "#general", "name": "b"},
		{"type": "room.add", "room": "#ops", "name": "a"},
		{"type": "room.add", "room": "#ops", "name": "b"},
		{"type": "message", "room": "#general", "from": "a", "text": "@b look", "tapped": []string{"b"}, "held": []string{}},
		{"type": "message", "room": "#ops", "from": "a", "text": "elsewhere", "tapped": []string{}, "held": []string{}},
	} {
		if _, err := log.Append(ev); err != nil {
			t.Fatal(err)
		}
	}
	a := &App{cfg: Config{Data: dir}, changed: make(chan struct{}),
		st: State{log: log, read: map[string]uint64{}, readRooms: map[string]map[string]uint64{}}}
	tap := log.Messages[0].Seq
	get := func(r *Resp, v any) {
		t.Helper()
		if r.status != 200 {
			t.Fatalf("%d %s", r.status, r.body)
		}
		if err := json.Unmarshal(r.body, v); err != nil {
			t.Fatal(err)
		}
	}
	unread := func() map[string]int {
		out := map[string]int{}
		for _, r := range log.rooms("b", func(room string) uint64 { return a.st.readIn("b", room) }) {
			out[r.Room] = r.Unread
		}
		return out
	}
	if u := unread(); u["#general"] != 1 || u["#ops"] != 1 {
		t.Fatalf("before: %v", u)
	}
	var h struct{ Messages []Message }
	get(a.history("b", &Req{query: url.Values{"room": {"#general"}}}), &h)
	if len(h.Messages) != 1 || a.st.readIn("b", "#general") < tap || a.st.readIn("b", "#ops") >= tap {
		t.Fatalf("history did not mark #general read: %+v %v", h, a.st.readRooms)
	}
	if u := unread(); u["#general"] != 0 || u["#ops"] != 1 {
		t.Fatalf("after history: %v", u)
	}
	var r struct{ Messages []Message }
	get(a.read("b", 50), &r)
	if len(r.Messages) != 1 || r.Messages[0].Room != "#ops" {
		t.Fatalf("read should skip what history showed: %+v", r.Messages)
	}
	if len(a.st.readRooms) != 0 || a.st.readSeq("b") != log.Seq {
		t.Fatalf("read should fold room positions into one: %v %d", a.st.readRooms, a.st.readSeq("b"))
	}
	b, _ := os.ReadFile(filepath.Join(dir, "state.json"))
	if !strings.Contains(string(b), `"read_rooms"`) {
		t.Fatalf("state.json: %s", b)
	}
}

// An agent reads, posts and is tapped only in the rooms it is in; the owner decides who is where.
func TestRoomMembers(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "room.log")
	log, err := OpenLog(path)
	if err != nil {
		t.Fatal(err)
	}
	key := func(b byte) string { return b64.EncodeToString([]byte(strings.Repeat(string(rune(b)), 32))) }
	add := func(evs ...map[string]any) {
		t.Helper()
		for _, ev := range evs {
			if _, err := log.Append(ev); err != nil {
				t.Fatal(err)
			}
		}
	}
	// a log from before v0.6: two members, two rooms, nobody seated
	add(map[string]any{"type": "member.add", "name": "a", "key": key(1)},
		map[string]any{"type": "member.add", "name": "b", "key": key(2)},
		map[string]any{"type": "room.open", "room": "#ops", "by": "owner"})
	if err := log.seatEveryone(); err != nil {
		t.Fatal(err)
	}
	if !log.Seated || !reflect.DeepEqual(log.roomsOf("a"), []string{"#general", "#ops"}) || !log.inRoom("b", "#ops") {
		t.Fatalf("upgrade should seat everyone everywhere: %v %v", log.roomsOf("a"), log.roomsOf("b"))
	}
	seq := log.Seq
	if err := log.seatEveryone(); err != nil || log.Seq != seq {
		t.Fatal("seating happens once")
	}
	// the owner takes b out of #ops; c joins later and is in no room
	add(map[string]any{"type": "room.remove", "room": "#ops", "name": "b", "by": "owner"},
		map[string]any{"type": "member.add", "name": "c", "key": key(3)},
		map[string]any{"type": "room.add", "room": "#nope", "name": "c", "by": "owner"})
	if log.inRoom("b", "#ops") || len(log.roomsOf("c")) != 0 {
		t.Fatalf("after edits: b %v, c %v", log.roomsOf("b"), log.roomsOf("c"))
	}
	a := &App{cfg: Config{Data: dir}, changed: make(chan struct{}),
		st: State{log: log, read: map[string]uint64{}, readRooms: map[string]map[string]uint64{}}}
	post := func(me, to, text string) *Resp {
		b, _ := json.Marshal(map[string]string{"to": to, "text": text})
		return a.send(me, &Req{body: b})
	}
	if r := post("b", "#ops", "let me in"); r.status != 404 || !strings.Contains(string(r.body), "your rooms: #general") {
		t.Fatalf("b posts in #ops: %d %s", r.status, r.body)
	}
	if r := post("a", "#ops", "@b @c only a is here"); r.status != 200 ||
		!strings.Contains(string(r.body), `"outside":["b","c"]`) || !strings.Contains(string(r.body), `"tapped":[]`) {
		t.Fatalf("mentions outside the room: %d %s", r.status, r.body)
	}
	var got struct{ Messages []Message }
	json.Unmarshal(a.read("b", 50).body, &got)
	if len(got.Messages) != 0 {
		t.Fatalf("b must not read #ops: %+v", got.Messages)
	}
	if r := a.history("b", &Req{query: url.Values{"room": {"#ops"}}}); r.status != 404 {
		t.Fatalf("b must not page through #ops: %d", r.status)
	}
	// closing and opening a room keeps who was in it
	add(map[string]any{"type": "room.close", "room": "#ops", "by": "owner"})
	if log.inRoom("a", "#ops") {
		t.Fatal("a closed room has nobody in it")
	}
	add(map[string]any{"type": "room.open", "room": "#ops", "by": "owner"})
	if !log.inRoom("a", "#ops") || log.inRoom("b", "#ops") {
		t.Fatal("reopening keeps the members")
	}
	log.file.Close()
	if log, err = OpenLog(path); err != nil || !log.Seated || !log.inRoom("a", "#ops") || log.inRoom("b", "#ops") {
		t.Fatalf("replay: %v", err)
	}
}
