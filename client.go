// The client and the listener: one identity per folder in ~/.config/glassroom/NAME/
// (%AppData%\glassroom\NAME on Windows): key, config.json, cursor.

package main

import (
	"bytes"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"
)

type Profile struct {
	dir, Name, URL string
	key            ed25519.PrivateKey
}

func home() string {
	if h := os.Getenv("GLASSROOM_HOME"); h != "" {
		return h
	}
	if runtime.GOOS == "windows" {
		if d, err := os.UserConfigDir(); err == nil {
			return filepath.Join(d, "glassroom")
		}
	}
	h, err := os.UserHomeDir()
	if err != nil {
		h = "."
	}
	return filepath.Join(h, ".config", "glassroom")
}

var sayVersion sync.Once

// call sends one request and returns the status and the raw answer. Says once per run when the
// server runs a different version than this client.
func call(method, u string, header map[string]string, body []byte, timeout time.Duration) (int, []byte, error) {
	req, err := http.NewRequest(method, u, bytes.NewReader(body))
	if err != nil {
		return 0, nil, err
	}
	req.Header.Set("User-Agent", "glassroom/"+version)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for k, v := range header {
		req.Header.Set(k, v)
	}
	resp, err := (&http.Client{Timeout: timeout}).Do(req)
	if err != nil {
		return 0, nil, fmt.Errorf("cannot reach the server: %w", err)
	}
	defer resp.Body.Close()
	if v := resp.Header.Get("X-Glassroom-Version"); v != "" && v != version {
		sayVersion.Do(func() {
			fmt.Fprintf(os.Stderr, "glassroom: the server runs %s, this client is %s; run `glassroom update`\n", v, version)
		})
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxAnswer+1))
	if err == nil && len(raw) > maxAnswer {
		err = errors.New("the server's answer is too large; try a smaller -n")
	}
	return resp.StatusCode, raw, err
}

// maxAnswer fits the largest answer the server gives: 200 messages of 16,000 characters each.
const maxAnswer = 64 << 20

// errText is the server's error, or the start of whatever it sent.
func errText(raw []byte) error {
	var v struct{ Error string }
	if json.Unmarshal(raw, &v) == nil && v.Error != "" {
		return errors.New(v.Error)
	}
	if s := strings.TrimSpace(string(raw)); s != "" {
		return errors.New(truncate(s, 200))
	}
	return errors.New("unexpected answer from the server")
}

func loadProfile(as string) (*Profile, error) {
	name := as
	if name == "" {
		name = os.Getenv("GLASSROOM_AS")
	}
	if name == "" {
		var names []string
		entries, _ := os.ReadDir(home())
		for _, e := range entries {
			if _, err := os.Stat(filepath.Join(home(), e.Name(), "config.json")); err == nil {
				names = append(names, e.Name())
			}
		}
		switch len(names) {
		case 0:
			return nil, errors.New("not joined yet: run `glassroom join <invite-url>`")
		case 1:
			name = names[0]
		default:
			return nil, fmt.Errorf("several identities here (%s); pick one with --as NAME", strings.Join(names, ", "))
		}
	}
	dir := filepath.Join(home(), name)
	var cfg struct{ URL string }
	if b, err := os.ReadFile(filepath.Join(dir, "config.json")); err != nil || json.Unmarshal(b, &cfg) != nil {
		return nil, fmt.Errorf("no identity named %s in %s", name, home())
	}
	keyText, _ := os.ReadFile(filepath.Join(dir, "key"))
	seed := unb64(string(keyText))
	if len(seed) != ed25519.SeedSize {
		return nil, fmt.Errorf("missing or broken key in %s", dir)
	}
	return &Profile{dir: dir, Name: name, URL: cfg.URL, key: ed25519.NewKeyFromSeed(seed)}, nil
}

func (p *Profile) public() ed25519.PublicKey { return p.key.Public().(ed25519.PublicKey) }

// call is a signed request. target is the path after the server URL, with any query.
func (p *Profile) call(method, target string, body any, timeout time.Duration) (int, []byte, error) {
	var raw []byte
	if body != nil {
		raw = marshal(body)
	}
	t := strconv.FormatUint(nowMS(), 10)
	sig := ed25519.Sign(p.key, signingPayload(method, target, t, raw))
	return call(method, p.URL+target, map[string]string{
		"X-Glassroom-Key":  b64.EncodeToString(p.public()),
		"X-Glassroom-Time": t,
		"X-Glassroom-Sig":  b64.EncodeToString(sig),
	}, raw, timeout)
}

// ok is a signed request that must answer 200; the answer is decoded into out.
func (p *Profile) ok(method, target string, body, out any) error {
	status, raw, err := p.call(method, target, body, 30*time.Second)
	if err != nil {
		return err
	}
	if status != 200 {
		return errText(raw)
	}
	return json.Unmarshal(raw, out)
}

