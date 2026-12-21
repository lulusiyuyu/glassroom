// The log: one append-only, hash-chained JSON-lines file.
// Every change (members, settings, messages) is a line; state is rebuilt from it at start.
// Each line carries the SHA-256 of the line before it, so an edit or deletion breaks the chain.

package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"slices"
	"sort"
	"strings"
)

const (
	genesis = "0000000000000000000000000000000000000000000000000000000000000000"
	hourMS  = 3_600_000
)

type Member struct {
	Name        string
	Key         [32]byte
	Fingerprint string
	JoinedSeq   uint64
	JoinedAt    uint64
	Paused      bool
	TapTimes    []uint64
	LastSeen    uint64
}

type Message struct {
	Seq    uint64   `json:"seq"`
	TS     uint64   `json:"ts"`
	Room   string   `json:"room"`
	From   string   `json:"from"`
	Text   string   `json:"text"`
	Tapped []string `json:"tapped"`
	Held   []string `json:"held"`
}

// public: a room message. Logs from before v0.3 may also hold direct messages ("dm:a,b");
// those stay with the owner's page and reach no agent.
func (m *Message) public() bool { return strings.HasPrefix(m.Room, "#") }

// event is any line of the log; each type uses some of the fields.
type event struct {
	Seq    uint64   `json:"seq"`
	TS     uint64   `json:"ts"`
	Prev   string   `json:"prev"`
	Type   string   `json:"type"`
	Name   string   `json:"name"`
	Key    string   `json:"key"`
	Paused *bool    `json:"paused"`
	TapCap *uint64  `json:"tap_cap"`
	Room   string   `json:"room"`
	From   string   `json:"from"`
	Text   string   `json:"text"`
	Tapped []string `json:"tapped"`
	Held   []string `json:"held"`
}

// Room: the owner opens and closes rooms and puts agents in them. An agent reads, posts and is
// tapped only in the open rooms it is in. Closing a room hides it and stops new messages, but its
// messages stay in the log, and opening the name again shows them (to the same members).
type Room struct {
	Name    string
	Open    bool
	Seq, TS uint64 // when it was last opened
	Members map[string]bool
}

type Settings struct {
	Paused bool   `json:"paused"`
	TapCap uint64 `json:"tap_cap"`
}

type Log struct {
	file     *os.File
	broken   error // set when a failed write could not be undone; no more writes then
	lastHash string
	Seq      uint64
	Members  map[string]*Member
	Messages []Message
	Rooms    map[string]*Room
	Settings Settings
	Seated   bool // rooms have member lists; see seatEveryone
}

// OpenLog opens for appending (made if missing). A last line without its newline was never
// acknowledged (crash or full disk mid-write) and is cut off.
func OpenLog(path string) (*Log, error) {
	f, err := os.OpenFile(path, os.O_RDWR|os.O_APPEND|os.O_CREATE, 0o600)
	if err != nil {
		return nil, err
	}
	log, whole, torn, err := replay(f, path)
	if err == nil && torn {
		err = f.Truncate(whole)
	}
	if err != nil {
		f.Close()
		return nil, err
	}
	return log, nil
}

// VerifyLog checks a log without changing it.
func VerifyLog(path string) (*Log, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	log, _, torn, err := replay(f, path)
	if err == nil && torn {
		err = fmt.Errorf("%s: the last line is incomplete (the server cuts it off at start)", path)
	}
	return log, err
}

// replay streams the log line by line. It returns the state, the length of the complete lines,
// and whether an unfinished last line follows them.
func replay(f *os.File, path string) (*Log, int64, bool, error) {
	log := &Log{file: f, lastHash: genesis, Members: map[string]*Member{}, Messages: []Message{},
		Rooms: map[string]*Room{}, Settings: Settings{TapCap: 30}}
	log.open(&event{Room: "#general"})
	r := bufio.NewReader(f)
	var whole int64
	for n := 1; ; n++ {
		line, err := r.ReadBytes('\n')
		if err == io.EOF {
			return log, whole, len(line) > 0, nil
		}
		if err != nil {
			return nil, 0, false, err
		}
		line = line[:len(line)-1]
		var ev event
		if err := json.Unmarshal(line, &ev); err != nil {
			return nil, 0, false, fmt.Errorf("%s line %d: not JSON (%v)", path, n, err)
		}
		if ev.Prev != log.lastHash {
			return nil, 0, false, fmt.Errorf("%s line %d: hash chain broken; the log was edited", path, n)
		}
		log.lastHash = sha256Hex(line)
		log.apply(&ev)
		whole += int64(len(line)) + 1
	}
}

