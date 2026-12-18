package hub

import (
	"errors"
	"path/filepath"
	"time"

	"github.com/base698/amythest/internal/collector/collect"
)

type GitCheckpoint struct{ Tip, Session string }

// PollRepository advances the checkpoint in the same atomic write as the
// delivery queue. These are repository observations, never agent, assignment
// or approval claims. Historical runs do not create live slots or inbox work.
func (q *Queue) PollRepository(repo collect.Repository) error {
	key := hookKey(repo.Path, repo.Project+"\x00"+repo.Branch+"\x00"+repo.Since.Format(time.RFC3339))
	snap := q.Snapshot()
	prev := snap.Git[key]
	tip, changes, err := repo.Changes(prev.Tip)
	if err != nil || tip == prev.Tip {
		return err
	}
	name := collect.CanonicalRepo(repo.Path)
	if name == "" {
		namespace := snap.Client
		if namespace == "" {
			namespace = snap.Generation
		}
		name = namespace + ":" + repo.Path
	}
	if len(name) > 900 {
		return errors.New("repository identity too long")
	}
	return q.Update(func(s *State) error {
		if s.Git[key] != prev {
			return errors.New("commit checkpoint changed during scan")
		}
		next := GitCheckpoint{Tip: tip, Session: prev.Session}
		if len(changes) > 0 {
			first, last := changes[0].Time, changes[0].Time
			for _, a := range changes {
				if a.Time.Before(first) {
					first = a.Time
				}
				if a.Time.After(last) {
					last = a.Time
				}
			}
			if next.Session == "" {
				next.Session = ID()
				s.append(Event{Kind: "slot.seen", At: first, Session: next.Session, Historical: true, Pane: "git:" + key, Agent: "git", Provider: "git:" + filepath.Base(repo.Path), Project: repo.Project})
			}
			run := ID()
			s.append(Event{Kind: "run.start", At: first, Session: next.Session, Run: run, Historical: true})
			for _, a := range changes {
				art := &Artifact{Key: "commit:" + name + ":" + a.Ref, Kind: "commit", Ref: a.Ref, Title: a.Title, Repo: repo.Path, Attribution: "branch"}
				s.append(Event{Kind: "artifact", At: a.Time, Session: next.Session, Run: run, Artifact: art, Historical: true})
			}
			s.append(Event{Kind: "run.finish", At: last, Session: next.Session, Run: run, Outcome: "success", Historical: true})
		}
		if s.Git == nil {
			s.Git = map[string]GitCheckpoint{}
		}
		s.Git[key] = next
		return nil
	})
}
