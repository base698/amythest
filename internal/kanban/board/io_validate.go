package board

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

// boardFileExists reports the board file in either format — existence
// checks must see legacy boards or they would be shadowed by fresh ones.
func boardFileExists(path string) (bool, error) {
	for _, candidate := range []string{path, legacySibling(path)} {
		if candidate == "" {
			continue
		}
		if _, err := os.Stat(candidate); err == nil {
			return true, nil
		} else if !errors.Is(err, os.ErrNotExist) {
			return false, err
		}
	}
	return false, nil
}

// readBoard loads a board file. It reads the YAML path, falling back to
// the not-yet-migrated legacy markdown sibling, and sniffs the content
// rather than trusting the extension (a crash-recovery journal can restore
// pre-migration bytes into the YAML path).
func readBoard(path string) (Board, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		if legacy := legacySibling(path); legacy != "" {
			if legacyData, legacyErr := os.ReadFile(legacy); legacyErr == nil {
				data, err = legacyData, nil
			}
		}
	}
	if err != nil {
		return Board{}, err
	}
	board, err := parseBoard(data, path)
	if err != nil {
		return Board{}, err
	}
	return normalizeBoard(board, path)
}

func parseBoard(data []byte, path string) (Board, error) {
	text := string(data)
	startMarker, endMarker := dataStart, dataEnd
	start := strings.Index(text, startMarker)
	if start < 0 {
		startMarker, endMarker = legacyDataStart, legacyDataEnd
		start = strings.Index(text, startMarker)
	}
	if start < 0 {
		// No embedded-JSON markers. Frontmatter opens the v4 markdown
		// note; anything else is a v3 whole-file YAML document.
		if strings.HasPrefix(strings.ReplaceAll(text, "\r\n", "\n"), "---\n") {
			return parseBoardMarkdown(data, path)
		}
		var board Board
		if err := yaml.Unmarshal(data, &board); err != nil {
			return Board{}, fmt.Errorf("parse %s: %w", path, err)
		}
		return board, nil
	}
	start += len(startMarker)
	end := strings.Index(text[start:], endMarker)
	if end < 0 {
		return Board{}, fmt.Errorf("%s has incomplete Kanban data", path)
	}
	var board Board
	if err := json.Unmarshal([]byte(text[start:start+end]), &board); err != nil {
		return Board{}, fmt.Errorf("parse %s: %w", path, err)
	}
	return board, nil
}

// normalizeBoard validates and back-fills a parsed board, whatever its
// source format or age.
func normalizeBoard(board Board, path string) (Board, error) {
	if board.Version < 1 || board.Version > 4 || !validBoardName(board.Name) {
		return Board{}, fmt.Errorf("unsupported or invalid board data in %s", path)
	}
	if board.DisplayName == "" {
		board.DisplayName = displayName(board.Name)
	}
	if board.Version == 1 {
		board.Pinned = true // predecessor server had no pinning; keep all visible
	}
	board.Version = 4
	if board.Cards == nil {
		board.Cards = []Card{}
	}
	for i := range board.Cards {
		card := &board.Cards[i]
		if card.ID == "" {
			// Hand-added card: name it deterministically so reads stay
			// stable; the next server write persists the id.
			card.ID = deterministicCardID(board.Name, card.Status, card.Title, i)
		}
		if card.Priority == "" {
			card.Priority = P2
		}
		// Hand-written files omit empty collections; the wire contract
		// promises arrays, never null.
		if card.Labels == nil {
			card.Labels = []string{}
		}
		if card.Comments == nil {
			card.Comments = []Comment{}
		}
		if card.Attachments == nil {
			card.Attachments = []Attachment{}
		}
	}
	if err := validateBoardMetadata(board); err != nil {
		return Board{}, fmt.Errorf("invalid board metadata in %s: %w", path, err)
	}
	return board, nil
}

// renderBoard serializes a board as its on-disk v4 markdown note (see
// markdown.go). The same typed struct backs the JSON wire format, so what
// you edit by hand is exactly what the API serves.
func renderBoard(board Board, doneOnly bool, now time.Time) []byte {
	board.Version = 4
	if board.DisplayName == "" {
		board.DisplayName = displayName(board.Name)
	}
	return renderBoardMarkdown(board, doneOnly, now)
}