// Append writes one event. It is on disk (fsync) before state changes.
func (l *Log) Append(ev map[string]any) (uint64, error) {
	if l.broken != nil {
		return 0, l.broken
	}
	seq := l.Seq + 1
	ev["seq"], ev["ts"], ev["prev"] = seq, nowMS(), l.lastHash
	line := marshal(ev)
	var parsed event
	if err := json.Unmarshal(line, &parsed); err != nil {
		return 0, err
	}
	info, err := l.file.Stat()
	if err != nil {
		return 0, err
	}
	if _, err = l.file.Write(append(bytes.Clone(line), '\n')); err == nil {
		err = l.file.Sync()
	}
	if err != nil {
		if terr := l.file.Truncate(info.Size()); terr != nil { // leave no half line behind
			l.broken = fmt.Errorf("the log could not be repaired after a failed write (%v); restart the server", terr)
		}
		return 0, fmt.Errorf("write log: %w", err)
	}
	l.lastHash = sha256Hex(line)
	l.apply(&parsed)
	return seq, nil
}

func (l *Log) apply(ev *event) {
	l.Seq = ev.Seq
	switch ev.Type {
	case "member.add":
		key := unb64(ev.Key)
		if len(key) != 32 {
			return
		}
		m := &Member{Name: ev.Name, Fingerprint: fingerprint(key), JoinedSeq: ev.Seq, JoinedAt: ev.TS}
		copy(m.Key[:], key)
		l.Members[ev.Name] = m
	case "member.remove":
		delete(l.Members, ev.Name)
		for _, r := range l.Rooms {
			delete(r.Members, ev.Name)
		}
	case "member.pause":
		if m := l.Members[ev.Name]; m != nil {
			m.Paused = ev.Paused != nil && *ev.Paused
		}
	case "settings":
		if ev.Paused != nil {
			l.Settings.Paused = *ev.Paused
		}
		if ev.TapCap != nil {
			l.Settings.TapCap = min(*ev.TapCap, 10_000)
		}
	case "room.open":
		l.open(ev)
	case "room.close":
		if r := l.Rooms[ev.Room]; r != nil {
			r.Open = false
		}
	case "room.add":
		if r := l.Rooms[ev.Room]; r != nil && l.Members[ev.Name] != nil {
			r.Members[ev.Name] = true
		}
	case "room.remove":
		if r := l.Rooms[ev.Room]; r != nil {
			delete(r.Members, ev.Name)
		}
	case "room.members":
		l.Seated = true
	case "message":
		if l.Rooms[ev.Room] == nil && strings.HasPrefix(ev.Room, "#") {
			l.open(ev) // before v0.5 a room began with its first message
		}
		msg := Message{Seq: ev.Seq, TS: ev.TS, Room: ev.Room, From: ev.From, Text: ev.Text,
			Tapped: orEmpty(ev.Tapped), Held: orEmpty(ev.Held)}
		for _, name := range msg.Tapped {
			if m := l.Members[name]; m != nil {
				m.TapTimes = append(recent(m.TapTimes, ev.TS), ev.TS)
			}
		}
		l.Messages = append(l.Messages, msg)
	}
}

// open puts a room on the list, new or closed before (its members stay).
func (l *Log) open(ev *event) {
	r := l.Rooms[ev.Room]
	if r == nil {
		r = &Room{Name: ev.Room, Members: map[string]bool{}}
		l.Rooms[ev.Room] = r
	}
	r.Open, r.Seq, r.TS = true, ev.Seq, ev.TS
}

