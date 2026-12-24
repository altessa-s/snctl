// Copyright 2026 ALTESSA SOLUTIONS INC.
// Use of this source code is governed by the MIT license that can be found in
// the LICENSE file.

package secretfile_test

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/altessa-s/snctl/internal/adapter/secretfile"
	"github.com/altessa-s/snctl/internal/port"
)

// token is a synthetic secret value that the tests save, and look for in errors to prove it is not leaked.
const token = "secret-device-token-value"

// newStore returns a Store for token.json in a profile folder that does not yet exist, and that file's path.
func newStore(t *testing.T) (*secretfile.Store, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "profile", "token.json")

	return secretfile.New(path), path
}

// TestSaveReadForget pins that Save and Secret round-trip two secrets with owner-only modes, that Forget of an
// absent name succeeds, and that forgetting the last secret deletes the file and leaves only the lock file.
func TestSaveReadForget(t *testing.T) {
	t.Parallel()
	s, path := newStore(t)

	ctx := t.Context()
	if _, ok, err := s.Secret(ctx, port.SecretAccessToken); ok || err != nil {
		t.Fatalf("empty store: %v %v", ok, err)
	}

	if err := s.Save(ctx, port.SecretAccessToken, token); err != nil {
		t.Fatal(err)
	}

	if err := s.Save(ctx, port.SecretAccount, "user"); err != nil {
		t.Fatal(err)
	}

	if v, ok, err := s.Secret(ctx, port.SecretAccessToken); !ok || err != nil || v != token {
		t.Fatalf("read back %v %v", ok, err)
	}

	if s.Path() != path {
		t.Fatalf("path %s", s.Path())
	}

	if runtime.GOOS != "windows" {
		assertMode(t, path, 0o600)
		assertMode(t, filepath.Dir(path), 0o700)
	}

	if err := s.Forget(ctx, port.SecretClientID); err != nil {
		t.Fatalf("forgetting an absent name: %v", err)
	}

	if err := s.Forget(ctx, port.SecretAccessToken); err != nil {
		t.Fatal(err)
	}

	if _, ok, _ := s.Secret(ctx, port.SecretAccessToken); ok {
		t.Fatal("forgotten value is still there")
	}

	if err := s.Forget(ctx, port.SecretAccount); err != nil {
		t.Fatal(err)
	}

	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("an empty store left its file: %v", err)
	}

	entries, _ := os.ReadDir(filepath.Dir(path))
	if len(entries) != 1 || entries[0].Name() != "token.json.lock" || !entries[0].Type().IsRegular() {
		t.Fatalf("staging files left behind: %v", entries)
	}
}

// assertMode fails the test unless the permission bits of path equal want.
func assertMode(t *testing.T, path string, want os.FileMode) {
	t.Helper()

	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}

	if got := info.Mode().Perm(); got != want {
		t.Fatalf("%s mode %o, want %o", path, got, want)
	}
}

// TestRefusesAFileOthersCanRead pins that Secret, Save and Forget fail with ErrExposed, naming chmod 600, when the
// token file is readable by others.
func TestRefusesAFileOthersCanRead(t *testing.T) {
	t.Parallel()

	if runtime.GOOS == "windows" {
		t.Skip("no permission bits on Windows")
	}

	s, path := newStore(t)
	if err := s.Save(t.Context(), port.SecretAccessToken, token); err != nil {
		t.Fatal(err)
	}

	if err := os.Chmod(path, 0o644); err != nil {
		t.Fatal(err)
	}

	_, _, err := s.Secret(t.Context(), port.SecretAccessToken)
	if !errors.Is(err, secretfile.ErrExposed) || !strings.Contains(err.Error(), "chmod 600") {
		t.Fatalf("got %v", err)
	}

	if err := s.Save(t.Context(), port.SecretAccount, "x"); !errors.Is(err, secretfile.ErrExposed) {
		t.Fatalf("save over an exposed file: %v", err)
	}

	if err := s.Forget(t.Context(), port.SecretAccount); !errors.Is(err, secretfile.ErrExposed) {
		t.Fatalf("forget on an exposed file: %v", err)
	}
}

// TestMalformedFileDoesNotLeakTheValue pins that an error about a malformed token file does not contain its
// secret value.
func TestMalformedFileDoesNotLeakTheValue(t *testing.T) {
	t.Parallel()

	s, path := newStore(t)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(path, []byte(`{"accessToken": "`+token), 0o600); err != nil {
		t.Fatal(err)
	}

	_, _, err := s.Secret(t.Context(), port.SecretAccessToken)
	if err == nil || strings.Contains(err.Error(), token) {
		t.Fatalf("got %v", err)
	}
}

