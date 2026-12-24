// Copyright 2026 ALTESSA SOLUTIONS INC.
// Use of this source code is governed by the MIT license that can be found in
// the LICENSE file.

package clitest

import (
	"context"

	"github.com/altessa-s/snctl/cmd/snctl/commands/cliutil"
	"github.com/altessa-s/snctl/internal/port"
)

// Fake is an in-memory stand-in for the profile and secrets services. It returns the configured values and Err, and
// records the names passed to Add, Remove and Migrate instead of touching any config or keychain.
type Fake struct {
	Err            error
	Profiles       []port.ProfileSettings
	Status         port.SecretsStatus
	Migration      port.SecretsMigration
	Added, Removed string
	Migrated       port.SecretsBackend
}

// Services presents the fake through the command line's ports.
func (f *Fake) Services() cliutil.Services {
	return cliutil.Services{Profiles: profileFake{f}, Secrets: secretFake{f}}
}

// profileFake serves the profiles held by Fake.
type profileFake struct{ f *Fake }

// List returns the profiles configured in the fake and its Err.
func (p profileFake) List(context.Context) ([]port.ProfileSettings, error) {
	return p.f.Profiles, p.f.Err
}

// Info returns the first configured profile whatever name is asked, or an empty one with Err when Err is set.
func (p profileFake) Info(context.Context, string) (port.ProfileSettings, error) {
	if len(p.f.Profiles) == 0 {
		return port.ProfileSettings{}, p.f.Err
	}

	return p.f.Profiles[0], p.f.Err
}

// Add stores the profile name in Added and returns Err. It does not create a profile.
func (p profileFake) Add(_ context.Context, n, _, _ string) error { p.f.Added = n; return p.f.Err }

// Remove stores the profile name in Removed and returns Err. It does not delete a profile.
func (p profileFake) Remove(_ context.Context, n string) error { p.f.Removed = n; return p.f.Err }

// secretFake serves the secrets status and migration held by Fake.
type secretFake struct{ f *Fake }

// Status returns the secrets status configured in the fake and its Err.
func (s secretFake) Status(context.Context) (port.SecretsStatus, error) { return s.f.Status, s.f.Err }

// Migrate stores the target backend in Migrated and returns the configured migration and Err.
func (s secretFake) Migrate(_ context.Context, to port.SecretsBackend, _ port.MigrateOptions) (port.SecretsMigration, error) {
	s.f.Migrated = to
	return s.f.Migration, s.f.Err
}
