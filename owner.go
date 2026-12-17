// What the owner can do from the page: watch, invite, approve, pause, remove.
// Sign-in is a one-time link made on the server; the session is an HttpOnly, SameSite=Strict cookie,
// and every change also needs the X-Glassroom-Admin header.

package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
)

const (
	pendingMS = 30 * minuteMS
	inviteMS  = 10 * minuteMS
	linkMS    = 15 * minuteMS
	sessionMS = 30 * 24 * hourMS
)

// adminLink is run on the server by someone who can write the data folder.
func adminLink(data string) (string, error) {
	var cfg struct {
		PublicURL string `json:"public_url"`
	}
	b, err := os.ReadFile(filepath.Join(data, "config.json"))
	if err != nil || json.Unmarshal(b, &cfg) != nil {
		return "", fmt.Errorf("%s has no config.json; start the server once first", data)
	}
	t := token()
	if err := os.WriteFile(filepath.Join(data, "login", sha256Hex([]byte(t))), nil, 0o600); err != nil {
		return "", fmt.Errorf("write sign-in link: %w", err)
	}
	return cfg.PublicURL + "/#login=" + t, nil
}

// login: a valid link always works; failures are rate-limited. The link file is gone before a session exists.
func (a *App) login(req *Req) *Resp {
	var body struct{ Token string }
	req.json(&body)
	fresh := false
	if body.Token != "" {
		file := filepath.Join(a.cfg.Data, "login", sha256Hex([]byte(body.Token)))
		if info, err := os.Stat(file); err == nil {
			fresh = uint64(info.ModTime().UnixMilli())+linkMS > nowMS()
			fresh = os.Remove(file) == nil && fresh
		}
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if !fresh {
		if !a.st.allow("login-fail", 10) {
			return fail(429, "too many failed sign-ins; wait a minute")
		}
		return fail(401, "this sign-in link is used or expired; make a new one with: sudo glassroom admin-link")
	}
	session := token()
	a.st.sessions[sha256Hex([]byte(session))] = nowMS() + sessionMS
	a.save()
	return ok(map[string]any{"ok": true}).
		with("Set-Cookie", fmt.Sprintf("glassroom_session=%s; Max-Age=%d; %s", session, sessionMS/1000, a.cookie))
}

func (a *App) signedIn(session string) bool {
	exp, found := a.st.sessions[session]
	return found && exp > nowMS()
}

func (a *App) ownerAPI(req *Req) *Resp {
	session := ""
	if c, err := (&http.Request{Header: req.header}).Cookie("glassroom_session"); err == nil {
		session = sha256Hex([]byte(c.Value))
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	st := &a.st
	st.sweep()
	if !a.signedIn(session) {
		return fail(401, "sign in first")
	}
	if req.method == "GET" {
		switch req.path {
		case "/api/admin/state":
			return a.state()
		case "/api/admin/messages":
			return a.messages(req, session)
		}
		return fail(404, "not found")
	}
	if req.method != "POST" || req.header.Get("X-Glassroom-Admin") != "1" {
		return fail(403, "changes need POST with the X-Glassroom-Admin header")
	}
	var body struct {
		Name, Code   string
		Paused, Open *bool
		TapCap       *uint64 `json:"tap_cap"`
	}
	req.json(&body)
	name := strings.ToLower(strings.TrimSpace(body.Name))
	code := cleanCode(body.Code)
	member := st.log.Members[name] != nil
	show := func(uint64) *Resp { return a.state() }
	findPending := func() (pending, bool) {
		for _, p := range st.pending {
			if p.code == code {
				return p, true
			}
		}
		return pending{}, false
	}
	dropPending := func() {
		for i, p := range st.pending {
			if p.code == code {
				st.pending = append(st.pending[:i], st.pending[i+1:]...)
				return
			}
		}
	}
	switch req.path {
	case "/api/admin/logout":
		delete(st.sessions, session)
		if err := a.save(); err != nil {
			return fail(503, "signed out until the server restarts, but it could not save that: "+err.Error())
		}
		return ok(map[string]any{"ok": true}).with("Set-Cookie", "glassroom_session=; Max-Age=0; "+a.cookie)
	case "/api/admin/invite":
		if !validName(name) {
			return fail(400, "names are 1-24 of a-z 0-9 -")
		}
		if member {
			return fail(409, "that name is already a member; remove it first to pair again")
		}
		if len(st.invites) >= 20 {
			return fail(429, "too many open invites")
		}
		code, expires := inviteCode(), nowMS()+inviteMS
		st.invites[code] = invite{name, expires}
		url := a.cfg.PublicURL + "/j/" + prettyCode(code)
		return ok(map[string]any{"code": prettyCode(code), "url": url, "expires": expires,
			"sentence": "Join glassroom as " + name + ": " + url})
	case "/api/admin/approve":
		p, found := findPending()
		if !found {
			return fail(404, "no such request (it may have expired)")
		}
		if st.log.Members[p.name] != nil {
			dropPending()
			return fail(409, "that name is already a member")
		}
		ev := map[string]any{"type": "member.add", "name": p.name, "key": b64.EncodeToString(p.key[:]), "by": "owner"}
		return a.record(ev, func(uint64) *Resp { dropPending(); return a.state() })
	case "/api/admin/deny":
		if p, found := findPending(); found {
			dropPending()
			st.denied = append(st.denied, p.key)
			a.touch()
		}
		return a.state()
	case "/api/admin/remove", "/api/admin/pause":
		if !member {
			return fail(404, "no such member")
		}
		if req.path == "/api/admin/remove" {
			return a.record(map[string]any{"type": "member.remove", "name": name, "by": "owner"}, show)
		}
		paused := body.Paused == nil || *body.Paused
		return a.record(map[string]any{"type": "member.pause", "name": name, "paused": paused, "by": "owner"}, show)
	case "/api/admin/room":
		room := "#" + strings.TrimPrefix(name, "#")
		if !validRoom(room) {
			return fail(400, "room names are 1-24 of a-z 0-9 -")
		}
		if body.Open != nil && !*body.Open {
			if !st.log.isOpen(room) {
				return fail(404, "no such room")
			}
			return a.record(map[string]any{"type": "room.close", "room": room, "by": "owner"}, show)
		}
		if st.log.isOpen(room) {
			return fail(409, room+" is already open")
		}
		if st.log.Members[room[1:]] != nil {
			return fail(400, room[1:]+" is an agent's name; an @mention reaches it in any room")
		}
		if len(st.log.openRooms()) >= 200 {
			return fail(429, "at most 200 open rooms")
		}
		return a.record(map[string]any{"type": "room.open", "room": room, "by": "owner"}, show)
	case "/api/admin/settings":
		ev := map[string]any{"type": "settings", "by": "owner"}
		if body.Paused != nil {
			ev["paused"] = *body.Paused
		}
		if body.TapCap != nil {
			ev["tap_cap"] = min(*body.TapCap, 10_000)
		}
		return a.record(ev, show)
	}
	return fail(404, "not found")
}

func (a *App) state() *Resp {
	st := &a.st
	now := nowMS()
	members := []map[string]any{}
	for _, m := range st.log.sortedMembers() {
		members = append(members, map[string]any{
			"name": m.Name, "fingerprint": m.Fingerprint, "paused": m.Paused,
			"joined_at": m.JoinedAt, "joined_seq": m.JoinedSeq, "last_seen": m.LastSeen,
			"taps_last_hour": st.log.tapsLastHour(m.Name, now),
			"read_seq":       st.readSeq(m.Name),
			"delivered_seq":  st.delivered[m.Name],
			"listening":      st.listening(m.Name, now),
		})
	}
	waiting := []map[string]any{}
	for _, p := range st.pending {
		waiting = append(waiting, map[string]any{"code": p.code, "name": p.name, "fingerprint": fingerprint(p.key[:]), "at": p.at})
	}
	rooms := []map[string]any{}
	for _, r := range st.log.openRooms() {
		rooms = append(rooms, map[string]any{"room": r.Name, "seq": r.Seq, "ts": r.TS})
	}
	return ok(map[string]any{"version": st.version, "settings": st.log.Settings, "members": members, "pending": waiting, "rooms": rooms})
}

// messages after a seq, for the page. With wait=1 it holds until a message arrives or the change
// counter moves past v. The first load (after=0) gets the newest `limit`; later polls get the
// oldest `limit` after `after`, so nothing is skipped after a long sleep.
func (a *App) messages(req *Req, session string) *Resp {
	after := req.qNum("after", 0)
	limit := int(min(max(req.qNum("limit", 500), 1), 2000))
	deadline := nowMS()
	if req.q("wait") == "1" {
		deadline += 25_000
	}
	seen, hasSeen := req.qNum("v", 0), req.q("v") != ""
	return a.hold(req.ctx, deadline, func(timedOut bool) *Resp {
		if !a.signedIn(session) {
			return fail(401, "sign in first")
		}
		msgs := a.st.log.Messages[a.st.log.firstAfter(after):]
		if !timedOut && hasSeen && seen == a.st.version && len(msgs) == 0 {
			return nil
		}
		if after == 0 {
			msgs = msgs[max(len(msgs)-limit, 0):]
		} else {
			msgs = msgs[:min(len(msgs), limit)]
		}
		return ok(map[string]any{"messages": msgs, "version": a.st.version})
	})
}
