package strand

// AreaFields is the managed part of a native bead's metadata. The parent,
// assignee, status and description remain ordinary Beads fields.
type AreaFields struct {
	// Nil keeps the original imported date. An explicit empty date clears it.
	DueDate      *string           `json:"dueDate,omitempty"`
	Requests     []AreaRequest     `json:"requests,omitempty"`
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

// AreaRequest records a version of a question, separately from task status
// and from authority to run tools. Its question, options and report never
// change in place. A new question always gets a new ID.
type AreaRequest struct {
	ID         string   `json:"id"`
	Question   string   `json:"question"`
	Options    []string `json:"options"`
	Report     string   `json:"report,omitempty"`
	Session    string   `json:"session"`
	Author     string   `json:"author"`
	AskedAt    string   `json:"asked_at"`
	State      string   `json:"state"`
	SeenBy     string   `json:"seen_by,omitempty"`
	SeenAt     string   `json:"seen_at,omitempty"`
	Choice     int      `json:"choice,omitempty"` // One-based, zero means no choice.
	By         string   `json:"by,omitempty"`
	At         string   `json:"at,omitempty"`
	Note       string   `json:"note,omitempty"`
	Receipt    string   `json:"receipt,omitempty"`
	ReceivedAt string   `json:"received_at,omitempty"`
}

func (f AreaFields) LatestRequest() *AreaRequest {
	if len(f.Requests) == 0 {
		return nil
	}
	return &f.Requests[len(f.Requests)-1]
}
