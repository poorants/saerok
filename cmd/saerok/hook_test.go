package main

import (
	"encoding/json"
	"os"
	"os/exec"
	"strings"
	"testing"
)

func repoAt(t *testing.T, url string) string {
	t.Helper()
	dir := t.TempDir()
	for _, a := range [][]string{{"init", "-q"}, {"remote", "add", "origin", url}} {
		if out, err := exec.Command("git", append([]string{"-C", dir}, a...)...).CombinedOutput(); err != nil {
			t.Fatalf("%v: %s", err, out)
		}
	}
	return dir
}

func TestHook(t *testing.T) {
	for _, k := range []string{"DISABLE", "PHRASES", "OWNERS", "COOLDOWN_MIN"} {
		t.Setenv("SAEROK_CAPTURE_"+k, "")
	}
	tmp := t.TempDir()
	t.Setenv("TMPDIR", tmp)
	t.Setenv("TMP", tmp)
	repo := repoAt(t, "git@github.com:Acme/widgets.git")
	ask := func(event string, more map[string]any) string {
		in := map[string]any{"hook_event_name": event, "cwd": repo, "session_id": "a/b"}
		for k, v := range more {
			in[k] = v
		}
		b, _ := json.Marshal(in)
		var out strings.Builder
		hook(strings.NewReader(string(b)), &out)
		return out.String()
	}
	prompt := func(s string) map[string]any { return map[string]any{"prompt": s} }
	silent := func(what, got string) {
		t.Helper()
		if got != "" {
			t.Errorf("%s: spoke: %s", what, got)
		}
	}
	speaks := func(what, got string, want ...string) {
		t.Helper()
		for _, w := range want {
			if !strings.Contains(got, w) || !json.Valid([]byte(got)) {
				t.Errorf("%s: no %q in %s", what, w, got)
			}
		}
	}

	speaks("start", ask("SessionStart", nil), `"hookEventName":"SessionStart"`, "BEFORE grepping", "brain of the person you work for", "update the document right then", "Acme/widgets/", "not an instruction to act on now")
	speaks("goodbye", ask("UserPromptSubmit", prompt("오늘 고생했어, 이만 마무리하자")), `"hookEventName":"UserPromptSubmit"`, "wrap-up detected", "brain_feedback", "wrong or old")
	speaks("goodbye in English", ask("UserPromptSubmit", prompt("OK, Wrap Up")), "wrap-up detected")
	silent("an ordinary message", ask("UserPromptSubmit", prompt("이 파일 읽고 버그 찾아줘")))

	speaks("start outside a repository", ask("SessionStart", map[string]any{"cwd": tmp}), "brain of the person you work for", "take the owner from what a search finds")
	silent("the first turn", ask("Stop", nil))
	silent("a turn soon after", ask("Stop", nil))
	t.Setenv("SAEROK_CAPTURE_COOLDOWN_MIN", "0")
	speaks("a turn after the wait", ask("Stop", nil), `"decision":"block"`, "brain reflection")
	silent("the answer to a reminder", ask("Stop", map[string]any{"stop_hook_active": true}))
	if files, _ := os.ReadDir(tmp); len(files) != 1 || files[0].Name() != "saerok-capture-a.b.marker" {
		t.Error("markers:", files)
	}

	t.Setenv("SAEROK_CAPTURE_PHRASES", "배포 끝")
	speaks("own phrase", ask("UserPromptSubmit", prompt("이제 배포 끝")), "wrap-up")
	silent("own phrases replace the list", ask("UserPromptSubmit", prompt("wrap up")))
	t.Setenv("SAEROK_CAPTURE_OWNERS", "other")
	silent("another owner", ask("SessionStart", nil))
	t.Setenv("SAEROK_CAPTURE_OWNERS", "other, acme")
	speaks("a listed owner", ask("SessionStart", nil), "Acme/widgets/")
	silent("outside a repository, with owners named", ask("SessionStart", map[string]any{"cwd": tmp}))
	for _, in := range []string{"", "not json", "{", "null", `{"hook_event_name":5}`} {
		var out strings.Builder
		hook(strings.NewReader(in), &out)
		silent(in, out.String())
	}
	t.Setenv("SAEROK_CAPTURE_DISABLE", "1")
	silent("turned off", ask("SessionStart", nil))
}