// TestRefusesADirectoryAndUnwritablePlaces pins that Secret fails when the token file is a directory and Save fails
// when its parent is a regular file.
func TestRefusesADirectoryAndUnwritablePlaces(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()

	s := secretfile.New(dir)
	if _, _, err := s.Secret(t.Context(), port.SecretAccessToken); err == nil {
		t.Fatal("read a directory as the token file")
	}

	blocker := filepath.Join(dir, "file")
	if err := os.WriteFile(blocker, nil, 0o600); err != nil {
		t.Fatal(err)
	}

	under := secretfile.New(filepath.Join(blocker, "token.json"))
	if err := under.Save(t.Context(), port.SecretAccessToken, token); err == nil {
		t.Fatal("saved under a file")
	}
}

// TestNewNeedsAPath pins that New panics for an empty path.
func TestNewNeedsAPath(t *testing.T) {
	t.Parallel()

	defer func() {
		if recover() == nil {
			t.Fatal("an empty path did not panic")
		}
	}()

	secretfile.New("")
}

// TestUnreadableDirectory pins that Secret returns an error when the directory of the token file has no permissions.
func TestUnreadableDirectory(t *testing.T) {
	t.Parallel()

	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("needs POSIX permissions and a non-root user")
	}

	dir := filepath.Join(t.TempDir(), "locked")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}

	s := secretfile.New(filepath.Join(dir, "token.json"))
	if err := s.Save(t.Context(), port.SecretAccessToken, token); err != nil {
		t.Fatal(err)
	}

	if err := os.Chmod(dir, 0o000); err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })

	if _, _, err := s.Secret(t.Context(), port.SecretAccessToken); err == nil {
		t.Fatal("read through a directory without permissions")
	}
}

// TestNotAnObjectOfStrings pins that a token file holding an array or a non-string value is an error, and that a
// file holding null reads as empty.
func TestNotAnObjectOfStrings(t *testing.T) {
	t.Parallel()

	for _, body := range []string{`["a"]`, `{"accessToken": 7}`, `null`} {
		s, path := newStore(t)
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}

		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}

		v, ok, err := s.Secret(t.Context(), port.SecretAccessToken)
		if body == "null" {
			if err != nil || ok || v != "" {
				t.Fatalf("null: %q %v %v", v, ok, err)
			}

			continue
		}

		if err == nil {
			t.Fatalf("%s accepted", body)
		}
	}
}

// TestSaveOverANullFile pins that Save into a token file that holds null succeeds and the value reads back.
func TestSaveOverANullFile(t *testing.T) {
	t.Parallel()

	s, path := newStore(t)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(path, []byte("null"), 0o600); err != nil {
		t.Fatal(err)
	}

	if err := s.Save(t.Context(), port.SecretAccessToken, token); err != nil {
		t.Fatal(err)
	}

	if v, ok, err := s.Secret(t.Context(), port.SecretAccessToken); err != nil || !ok || v != token {
		t.Fatalf("%v %v", ok, err)
	}

	if err := s.Forget(t.Context(), port.SecretAccount); err != nil {
		t.Fatal(err)
	}
}

// BenchmarkSecret measures Secret on a store with one saved value and reports allocations.
func BenchmarkSecret(b *testing.B) {
	s := secretfile.New(filepath.Join(b.TempDir(), "token.json"))
	if err := s.Save(b.Context(), port.SecretAccount, token); err != nil {
		b.Fatal(err)
	}

	b.ReportAllocs()

	for b.Loop() {
		if _, _, err := s.Secret(b.Context(), port.SecretAccount); err != nil {
			b.Fatal(err)
		}
	}
}

// TestReadOnlyDirectory pins that Save and Forget fail when the directory is read-only, leave the file as it was,
// and succeed again once the directory is writable.
func TestReadOnlyDirectory(t *testing.T) {
	t.Parallel()

	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("needs POSIX permissions and a non-root user")
	}

	dir := filepath.Join(t.TempDir(), "ro")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}

	s := secretfile.New(filepath.Join(dir, "token.json"))
	if err := s.Save(t.Context(), port.SecretAccessToken, token); err != nil {
		t.Fatal(err)
	}

	if err := s.Save(t.Context(), port.SecretAccount, "user"); err != nil {
		t.Fatal(err)
	}

	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })

	if err := s.Save(t.Context(), port.SecretClientID, "id"); err == nil {
		t.Fatal("saved into a read-only directory")
	}

	if err := s.Forget(t.Context(), port.SecretAccessToken); err == nil {
		t.Fatal("rewrote a file in a read-only directory")
	}

	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}

	if err := s.Forget(t.Context(), port.SecretAccessToken); err != nil {
		t.Fatal(err)
	}

	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}

	if err := s.Forget(t.Context(), port.SecretAccount); err == nil {
		t.Fatal("removed the last value's file from a read-only directory")
	}
}
