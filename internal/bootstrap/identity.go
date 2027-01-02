// Package bootstrap defines the public guest identity exchanged through QGA.
package bootstrap

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"regexp"
)

const (
	File               = "/run/runrs-runr/identity.json"
	Endpoint           = "/v1/guest/identify"
	MaxBytes           = 512
	NativeProtocol     = "runrs-guest/1"
	DiagnosticProtocol = "runrs-guest/2"
	RouteProtocol      = "runrs-key/"
)

func IsNativeProtocol(p string) bool { return p == NativeProtocol || p == DiagnosticProtocol }

var ErrIdentity = errors.New("invalid or mismatched guest identity")
var uuidPattern = regexp.MustCompile(`^[a-f0-9]{8}-[a-f0-9]{4}-[a-f0-9]{4}-[a-f0-9]{4}-[a-f0-9]{12}$`)

type Identity struct {
	UUID string            `json:"uuid"`
	Key  ed25519.PublicKey `json:"publicKey"`
}

func (id Identity) Valid() bool {
	return uuidPattern.MatchString(id.UUID) && id.UUID != "00000000-0000-0000-0000-000000000000" && id.UUID != "ffffffff-ffff-ffff-ffff-ffffffffffff" && len(id.Key) == ed25519.PublicKeySize
}

func (id Identity) Fingerprint() string {
	digest := sha256.Sum256(id.Key)
	return hex.EncodeToString(digest[:])
}

// Accept only the exact representation written by the bootstrap service.
// Reject additional fields, duplicate keys and trailing data.
func Parse(data []byte, uuid string) (Identity, error) {
	var id Identity
	if len(data) > MaxBytes || json.Unmarshal(data, &id) != nil || !id.Valid() || id.UUID != uuid {
		return Identity{}, ErrIdentity
	}
	canonical, _ := json.Marshal(id)
	if !bytes.Equal(data, canonical) {
		return Identity{}, ErrIdentity
	}
	return id, nil
}
