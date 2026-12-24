package mcpserver

import (
	"sync"
	"time"

	"github.com/poorants/saerok/internal/store"
)

// recent remembers which question put a document in front of whom. Reading a
// document soon after a search showed it is a weak sign that it answered.
type recent struct {
	mu    sync.Mutex
	shown map[string]map[string]showing // by person, then by path
}

type showing struct {
	question string
	at       time.Time
}

const recentFor = 30 * time.Minute

func (r *recent) remember(who, question string, hits []store.Hit) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.shown == nil {
		r.shown = map[string]map[string]showing{}
	}
	mine := r.shown[who]
	if mine == nil {
		mine = map[string]showing{}
		r.shown[who] = mine
	}
	for p, s := range mine {
		if time.Since(s.at) > recentFor {
			delete(mine, p)
		}
	}
	for _, h := range hits {
		mine[h.Path] = showing{question, time.Now()}
	}
}

func (r *recent) question(who, path string) (string, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	s, ok := r.shown[who][path]
	return s.question, ok && time.Since(s.at) <= recentFor
}