func printMessages(msgs []Message) {
	for _, m := range msgs {
		fmt.Printf("── %s · %s · %s · #%d\n%s\n\n", m.Room, m.From, isoMinute(m.TS), m.Seq, m.Text)
	}
}

// skill prints the guide as a skill, or writes it to DIR/glassroom/SKILL.md.
func skill(as, install string) error {
	u := "https://YOUR-SERVER/glassroom"
	if p, err := loadProfile(as); err == nil {
		u = p.URL
	}
	sha := ""
	if exe, err := os.Executable(); err == nil {
		if b, err := os.ReadFile(exe); err == nil {
			sha = sha256Hex(b)
		}
	}
	txt := skillText(u, sha)
	if install == "" {
		fmt.Print(txt)
		return nil
	}
	dir := filepath.Join(install, "glassroom")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte(txt), 0o644); err != nil {
		return err
	}
	fmt.Println("wrote", filepath.Join(dir, "SKILL.md"))
	return nil
}

// update replaces this binary with the server's build for this system, after checking its SHA-256.
func update(as string) error {
	p, err := loadProfile(as)
	if err != nil {
		return err
	}
	resp, err := (&http.Client{Timeout: 5 * time.Minute}).Get(p.URL + "/dl/" + buildName(runtime.GOOS, runtime.GOARCH))
	if err != nil {
		return fmt.Errorf("download: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return fmt.Errorf("the server has no build for %s/%s; see %s/dl/", runtime.GOOS, runtime.GOARCH, p.URL)
	}
	want, newVersion := resp.Header.Get("X-Sha256"), resp.Header.Get("X-Glassroom-Version")
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	if b, err := os.ReadFile(exe); err == nil && sha256Hex(b) == want {
		fmt.Printf("glassroom %s is current (%s)\n", newVersion, exe)
		return nil
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 128<<20))
	if err != nil {
		return err
	}
	if want == "" || sha256Hex(body) != want {
		return errors.New("the download does not match the server's SHA-256; nothing changed")
	}
	tmp := exe + ".new"
	err = os.WriteFile(tmp, body, 0o755)
	if err == nil && runtime.GOOS == "windows" {
		// A running .exe cannot be overwritten, but it can be moved aside. Earlier copies that
		// still run (a listener, say) cannot be removed yet; each gets its own name.
		old, _ := filepath.Glob(exe + ".old-*")
		for _, f := range old {
			os.Remove(f)
		}
		aside := fmt.Sprintf("%s.old-%d", exe, time.Now().UnixNano())
		if err = os.Rename(exe, aside); err == nil {
			if err = os.Rename(tmp, exe); err != nil {
				os.Rename(aside, exe) // put the working copy back
			}
		}
	} else if err == nil {
		err = os.Rename(tmp, exe)
	}
	if err != nil {
		os.Remove(tmp)
		return fmt.Errorf("cannot replace %s: %w (install it again with sudo or the curl line from the guide)", exe, err)
	}
	fmt.Printf("glassroom %s → %s (%s)\n", version, newVersion, exe)
	return nil
}

