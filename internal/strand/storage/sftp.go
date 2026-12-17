package storage

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/base698/amythest/internal/strand/artifact"
)

// SFTPConfig belongs to the local operator. Never derive a login, key file
// or trusted destination from a manifest. Root is an existing SFTP-visible
// share directory, e.g. /Strand/objects, not a NAS filesystem path.
type SFTPConfig struct {
	Host           string
	Port           uint16 // zero selects the SSH default
	Root           string
	User           string `json:"-"`
	IdentityFile   string `json:"-"`
	KnownHostsFile string `json:"-"`
}

// Runner executes a batch with dir as the local working directory and
// returns stdout. A failed command must fail the batch unless prefixed by -.
type Runner func(ctx context.Context, dir string, args []string, batch string) ([]byte, error)

// SFTP uses a verified local cache for reads. Has always probes the remote.
type SFTP struct {
	cache *Local
	root  string
	args  []string
	run   Runner
}

var _ Store = (*SFTP)(nil)

var (
	loginName = regexp.MustCompile(`^[a-zA-Z0-9_][a-zA-Z0-9_.-]*$`)
	plainPath = regexp.MustCompile(`^/[a-zA-Z0-9_./-]+$`)
	volume    = regexp.MustCompile(`(?i)^/volume(usb)?[0-9]+(/|$)`)
)

func safePath(p string) bool {
	return plainPath.MatchString(p) && path.Clean(p) == p
}

// NewSFTP performs no I/O. A nil runner selects the OS OpenSSH sftp client.
func NewSFTP(cache *Local, c SFTPConfig, run Runner) (*SFTP, error) {
	if cache == nil || cache.dir == "" {
		return nil, errors.New("SFTP requires a local cache")
	}
	if !loginName.MatchString(c.Host) || !loginName.MatchString(c.User) ||
		strings.EqualFold(c.User, "root") || strings.EqualFold(c.User, "admin") {
		return nil, errors.New("SFTP requires a host and dedicated user")
	}
	if !safePath(c.Root) || volume.MatchString(c.Root) {
		return nil, errors.New("invalid SFTP share root")
	}
	if !safePath(c.IdentityFile) || !safePath(c.KnownHostsFile) || c.IdentityFile == c.KnownHostsFile {
		return nil, errors.New("SFTP requires separate absolute identity and known-hosts file paths")
	}
	if run == nil {
		run = runClient
	}
	args := []string{
		"-b", "-", "-F", os.DevNull,
		"-oBatchMode=yes", "-oPreferredAuthentications=publickey",
		"-oIdentitiesOnly=yes", "-oIdentityAgent=none",
		"-oIdentityFile=" + c.IdentityFile,
		"-oStrictHostKeyChecking=yes", "-oUpdateHostKeys=no",
		"-oGlobalKnownHostsFile=" + os.DevNull, "-oUserKnownHostsFile=" + c.KnownHostsFile,
	}
	if c.Port != 0 {
		args = append(args, "-P", strconv.Itoa(int(c.Port)))
	}
	args = append(args, c.User+"@"+c.Host)
	return &SFTP{cache: cache, root: c.Root, args: args, run: run}, nil
}

func runClient(ctx context.Context, dir string, args []string, batch string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, "sftp", args...)
	cmd.Dir = dir
	cmd.Stdin = strings.NewReader(batch)
	// A child ssh process can briefly hold the pipes open after cancellation.
	cmd.WaitDelay = time.Second
	return cmd.Output()
}

func (s *SFTP) batch(ctx context.Context, commands ...string) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	out, err := s.run(ctx, s.cache.dir, s.args, "@"+strings.Join(commands, "\n@")+"\n")
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if err != nil {
		// Do not pass through SSH diagnostics, arguments or login details.
		var ops []string
		for _, cmd := range commands {
			op, _, _ := strings.Cut(cmd, " ")
			ops = append(ops, strings.TrimPrefix(op, "-"))
		}
		return nil, fmt.Errorf("SFTP %s failed", strings.Join(ops, "/"))
	}
	return out, nil
}

func (s *SFTP) objects() string { return s.root + "/sha256" }

func (s *SFTP) listed(ctx context.Context, dir, name string) (bool, error) {
	out, err := s.batch(ctx, "cd "+dir, "ls -1")
	if err != nil {
		return false, err
	}
	for line := range strings.Lines(string(out)) {
		if strings.TrimSuffix(line, "\n") == name {
			return true, nil
		}
	}
	return false, nil
}

