package chat

import (
	"math/rand"
	"time"

	"kong/locales"
)

// What a bot mutters while it is at work: Alma's lines and her pace. Quiet for
// the first moment, then a word or two every few seconds, never the same one
// twice running.

const (
	murmurFirst = 2500 * time.Millisecond
	// murmurLate is when it is clearly on something longer and the lines change.
	murmurLate = 15 * time.Second
)

func murmurLines(tx locales.Messages, late bool) []string {
	if late {
		return []string{tx.BotsMurmurStillOn(), tx.BotsMurmurTricky(), tx.BotsMurmurChecking(), tx.BotsMurmurHangOn(), tx.BotsMurmurNearly()}
	}
	return []string{tx.BotsMurmurHmm(), tx.BotsMurmurLook(), tx.BotsMurmurOneSec(), tx.BotsMurmurThinking(), tx.BotsMurmurSorting()}
}

// murmurs is one stretch of work. Every line of a set comes once before any
// comes back.
type murmurs struct {
	rng     *rand.Rand
	began   time.Time
	next    time.Duration
	pending []int
	late    bool
	line    int // of the set, -1 while it is quiet
}

func newMurmurs(now time.Time) murmurs {
	return murmurs{rng: rand.New(rand.NewSource(now.UnixNano())), began: now, next: murmurFirst, line: -1}
}

// at is what it mutters now, "" for nothing yet, and when that changes.
func (m *murmurs) at(tx locales.Messages, now time.Time) (string, time.Duration) {
	at := now.Sub(m.began)
	if at >= m.next {
		late, last := at > murmurLate, m.line
		if late != m.late {
			last = -1
		}
		lines := murmurLines(tx, late)
		if len(m.pending) == 0 || late != m.late {
			m.pending = m.rng.Perm(len(lines))
			if m.pending[0] == last {
				m.pending[0], m.pending[1] = m.pending[1], m.pending[0]
			}
		}
		m.line, m.pending, m.late = m.pending[0], m.pending[1:], late
		wait := 3800 * time.Millisecond
		if late {
			wait = 5500 * time.Millisecond
		}
		m.next = at + wait + time.Duration(m.rng.Int63n(int64(1600*time.Millisecond)))
	}
	if m.line < 0 {
		return "", m.next - at
	}
	return murmurLines(tx, m.late)[m.line], m.next - at
}
