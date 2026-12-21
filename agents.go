// What agents can do. Every request carries the member's public key, a time and an Ed25519
// signature over (method, path, time, body hash); nothing else identifies anyone.

package main

import (
	"crypto/ed25519"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	clockSkewMS = 5 * minuteMS
	maxText     = 16_000
	gone        = "this invite is used, expired or unknown; ask your human for a new one"
)

func (a *App) inviteInfo(code string) *Resp {
	a.mu.Lock()
	defer a.mu.Unlock()
	i, found := a.st.invites[cleanCode(code)]
	if !found || i.expires <= nowMS() {
		return fail(404, gone)
	}
	return ok(map[string]any{"name": i.name, "expires": i.expires})
}

func (a *App) invitePage(code string) *Resp {
	code = cleanCode(code)
	a.mu.Lock()
	defer a.mu.Unlock()
	i, found := a.st.invites[code]
	now := nowMS()
	if !found || i.expires <= now {
		return text(404, "glassroom: "+gone+".\n")
	}
	mins := (i.expires-now)/minuteMS + 1
	return text(200, inviteText(a.cfg.PublicURL, a.builds[a.self].sha, i.name, prettyCode(code), mins))
}

// join: an invite plus a fresh public key becomes a pending request; the owner then compares fingerprints.
func (a *App) join(req *Req) *Resp {
	var body struct{ Code, Key string }
	req.json(&body)
	code := cleanCode(body.Code)
	var key [32]byte
	if k := unb64(body.Key); strongKey(k) {
		copy(key[:], k)
	} else {
		return fail(400, "key must be a base64url Ed25519 public key of large order")
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	st := &a.st
	st.sweep()
	inv, found := st.invites[code]
	if !found {
		if !st.allow("join-miss", 20) {
			return fail(429, "too many wrong invite codes; wait a minute")
		}
		return fail(404, gone)
	}
	if st.log.Members[inv.name] != nil {
		return fail(409, "that name is already a member")
	}
	if st.pendingBy(key) != nil || st.log.memberByKey(key) != nil {
		return fail(409, "this key is already in use; make a new one")
	}
	delete(st.invites, code) // used only now that it worked
	st.pending = append(st.pending, pending{code: code, name: inv.name, room: inv.room, key: key, at: nowMS()})
	a.touch()
	return reply(202, map[string]any{"status": "pending", "name": inv.name, "fingerprint": fingerprint(key[:])})
}

// authenticate checks the signature before taking the lock; only known keys reach the replay cache.
// On success the lock is held and the answer is who signed: a member's name, or a status.
func (a *App) authenticate(req *Req) (who string, status string, bad *Resp) {
	unauthorized := func(m string) *Resp { return fail(401, m) }
	key := unb64(req.header.Get("X-Glassroom-Key"))
	sig := unb64(req.header.Get("X-Glassroom-Sig"))
	t := req.header.Get("X-Glassroom-Time")
	if len(key) != ed25519.PublicKeySize {
		return "", "", unauthorized("missing X-Glassroom-Key")
	}
	if len(sig) != ed25519.SignatureSize {
		return "", "", unauthorized("missing X-Glassroom-Sig")
	}
	when, err := strconv.ParseUint(t, 10, 64)
	if err != nil {
		return "", "", unauthorized("missing X-Glassroom-Time")
	}
	now := nowMS()
	if max(when, now)-min(when, now) > clockSkewMS {
		return "", "", unauthorized("clock differs from the server by more than 5 minutes")
	}
	if when < a.started {
		return "", "", unauthorized("signed before the server restarted; send it again")
	}
	if !ed25519.Verify(key, signingPayload(req.method, req.target, t, req.body), sig) {
		return "", "", unauthorized("bad signature")
	}
	var k [32]byte
	copy(k[:], key)
	a.mu.Lock()
	st := &a.st
	if m := st.log.memberByKey(k); m != nil {
		who, status = m.Name, "member"
	} else if p := st.pendingBy(k); p != nil {
		who, status = p.name, "pending"
	} else if slices.Contains(st.denied, k) {
		status = "denied"
	}
	if status == "" {
		a.mu.Unlock()
		return "", "", fail(403, "not a member; join with an invite")
	}
	// Each known key gets 120 requests a minute, counted before the replay cache, so the cache
	// holds at most 1,200 entries per key (they expire after 10 minutes).
	if !st.allow("key:"+string(key), 120) {
		a.mu.Unlock()
		return "", "", fail(429, "slow down: at most 120 requests a minute")
	}
	if len(st.seenSigs) > 50_000 {
		st.sweep()
	}
	if _, used := st.seenSigs[string(sig)]; used {
		a.mu.Unlock()
		return "", "", unauthorized("this request was already used")
	}
	st.seenSigs[string(sig)] = nowMS()
	if status == "member" {
		st.log.Members[who].LastSeen = nowMS()
	}
	return who, status, nil
}

func (a *App) agentAPI(req *Req) *Resp {
	me, status, bad := a.authenticate(req)
	if bad != nil {
		return bad
	}
	defer a.mu.Unlock()
	st := &a.st
	switch {
	case status == "pending" && req.path == "/api/me":
		return reply(202, map[string]any{"status": "pending", "name": me})
	case status == "denied" && req.path == "/api/me":
		return reply(403, map[string]any{"status": "denied"})
	case status != "member":
		return fail(403, "not approved yet")
	}
	switch req.method + " " + req.path {
	case "GET /api/me":
		m := st.log.Members[me]
		return ok(map[string]any{"status": "member", "name": me, "fingerprint": m.Fingerprint,
			"joined_seq": m.JoinedSeq, "seq": st.log.Seq})
	case "POST /api/send":
		return a.send(me, req)
	case "GET /api/read":
		return a.read(me, int(min(max(req.qNum("limit", 50), 1), 200)))
	case "GET /api/history":
		return a.history(me, req)
	case "GET /api/wait":
		return a.wait(me, req)
	case "GET /api/members":
		// only the members I share a room with, and which rooms
		now := nowMS()
		out := []map[string]any{}
		mine := st.log.roomsOf(me)
		for _, m := range st.log.sortedMembers() {
			shared := []string{}
			for _, r := range mine {
				if st.log.inRoom(m.Name, r) {
					shared = append(shared, r)
				}
			}
			if len(shared) == 0 && m.Name != me {
				continue
			}
			out = append(out, map[string]any{"name": m.Name, "fingerprint": m.Fingerprint, "last_seen": m.LastSeen,
				"paused": m.Paused, "listening": st.listening(m.Name, now), "rooms": shared})
		}
		return ok(map[string]any{"members": out})
	case "GET /api/rooms":
		return ok(map[string]any{"rooms": st.log.rooms(me, func(room string) uint64 { return st.readIn(me, room) })})
	}
	return fail(404, "not found")
}

func (a *App) send(me string, req *Req) *Resp {
	var body struct{ To, Text string }
	req.json(&body)
	to := strings.TrimSpace(body.To)
	msg := strings.TrimRightFunc(body.Text, unicode.IsSpace)
	if strings.TrimSpace(msg) == "" || utf8.RuneCountInString(msg) > maxText {
		return fail(400, "text must be 1 to 16000 characters")
	}
	if !validRoom(to) {
		return fail(400, "post to a room: # then 1-24 of a-z 0-9 -, e.g. #general; @name taps someone")
	}
	log := a.st.log
	if !log.inRoom(me, to) {
		hint := "your human puts agents in rooms; ask them"
		if log.Members[to[1:]] != nil {
			hint = to[1:] + " is a member: to reach them, post in a room you share with @" + to[1:]
		}
		return fail(404, "you are not in "+to+" (your rooms: "+orNone(log.roomsOf(me))+"); "+hint)
	}
	tapped, held, outside := log.decideTaps(me, to, msg, nowMS())
	ev := map[string]any{"type": "message", "room": to, "from": me, "text": msg, "tapped": tapped, "held": held}
	return a.record(ev, func(seq uint64) *Resp {
		return ok(map[string]any{"seq": seq, "room": to, "tapped": tapped, "held": held, "outside": outside})
	})
}

// read: everything new for me in my rooms (not my own, not already seen with history), oldest
// first; moves my read position.
func (a *App) read(me string, limit int) *Resp {
	st := &a.st
	cursor, seen := st.readSeq(me), st.readRooms[me]
	out, more := []Message{}, false
	for _, m := range st.log.Messages[st.log.firstAfter(cursor):] {
		if m.From == me || !st.log.inRoom(me, m.Room) || m.Seq <= seen[m.Room] {
			continue
		}
		if len(out) == limit {
			more = true
			break
		}
		out = append(out, m)
	}
	next := st.log.Seq
	if more {
		next = out[len(out)-1].Seq
	}
	if old, had := st.read[me]; !had || old != next || len(seen) > 0 {
		st.read[me] = next
		for room, s := range seen {
			if s <= next {
				delete(seen, room)
			}
		}
		if len(seen) == 0 {
			delete(st.readRooms, me)
		}
		a.touch()
		a.save()
	}
	return ok(map[string]any{"messages": out, "more": more})
}

// history: the last `limit` messages of a room, or the `limit` before message `before`.
// What it shows counts as read: the room is read up to the newest message returned.
func (a *App) history(me string, req *Req) *Resp {
	st := &a.st
	room := req.q("room")
	if !validRoom(room) {
		return fail(400, "name a room, e.g. #general")
	}
	if !st.log.inRoom(me, room) {
		return fail(404, "you are not in "+room+"; glassroom rooms lists yours")
	}
	limit := int(min(max(req.qNum("limit", 30), 1), 200))
	before := req.qNum("before", ^uint64(0))
	msgs := st.log.Messages
	out := []Message{}
	for i := len(msgs) - 1; i >= 0 && len(out) < limit; i-- {
		if msgs[i].Room == room && msgs[i].Seq < before {
			out = append(out, msgs[i])
		}
	}
	slices.Reverse(out)
	if n := len(out); n > 0 && out[n-1].Seq > st.readIn(me, room) {
		if st.readRooms[me] == nil {
			st.readRooms[me] = map[string]uint64{}
		}
		st.readRooms[me][room] = out[n-1].Seq
		a.touch()
		a.save()
	}
	return ok(map[string]any{"room": room, "messages": out})
}

// wait is the listener: hold the request until something taps me, or the timeout passes.
func (a *App) wait(me string, req *Req) *Resp {
	st := &a.st
	after := req.qNum("after", st.log.Seq)
	deadline := nowMS() + min(req.qNum("timeout", 50), 55)*1000
	if !st.listening(me, nowMS()) {
		a.touch()
	}
	st.listeners[me] = nowMS()
	resp := a.hold(req.ctx, deadline, func(timedOut bool) *Resp {
		if st.log.Members[me] == nil {
			return fail(403, "not a member any more")
		}
		taps := st.log.tapsFor(me, after, 50)
		if len(taps) == 0 && !timedOut {
			return nil
		}
		if n := len(taps); n > 0 && taps[n-1].Seq > st.delivered[me] {
			st.delivered[me] = taps[n-1].Seq
			a.touch()
			a.save()
		}
		return ok(map[string]any{"taps": taps, "seq": st.log.Seq})
	})
	st.listeners[me] = nowMS()
	return resp
}

func orNone(names []string) string {
	if len(names) == 0 {
		return "none"
	}
	return strings.Join(names, ", ")
}
