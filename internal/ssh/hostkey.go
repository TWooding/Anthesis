package ssh

import (
	"errors"
	"fmt"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"sync"

	gossh "golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"

	"github.com/twooding/anthesis/internal/logger"
)

const skipHostKeyHint = `or set metadata "insecure: \"true\"" on the host to skip host key verification (not recommended)`

// knownHostsMu serialises recording of new hosts, so parallel connections to
// the same new host add a single entry.
var knownHostsMu sync.Mutex

// defaultKnownHostsPath returns the current user's OpenSSH known_hosts file.
func defaultKnownHostsPath() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", &KnownHostsError{Err: fmt.Errorf("failed to determine home directory: %w", err)}
	}
	return filepath.Join(home, ".ssh", "known_hosts"), nil
}

// newHostKeyCallback verifies host keys against the OpenSSH known_hosts file
// at path using trust on first use (like OpenSSH's StrictHostKeyChecking=accept-new):
// a host that is not listed is trusted and recorded in the file, while a host
// whose key differs from the recorded one is rejected. A missing file is
// created; one that cannot be created or parsed is an error rather than a
// reason to skip verification.
func newHostKeyCallback(log logger.Logger, path string) (gossh.HostKeyCallback, error) {
	if err := ensureKnownHostsFile(path); err != nil {
		return nil, &KnownHostsError{Path: path, Err: err}
	}

	verify, err := knownhosts.New(path)
	if err != nil {
		return nil, &KnownHostsError{Path: path, Err: err}
	}

	return func(hostname string, remote net.Addr, key gossh.PublicKey) error {
		err := verify(hostname, remote, key)
		if !isUnknownHost(err) {
			return err
		}
		return trustOnFirstUse(log, path, hostname, remote, key)
	}, nil
}

// KnownHostsError means host keys could not be verified because the
// known_hosts file could not be located, created, or parsed.
type KnownHostsError struct {
	Path string // empty when the location itself could not be determined
	Err  error
}

func (e *KnownHostsError) Error() string {
	if e.Path == "" {
		return fmt.Sprintf("cannot locate known_hosts: %v; %s", e.Err, skipHostKeyHint)
	}
	return fmt.Sprintf("cannot use known_hosts file %s: %v; fix the file or its permissions, %s", e.Path, e.Err, skipHostKeyHint)
}

func (e *KnownHostsError) Unwrap() error { return e.Err }

// IsKnownHostsError reports whether err is a *KnownHostsError.
func IsKnownHostsError(err error) bool {
	var knownHostsErr *KnownHostsError
	return errors.As(err, &knownHostsErr)
}

// IsHostKeyError reports whether err was caused by host key verification:
// the host presented a key that differs from the recorded one, or one that
// has been revoked.
func IsHostKeyError(err error) bool {
	var keyErr *knownhosts.KeyError
	var revoked *knownhosts.RevokedError
	return errors.As(err, &keyErr) || errors.As(err, &revoked)
}

// isUnknownHost reports whether err means the host is simply not listed in
// known_hosts, as opposed to listed with a different key.
func isUnknownHost(err error) bool {
	var keyErr *knownhosts.KeyError
	return errors.As(err, &keyErr) && len(keyErr.Want) == 0
}

func trustOnFirstUse(log logger.Logger, path, hostname string, remote net.Addr, key gossh.PublicKey) error {
	knownHostsMu.Lock()
	defer knownHostsMu.Unlock()

	// Another connection may have recorded this host since the file was loaded.
	if fresh, err := knownhosts.New(path); err == nil {
		if err := fresh(hostname, remote, key); !isUnknownHost(err) {
			return err
		}
	}

	fingerprint := gossh.FingerprintSHA256(key)
	if err := appendKnownHost(path, hostname, key); err != nil {
		log.Warn("Trusting unknown SSH host key but could not record it in known_hosts",
			"host", hostname, "fingerprint", fingerprint, "path", path, "error", err)
		return nil
	}

	log.Warn("Added unknown SSH host to known_hosts (trust on first use); verify the fingerprint if you did not expect a new host",
		"host", hostname, "fingerprint", fingerprint, "path", path)
	return nil
}

func ensureKnownHostsFile(path string) error {
	if _, err := os.Stat(path); err == nil {
		return nil
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	}

	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if errors.Is(err, fs.ErrExist) {
		return nil
	}
	if err != nil {
		return err
	}
	return f.Close()
}

func appendKnownHost(path, hostname string, key gossh.PublicKey) (err error) {
	f, err := os.OpenFile(path, os.O_RDWR|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	defer func() {
		if cerr := f.Close(); err == nil {
			err = cerr
		}
	}()

	line := knownhosts.Line([]string{knownhosts.Normalize(hostname)}, key) + "\n"

	// A hand-edited file may not end with a newline; start on a fresh line so
	// the new entry does not fuse with the last one.
	if info, statErr := f.Stat(); statErr == nil && info.Size() > 0 {
		last := make([]byte, 1)
		if _, readErr := f.ReadAt(last, info.Size()-1); readErr == nil && last[0] != '\n' {
			line = "\n" + line
		}
	}

	_, err = f.WriteString(line)
	return err
}
