package server

import (
	"bytes"
	"github.com/base698/amythest/internal/server/strandapi"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"filippo.io/age"
	"github.com/base698/amythest/internal/strand/storage"
)

// Manifests are read locally even when the bytes live exclusively on a share.
func TestStrandArtifactShared(t *testing.T) {
	data := t.TempDir()
	g, _ := artifactFixture(t, data, "wg-test")
	local, err := storage.NewLocal(filepath.Join(data, "strand-objects"))
	checkArtifact(t, err)
	m, ok := g.Manifest(local)
	if !ok {
		t.Fatal("fixture")
	}
	id, err := age.GenerateHybridIdentity()
	checkArtifact(t, err)
	key := filepath.Join(t.TempDir(), "key")
	share, err := filepath.EvalSymlinks(t.TempDir())
	checkArtifact(t, err)
	checkArtifact(t, os.WriteFile(key, []byte(id.String()+"\n"), 0600))
	checkArtifact(t, os.Mkdir(filepath.Join(share, "sha256"), 0700))
	checkArtifact(t, os.WriteFile(filepath.Join(share, "recipient"), []byte(id.Recipient().String()+"\n"), 0600))
	t.Setenv("AMYTHEST_STRAND_SHARED_DIR", share)
	t.Setenv("AMYTHEST_STRAND_IDENTITY", "")
	if _, err := strandapi.Payloads(local); err == nil {
		t.Fatal("incomplete configuration silently fell back")
	}
	t.Setenv("AMYTHEST_STRAND_IDENTITY", key)
	payloads, err := strandapi.Payloads(local)
	checkArtifact(t, err)
	p := m.Artifacts[0]
	if p.Path != artifactNote {
		t.Fatal(p.Path)
	}
	setting := artifactSettings(t, g)
	s, token := artifactServer(t, data, "private", setting)
	target := strandapi.ArtifactFilePath + artifactQuery + "&path=" + url.QueryEscape(p.Path) + "&view=raw"
	// Local rollback data is present but cannot mask an incomplete move.
	artifactGet(t, s, token, target, 404)
	checkArtifact(t, payloads.Put(t.Context(), p, strings.NewReader(artifactText)))
	checkArtifact(t, os.Remove(filepath.Join(data, "strand-objects", "sha256", strings.TrimPrefix(p.OID, "sha256:"))))
	s, token = artifactServer(t, data, "private", setting)
	artifactGet(t, s, "", target, 401)
	if got := artifactGet(t, s, token, target, 200); got.Body.String() != artifactText {
		t.Fatal("wrong body")
	}
	checkArtifact(t, os.Remove(filepath.Join(share, "recipient")))
	artifactGet(t, s, token, target, 503)
	artifactGet(t, s, token, strandapi.ArtifactListPath+artifactQuery, 200)
	// Restore local-only mode without changing the pin or the URL.
	checkArtifact(t, local.Put(t.Context(), p, bytes.NewBufferString(artifactText)))
	checkArtifact(t, os.Unsetenv("AMYTHEST_STRAND_SHARED_DIR"))
	checkArtifact(t, os.Unsetenv("AMYTHEST_STRAND_IDENTITY"))
	s, token = artifactServer(t, data, "private", setting)
	artifactGet(t, s, token, target, 200)
}
