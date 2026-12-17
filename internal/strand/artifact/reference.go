package artifact

import (
	"encoding/json"
	"fmt"
	"maps"
	"strconv"
	"strings"
)

// Origin holds machine-specific metadata for a reverse conversion. Keep it
// local, outside the portable manifest.
type Origin struct {
	pin    Pointer
	vault  bool
	fields map[string]json.RawMessage
}

// ImportReference converts one vault index entry, materialized input, or
// media file record. Only the caller chooses the bundle path and author.
// Legacy target strings are opaque and never opened.
func ImportReference(data []byte, name, author string) (Pointer, Origin, error) {
	if err := checkJSON(data); err != nil {
		return Pointer{}, Origin{}, err
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		return Pointer{}, Origin{}, err
	}
	p := Pointer{Path: name, Author: author, Size: -1}
	vault := fields["sha256"] != nil
	if vault {
		var digest string
		var stat []json.RawMessage
		if fields["oid"] != nil || fields["size"] != nil ||
			json.Unmarshal(fields["sha256"], &digest) != nil ||
			json.Unmarshal(fields["stat"], &stat) != nil || len(stat) != 5 {
			return Pointer{}, Origin{}, fmt.Errorf("invalid vault reference")
		}
		// Device and inode may exceed MaxInt64. Never round through float64.
		for i, value := range stat {
			var err error
			switch i {
			case 0, 1:
				_, err = strconv.ParseUint(string(value), 10, 64)
			case 2:
				p.Size, err = strconv.ParseInt(string(value), 10, 64)
			default:
				_, err = strconv.ParseInt(string(value), 10, 64)
			}
			if err != nil {
				return Pointer{}, Origin{}, fmt.Errorf("invalid vault stat[%d]: %w", i, err)
			}
		}
		p.OID = "sha256:" + digest
		delete(fields, "sha256")
	} else {
		var target string
		if json.Unmarshal(fields["target"], &target) != nil || target == "" ||
			json.Unmarshal(fields["oid"], &p.OID) != nil ||
			json.Unmarshal(fields["size"], &p.Size) != nil {
			return Pointer{}, Origin{}, fmt.Errorf("expected a pinned workgraph file reference")
		}
		delete(fields, "oid")
		delete(fields, "size")
	}
	if err := p.Validate(); err != nil {
		return Pointer{}, Origin{}, err
	}
	return p, Origin{pin: p, vault: vault, fields: fields}, nil
}

// Export restores a workgraph record for the original path and bytes.
// Never attach a cached stat signature or savedTarget to a different pin.
func (o Origin) Export(p Pointer) ([]byte, error) {
	if o.fields == nil || p.Path != o.pin.Path || p.OID != o.pin.OID || p.Size != o.pin.Size {
		return nil, fmt.Errorf("pointer does not match original reference")
	}
	fields := maps.Clone(o.fields)
	if o.vault {
		fields["sha256"], _ = json.Marshal(strings.TrimPrefix(p.OID, "sha256:"))
	} else {
		fields["oid"], _ = json.Marshal(p.OID)
		fields["size"], _ = json.Marshal(p.Size)
	}
	return json.Marshal(fields)
}