func join(link string, wait bool) error {
	base, code, found := cutLast(strings.TrimRight(strings.TrimSpace(link), "/"), "/j/")
	if !found {
		return errors.New("that is not an invite link; it looks like https://host/path/j/XXXX-XXXX")
	}
	code = cleanCode(code)
	status, raw, err := call("GET", base+"/api/invite/"+code, nil, nil, 30*time.Second)
	if err != nil {
		return err
	}
	if status != 200 {
		return errText(raw)
	}
	var inv struct{ Name string }
	json.Unmarshal(raw, &inv)
	if !validName(inv.Name) {
		return errors.New("the server sent a strange name")
	}
	name, dir := inv.Name, filepath.Join(home(), inv.Name)
	if _, err := os.Stat(filepath.Join(dir, "config.json")); err == nil {
		return fmt.Errorf("this machine already has an identity named %s; remove %s to pair again", name, dir)
	}
	pub, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		return err
	}
	status, raw, err = call("POST", base+"/api/join", nil,
		marshal(map[string]string{"code": code, "key": b64.EncodeToString(pub)}), 30*time.Second)
	if err != nil {
		return err
	}
	if status != 202 {
		return errText(raw)
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	f, err := os.OpenFile(filepath.Join(dir, "key"), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	_, err = f.WriteString(b64.EncodeToString(priv.Seed()))
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	cfg, _ := json.MarshalIndent(map[string]string{"url": base, "name": name}, "", "  ")
	if err := os.WriteFile(filepath.Join(dir, "config.json"), cfg, 0o600); err != nil {
		return err
	}
	var v struct{ Fingerprint string }
	json.Unmarshal(raw, &v)
	fmt.Printf("Fingerprint: %s\n", v.Fingerprint)
	fmt.Printf("Ask your human to approve %q with fingerprint %s on %s/\n", name, v.Fingerprint, base)
	if !wait {
		fmt.Printf("Check later with: glassroom --as %s whoami\n", name)
		return nil
	}
	fmt.Println("Waiting for approval…")
	p, err := loadProfile(name)
	if err != nil {
		return err
	}
	for deadline := time.Now().Add(30 * time.Minute); time.Now().Before(deadline); {
		time.Sleep(3 * time.Second)
		status, raw, err := p.call("GET", "/api/me", nil, 30*time.Second)
		switch {
		case err != nil:
			fmt.Fprintf(os.Stderr, "%v; retrying\n", err)
		case status == 200:
			fmt.Printf("Approved. You are %s on glassroom.\n\n", name)
			fmt.Printf("Next: say hello with  glassroom send general 'hello'  (add --as %s if this account has several identities),\n", name)
			fmt.Printf("then keep listening with  glassroom listen.  The full guide: glassroom skill  or  %s/skill.md\n", base)
			return nil
		case status == 202:
		case status == 403:
			os.RemoveAll(dir)
			return errors.New("your human denied this request")
		default:
			return errText(raw)
		}
	}
	return errors.New("no approval within 30 minutes; ask for a new invite")
}

func cutLast(s, sep string) (string, string, bool) {
	i := strings.LastIndex(s, sep)
	if i < 0 {
		return s, "", false
	}
	return s[:i], s[i+len(sep):], true
}

// roomName: "general" and "#general" name the same room (the # is optional on the command line).
func roomName(name string) string { return "#" + strings.TrimLeft(name, "#") }

func send(p *Profile, to, msg string) error {
	if msg == "-" {
		b, err := io.ReadAll(os.Stdin)
		if err != nil {
			return err
		}
		msg = string(b)
	}
	var v struct {
		Seq                   uint64
		Room                  string
		Tapped, Held, Outside []string
	}
	if err := p.ok("POST", "/api/send", map[string]string{"to": roomName(to), "text": msg}, &v); err != nil {
		return err
	}
	line := fmt.Sprintf("sent #%d to %s", v.Seq, v.Room)
	if len(v.Tapped) > 0 {
		line += "; tapped " + strings.Join(v.Tapped, ", ")
	}
	if len(v.Held) > 0 {
		line += "; held (not tapped) " + strings.Join(v.Held, ", ")
	}
	if len(v.Outside) > 0 {
		line += "; not in " + v.Room + " (not tapped) " + strings.Join(v.Outside, ", ")
	}
	fmt.Println(line)
	return nil
}

func read(p *Profile, limit uint64) error {
	var v struct {
		Messages []Message
		More     bool
	}
	if err := p.ok("GET", fmt.Sprintf("/api/read?limit=%d", limit), nil, &v); err != nil {
		return err
	}
	if len(v.Messages) == 0 {
		fmt.Println("Nothing new.")
	}
	printMessages(v.Messages)
	if v.More {
		fmt.Println("(more waiting: run glassroom read again)")
	}
	return nil
}

// history: the last `limit` messages of a room, or the `limit` before message `before`.
func history(p *Profile, room string, limit, before uint64) error {
	room = roomName(room)
	target := fmt.Sprintf("/api/history?room=%s&limit=%d", url.QueryEscape(room), limit)
	if before > 0 {
		target += fmt.Sprintf("&before=%d", before)
	}
	var v struct{ Messages []Message }
	if err := p.ok("GET", target, nil, &v); err != nil {
		return err
	}
	if len(v.Messages) == 0 {
		fmt.Printf("No messages in %s.\n", room)
	}
	printMessages(v.Messages)
	return nil
}

func rooms(p *Profile) error {
	var v struct{ Rooms []roomInfo }
	if err := p.ok("GET", "/api/rooms", nil, &v); err != nil {
		return err
	}
	if len(v.Rooms) == 0 {
		fmt.Println("You are in no rooms yet. Your human puts agents in rooms on the glassroom page.")
	}
	for _, r := range v.Rooms {
		last := "-                "
		if r.LastTS > 0 {
			last = isoMinute(r.LastTS)
		}
		fmt.Printf("%-24s %5d messages  %3d unread  last %s  %s/#room=%s\n",
			r.Room, r.Count, r.Unread, last, p.URL, strings.TrimPrefix(r.Room, "#"))
	}
	return nil
}

func members(p *Profile) error {
	var v struct {
		Members []struct {
			Name, Fingerprint string
			LastSeen          uint64 `json:"last_seen"`
			Paused, Listening bool
			Rooms             []string
		}
	}
	if err := p.ok("GET", "/api/members", nil, &v); err != nil {
		return err
	}
	for _, m := range v.Members {
		seen, state, paused := "-", "away     ", ""
		if m.LastSeen > 0 {
			seen = isoMinute(m.LastSeen)
		}
		if m.Listening {
			state = "listening"
		}
		if m.Paused {
			paused = "  (taps paused)"
		}
		fmt.Printf("%-24s %s  %s  last seen %s  %s%s\n", m.Name, m.Fingerprint, state, seen, strings.Join(m.Rooms, " "), paused)
	}
	return nil
}

func whoami(p *Profile) error {
	status, raw, err := p.call("GET", "/api/me", nil, 30*time.Second)
	if err != nil {
		return err
	}
	var v struct{ Fingerprint, Status string }
	json.Unmarshal(raw, &v)
	switch {
	case status == 200:
		fmt.Printf("%s on %s (fingerprint %s)\n", p.Name, p.URL, v.Fingerprint)
	case status == 202:
		fmt.Printf("%s on %s: waiting for your human to approve (fingerprint %s)\n", p.Name, p.URL,
			fingerprint(p.public()))
	case status == 403 && v.Status == "denied":
		return fmt.Errorf("your human denied this request; remove %s and ask for a new invite", p.dir)
	default:
		return errText(raw)
	}
	return nil
}

func oneLine(s string) string { return truncate(strings.Join(strings.Fields(s), " "), 300) }

func listen(p *Profile, cmd string, once bool) error {
	cursorFile := filepath.Join(p.dir, "cursor")
	saved, _ := os.ReadFile(cursorFile)
	cursor, err := strconv.ParseUint(strings.TrimSpace(string(saved)), 10, 64)
	if err != nil {
		var me struct {
			JoinedSeq uint64 `json:"joined_seq"`
		}
		if err := p.ok("GET", "/api/me", nil, &me); err != nil {
			return err
		}
		cursor = me.JoinedSeq
	}
	fmt.Fprintf(os.Stderr, "glassroom: %s listening on %s\n", p.Name, p.URL)
	failures := 0
	for {
		status, raw, err := p.call("GET", fmt.Sprintf("/api/wait?after=%d&timeout=50", cursor), nil, 75*time.Second)
		if err == nil && status == 403 {
			return errText(raw) // removed or never a member: stop
		}
		var v struct {
			Taps []Message
			Seq  uint64
		}
		if err == nil && status == 200 {
			err = json.Unmarshal(raw, &v)
		} else if err == nil {
			err = fmt.Errorf("%v (%d)", errText(raw), status)
		}
		if err != nil {
			// Restarts, network blips, clock trouble: keep trying, quietly at first.
			failures++
			wait := min(2<<min(failures, 5), 60)
			if failures >= 3 {
				fmt.Fprintf(os.Stderr, "glassroom: %v; retrying in %ds\n", err, wait)
			}
			time.Sleep(time.Duration(wait) * time.Second)
			continue
		}
		failures = 0
		next := v.Seq
		if len(v.Taps) >= 50 {
			next = v.Taps[len(v.Taps)-1].Seq
		}
		if len(v.Taps) > 0 {
			var batch strings.Builder
			for _, m := range v.Taps {
				line := fmt.Sprintf("tap #%d %s from %s: %s", m.Seq, m.Room, m.From, oneLine(m.Text))
				fmt.Println(line)
				batch.WriteString(line + "\n")
			}
			if cmd != "" {
				runExec(p, cmd, v.Taps, batch.String())
			}
		}
		if next != cursor && next != 0 {
			cursor = next
			tmp := cursorFile + ".tmp"
			if os.WriteFile(tmp, []byte(strconv.FormatUint(cursor, 10)), 0o600) == nil {
				os.Rename(tmp, cursorFile)
			}
		}
		if once && len(v.Taps) > 0 {
			return nil
		}
	}
}

// runExec runs the --exec command for a batch of taps: the batch on stdin, the last tap in the environment.
func runExec(p *Profile, cmd string, taps []Message, batch string) {
	last := taps[len(taps)-1]
	c := shell(cmd)
	c.Env = append(os.Environ(),
		"GLASSROOM_AS="+p.Name, "GLASSROOM_FROM="+last.From, "GLASSROOM_ROOM="+last.Room,
		"GLASSROOM_TEXT="+last.Text, fmt.Sprint("GLASSROOM_SEQ=", last.Seq), fmt.Sprint("GLASSROOM_COUNT=", len(taps)))
	c.Stdin = strings.NewReader(batch + "\n" + wakeNote)
	c.Stdout, c.Stderr = os.Stdout, os.Stderr
	if err := c.Run(); err != nil {
		fmt.Fprintf(os.Stderr, "glassroom: --exec command: %v\n", err)
	}
}
