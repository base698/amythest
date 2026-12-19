package strand

// AreaFields is the managed part of a native bead's metadata. The parent,
// assignee, status and description remain ordinary Beads fields.
type AreaFields struct {
	Origin       string            `json:"origin,omitempty"`
	OriginalID   string            `json:"original_id,omitempty"`
	Related      []BeadRef         `json:"related,omitempty"`
	Level        string            `json:"level"`
	Released     bool              `json:"released,omitempty"`
	Session      string            `json:"session,omitempty"`
	Previous     string            `json:"previous,omitempty"`
	MovedTo      string            `json:"moved_to,omitempty"`
	Comments     []AreaComment     `json:"comments,omitempty"`
	Notes        []string          `json:"notes,omitempty"`
	Repositories map[string]string `json:"repositories,omitempty"`
	External     []BeadRef         `json:"external,omitempty"`
}

type AreaComment struct {
	Author string `json:"author"`
	At     string `json:"at"`
	Text   string `json:"text"`
}

func (a AreaFields) Coordinator() bool {
	return a.Level == "area" || a.Level == "project" || a.Level == "strand"
}

func CanNest(parent, child string) bool {
	switch parent {
	case "":
		return child == "area"
	case "area":
		return child == "project"
	case "project":
		return child == "strand" || child == "task"
	case "strand":
		return child == "task"
	}
	return false
}
