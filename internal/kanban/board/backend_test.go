package board

import (
	"errors"
	"testing"
	"time"
)

type valueBackend struct{ Backend }

func TestConfiguredRejectsTypedNil(t *testing.T) {
	var store *Store
	var wrapped *valueBackend
	for name, b := range map[string]Backend{"nil": nil, "nil store": store, "nil wrapper": wrapped} {
		if Configured(b) {
			t.Errorf("%s: reported as configured", name)
		}
	}
	for name, b := range map[string]Backend{"store": NewStore(t.TempDir(), time.Now), "value": valueBackend{}} {
		if !Configured(b) {
			t.Errorf("%s: reported as missing", name)
		}
	}
}

func TestTaskMoveBoardFromAnotherBackend(t *testing.T) {
	failure := errors.New("directory sync failed")
	var deleted Card
	tx := NewTaskMoveBoard(func(in CardInput) (Card, bool, error) {
		return Card{ID: "k_1", Title: in.Title}, true, failure
	}, func(c Card) (Card, bool, error) {
		deleted = c
		return c, true, nil
	})
	card, committed, err := tx.Create(CardInput{Title: "Moved"})
	if card.Title != "Moved" || !committed || !errors.Is(err, failure) {
		t.Fatal("create lost part of its result", card, committed, err)
	}
	if _, committed, err := tx.DeleteExact(card); !committed || err != nil || deleted.ID != "k_1" {
		t.Fatal("delete lost part of its result", committed, err)
	}
	for _, empty := range []*TaskMoveBoard{nil, {}, NewTaskMoveBoard(nil, nil)} {
		if _, committed, err := empty.Create(CardInput{}); committed || err == nil {
			t.Fatal("an unavailable transaction created a card")
		}
		if _, committed, err := empty.DeleteExact(card); committed || err == nil {
			t.Fatal("an unavailable transaction deleted a card")
		}
	}
}