// OpenSSH has no distinct batch exit code for a missing file. Confirm a
// miss with a successful listing, never by guessing from localized stderr.
func (s *SFTP) download(ctx context.Context, key, tmp string) (bool, error) {
	get := "get " + s.objects() + "/" + key + " " + filepath.Base(tmp)
	if _, err := s.batch(ctx, get); err == nil {
		return true, nil
	}
	exists, err := s.listed(ctx, s.objects(), key)
	if err != nil {
		// A freshly provisioned share may have no sha256 directory, or
		// a concurrent writer may have just created it.
		if dir, err := s.listed(ctx, s.root, "sha256"); err != nil || !dir {
			return false, err
		}
		exists, err = s.listed(ctx, s.objects(), key)
	}
	if err != nil || !exists {
		return false, err
	}
	// Another writer may have published between get and ls. Retry once.
	_, err = s.batch(ctx, get)
	return err == nil, err
}

func (s *SFTP) Has(ctx context.Context, p artifact.Pointer) (bool, error) {
	key, err := s.cache.key(ctx, p)
	if err != nil {
		return false, sftpCacheError(err)
	}
	return s.fetch(ctx, p, key, false)
}

// Restore distinguishes missing remote bytes from an unavailable local
// directory. Only a successful remote listing can confirm a missing object.
func sftpCacheError(err error) error {
	if errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("SFTP cache unavailable: %v", err)
	}
	return err
}

func (s *SFTP) Get(ctx context.Context, p artifact.Pointer) (io.ReadCloser, error) {
	r, err := s.cache.Get(ctx, p)
	if !errors.Is(err, fs.ErrNotExist) && !errors.Is(err, ErrIntegrity) {
		return r, err
	}
	cacheErr := err
	key, err := s.cache.key(ctx, p)
	if err != nil {
		return nil, sftpCacheError(err)
	}
	ok, err := s.fetch(ctx, p, key, true)
	if !ok {
		if err == nil {
			err = fmt.Errorf("%s: %w", p.OID, fs.ErrNotExist)
		}
		if errors.Is(cacheErr, ErrIntegrity) {
			// A corrupt local copy says nothing about remote integrity.
			err = fmt.Errorf("%w (the cached copy is corrupt)", err)
		}
		return nil, err
	}
	r, err = s.cache.Get(ctx, p)
	return r, sftpCacheError(err)
}

func (s *SFTP) fetch(ctx context.Context, p artifact.Pointer, key string, fill bool) (bool, error) {
	tmp, err := s.newDownload()
	if err != nil {
		return false, sftpCacheError(err)
	}
	defer os.Remove(tmp)
	if ok, err := s.download(ctx, key, tmp); !ok {
		return false, err
	}
	if fill {
		err = s.cache.publish(ctx, p, tmp, key)
	} else {
		err = checkTemp(ctx, p, tmp)
	}
	return err == nil, sftpCacheError(err)
}

// Pre-create downloads privately. Only the generated basename goes into
// the batch, even when the cache path contains spaces or shell metacharacters.
func (s *SFTP) newDownload() (string, error) {
	f, err := os.CreateTemp(s.cache.dir, ".part-")
	if err != nil {
		return "", err
	}
	if err := f.Close(); err != nil {
		os.Remove(f.Name())
		return "", err
	}
	return f.Name(), nil
}

// Put retains a verified local copy even if the remote is unavailable.
// A cache hit alone can never acknowledge publication to the remote.
func (s *SFTP) Put(ctx context.Context, p artifact.Pointer, src io.Reader) error {
	if err := s.cache.Put(ctx, p, src); err != nil {
		return err
	}
	key, err := s.cache.key(ctx, p)
	if err != nil {
		return err
	}
	if ok, err := s.fetch(ctx, p, key, false); err != nil || ok {
		return err
	}
	tmp, err := s.newDownload()
	if err != nil {
		return err
	}
	defer os.Remove(tmp)
	dest := s.objects() + "/" + key
	stage := s.objects() + "/.upload-" + rand.Text()
	published := false
	defer func() {
		if !published {
			// An interrupted upload may have left a partial file. Only ever
			// remove our own unpredictable name, even if rename lost its reply.
			cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			defer cancel()
			s.batch(cleanup, "rm "+stage)
		}
	}()
	// A racing mkdir is harmless. The put and read-back must both succeed.
	if _, err := s.batch(ctx, "-mkdir "+s.objects(), "put "+key+" "+stage,
		"get "+stage+" "+filepath.Base(tmp)); err != nil {
		return err
	}
	if err := checkTemp(ctx, p, tmp); err != nil {
		return err
	}
	_, err = s.batch(ctx, "rename "+stage+" "+dest)
	if err == nil {
		published = true
		return nil
	}
	// Servers may reject an existing destination. Accept a racing writer
	// or a lost acknowledgement only after verifying the final remote bytes.
	if ok, probeErr := s.Has(ctx, p); ok || probeErr != nil {
		return probeErr
	}
	return err
}
