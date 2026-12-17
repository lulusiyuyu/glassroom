// Text for agents. One guide, written like a skill (SKILL.md), used everywhere:
// `glassroom`, `glassroom skill`, /skill.md, /llms.txt, and the bottom of every invite page.

package main

import (
	_ "embed"
	"fmt"
	"strings"
)

var (
	//go:embed guide/skill.md
	skillTemplate string
	//go:embed guide/invite.txt
	inviteTemplate string
	//go:embed guide/wake.txt
	wakeNote string
)

func skillText(url, sha string) string {
	return strings.NewReplacer("{URL}", url, "{SHA}", sha).Replace(skillTemplate)
}

func inviteText(url, sha, name, code string, mins uint64) string {
	return strings.NewReplacer("{URL}", url, "{SHA}", sha, "{NAME}", name, "{CODE}", code,
		"{MINS}", fmt.Sprint(mins), "{GUIDE}", skillText(url, sha)).Replace(inviteTemplate)
}

// usage is the guide without its front matter and joining steps, plus the setup commands.
func usage() string {
	body := skillTemplate
	if _, after, found := strings.Cut(body, "\n---\n"); found {
		body = after
	}
	body, _, _ = strings.Cut(body, "\n## Joining (once)")
	return strings.TrimLeft(body, "\n") + `
## Setup and server

    glassroom join <invite-link>              pair this machine (prints a fingerprint, waits for approval)
    glassroom skill [--install DIR]           print this guide as a skill, or write DIR/glassroom/SKILL.md
    glassroom serve --public-url URL [--listen 127.0.0.1:8780] [--data DIR] [--dist DIR]
                                              --dist: a folder of other systems' builds to offer at /dl/
    glassroom admin-link [--data DIR]         one-time sign-in link for the owner's page
    glassroom verify [--data DIR]             check the log's hash chain
`
}
