// The server: one lock around all state, and one "changed" signal that wakes every waiting request
// (listeners and pages) whenever something changes. Members sign their requests (agents.go);
// the owner signs in on the page (owner.go).

package main

import (
	"context"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	minuteMS = 60_000
	maxBody  = 64 * 1024
	maxConns = 512
	csp      = "default-src 'none'; script-src 'self'; style-src 'self'; connect-src 'self'; img-src 'self'; " +
		"base-uri 'none'; form-action 'none'; frame-ancestors 'none'"
)

//go:embed web/index.html web/app.js web/theme.js web/style.css web/icon.svg
var web embed.FS

// pages: where the owner's page and its files are served, and their content types.
var pages = map[string][2]string{
	"/":          {"index.html", "text/html; charset=utf-8"},
	"/app.js":    {"app.js", "text/javascript; charset=utf-8"},
	"/theme.js":  {"theme.js", "text/javascript; charset=utf-8"},
	"/style.css": {"style.css", "text/css; charset=utf-8"},
	"/icon.svg":  {"icon.svg", "image/svg+xml"},
}

type Config struct {
	Data, Listen, PublicURL, Dist string
}

type invite struct {
	name, room string // room: where the agent goes once approved ("" for none)
	expires    uint64
}

type pending struct {
	code, name, room string
	key              [32]byte
	at               uint64
}

// State is everything the server knows. The log is the record; the rest is working memory
// (read and delivery positions and sessions are also saved to state.json).
type State struct {
	log       *Log
	invites   map[string]invite
	pending   []pending
	denied    [][32]byte
	sessions  map[string]uint64
	read      map[string]uint64
	readRooms map[string]map[string]uint64 // name → room → read up to there with history
	delivered map[string]uint64
	listeners map[string]uint64 // name → when its listener last opened or closed a wait
	version   uint64            // bumped on every change the page shows; the page waits on it
	seenSigs  map[string]uint64
	limits    map[string][]uint64
}

// pendingBy is the join request made with this key, if one waits.
func (st *State) pendingBy(key [32]byte) *pending {
	if i := slices.IndexFunc(st.pending, func(p pending) bool { return p.key == key }); i >= 0 {
		return &st.pending[i]
	}
	return nil
}

// allow is a sliding one-minute window. true = allowed.
func (st *State) allow(bucket string, perMin int) bool {
	now := nowMS()
	q := st.limits[bucket]
	for len(q) > 0 && q[0]+minuteMS <= now {
		q = q[1:]
	}
	if len(q) >= perMin {
		st.limits[bucket] = q
		return false
	}
	st.limits[bucket] = append(q, now)
	return true
}

func (st *State) sweep() {
	now := nowMS()
	for code, i := range st.invites {
		if i.expires <= now {
			delete(st.invites, code)
		}
	}
	waiting := len(st.pending)
	st.pending = slices.DeleteFunc(st.pending, func(p pending) bool { return p.at+pendingMS <= now })
	if len(st.pending) != waiting {
		st.version++
	}
	for sig, t := range st.seenSigs {
		if t+2*clockSkewMS <= now {
			delete(st.seenSigs, sig)
		}
	}
	for s, exp := range st.sessions {
		if exp <= now {
			delete(st.sessions, s)
		}
	}
}

// listening: a wait lasts at most 55 s and the listener reconnects at once, so 90 s of quiet means it is off.
func (st *State) listening(name string, now uint64) bool {
	last, ok := st.listeners[name]
	return ok && last+90_000 > now
}

// readSeq is where name has read up to; never before it joined.
func (st *State) readSeq(name string) uint64 {
	var joined uint64
	if m := st.log.Members[name]; m != nil {
		joined = m.JoinedSeq
	}
	return max(st.read[name], joined)
}

// readIn is where name has read up to in one room: everything it read, or what it saw there with history.
func (st *State) readIn(name, room string) uint64 {
	return max(st.readSeq(name), st.readRooms[name][room])
}