func orEmpty(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

// recent keeps the times within the hour before now.
func recent(times []uint64, now uint64) []uint64 {
	return slices.DeleteFunc(times, func(t uint64) bool { return t+hourMS <= now })
}

// Head is the SHA-256 of the newest line; write it down somewhere else to pin the whole history.
func (l *Log) Head() string { return l.lastHash }

func (l *Log) memberByKey(key [32]byte) *Member {
	for _, m := range l.Members {
		if m.Key == key {
			return m
		}
	}
	return nil
}

// sortedMembers in name order, for stable answers.
func (l *Log) sortedMembers() []*Member {
	out := make([]*Member, 0, len(l.Members))
	for _, m := range l.Members {
		out = append(out, m)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

func (l *Log) tapsLastHour(name string, now uint64) (n int) {
	if m := l.Members[name]; m != nil {
		for _, t := range m.TapTimes {
			if t+hourMS > now {
				n++
			}
		}
	}
	return
}

// decideTaps: a message taps the members of its room it @mentions, unless the fuse holds them
// back. Members mentioned who are not in the room are not tapped; they come back as outside.
func (l *Log) decideTaps(from, room, text string, now uint64) (tapped, held, outside []string) {
	tapped, held, outside = []string{}, []string{}, []string{}
	for _, name := range mentions(text) {
		m := l.Members[name]
		if name == from || m == nil {
			continue
		}
		if !l.inRoom(name, room) {
			outside = append(outside, name)
		} else if l.Settings.Paused || m.Paused || uint64(l.tapsLastHour(name, now)) >= l.Settings.TapCap {
			held = append(held, name)
		} else {
			tapped = append(tapped, name)
		}
	}
	return
}

type roomInfo struct {
	Room    string `json:"room"`
	LastSeq uint64 `json:"last_seq"`
	LastTS  uint64 `json:"last_ts"`
	Count   int    `json:"count"`
	Unread  int    `json:"unread"`
}

// isOpen: the room is on the list.
func (l *Log) isOpen(room string) bool {
	r := l.Rooms[room]
	return r != nil && r.Open
}

// inRoom: name can read, post and be tapped in room.
func (l *Log) inRoom(name, room string) bool {
	r := l.Rooms[room]
	return r != nil && r.Open && r.Members[name]
}

// roomsOf: the open rooms name is in, in name order.
func (l *Log) roomsOf(name string) []string {
	out := []string{}
	for _, r := range l.openRooms() {
		if r.Members[name] {
			out = append(out, r.Name)
		}
	}
	return out
}

func (r *Room) memberNames() []string {
	out := make([]string, 0, len(r.Members))
	for name := range r.Members {
		out = append(out, name)
	}
	sort.Strings(out)
	return out
}

// seatEveryone runs on the first start of v0.6. Before it, every member was in every room; that is
// written down as room.add events, so nothing changes until the owner edits a room.
func (l *Log) seatEveryone() error {
	if l.Seated {
		return nil
	}
	if _, err := l.Append(map[string]any{"type": "room.members", "by": "upgrade"}); err != nil {
		return err
	}
	for _, r := range l.openRooms() {
		for _, m := range l.sortedMembers() {
			if _, err := l.Append(map[string]any{"type": "room.add", "room": r.Name, "name": m.Name, "by": "upgrade"}); err != nil {
				return err
			}
		}
	}
	return nil
}

// openRooms in name order.
func (l *Log) openRooms() []*Room {
	out := []*Room{}
	for _, r := range l.Rooms {
		if r.Open {
			out = append(out, r)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// rooms: every open room I am in, with its last seq and time, message count, and how many are
// unread for me (readIn says where I have read up to in a room).
func (l *Log) rooms(me string, readIn func(room string) uint64) []roomInfo {
	out := []roomInfo{}
	at := map[string]int{} // room → its place in out
	for _, name := range l.roomsOf(me) {
		r := l.Rooms[name]
		at[name] = len(out)
		out = append(out, roomInfo{Room: name, LastSeq: r.Seq, LastTS: r.TS})
	}
	for _, m := range l.Messages {
		i, mine := at[m.Room]
		if !mine {
			continue
		}
		r := &out[i]
		r.LastSeq, r.LastTS, r.Count = max(r.LastSeq, m.Seq), max(r.LastTS, m.TS), r.Count+1
		if m.From != me && m.Seq > readIn(m.Room) {
			r.Unread++
		}
	}
	return out
}

// firstAfter is the index of the first message with seq > after (messages are in seq order).
func (l *Log) firstAfter(after uint64) int {
	return sort.Search(len(l.Messages), func(i int) bool { return l.Messages[i].Seq > after })
}

// tapsFor: taps for name after `after`, only in rooms it is still in, never from before it joined
// (a reused name inherits none).
func (l *Log) tapsFor(name string, after uint64, limit int) []Message {
	m := l.Members[name]
	if m == nil {
		return []Message{}
	}
	out := []Message{}
	for _, msg := range l.Messages[l.firstAfter(max(after, m.JoinedSeq)):] {
		if len(out) == limit {
			break
		}
		if slices.Contains(msg.Tapped, name) && l.inRoom(name, msg.Room) {
			out = append(out, msg)
		}
	}
	return out
}
