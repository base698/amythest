package artifact

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
	"unicode/utf8"
)

type wireManifest Manifest

func (m Manifest) MarshalJSON() ([]byte, error) {
	if err := m.Validate(); err != nil {
		return nil, err
	}
	return json.Marshal(wireManifest(m))
}

func (m *Manifest) UnmarshalJSON(data []byte) error {
	if err := checkJSON(data); err != nil {
		return err
	}
	var next wireManifest
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&next); err != nil {
		return err
	}
	if err := Manifest(next).Validate(); err != nil {
		return err
	}
	*m = Manifest(next)
	return nil
}

// Distinguish an omitted size from a pinned empty file.
func (p *Pointer) UnmarshalJSON(data []byte) error {
	type wirePointer Pointer
	next := wirePointer{Size: -1}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&next); err != nil {
		return err
	}
	if err := Pointer(next).Validate(); err != nil {
		return err
	}
	*p = Pointer(next)
	return nil
}

// encoding/json otherwise silently merges duplicate fields and replaces
// malformed UTF-8. In particular a second path or OID could change a pin.
func checkJSON(data []byte) error {
	if !utf8.Valid(data) || !json.Valid(data) {
		return fmt.Errorf("invalid artifact JSON")
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	var visit func() error
	visit = func() error {
		token, err := dec.Token()
		if err != nil {
			return err
		}
		if token != json.Delim('{') && token != json.Delim('[') {
			return nil
		}
		seen := map[string]bool{}
		for dec.More() {
			if token == json.Delim('{') {
				key, err := dec.Token()
				if err != nil {
					return err
				}
				name := strings.ToUpper(key.(string))
				if seen[name] {
					return fmt.Errorf("duplicate JSON field %q", key)
				}
				seen[name] = true
			}
			if err := visit(); err != nil {
				return err
			}
		}
		_, err = dec.Token()
		return err
	}
	return visit()
}