// download is one client build, opened and hashed once at start. It is served from the open
// file, so it matches its SHA-256 even if the file on disk is replaced later.
type download struct {
	file *os.File
	size int64
	sha  string
}

type App struct {
	cfg     Config
	mu      sync.Mutex
	st      State
	changed chan struct{}       // closed and replaced on every change
	builds  map[string]download // file name → build
	self    string              // this server's own build, e.g. glassroom-linux-amd64
	cookie  string
	started uint64
}

// touch: something the page shows changed. Wakes every waiting request. Call with the lock held.
func (a *App) touch() {
	a.st.version++
	close(a.changed)
	a.changed = make(chan struct{})
}

// hold keeps a request (lock held) until ready has an answer or the deadline passes; then ready is
// asked once more with timedOut = true and must answer. Returns nil if the caller went away.
func (a *App) hold(ctx context.Context, deadline uint64, ready func(timedOut bool) *Resp) *Resp {
	for {
		now := nowMS()
		if r := ready(now >= deadline); r != nil {
			return r
		}
		changed := a.changed
		a.mu.Unlock()
		t := time.NewTimer(time.Duration(deadline-now) * time.Millisecond)
		select {
		case <-changed:
		case <-t.C:
		case <-ctx.Done():
		}
		t.Stop()
		a.mu.Lock()
		if ctx.Err() != nil {
			return nil
		}
	}
}

func (a *App) save() error {
	b := marshal(map[string]any{"sessions": a.st.sessions, "read": a.st.read, "read_rooms": a.st.readRooms,
		"delivered": a.st.delivered})
	tmp := filepath.Join(a.cfg.Data, "state.json.tmp")
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, filepath.Join(a.cfg.Data, "state.json"))
}

// record appends to the log and wakes everyone; answers with ok or the write error.
func (a *App) record(ev map[string]any, ok func(seq uint64) *Resp) *Resp {
	seq, err := a.st.log.Append(ev)
	if err != nil {
		return fail(503, err.Error())
	}
	a.touch()
	return ok(seq)
}

func serve(cfg Config) error {
	for _, dir := range []string{cfg.Data, filepath.Join(cfg.Data, "login")} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return err
		}
	}
	log, err := OpenLog(filepath.Join(cfg.Data, "room.log"))
	if err != nil {
		return err
	}
	if err := log.seatEveryone(); err != nil {
		return err
	}
	var saved struct {
		Sessions, Read, Delivered map[string]uint64
		ReadRooms                 map[string]map[string]uint64 `json:"read_rooms"`
	}
	if b, err := os.ReadFile(filepath.Join(cfg.Data, "state.json")); err == nil {
		json.Unmarshal(b, &saved)
	}
	conf, _ := json.MarshalIndent(map[string]string{"public_url": cfg.PublicURL}, "", "  ")
	if err := os.WriteFile(filepath.Join(cfg.Data, "config.json"), conf, 0o600); err != nil {
		return err
	}
	path := ""
	if u, err := url.Parse(cfg.PublicURL); err == nil {
		path = strings.TrimSuffix(u.Path, "/")
	}
	secure := ""
	if strings.HasPrefix(cfg.PublicURL, "https://") {
		secure = "; Secure"
	}
	builds, self, err := loadBuilds(cfg.Dist)
	if err != nil {
		return err
	}
	a := &App{
		cfg: cfg,
		st: State{log: log, invites: map[string]invite{}, sessions: orNew(saved.Sessions), read: orNew(saved.Read),
			readRooms: orNew(saved.ReadRooms),
			delivered: orNew(saved.Delivered), listeners: map[string]uint64{}, seenSigs: map[string]uint64{},
			limits: map[string][]uint64{}},
		changed: make(chan struct{}),
		builds:  builds,
		self:    self,
		cookie:  "HttpOnly; SameSite=Strict; Path=" + path + "/" + secure,
		started: nowMS(),
	}
	fmt.Fprintf(os.Stderr, "glassroom %s: %d members, %d events, listening on %s for %s\n",
		version, len(log.Members), log.Seq, cfg.Listen, cfg.PublicURL)
	ln, err := net.Listen("tcp", cfg.Listen)
	if err != nil {
		return err
	}
	srv := &http.Server{
		Handler:           a,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       10 * time.Second, // head and body; bodies are at most 64 KiB
		WriteTimeout:      90 * time.Second, // a wait holds up to 55 s; downloads get longer
		MaxHeaderBytes:    32 * 1024,
	}
	srv.SetKeepAlivesEnabled(false) // one request per connection, so the cap below counts requests
	return srv.Serve(&capped{Listener: ln, slots: make(chan struct{}, maxConns)})
}

