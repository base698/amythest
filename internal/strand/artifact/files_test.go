package artifact

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeFile(t *testing.T, dir, name, content string) {
	t.Helper()
	dst := filepath.Join(dir, name)
	if err := os.MkdirAll(filepath.Dir(dst), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dst, []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
}

func TestCaptureAndVerifyRelocatedBundle(t *testing.T) {
	src, dst := t.TempDir(), t.TempDir()
	want := sample()
	for i, content := range []string{"abc", ""} {
		p := want.Artifacts[i]
		writeFile(t, src, p.Path, content)
		writeFile(t, dst, p.Path, content)
		got, err := Capture(src, p.Path, p.Author)
		if err != nil {
			t.Fatal(err)
		}
		if got.Path != p.Path || got.Author != p.Author || got.OID != p.OID || got.Size != p.Size {
			t.Fatalf("unexpected pin: %+v", got)
		}
	}
	m := roundTrip(t, want)
	if err := m.Verify(dst); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(dst, m.Artifacts[1].Path)); err != nil {
		t.Fatal(err)
	}
	if err := m.Verify(dst); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("missing asset: %v", err)
	}
}

func TestVerifyEveryName(t *testing.T) {
	dir := t.TempDir()
	m := Manifest{Version: Version, Inputs: []string{"a.mp4"}}
	for _, name := range []string{"a.mp4", "other/b.webm"} {
		writeFile(t, dir, name, "abc")
		p, err := Capture(dir, name, "Ada")
		if err != nil {
			t.Fatal(err)
		}
		m.Artifacts = append(m.Artifacts, p)
	}
	if m.Artifacts[0].OID != m.Artifacts[1].OID {
		t.Fatal("name affected digest")
	}
	if err := m.Verify(dir); err != nil {
		t.Fatal(err)
	}
	alias := m.Artifacts[1].Path
	for _, tc := range []struct{ content, reason string }{{"xyz", "digest"}, {"abcd", "size"}} {
		writeFile(t, dir, alias, tc.content)
		if err := m.Verify(dir); err == nil || !strings.Contains(err.Error(), tc.reason) || !strings.Contains(err.Error(), alias) {
			t.Fatalf("expected %s error for %s: %v", tc.reason, alias, err)
		}
		if m.Artifacts[1].OID != abcOID || m.Artifacts[1].Size != 3 {
			t.Fatal("verification repinned changed file")
		}
	}
	if err := os.Remove(filepath.Join(dir, alias)); err != nil {
		t.Fatal(err)
	}
	if err := m.Verify(dir); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("missing alias: %v", err)
	}
	if _, err := Capture(dir, alias, "Ada"); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("captured missing file: %v", err)
	}
}

func TestPathTraversal(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir, "review/img/plot.png", "")
	for _, name := range []string{"", ".", "..", "./a", "../a", "a/../../x", "img/../img/plot.png", "/absolute", "a//b", "a/", "C:/path", `a\b`, `\\host\path`, "a\x00b", "a\nb", "a\xffb"} {
		t.Run(name, func(t *testing.T) {
			if _, err := Capture(dir, name, "Ada"); err == nil || !strings.Contains(err.Error(), "invalid artifact path") {
				t.Fatalf("capture %q: %v", name, err)
			}
			p := sample().Artifacts[0]
			p.Path = name
			if err := p.Validate(); err == nil {
				t.Fatalf("accepted path %q", name)
			}
			m := sample()
			m.Artifacts[0].Assets = []string{name}
			if err := m.Validate(); err == nil {
				t.Fatalf("accepted asset %q", name)
			}
			m = sample()
			m.Inputs = []string{name}
			if err := m.Validate(); err == nil {
				t.Fatalf("accepted input %q", name)
			}
		})
	}
}

func TestRejectSymlinksAndDirectories(t *testing.T) {
	dir, outside := t.TempDir(), t.TempDir()
	writeFile(t, dir, "sub/file", "abc")
	writeFile(t, outside, "file", "abc")
	for name, target := range map[string]string{
		"link": "sub/file", "parent": "sub", "external": outside,
		"escape": filepath.Join(outside, "file"), "broken": "absent",
	} {
		if err := os.Symlink(target, filepath.Join(dir, name)); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct{ root, name string }{
		{dir, "link"}, {dir, "parent/file"}, {dir, "external/file"}, {dir, "escape"},
		{dir, "broken"}, {dir, "sub"}, {filepath.Join(dir, "parent"), "file"},
	} {
		if _, err := Capture(tc.root, tc.name, "Ada"); err == nil {
			t.Errorf("captured %+v", tc)
		}
		p := Pointer{Path: tc.name, OID: abcOID, Size: 3, Author: "Ada"}
		m := Manifest{Version: Version, Inputs: []string{tc.name}, Artifacts: []Pointer{p}}
		if err := m.Verify(tc.root); err == nil {
			t.Errorf("verified %+v", tc)
		}
	}
}