func cleanMarkdownText(value string) string {
	lines := strings.Split(strings.TrimSpace(value), "\n")
	for index := range lines {
		lines[index] = strings.TrimRight(lines[index], " 	")
	}
	return strings.Join(lines, "\n")
}

func atomicWrite(path string, data []byte) error {
	_, err := atomicWriteResult(path, data)
	return err
}

// atomicWriteResult reports whether rename installed data at path. An error
// from the subsequent directory sync does not make the committed state
// ambiguous to callers coordinating another file mutation.
func atomicWriteResult(path string, data []byte) (bool, error) {
	dir := filepath.Dir(path)
	temp, err := os.CreateTemp(dir, ".kanban-*.tmp")
	if err != nil {
		return false, err
	}
	tempName := temp.Name()
	defer os.Remove(tempName)
	if err := temp.Chmod(0o640); err != nil {
		temp.Close()
		return false, err
	}
	if _, err := temp.Write(data); err != nil {
		temp.Close()
		return false, err
	}
	if err := temp.Sync(); err != nil {
		temp.Close()
		return false, err
	}
	if err := temp.Close(); err != nil {
		return false, err
	}
	if err := os.Rename(tempName, path); err != nil {
		return false, err
	}
	if err := syncDir(dir); err != nil {
		return true, err
	}
	return true, nil
}

func syncDir(path string) error {
	dir, err := os.Open(path)
	if err != nil {
		return err
	}
	defer dir.Close()
	return dir.Sync()
}

func boardFromInput(input BoardInput) (Board, error) {
	name := strings.TrimSpace(input.Name)
	if name == "focus" {
		return Board{}, errors.New("board name is reserved")
	}
	pinned := true
	if input.Pinned != nil {
		pinned = *input.Pinned
	}
	value := Board{
		Version: 4, Name: name, DisplayName: strings.TrimSpace(input.DisplayName),
		Description: strings.TrimSpace(input.Description), Workspace: strings.TrimSpace(input.Workspace), Icon: strings.TrimSpace(input.Icon),
		Color: strings.TrimSpace(input.Color), SortOrder: input.SortOrder, Pinned: pinned,
		Cards: []Card{},
	}
	if value.DisplayName == "" {
		value.DisplayName = displayName(name)
	}
	if err := validateBoardMetadata(value); err != nil {
		return Board{}, err
	}
	return value, nil
}

func applyBoardSettingsPatch(value *Board, patch BoardSettingsPatch) error {
	if patch.DisplayName != nil {
		value.DisplayName = strings.TrimSpace(*patch.DisplayName)
	}
	if patch.Description != nil {
		value.Description = strings.TrimSpace(*patch.Description)
	}
	if patch.Workspace != nil {
		value.Workspace = strings.TrimSpace(*patch.Workspace)
	}
	if patch.Icon != nil {
		value.Icon = strings.TrimSpace(*patch.Icon)
	}
	if patch.Color != nil {
		value.Color = strings.TrimSpace(*patch.Color)
	}
	if patch.SortOrder != nil {
		value.SortOrder = *patch.SortOrder
	}
	if patch.Pinned != nil {
		value.Pinned = *patch.Pinned
	}
	if patch.Archived != nil {
		value.Archived = *patch.Archived
	}
	if patch.FocusCardID != nil {
		value.FocusCardID = strings.TrimSpace(*patch.FocusCardID)
	}
	if patch.DispatchEnabled != nil {
		value.DispatchEnabled = *patch.DispatchEnabled
	}
	if value.Archived {
		value.DispatchEnabled = false
		value.FocusCardID = ""
	}
	value.Version = 2
	return validateBoardMetadata(*value)
}

func validateBoardMetadata(value Board) error {
	if !validBoardName(value.Name) {
		return errors.New("invalid board name")
	}
	if value.DisplayName == "" || len(value.DisplayName) > 80 || strings.ContainsAny(value.DisplayName, "\r\n") {
		return errors.New("display name must be 1-80 characters on one line")
	}
	if len(value.Description) > 500 {
		return errors.New("board description exceeds 500 characters")
	}
	if len(value.Workspace) > 200 || strings.ContainsFunc(value.Workspace, func(r rune) bool { return r < 32 || r == 127 }) {
		return errors.New("workspace must be at most 200 characters without control characters")
	}
	if len(value.Icon) > 32 || strings.ContainsAny(value.Icon, "\r\n") {
		return errors.New("board icon must be at most 32 characters on one line")
	}
	if value.Color != "" && !boardColorPattern.MatchString(value.Color) {
		return errors.New("board color must be a six-digit hex color")
	}
	if value.SortOrder < -10000 || value.SortOrder > 10000 {
		return errors.New("board sort order must be between -10000 and 10000")
	}
	if value.FocusCardID != "" && !validObjectID(value.FocusCardID) {
		return errors.New("invalid focus card id")
	}
	return nil
}

