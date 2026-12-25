package explorer

import (
	"cmp"
	"maps"
	"slices"
)

// pathAt is a file or folder of one computer.
type pathAt struct{ server, path string }

// seen is what views were last shown of files or folders, so that it shows at
// once the next time. When it all weighs more than limit, what was used longest
// ago goes.
type seen[T any] struct {
	limit  int64
	weight int64
	uses   uint64
	at     map[pathAt]*seenOnce[T]
}

type seenOnce[T any] struct {
	what   T
	weight int64
	used   uint64
}

func newSeen[T any](limit int64) seen[T] {
	return seen[T]{limit: limit, at: make(map[pathAt]*seenOnce[T])}
}

func (s *seen[T]) keep(at pathAt, what T, weight int64) {
	s.forget(at)
	s.uses++
	s.at[at] = &seenOnce[T]{what: what, weight: weight, used: s.uses}
	s.weight += weight
	if s.weight <= s.limit {
		return
	}
	oldest := slices.SortedFunc(maps.Keys(s.at), func(a, b pathAt) int { return cmp.Compare(s.at[a].used, s.at[b].used) })
	for _, old := range oldest {
		if s.weight <= s.limit*3/4 || old == at {
			break
		}
		s.forget(old)
	}
}

func (s *seen[T]) look(at pathAt) (what T, ok bool) {
	one := s.at[at]
	if one == nil {
		return what, false
	}
	s.uses++
	one.used = s.uses
	return one.what, true
}

func (s *seen[T]) has(at pathAt) bool { return s.at[at] != nil }

func (s *seen[T]) forget(at pathAt) {
	if one := s.at[at]; one != nil {
		s.weight -= one.weight
		delete(s.at, at)
	}
}

func (s *seen[T]) forgetIf(drop func(at pathAt, what T) bool) {
	for at, one := range s.at {
		if drop(at, one.what) {
			s.forget(at)
		}
	}
}
