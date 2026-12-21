//go:build integration && darwin && cgo

// Copyright 2026 ALTESSA SOLUTIONS INC.
// Use of this source code is governed by the MIT license that can be found in
// the LICENSE file.

// The real login Keychain, run by hand only: these tests skip unless
// SNCTL_KEYCHAIN_TESTS=1, and no CI job sets it, since a runner's
// Keychain may be locked or absent. Run them on a Mac with
// SNCTL_KEYCHAIN_TESTS=1 go test -tags integration ./internal/adapter/keychain/system.
// Every item goes under a service of its own and is deleted when the test
// ends.

package system_test

import (
	"crypto/rand"
	"fmt"
	"os"
	"testing"

	"github.com/altessa-s/snctl/internal/adapter/keychain"
	"github.com/altessa-s/snctl/internal/adapter/keychain/system"
	"github.com/altessa-s/snctl/internal/port"

	gokeychain "github.com/keybase/go-keychain"
)

// service skips the test unless SNCTL_KEYCHAIN_TESTS is 1 and otherwise returns a random service
// name that cannot collide with a real one.
func service(t *testing.T) string {
	t.Helper()

	if os.Getenv("SNCTL_KEYCHAIN_TESTS") != "1" {
		t.Skip("set SNCTL_KEYCHAIN_TESTS=1 to use the login Keychain")
	}

	return fmt.Sprintf("io.altessa.snctl.test.%s", rand.Text())
}

// TestIntegration_KeychainItems pins that on the login Keychain Get misses before Put, a second Put
// updates the item, Get returns the new value, and Delete works twice.
func TestIntegration_KeychainItems(t *testing.T) {
	svc := service(t)

	var k system.Keychain

	t.Cleanup(func() { _ = k.Delete(svc, "work/accessToken") })

	if _, ok, err := k.Get(svc, "work/accessToken"); ok || err != nil {
		t.Fatalf("%v %v", ok, err)
	}

	if err := k.Put(svc, "work/accessToken", "snctl test", "first"); err != nil {
		t.Fatal(err)
	}

	if err := k.Put(svc, "work/accessToken", "snctl test", "second"); err != nil {
		t.Fatal("an update failed:", err)
	}

	if v, ok, err := k.Get(svc, "work/accessToken"); v != "second" || !ok || err != nil {
		t.Fatalf("%q %v %v", v, ok, err)
	}

	if err := k.Delete(svc, "work/accessToken"); err != nil {
		t.Fatal(err)
	}

	if err := k.Delete(svc, "work/accessToken"); err != nil {
		t.Fatal("deleting a missing item failed:", err)
	}
}

// TestIntegration_KeychainStore pins that a Store over the login Keychain saves an access token and reads
// the same value back.
func TestIntegration_KeychainStore(t *testing.T) {
	svc := service(t)
	s := keychain.New(svc, "work")

	t.Cleanup(func() {
		for _, n := range []port.SecretName{port.SecretAccessToken, port.SecretAccount} {
			_ = s.Forget(t.Context(), n)
		}
	})

	if err := s.Save(t.Context(), port.SecretAccessToken, "token"); err != nil {
		t.Fatal(err)
	}

	if v, ok, err := s.Secret(t.Context(), port.SecretAccessToken); v != "token" || !ok || err != nil {
		t.Fatalf("%q %v %v", v, ok, err)
	}
}

// TestIntegration_KeychainReplacesForeignAttributes pins that an item someone left with weaker attributes, readable
// whenever the Mac is unlocked, is replaced whole by Put, not updated in place: one item, the new value, created with
// snctl's own attributes.
func TestIntegration_KeychainReplacesForeignAttributes(t *testing.T) {
	svc := service(t)

	var k system.Keychain

	t.Cleanup(func() { _ = k.Delete(svc, "work/accessToken") })

	foreign := gokeychain.NewGenericPassword(svc, "work/accessToken", "someone else", []byte("old"), "")
	foreign.SetAccessible(gokeychain.AccessibleWhenUnlocked)

	if err := gokeychain.AddItem(foreign); err != nil {
		t.Fatal(err)
	}

	if err := k.Put(svc, "work/accessToken", "snctl work accessToken", "new"); err != nil {
		t.Fatal(err)
	}

	q := gokeychain.NewItem()
	q.SetSecClass(gokeychain.SecClassGenericPassword)
	q.SetService(svc)
	q.SetAccount("work/accessToken")
	q.SetMatchLimit(gokeychain.MatchLimitAll)
	q.SetReturnAttributes(true)

	got, err := gokeychain.QueryItem(q)
	if err != nil || len(got) != 1 || got[0].Label != "snctl work accessToken" {
		t.Fatalf("%d items, %v", len(got), err)
	}

	if value, found, err := k.Get(svc, "work/accessToken"); err != nil || !found || value != "new" {
		t.Fatalf("value %v %v", found, err)
	}
}
