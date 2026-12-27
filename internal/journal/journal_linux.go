// Package journal serializes local hardware operations and persists write intent.
package journal

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/workflow-estate/DevicePlane/sdk"
)

const Root = "/var/lib/deviceplane"

type Event struct {
	Time  time.Time `json:"time"`
	Boot  string    `json:"boot"`
	Phase string    `json:"phase"`
}

type Record struct {
	Bundle    sdk.Bundle `json:"bundle"`
	Operation string     `json:"operation"`
	Backup    string     `json:"backup_sha256,omitempty"`
	Events    []Event    `json:"events"`
}

func (r Record) Phase() string {
	if len(r.Events) == 0 {
		return ""
	}
	return r.Events[len(r.Events)-1].Phase
}

func (r Record) Complete() bool {
	switch r.Phase() {
	case "verified", "updated", "rolled-back", "source-confirmed":
		return true
	}
	return false
}

// A checksum detects accidental corruption of local progress metadata.
// Bundle authenticity is checked separately against the release public key.
type envelope struct {
	Record json.RawMessage `json:"record"`
	Digest string          `json:"sha256"`
}

type Store struct {
	dir     string
	boot    string
	lock    *os.File
	current *Record
	failed  error
}

func Open() (*Store, error) {
	if os.Geteuid() != 0 {
		return nil, errors.New("local hardware journal requires root")
	}
	data, err := os.ReadFile("/proc/sys/kernel/random/boot_id")
	if err != nil {
		return nil, err
	}
	return open(Root, strings.TrimSpace(string(data)), "/run/deviceplane-driver.lock")
}

func syncDir(path string) error {
	d, err := os.Open(path)
	if err != nil {
		return err
	}
	defer d.Close()
	return d.Sync()
}

func open(dir, boot, lockPath string) (*Store, error) {
	if boot == "" {
		return nil, errors.New("missing boot ID")
	}
	lock, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR|syscall.O_NOFOLLOW, 0600)
	if err != nil {
		return nil, err
	}
	ok := false
	defer func() {
		if !ok {
			lock.Close()
		}
	}()
	if err = syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		return nil, fmt.Errorf("host update lock: %w", err)
	}
	if err = os.Mkdir(dir, 0700); err != nil && !os.IsExist(err) {
		return nil, err
	}
	info, err := os.Lstat(dir)
	if err != nil || !info.IsDir() || info.Mode().Perm() != 0700 || int(info.Sys().(*syscall.Stat_t).Uid) != os.Geteuid() {
		return nil, errors.New("journal must be an owned private directory (0700)")
	}
	if err = syncDir(filepath.Dir(dir)); err != nil {
		return nil, err
	}
	s := &Store{dir: dir, boot: boot, lock: lock}
	data, err := os.ReadFile(filepath.Join(dir, "transaction.json"))
	if err == nil {
		var r Record
		var saved envelope
		if json.Unmarshal(data, &saved) != nil || fmt.Sprintf("%x", sha256.Sum256(saved.Record)) != saved.Digest || json.Unmarshal(saved.Record, &r) != nil || r.Bundle.Validate() != nil || r.Phase() == "" || r.Events[0].Boot == "" || (r.Bundle.Module == "" && r.Bundle.FirmwareTarget == nil) {
			return nil, errors.New("invalid hardware journal; refusing writes")
		}
		s.current = &r
	} else if !os.IsNotExist(err) {
		return nil, err
	}
	ok = true
	return s, nil
}

func (s *Store) Close() error { return s.lock.Close() }

func (s *Store) Current() *Record { return s.current }

func (s *Store) SameBoot() bool { return s.current != nil && s.current.Events[0].Boot == s.boot }

// Keep the lock held if the parent exits while a hardware command is running.
type lockKey struct{}

func (s *Store) Context(ctx context.Context) context.Context {
	return context.WithValue(ctx, lockKey{}, s.lock)
}

func Inherit(ctx context.Context, cmd *exec.Cmd) {
	if lock, ok := ctx.Value(lockKey{}).(*os.File); ok {
		cmd.ExtraFiles = append(cmd.ExtraFiles, lock)
	}
}

func (s *Store) Check(b sdk.Bundle, op string) error {
	if s.failed != nil {
		return s.failed
	}
	r := s.current
	if r == nil || r.Complete() {
		return nil
	}
	if op == "activate" && r.Phase() == "staged" && string(b.Signature) == string(r.Bundle.Signature) {
		return nil
	}
	return fmt.Errorf("unfinished host transaction (%s); inspect dp-agent journal and run recovery", r.Phase())
}

// A failed persistence attempt poisons this handle. A fresh reader must inspect
// the durable state before another hardware command can be issued.
func (s *Store) replace(name string, src io.Reader) error {
	if s.failed != nil {
		return s.failed
	}
	f, err := os.CreateTemp(s.dir, ".pending-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = io.Copy(f, src)
	if err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err == nil {
		err = os.Rename(f.Name(), filepath.Join(s.dir, name))
	}
	if err == nil {
		err = syncDir(s.dir)
	}
	return err
}

func (s *Store) Begin(b sdk.Bundle, op, backup string) error {
	if err := s.Check(b, op); err != nil {
		return err
	}
	if err := b.Validate(); err != nil {
		return err
	}
	r := &Record{Bundle: b, Operation: op}
	if s.current != nil && !s.current.Complete() {
		r.Events = s.current.Events
	}
	if b.Module != "" {
		f, err := os.Open(backup)
		if err != nil {
			return err
		}
		defer f.Close()
		h := sha256.New()
		if err := s.replace("previous.ko", io.TeeReader(f, h)); err != nil {
			return err
		}
		r.Backup = fmt.Sprintf("%x", h.Sum(nil))
	}
	s.current = r
	return s.Mark("intent:" + op)
}

func (s *Store) Mark(phase string) error {
	if s.failed != nil {
		return s.failed
	}
	if s.current == nil {
		return errors.New("no active transaction")
	}
	s.current.Events = append(s.current.Events, Event{time.Now().UTC(), s.boot, phase})
	data, err := json.Marshal(s.current)
	if err == nil {
		data, err = json.Marshal(envelope{Record: data, Digest: fmt.Sprintf("%x", sha256.Sum256(data))})
		if err == nil {
			err = s.replace("transaction.json", bytes.NewReader(data))
		}
	}
	s.failed = err
	if err == nil && s.current.Complete() && s.current.Backup != "" {
		os.Remove(filepath.Join(s.dir, "previous.ko"))
	}
	return err
}

func (s *Store) Backup() (string, error) {
	if s.current == nil || !s.SameBoot() || s.current.Complete() {
		return "", errors.New("no restorable same-boot transaction")
	}
	path := filepath.Join(s.dir, "previous.ko")
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err = io.Copy(h, f); err != nil {
		return "", err
	}
	if fmt.Sprintf("%x", h.Sum(nil)) != s.current.Backup {
		return "", errors.New("rollback image hash mismatch")
	}
	return path, nil
}