func copyBoardMetadata(destination *Board, source Board) {
	destination.Version = 2
	destination.Name = source.Name
	destination.DisplayName = source.DisplayName
	destination.Description = source.Description
	destination.Workspace = source.Workspace
	destination.Icon = source.Icon
	destination.Color = source.Color
	destination.SortOrder = source.SortOrder
	destination.Pinned = source.Pinned
	destination.Archived = source.Archived
	destination.FocusCardID = source.FocusCardID
	destination.DispatchEnabled = source.DispatchEnabled
}

func validateInput(input CardInput) error {
	if input.Status == "" {
		input.Status = Triage
	}
	if input.Priority == "" {
		input.Priority = P2
	}
	return validateCard(Card{Title: strings.TrimSpace(input.Title), Description: input.Description, DueDate: strings.TrimSpace(input.DueDate), Milestone: strings.ToLower(strings.TrimSpace(input.Milestone)), Priority: input.Priority, Status: input.Status, Assignee: input.Assignee, Agent: input.Agent, Blocked: input.Blocked, Labels: input.Labels})
}
func validateCard(card Card) error {
	if card.Title == "" || len(card.Title) > 200 || strings.ContainsAny(card.Title, "\r\n") {
		return errors.New("title must be 1-200 characters on one line")
	}
	if len(card.Description) > 10000 {
		return errors.New("description exceeds 10000 characters")
	}
	if card.DueDate != "" {
		parsed, err := time.Parse("2006-01-02", card.DueDate)
		if err != nil || parsed.Format("2006-01-02") != card.DueDate {
			return errors.New("due date must be a valid YYYY-MM-DD date")
		}
	}
	if len(card.Milestone) > 32 || strings.ContainsAny(card.Milestone, "\r\n`") {
		return errors.New("milestone must be at most 32 safe characters")
	}
	if !ValidPriority(card.Priority) {
		return errors.New("invalid card priority")
	}
	if !ValidStatus(card.Status) {
		return errors.New("invalid card status")
	}
	if len(card.Assignee) > 80 {
		return errors.New("assignee exceeds 80 characters")
	}
	if len(card.Agent) > 64 || strings.ContainsAny(card.Agent, "\r\n`") {
		return errors.New("agent must be at most 64 safe characters")
	}
	if len(card.Labels) > 10 {
		return errors.New("at most 10 labels are allowed")
	}
	for _, label := range card.Labels {
		if len(label) == 0 || len(label) > 32 || strings.ContainsAny(label, "\r\n`") {
			return errors.New("labels must be 1-32 safe characters")
		}
	}
	return nil
}
func normalizeLabels(labels []string) []string {
	seen := map[string]bool{}
	out := make([]string, 0, len(labels))
	for _, label := range labels {
		label = strings.ToLower(strings.TrimSpace(label))
		if label != "" && !seen[label] {
			seen[label] = true
			out = append(out, label)
		}
	}
	sort.Strings(out)
	return out
}
func newID(now time.Time) string {
	buf := make([]byte, 5)
	if _, err := rand.Read(buf); err != nil {
		panic(err)
	}
	return fmt.Sprintf("k_%x_%s", now.UnixMilli(), hex.EncodeToString(buf))
}
func cardIndex(cards []Card, id string) int {
	for i := range cards {
		if cards[i].ID == id {
			return i
		}
	}
	return -1
}
func validBoardName(name string) bool { return boardNamePattern.MatchString(name) }
func displayName(name string) string {
	if name == "" {
		return ""
	}
	return strings.ToUpper(name[:1]) + strings.ReplaceAll(name[1:], "-", " ")
}
func statusLabel(status Status) string {
	switch status {
	case Triage:
		return "Triage"
	case Backlog:
		return "Backlog"
	case Ready:
		return "Ready"
	case InProgress:
		return "In progress"
	case Verify:
		return "Verify"
	case Done:
		return "Done"
	default:
		return string(status)
	}
}