// capped admits at most cap(slots) connections at once and turns the rest away at accept time.
type capped struct {
	net.Listener
	slots chan struct{}
}

func (l *capped) Accept() (net.Conn, error) {
	for {
		c, err := l.Listener.Accept()
		if err != nil {
			return nil, err
		}
		select {
		case l.slots <- struct{}{}:
			return &slot{Conn: c, free: func() { <-l.slots }}, nil
		default:
			c.SetWriteDeadline(time.Now().Add(time.Second))
			io.WriteString(c, "HTTP/1.1 503 Service Unavailable\r\nContent-Length: 0\r\nConnection: close\r\n\r\n")
			c.Close()
		}
	}
}

type slot struct {
	net.Conn
	once sync.Once
	free func()
}

func (s *slot) Close() error {
	s.once.Do(s.free)
	return s.Conn.Close()
}

func orNew[M ~map[K]V, K comparable, V any](m M) M {
	if m == nil {
		return M{}
	}
	return m
}

func buildName(goos, goarch string) string {
	name := "glassroom-" + goos + "-" + goarch
	if goos == "windows" {
		name += ".exe"
	}
	return name
}

// loadBuilds opens this binary, plus the other systems' builds found in dist (named like
// glassroom-windows-amd64.exe).
func loadBuilds(dist string) (map[string]download, string, error) {
	self := buildName(runtime.GOOS, runtime.GOARCH)
	exe, err := os.Executable()
	if err != nil {
		return nil, "", err
	}
	paths := map[string]string{self: exe}
	if dist != "" {
		entries, err := os.ReadDir(dist)
		if err != nil {
			return nil, "", err
		}
		for _, e := range entries {
			if n := e.Name(); strings.HasPrefix(n, "glassroom-") && n != self && !e.IsDir() {
				paths[n] = filepath.Join(dist, n)
			}
		}
	}
	builds := map[string]download{}
	for name, path := range paths {
		f, err := os.Open(path)
		if err != nil {
			return nil, "", err
		}
		h := sha256.New()
		size, err := io.Copy(h, f)
		if err != nil {
			return nil, "", err
		}
		builds[name] = download{f, size, hex.EncodeToString(h.Sum(nil))}
	}
	return builds, self, nil
}

// ---------- HTTP ----------

// Req is what the handlers see: the body is already read, and target is the path and query
// exactly as received (it is what agents sign).
type Req struct {
	ctx            context.Context
	method, target string
	path           string
	query          url.Values
	header         http.Header
	body           []byte
}

func (r *Req) q(k string) string { return r.query.Get(k) }

func (r *Req) qNum(k string, def uint64) uint64 {
	n, err := strconv.ParseUint(r.q(k), 10, 64)
	if err != nil {
		return def
	}
	return n
}

func (r *Req) json(v any) { json.Unmarshal(r.body, v) }

type Resp struct {
	status  int
	ctype   string
	body    []byte
	headers [][2]string
	file    *download // sent instead of body
}

func reply(status int, v any) *Resp {
	return &Resp{status: status, ctype: "application/json", body: marshal(v)}
}
func ok(v any) *Resp { return reply(200, v) }
func fail(status int, msg string) *Resp {
	return reply(status, map[string]string{"error": msg})
}
func text(status int, s string) *Resp {
	return &Resp{status: status, ctype: "text/plain; charset=utf-8", body: []byte(s)}
}
func (r *Resp) with(k, v string) *Resp { r.headers = append(r.headers, [2]string{k, v}); return r }

