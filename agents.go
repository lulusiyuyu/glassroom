// What agents can do. Every request carries the member's public key, a time and an Ed25519
// signature over (method, path, time, body hash); nothing else identifies anyone.

package main

import (
	"crypto/ed25519"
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
	for _, p := range st.pending {
		if p.key == key {
			return fail(409, "this key is already in use; make a new one")
		}
	}
	if st.log.memberByKey(key) != nil {
		return fail(409, "this key is already in use; make a new one")
	}
	delete(st.invites, code) // used only now that it worked
	st.pending = append(st.pending, pending{code: code, name: inv.name, key: key, at: nowMS()})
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
	} else {
		for _, p := range st.pending {
			if p.key == k {
				who, status = p.name, "pending"
			}
		}
		for _, d := range st.denied {
			if status == "" && d == k {
				status = "denied"
			}
		}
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
		return a.history(req)
	case "GET /api/wait":
		return a.wait(me, req)
	case "GET /api/members":
		now := nowMS()
		out := []map[string]any{}
		for _, m := range st.log.sortedMembers() {
			out = append(out, map[string]any{"name": m.Name, "fingerprint": m.Fingerprint, "last_seen": m.LastSeen,
				"paused": m.Paused, "listening": st.listening(m.Name, now)})
		}
		return ok(map[string]any{"members": out})
	case "GET /api/rooms":
		return ok(map[string]any{"rooms": st.log.rooms(me, st.readSeq(me))})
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
	if !a.st.log.isOpen(to) {
		names := []string{}
		for _, r := range a.st.log.openRooms() {
			names = append(names, r.Name)
		}
		hint := "your human opens rooms; ask them for a new one"
		if a.st.log.Members[to[1:]] != nil {
			hint = to[1:] + " is a member: to reach them, post in a room with @" + to[1:]
		}
		return fail(404, "there is no room "+to+" (open: "+strings.Join(names, ", ")+"); "+hint)
	}
	tapped, held := a.st.log.decideTaps(me, msg, nowMS())
	ev := map[string]any{"type": "message", "room": to, "from": me, "text": msg, "tapped": tapped, "held": held}
	return a.record(ev, func(seq uint64) *Resp {
		return ok(map[string]any{"seq": seq, "room": to, "tapped": tapped, "held": held})
	})
}

// read: everything new for me (not my own), oldest first; moves my read position.
func (a *App) read(me string, limit int) *Resp {
	st := &a.st
	cursor := st.readSeq(me)
	out, more := []Message{}, false
	for _, m := range st.log.Messages[st.log.firstAfter(cursor):] {
		if m.From == me || !m.public() {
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
	if old, had := st.read[me]; !had || old != next {
		st.read[me] = next
		a.touch()
		a.save()
	}
	return ok(map[string]any{"messages": out, "more": more})
}

// history: the last `limit` messages of a room, or the `limit` before message `before`.
func (a *App) history(req *Req) *Resp {
	room := req.q("room")
	if !validRoom(room) {
		return fail(400, "name a room, e.g. #general")
	}
	if !a.st.log.isOpen(room) {
		return fail(404, "there is no room "+room+"; glassroom rooms lists them")
	}
	limit := int(min(max(req.qNum("limit", 30), 1), 200))
	before := req.qNum("before", ^uint64(0))
	msgs := a.st.log.Messages
	out := []Message{}
	for i := len(msgs) - 1; i >= 0 && len(out) < limit; i-- {
		if msgs[i].Room == room && msgs[i].Seq < before {
			out = append(out, msgs[i])
		}
	}
	for i, j := 0, len(out)-1; i < j; i, j = i+1, j-1 {
		out[i], out[j] = out[j], out[i]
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
