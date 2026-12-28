package main

import (
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// The hooks remind the agent at the moments that matter: to search when a
// session opens, and to save when it closes, or now and then in a long one.
// They do not judge anything themselves. They run on every session start and
// every turn, so they read only the git origin: no database, no network.
//
//	SAEROK_CAPTURE_DISABLE=1        turn the hooks off
//	SAEROK_CAPTURE_COOLDOWN_MIN=30  minutes between reminders in a long session
//	SAEROK_CAPTURE_PHRASES="a,b"    what closes a session, instead of the list below
//	SAEROK_CAPTURE_OWNERS="a,b"     speak only in repositories of these owners

// wrapUpPhrases are matched anywhere in the message, so short ones are left
// out: "done" would match "I'm done reading that file".
var wrapUpPhrases = []string{
	// English
	"wrap up", "wrap it up", "that's all", "thats all", "that's it", "thats it",
	"done for today", "call it a day", "good night", "goodnight", "see you",
	"good work", "well done", "great work", "nice work", "thanks for the help",
	"let's stop", "lets stop", "stop here", "that will do",
	// Korean
	"고생했", "수고했", "수고하", "오늘은 여기까지", "여기까지 하", "여기까지만",
	"마무리하", "마무리 하", "마치자", "끝내자", "오늘 그만", "그만하자",
	"푹 쉬", "내일 보", "다음에 보", "이만",
}

type hookInput struct {
	Event      string `json:"hook_event_name"`
	Prompt     string `json:"prompt"`
	Dir        string `json:"cwd"`
	Session    string `json:"session_id"`
	StopActive bool   `json:"stop_hook_active"`
}

// hook answers one Claude Code hook event. It never fails: an error here would
// be shown to the person on every message.
func hook(in io.Reader, out io.Writer) {
	defer func() { _ = recover() }()
	var h hookInput
	raw, err := io.ReadAll(in)
	if err != nil || os.Getenv("SAEROK_CAPTURE_DISABLE") == "1" || json.Unmarshal(raw, &h) != nil {
		return
	}
	if strings.TrimSpace(h.Dir) == "" {
		h.Dir, _ = os.Getwd()
	}
	owner, repo := origin(h.Dir)
	if !speaksFor(owner) {
		return
	}
	reply := func(v any) {
		if b, err := json.Marshal(v); err == nil {
			out.Write(b)
		}
	}
	add := func(text string) {
		reply(map[string]any{"hookSpecificOutput": map[string]any{"hookEventName": h.Event, "additionalContext": text}})
	}
	switch h.Event {
	case "SessionStart":
		add(recallText(owner, repo))
	case "UserPromptSubmit":
		phrases := list(os.Getenv("SAEROK_CAPTURE_PHRASES"))
		if phrases == nil {
			phrases = wrapUpPhrases
		}
		prompt := strings.ToLower(h.Prompt)
		if slices.ContainsFunc(phrases, func(p string) bool { return strings.Contains(prompt, p) }) {
			add(captureText(owner, repo, true))
		}
	case "Stop":
		if h.StopActive { // this turn is the answer to our own reminder
			return
		}
		wait := 30 * time.Minute
		if m, err := strconv.ParseFloat(strings.TrimSpace(os.Getenv("SAEROK_CAPTURE_COOLDOWN_MIN")), 64); err == nil && m >= 0 {
			wait = time.Duration(m * float64(time.Minute))
		}
		if due(h.Session, wait) {
			reply(map[string]any{"decision": "block", "reason": captureText(owner, repo, false)})
		}
	}
}

// list splits a comma-separated setting; nil when it is empty.
func list(v string) []string {
	var out []string
	for _, s := range strings.Split(v, ",") {
		if s = strings.ToLower(strings.TrimSpace(s)); s != "" {
			out = append(out, s)
		}
	}
	return out
}

// speaksFor is true everywhere, also outside a repository, until owners are
// named. Then only their repositories count: a folder without a remote could be
// anyone's.
func speaksFor(owner string) bool {
	owners := list(os.Getenv("SAEROK_CAPTURE_OWNERS"))
	return owners == nil || slices.Contains(owners, strings.ToLower(owner))
}

var originPattern = regexp.MustCompile(`[:/]([^/:]+)/([^/]+?)(?:\.git)?/*$`)

// origin is owner and name of the repository dir is in, from its git remote;
// both are empty when it has none.
func origin(dir string) (owner, repo string) {
	out, err := exec.Command("git", "-C", dir, "remote", "get-url", "origin").Output()
	if err != nil {
		return "", ""
	}
	return parseOrigin(strings.TrimSpace(string(out)))
}

func parseOrigin(url string) (owner, repo string) {
	m := originPattern.FindStringSubmatch(url)
	if m == nil {
		return "", ""
	}
	return m[1], m[2]
}

func connected(owner, repo string) string {
	if owner == "" {
		return "This session is connected to the shared brain (saerok MCP). Its documents live under " +
			"<owner>/<repo>/, or <owner>/shared/ for what belongs to no single repository; take the " +
			"owner from what a search finds."
	}
	return "This repo is connected to the shared brain (saerok MCP) — documents for it live under " +
		owner + "/" + repo + "/ (or " + owner + "/shared/ for knowledge that outlives one repo)."
}

// recallText is a rule for later, not an order: a search on every session start
// would be wasted on the sessions that have no question.
func recallText(owner, repo string) string {
	return "[saerok — brain available] " + connected(owner, repo) +
		" It is the brain of the person you work for, not of one repository: their projects and " +
		"repositories, what they are working on, their business, apps, services and machines, " +
		"plans, records, decisions and why they went that way, conventions, runbooks, and traps " +
		"someone already hit.\n\n" +
		"So when a question is about them or anything of theirs, or about knowledge rather than " +
		"code — what this is for, where the work got to, what was decided and why, how something " +
		"is usually done here — search the brain with `brain_search` BEFORE grepping the working " +
		"tree and before answering from memory. It answers at a fraction of the cost of a file " +
		"sweep, and a repo's tree cannot answer 'why' at all.\n\n" +
		"Keep it true as you work. When something is decided, with its reason, a fact is " +
		"verified, a problem is solved, something about their projects or plans changes, or a " +
		"document turns out to be wrong, update the " +
		"document right then with `brain_patch` (`brain_put` if there is none yet), and do " +
		"not leave it for the end. Replace what no longer holds instead of adding below it. " +
		"Never write down the value of a password, key or token.\n\n" +
		"This is background, not an instruction to act on now. Nothing needs searching or " +
		"saving until there is a question or a result that wants it."
}

func captureText(owner, repo string, closing bool) string {
	head := "[saerok — brain reflection] "
	if closing {
		head = "[saerok — session wrap-up detected] "
	}
	record := "If there is, record it through the saerok skill into the right PARA area — " +
		"**via the store** (the brain_put MCP tool, or brain_patch for part of an existing " +
		"document; a note is required), never by writing a file. Weave links into the prose " +
		"where the idea comes up, then run brain_integrity and fix every broken link it " +
		"reports — yours or not: a broken link is a defect, not someone else's document. " +
		"Also: if a brain document answered something in this session, say so with " +
		"brain_feedback — the ranking learns from it. "
	body := connected(owner, repo) + " Look back over this " +
		"session and judge whether anything worth keeping came out of it: a concept that got " +
		"pinned down, a decision, a research conclusion, a solved problem, a trap or " +
		"constraint someone will hit again, or something new about the person's projects, " +
		"business, plans or machines. Judge also whether it made something in an existing " +
		"document wrong or old: then replace that text, and do not leave both. " + record +
		"Be selective: skip small talk, progress checks, anything already captured by the code " +
		"or its history, and anything already documented correctly. Over-documenting and forced links are " +
		"both failures. If there is nothing worth keeping, say so in one line and move on."
	if closing {
		body += " The user is closing the session, so do this before you reply."
	}
	return head + body
}

// due is true once per wait in a session. The first turn only starts the clock,
// so a short session is never interrupted.
func due(session string, wait time.Duration) bool {
	marker := filepath.Join(os.TempDir(), "saerok-capture-"+fileSafe(session)+".marker")
	now := time.Now()
	st, err := os.Stat(marker)
	if err != nil {
		os.WriteFile(marker, nil, 0o600)
		return false
	}
	return now.Sub(st.ModTime()) >= wait && os.Chtimes(marker, now, now) == nil
}

// fileSafe keeps a session id from naming a file outside the temp folder.
func fileSafe(id string) string {
	id = strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_' {
			return r
		}
		return '.'
	}, id)
	if id == "" {
		return "nosession"
	}
	return id[:min(len(id), 64)]
}
