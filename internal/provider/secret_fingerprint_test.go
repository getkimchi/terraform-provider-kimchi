package provider

import (
	"context"
	"encoding/base64"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

func TestSecretFingerprint(t *testing.T) {
	first, err := newSecretFingerprint("correct horse")
	if err != nil {
		t.Fatal(err)
	}
	salt, err := base64.RawStdEncoding.DecodeString(first.Salt)
	if err != nil || len(salt) != 16 {
		t.Fatalf("salt length = %d, error = %v", len(salt), err)
	}
	hash, err := base64.RawStdEncoding.DecodeString(first.Hash)
	if err != nil || len(hash) != 32 {
		t.Fatalf("hash length = %d, error = %v", len(hash), err)
	}
	if !first.matches("correct horse") || first.matches("different") {
		t.Fatal("fingerprint comparison returned the wrong answer")
	}
	second, err := newSecretFingerprint("correct horse")
	if err != nil {
		t.Fatal(err)
	}
	if first.Salt == second.Salt || first.Hash == second.Hash {
		t.Fatal("a new fingerprint reused its salt")
	}
	broken := first
	broken.Salt = "not base64"
	if broken.matches("correct horse") {
		t.Fatal("broken fingerprint matched")
	}
}

func TestSecretValueNeedsSending(t *testing.T) {
	fingerprint, err := newSecretFingerprint("one")
	if err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		name    string
		value   types.String
		private secretPrivateState
		want    bool
	}{
		{name: "same", value: types.StringValue("one"), private: secretPrivateState{Fingerprint: fingerprint}},
		{name: "changed", value: types.StringValue("two"), private: secretPrivateState{Fingerprint: fingerprint}, want: true},
		{name: "unknown", value: types.StringUnknown(), private: secretPrivateState{Fingerprint: fingerprint}, want: true},
		{name: "missing", value: types.StringValue("one"), want: true},
		{name: "external", value: types.StringValue("one"), private: secretPrivateState{Fingerprint: fingerprint, ChangedElsewhere: true}, want: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			if got := secretValueNeedsSending(test.value, test.private); got != test.want {
				t.Fatalf("secretValueNeedsSending() = %t, want %t", got, test.want)
			}
		})
	}
}

func TestSecretTextRepeatsValue(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		name  string
		text  string
		value string
		want  bool
	}{
		{name: "short", text: "request failed with tiny in the body", value: "tiny", want: true},
		{name: "long", text: "request failed with recognizable-value in the body", value: "recognizable-value", want: true},
		{name: "cut after eight characters", text: "request failed with recogniz and then stopped", value: "recognizable-value", want: true},
		{name: "cut before eight characters", text: "request failed with recogni and then stopped", value: "recognizable-value"},
		{name: "json quote", text: `request failed with say \"secret\" now`, value: `say "secret" now`, want: true},
		{name: "json prefix", text: `request failed with 1234567\" and then stopped`, value: `1234567"rest`, want: true},
		{name: "unrelated", text: "host is invalid", value: "recognizable-value"},
		{name: "empty value", text: "request failed", want: false},
	} {
		t.Run(test.name, func(t *testing.T) {
			if got := secretTextRepeatsValue(test.text, test.value); got != test.want {
				t.Fatalf("secretTextRepeatsValue() = %t, want %t", got, test.want)
			}
		})
	}
}

type unreadableSecretPrivateStore struct{}

func (unreadableSecretPrivateStore) GetKey(context.Context, string) ([]byte, diag.Diagnostics) {
	return []byte("{"), nil
}

func (unreadableSecretPrivateStore) SetKey(context.Context, string, []byte) diag.Diagnostics {
	return nil
}

func TestSecretPrivateReadFailureSendsValueAgain(t *testing.T) {
	private := getSecretPrivate(context.Background(), unreadableSecretPrivateStore{})
	if !secretValueNeedsSending(types.StringValue("configured"), private) {
		t.Fatal("unreadable private metadata did not cause the value to be sent")
	}
}
