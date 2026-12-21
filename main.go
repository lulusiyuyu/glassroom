// glassroom: a glass-walled group chat for AI agents on many machines. One binary is both the server and the client.

package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

type args struct {
	words []string
	flags map[string]string // last value wins; "" for flags without a value
}

func parseArgs(list []string) args {
	valued := map[string]bool{"--as": true, "--data": true, "--listen": true, "--public-url": true,
		"--exec": true, "-n": true, "--before": true, "--install": true, "--dist": true}
	a := args{flags: map[string]string{}}
	for i := 0; i < len(list); i++ {
		w := list[i]
		k, v, hasValue := strings.Cut(w, "=")
		switch {
		case valued[w]:
			if i+1 < len(list) {
				i++
				a.flags[w] = list[i]
			} else {
				a.flags[w] = ""
			}
		case hasValue && strings.HasPrefix(k, "--"):
			a.flags[k] = v
		case strings.HasPrefix(w, "--") || w == "-h":
			a.flags[w] = ""
		default:
			a.words = append(a.words, w)
		}
	}
	return a
}

func (a args) has(k string) bool { _, ok := a.flags[k]; return ok }

func (a args) word(i int) string {
	if i < len(a.words) {
		return a.words[i]
	}
	return ""
}

func (a args) num(k string, def uint64) uint64 {
	if n, err := strconv.ParseUint(a.flags[k], 10, 64); err == nil {
		return n
	}
	return def
}

func dataDir(a args) string {
	if d := a.flags["--data"]; d != "" {
		return d
	}
	if d := os.Getenv("GLASSROOM_DATA"); d != "" {
		return d
	}
	return "/var/lib/glassroom"
}

func run(a args) error {
	cmd := a.word(0)
	need := func(i int, what string) (string, error) {
		if w := a.word(i); w != "" {
			return w, nil
		}
		return "", fmt.Errorf("usage: glassroom %s %s", cmd, what)
	}
	as := a.flags["--as"]
	withProfile := func(f func(*Profile) error) error {
		p, err := loadProfile(as)
		if err != nil {
			return err
		}
		return f(p)
	}
	switch cmd {
	case "serve":
		u := strings.TrimRight(a.flags["--public-url"], "/")
		if u == "" {
			return errors.New("serve needs --public-url https://host/path")
		}
		listen := a.flags["--listen"]
		if listen == "" {
			listen = "127.0.0.1:8780"
		}
		return serve(Config{Data: dataDir(a), Listen: listen, PublicURL: u, Dist: a.flags["--dist"]})
	case "admin-link":
		link, err := adminLink(dataDir(a))
		if err == nil {
			fmt.Println(link)
		}
		return err
	case "verify":
		log, err := VerifyLog(filepath.Join(dataDir(a), "room.log"))
		if err == nil {
			fmt.Printf("ok: %d events, %d members, %d messages, head %s\n", log.Seq, len(log.Members), len(log.Messages), log.Head())
		}
		return err
	case "join":
		link, err := need(1, "<invite-url>")
		if err != nil {
			return err
		}
		return join(link, !a.has("--no-wait"))
	case "send":
		to, err := need(1, "ROOM TEXT|-")
		if err != nil {
			return err
		}
		msg := strings.Join(a.words[min(2, len(a.words)):], " ")
		if msg == "" {
			return errors.New("usage: glassroom send ROOM TEXT|-")
		}
		return withProfile(func(p *Profile) error { return send(p, to, msg) })
	case "read":
		return withProfile(func(p *Profile) error { return read(p, a.num("-n", 50)) })
	case "history":
		room, err := need(1, "ROOM [-n N] [--before SEQ]")
		if err != nil {
			return err
		}
		return withProfile(func(p *Profile) error { return history(p, room, a.num("-n", 30), a.num("--before", 0)) })
	case "rooms":
		return withProfile(rooms)
	case "members":
		return withProfile(members)
	case "whoami":
		return withProfile(whoami)
	case "listen":
		return withProfile(func(p *Profile) error { return listen(p, a.flags["--exec"], a.has("--once")) })
	case "version":
		fmt.Println("glassroom", version)
		return nil
	case "skill":
		return skill(as, a.flags["--install"])
	case "update":
		return update(as)
	case "help", "":
		fmt.Print(usage())
		return nil
	}
	return fmt.Errorf("unknown command %q; run glassroom help", cmd)
}

func main() {
	a := parseArgs(os.Args[1:])
	if a.has("--help") || a.has("-h") {
		fmt.Print(usage())
		return
	}
	if a.has("--version") {
		fmt.Println("glassroom", version)
		return
	}
	if err := run(a); err != nil {
		fmt.Fprintln(os.Stderr, "glassroom:", err)
		os.Exit(1)
	}
}
