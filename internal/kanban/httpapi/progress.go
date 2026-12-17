package httpapi

import "github.com/base698/amythest/internal/kanban/board"

// ChildProgress belongs only to the response. Card writes and Markdown never
// accept or persist derived counts.
type ChildProgress struct {
	Completed int `json:"completed"`
	Total     int `json:"total"`
}

type cardResponse struct {
	board.Card
	Progress *ChildProgress `json:"childProgress,omitempty"`
}

func (s *server) cardResponse(c board.Card) cardResponse {
	out := cardResponse{Card: c}
	if s.config.Progress != nil {
		out.Progress = s.config.Progress()[c.ID]
	}
	return out
}

func (s *server) cardResponses(cards []board.Card) []cardResponse {
	if cards == nil {
		return nil
	}
	var counts map[string]*ChildProgress
	if s.config.Progress != nil {
		counts = s.config.Progress()
	}
	out := make([]cardResponse, len(cards))
	for i, c := range cards {
		out[i] = cardResponse{Card: c, Progress: counts[c.ID]}
	}
	return out
}

type boardResponse struct {
	board.Board
	Cards []cardResponse `json:"cards"`
}

func (s *server) boardResponse(b board.Board) boardResponse {
	return boardResponse{Board: b, Cards: s.cardResponses(b.Cards)}
}