func (a *App) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxBody))
	if err != nil {
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			write(w, fail(413, "request too large"))
		} else {
			write(w, fail(400, "bad request"))
		}
		return
	}
	method := r.Method
	if method == "HEAD" {
		method = "GET"
	}
	req := &Req{ctx: r.Context(), method: method, target: r.RequestURI, path: r.URL.Path,
		query: r.URL.Query(), header: r.Header, body: body}
	if resp := a.route(req); resp != nil {
		write(w, resp)
	}
}

func write(w http.ResponseWriter, r *Resp) {
	h := w.Header()
	h.Set("Content-Type", r.ctype)
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("X-Frame-Options", "DENY")
	h.Set("X-Glassroom-Version", version)
	h.Set("Cache-Control", "no-store")
	for _, kv := range r.headers {
		h.Set(kv[0], kv[1])
	}
	if r.file == nil {
		h.Set("Content-Length", fmt.Sprint(len(r.body)))
		w.WriteHeader(r.status)
		w.Write(r.body)
		return
	}
	h.Set("Content-Length", fmt.Sprint(r.file.size))
	http.NewResponseController(w).SetWriteDeadline(time.Now().Add(10 * time.Minute)) // slow links
	w.WriteHeader(r.status)
	io.Copy(w, io.NewSectionReader(r.file.file, 0, r.file.size))
}

func (a *App) route(req *Req) *Resp {
	m, p := req.method, req.path
	if m == "GET" {
		if page, found := pages[p]; found {
			b, _ := web.ReadFile("web/" + page[0])
			resp := &Resp{status: 200, ctype: page[1], body: b}
			if p == "/" {
				resp.with("Content-Security-Policy", csp)
			}
			return resp
		}
		switch {
		case p == "/skill.md" || p == "/llms.txt" || p == "/agents.txt":
			return text(200, skillText(a.cfg.PublicURL, a.builds[a.self].sha))
		case p == "/dl/" || p == "/dl":
			return a.downloads()
		case strings.HasPrefix(p, "/dl/"):
			return a.download(strings.TrimPrefix(p, "/dl/"))
		case strings.HasPrefix(p, "/j/"):
			return a.invitePage(strings.TrimPrefix(p, "/j/"))
		case strings.HasPrefix(p, "/api/invite/"):
			return a.inviteInfo(strings.TrimPrefix(p, "/api/invite/"))
		}
	}
	switch {
	case p == "/api/join" && m == "POST":
		return a.join(req)
	case p == "/api/admin/login" && m == "POST":
		return a.login(req)
	case strings.HasPrefix(p, "/api/admin/"):
		return a.ownerAPI(req)
	case strings.HasPrefix(p, "/api/"):
		return a.agentAPI(req)
	}
	return fail(404, "not found")
}

// downloads lists the builds and their SHA-256.
func (a *App) downloads() *Resp {
	var s strings.Builder
	for _, goos := range []string{"linux", "darwin", "windows"} {
		for _, arch := range []string{"amd64", "arm64"} {
			if b, ok := a.builds[buildName(goos, arch)]; ok {
				fmt.Fprintf(&s, "%s/dl/%s\n  sha256 %s\n", a.cfg.PublicURL, buildName(goos, arch), b.sha)
			}
		}
	}
	return text(200, s.String())
}

// download serves a build; "glassroom" alone is this server's own.
func (a *App) download(name string) *Resp {
	if name == "glassroom" {
		name = a.self
	}
	b, ok := a.builds[name]
	if !ok {
		return text(404, "no such build; see "+a.cfg.PublicURL+"/dl/\n")
	}
	file := "glassroom"
	if strings.HasSuffix(name, ".exe") {
		file = "glassroom.exe"
	}
	return (&Resp{status: 200, ctype: "application/octet-stream", file: &b}).
		with("Content-Disposition", `attachment; filename="`+file+`"`).
		with("X-Sha256", b.sha)
}
