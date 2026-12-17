package board

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

func (s *Store) AddAttachment(name, cardID, filename, contentType string, source io.Reader, size int64) (Attachment, error) {
	var created Attachment
	err := s.withLock(name, func() error {
		value, err := readBoard(s.boardPath(name))
		if err != nil {
			return err
		}
		index := cardIndex(value.Cards, cardID)
		if index < 0 {
			return os.ErrNotExist
		}
		if len(value.Cards[index].Attachments) >= MaxAttachmentsPerCard {
			return errors.New("attachment limit reached")
		}
		if size < 0 || size > MaxAttachmentSize {
			return errors.New("attachment size must be at most 10 MiB")
		}
		normalized, err := normalizeAttachmentFilename(filename)
		if err != nil {
			return err
		}
		contentType = strings.TrimSpace(contentType)
		if contentType == "" || len(contentType) > 100 || strings.ContainsAny(contentType, "\r\n") {
			return errors.New("invalid attachment content type")
		}
		now := s.now().UTC()
		created = Attachment{ID: newID(now), Filename: normalized, Size: size, ContentType: contentType, CreatedAt: now}
		dir, err := s.attachmentDirUnlocked(name, cardID, true)
		if err != nil {
			return err
		}
		filePath := filepath.Join(dir, attachmentDiskName(created))
		file, err := os.OpenFile(filePath, os.O_WRONLY|os.O_CREATE|os.O_EXCL|syscall.O_NOFOLLOW, 0o600)
		if err != nil {
			return err
		}
		written, copyErr := io.Copy(file, io.LimitReader(source, MaxAttachmentSize+1))
		closeErr := file.Close()
		if copyErr != nil || closeErr != nil || written != size {
			_ = os.Remove(filePath)
			if copyErr != nil {
				return copyErr
			}
			if closeErr != nil {
				return closeErr
			}
			return errors.New("attachment size did not match upload")
		}
		value.Cards[index].Attachments = append(value.Cards[index].Attachments, created)
		value.Cards[index].UpdatedAt = now
		if err := s.writeActive(name, value); err != nil {
			_ = os.Remove(filePath)
			return err
		}
		return nil
	})
	return created, err
}

func (s *Store) ListAttachments(name, cardID string) ([]Attachment, error) {
	attachments := []Attachment{}
	err := s.withReadLock(name, func() error {
		value, err := readBoard(s.boardPath(name))
		if err != nil {
			return err
		}
		index := cardIndex(value.Cards, cardID)
		if index < 0 {
			return os.ErrNotExist
		}
		attachments = append(attachments, value.Cards[index].Attachments...)
		return nil
	})
	return attachments, err
}

func (s *Store) DeleteAttachment(name, cardID, attachmentID string) error {
	return s.withLock(name, func() error {
		if !validObjectID(attachmentID) {
			return os.ErrNotExist
		}
		value, err := readBoard(s.boardPath(name))
		if err != nil {
			return err
		}
		cardAt := cardIndex(value.Cards, cardID)
		if cardAt < 0 {
			return os.ErrNotExist
		}
		attachmentAt := -1
		for i, candidate := range value.Cards[cardAt].Attachments {
			if candidate.ID == attachmentID {
				attachmentAt = i
				break
			}
		}
		if attachmentAt < 0 {
			return os.ErrNotExist
		}
		attachment := value.Cards[cardAt].Attachments[attachmentAt]
		dir, err := s.attachmentDirUnlocked(name, cardID, false)
		if err != nil {
			return err
		}
		filePath := filepath.Join(dir, attachmentDiskName(attachment))
		info, err := os.Lstat(filePath)
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 {
			return errors.New("attachment file is unsafe")
		}
		quarantine := filepath.Join(dir, ".deleting-"+attachment.ID)
		if err := os.Rename(filePath, quarantine); err != nil {
			return err
		}
		value.Cards[cardAt].Attachments = append(value.Cards[cardAt].Attachments[:attachmentAt], value.Cards[cardAt].Attachments[attachmentAt+1:]...)
		value.Cards[cardAt].UpdatedAt = s.now().UTC()
		if err := s.writeActive(name, value); err != nil {
			_ = os.Rename(quarantine, filePath)
			return err
		}
		return os.Remove(quarantine)
	})
}

func (s *Store) OpenAttachment(name, cardID, attachmentID string) (*os.File, Attachment, error) {
	var file *os.File
	var found Attachment
	err := s.withReadLock(name, func() error {
		value, err := readBoard(s.boardPath(name))
		if err != nil {
			return err
		}
		index := cardIndex(value.Cards, cardID)
		if index < 0 {
			return os.ErrNotExist
		}
		for _, candidate := range value.Cards[index].Attachments {
			if candidate.ID == attachmentID {
				found = candidate
				break
			}
		}
		if found.ID == "" {
			return os.ErrNotExist
		}
		dir, err := s.attachmentDirUnlocked(name, cardID, false)
		if err != nil {
			return err
		}
		file, err = os.OpenFile(filepath.Join(dir, attachmentDiskName(found)), os.O_RDONLY|syscall.O_NOFOLLOW, 0)
		if err != nil {
			return err
		}
		info, statErr := file.Stat()
		if statErr != nil || !info.Mode().IsRegular() || info.Size() != found.Size {
			_ = file.Close()
			file = nil
			if statErr != nil {
				return statErr
			}
			return errors.New("attachment file is invalid")
		}
		return nil
	})
	return file, found, err
}

func normalizeAttachmentFilename(name string) (string, error) {
	name = strings.ReplaceAll(name, "\\", "/")
	if index := strings.LastIndex(name, "/"); index >= 0 {
		name = name[index+1:]
	}
	name = strings.TrimSpace(name)
	name = strings.Map(func(r rune) rune {
		if r < 32 || r == 127 {
			return -1
		}
		return r
	}, name)
	if name == "" || name == "." || name == ".." {
		return "", errors.New("invalid attachment filename")
	}
	if len(name) > 180 {
		return "", errors.New("attachment filename must be at most 180 bytes")
	}
	return name, nil
}

func attachmentDiskName(value Attachment) string { return value.ID + "-" + value.Filename }

func (s *Store) attachmentDirUnlocked(name, cardID string, create bool) (string, error) {
	if !validObjectID(cardID) {
		return "", errors.New("invalid card id")
	}
	attachmentsDir := filepath.Join(s.root, name, "attachments")
	cardDir := filepath.Join(attachmentsDir, cardID)
	for _, dir := range []string{attachmentsDir, cardDir} {
		info, err := os.Lstat(dir)
		if errors.Is(err, os.ErrNotExist) && create {
			if err := os.Mkdir(dir, 0o750); err != nil && !errors.Is(err, os.ErrExist) {
				return "", err
			}
			info, err = os.Lstat(dir)
		}
		if err != nil {
			return "", err
		}
		if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
			return "", errors.New("attachment directory is unsafe")
		}
	}
	return cardDir, nil
}

func validObjectID(id string) bool {
	if id == "" || len(id) > 100 {
		return false
	}
	for _, r := range id {
		if !(r == '_' || r == '-' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9') {
			return false
		}
	}
	return true
}
