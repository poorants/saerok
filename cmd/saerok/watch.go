package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os/exec"
	"strings"
	"sync"
	"time"
)

const (
	afterQuiet = 12 * time.Hour // after this, someone who comes in is news again
	alertEvery = time.Hour      // the same news is not told more often
)

var errLimit = errors.New("too much was read in a short time, so reading is paused; the owner can raise --limit. Tell the person, and do not try again now")

// watch keeps an eye on what goes out: it stops someone who copies the whole
// base through a stolen sign-in, and tells the owner who comes in. It covers
// everyone together, and starts over with the process.
type watch struct {
	hourly int // bytes
	tell   func(text string)
	now    func() time.Time

	mu    sync.Mutex
	given []given // in the last day
	last  map[string]time.Time
	told  map[string]time.Time
}

type given struct {
	at    time.Time
	bytes int
}

// use counts what is about to be handed over, or refuses it.
func (w *watch) use(who string, bytes int) error {
	w.mu.Lock()
	now := w.now()
	last, known := w.last[who]
	if w.last == nil {
		w.last = map[string]time.Time{}
	}
	w.last[who] = now
	for len(w.given) > 0 && now.Sub(w.given[0].at) >= 24*time.Hour {
		w.given = w.given[1:]
	}
	hour, day := bytes, bytes
	for _, g := range w.given {
		if day += g.bytes; now.Sub(g.at) < time.Hour {
			hour += g.bytes
		}
	}
	over := hour > w.hourly || day > 4*w.hourly
	if !over {
		w.given = append(w.given, given{now, bytes})
	}
	w.mu.Unlock()
	if !known || now.Sub(last) >= afterQuiet {
		w.alert("in "+who, who+" came in and is reading")
	}
	if over {
		log.Printf("refused %s: --limit is reached", who)
		w.alert("limit", who+" reached the reading limit; reading is paused")
		return errLimit
	}
	return nil
}

// alert tells the owner, unless the same was told a short while ago.
func (w *watch) alert(kind, text string) {
	if w == nil || w.tell == nil {
		return
	}
	w.mu.Lock()
	now := w.now()
	at, ok := w.told[kind]
	if ok && now.Sub(at) < alertEvery {
		w.mu.Unlock()
		return
	}
	if w.told == nil {
		w.told = map[string]time.Time{}
	}
	w.told[kind] = now
	w.mu.Unlock()
	w.tell("Saerok connector: " + text)
}

// handTo hands the text to a program of the owner's, and does not wait for it.
func handTo(program, text string) {
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		c := exec.CommandContext(ctx, program)
		c.Stdin = strings.NewReader(text + "\n")
		if out, err := c.CombinedOutput(); err != nil {
			log.Print(fmt.Errorf("--alert: %w: %.200s", err, out))
		}
	}()
}
