package provider

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"golang.org/x/crypto/argon2"
)

const secretPrivateKey = "value_fingerprint"

type secretFingerprint struct {
	Salt string `json:"salt"`
	Hash string `json:"hash"`
}

// Terraform cannot compare a write-only value itself. A slow salted hash
// lets the plan notice a new value without storing it. updateTime shows
// changes made elsewhere.
type secretPrivateState struct {
	Fingerprint      secretFingerprint `json:"fingerprint"`
	UpdateTime       string            `json:"updateTime,omitempty"`
	ChangedElsewhere bool              `json:"changedElsewhere,omitempty"`
}

type secretPrivateStore interface {
	GetKey(context.Context, string) ([]byte, diag.Diagnostics)
	SetKey(context.Context, string, []byte) diag.Diagnostics
}

func newSecretFingerprint(value string) (secretFingerprint, error) {
	salt := make([]byte, 16)
	if _, err := rand.Read(salt); err != nil {
		return secretFingerprint{}, err
	}
	hash := argon2.IDKey([]byte(value), salt, 2, 19*1024, 1, 32)
	return secretFingerprint{
		Salt: base64.RawStdEncoding.EncodeToString(salt),
		Hash: base64.RawStdEncoding.EncodeToString(hash),
	}, nil
}

func (f secretFingerprint) matches(value string) bool {
	salt, saltErr := base64.RawStdEncoding.DecodeString(f.Salt)
	expected, hashErr := base64.RawStdEncoding.DecodeString(f.Hash)
	if saltErr != nil || hashErr != nil || len(salt) != 16 || len(expected) != 32 {
		return false
	}
	actual := argon2.IDKey([]byte(value), salt, 2, 19*1024, 1, 32)
	return subtle.ConstantTimeCompare(actual, expected) == 1
}

func getSecretPrivate(ctx context.Context, store secretPrivateStore) secretPrivateState {
	var private secretPrivateState
	if store == nil {
		return private
	}
	data, diags := store.GetKey(ctx, secretPrivateKey)
	if diags.HasError() || len(data) == 0 {
		return private
	}
	if err := json.Unmarshal(data, &private); err != nil {
		return secretPrivateState{}
	}
	return private
}

func setSecretPrivate(ctx context.Context, store secretPrivateStore, private secretPrivateState) diag.Diagnostics {
	data, err := json.Marshal(private)
	if err != nil {
		return diag.Diagnostics{diag.NewErrorDiagnostic("Cannot save secret metadata", "Terraform could not encode the private value fingerprint.")}
	}
	return store.SetKey(ctx, secretPrivateKey, data)
}

func secretValueNeedsSending(value types.String, private secretPrivateState) bool {
	if value.IsUnknown() || private.Fingerprint.Salt == "" || private.Fingerprint.Hash == "" || private.ChangedElsewhere {
		return true
	}
	return !value.IsNull() && !private.Fingerprint.matches(value.ValueString())
}
