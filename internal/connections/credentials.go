// Copyright 2026 The nbsandbox Authors
// SPDX-License-Identifier: Apache-2.0

package connections

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/azbyluthfan/nbsandbox/internal/store"
)

// Credential is a credential a run, session or function call supplies for
// one of its names whose connection takes one per run (docs/plan-v0.6.md,
// V4): never stored as data, returned or logged; kept sealed until the run
// or session ends.
type Credential struct {
	Value     string
	ExpiresAt time.Time // zero: not given
}

// UnmarshalJSON reads {"value": "...", "expires_at": "<RFC 3339>"}.
func (c *Credential) UnmarshalJSON(b []byte) error {
	var v struct {
		Value     string     `json:"value"`
		ExpiresAt *time.Time `json:"expires_at"`
	}
	dec := json.NewDecoder(strings.NewReader(string(b)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&v); err != nil {
		return fmt.Errorf("a credential is {\"value\": \"…\", \"expires_at\": \"<RFC 3339 time>\"}: %w", err)
	}
	c.Value = v.Value
	if v.ExpiresAt != nil {
		c.ExpiresAt = *v.ExpiresAt
	}
	return nil
}

// sealer seals credentials with AES-GCM under a key derived from the
// gateway key, which every nbsandboxd process has; the subject and name are
// the additional data, so a sealed value is only good for its run and name.
type sealer struct{ aead cipher.AEAD }

func newSealer(gatewayKey []byte) (*sealer, error) {
	if len(gatewayKey) == 0 {
		return nil, errors.New("no gateway key to derive the credentials key from")
	}
	m := hmac.New(sha256.New, gatewayKey)
	m.Write([]byte("nbsandbox run credentials v1"))
	block, err := aes.NewCipher(m.Sum(nil))
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	return &sealer{aead: aead}, nil
}

func (s *sealer) seal(subject, name, value string) []byte {
	nonce := make([]byte, s.aead.NonceSize())
	_, _ = rand.Read(nonce)
	return s.aead.Seal(nonce, nonce, []byte(value), []byte(subject+"\x00"+name))
}

func (s *sealer) open(subject, name string, sealed []byte) (string, error) {
	n := s.aead.NonceSize()
	if len(sealed) < n {
		return "", errors.New("sealed credential too short")
	}
	v, err := s.aead.Open(nil, sealed[:n], sealed[n:], []byte(subject+"\x00"+name))
	if err != nil {
		return "", fmt.Errorf("credential for %q can't be opened (another gateway key?)", name)
	}
	return string(v), nil
}

func (s *Service) credentialSealer() (*sealer, error) {
	s.sealOnce.Do(func() { s.seal, s.sealErr = newSealer(s.d.Fetcher.GatewayKey) })
	return s.seal, s.sealErr
}

// SealCredentials checks the credentials given for a run's, session's or
// call's names (name -> connection ID, as resolved for owner) and seals them
// for subject: every name whose connection takes a credential per run needs
// one, and a credential for any other name is refused.
func (s *Service) SealCredentials(ctx context.Context, subject, owner string, names map[string]string,
	given map[string]Credential, now time.Time) ([]store.RunCredential, error) {
	perRun, err := s.PerRunNames(ctx, owner, names)
	if err != nil {
		return nil, err
	}
	var missing []string
	for _, n := range perRun {
		if _, ok := given[n]; !ok {
			missing = append(missing, n)
		}
	}
	if len(missing) > 0 {
		return nil, invalid("connection_credentials: %s %s a credential per run: give one for each", strings.Join(missing, ", "), plural(len(missing), "takes", "take"))
	}
	keys := make([]string, 0, len(given))
	for n := range given {
		keys = append(keys, n)
	}
	sort.Strings(keys)
	var out []store.RunCredential
	for _, n := range keys {
		c := given[n]
		if !contains(perRun, n) {
			if _, ok := names[n]; !ok {
				return nil, invalid("connection_credentials: %q isn't a name this run reads", n)
			}
			return nil, invalid("connection_credentials: %q's connection keeps its own credential (only connections with credential per_run take one per run)", n)
		}
		if c.Value == "" || len(c.Value) > MaxSecret {
			return nil, invalid("connection_credentials: %q's value must be 1 byte to %d KiB", n, MaxSecret>>10)
		}
		if !c.ExpiresAt.IsZero() && !c.ExpiresAt.After(now) {
			return nil, invalid("connection_credentials: %q expired at %s", n, c.ExpiresAt.UTC().Format(time.RFC3339))
		}
		if len(out) == 0 {
			if _, err := s.credentialSealer(); err != nil {
				return nil, err
			}
		}
		out = append(out, store.RunCredential{Name: n, Sealed: s.seal.seal(subject, n, c.Value), ExpiresAt: c.ExpiresAt})
	}
	return out, nil
}

// PerRunNames are the names (of name -> connection ID, owner's) whose
// connection takes a credential per run, sorted.
func (s *Service) PerRunNames(ctx context.Context, owner string, names map[string]string) ([]string, error) {
	var out []string
	for name, id := range names {
		c, err := s.d.DB.ConnectionByID(ctx, id)
		if err != nil || c.Owner != owner {
			return nil, fmt.Errorf("%w: %q's connection no longer exists", ErrUnavailable, name)
		}
		var settings map[string]any
		if err := json.Unmarshal([]byte(c.Settings), &settings); err != nil {
			return nil, err
		}
		if PerRun(c.Type, settings) {
			out = append(out, name)
		}
	}
	sort.Strings(out)
	return out, nil
}

// openCredentials returns subject's credentials, opened, by name.
func (s *Service) openCredentials(ctx context.Context, subject string) (map[string]string, error) {
	creds, err := s.d.DB.Credentials(ctx, subject)
	if err != nil || len(creds) == 0 {
		return nil, err
	}
	sl, err := s.credentialSealer()
	if err != nil {
		return nil, err
	}
	out := make(map[string]string, len(creds))
	for n, c := range creds {
		v, err := sl.open(subject, n, c.Sealed)
		if err != nil {
			return nil, err
		}
		out[n] = v
	}
	return out, nil
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}
