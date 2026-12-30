package sandbox

import (
	"bytes"
	"crypto/ed25519"
	"testing"
)

// TestVerifySandboxRules checks that the launcher only accepts rules a
// parent benett signed with the session key: a sandboxed payload that
// forges its own ruleset (level full, arbitrary writable roots, network
// on) cannot produce a signature the session public key accepts, not
// even with a keypair of its own.
func TestVerifySandboxRules(t *testing.T) {
	pub, priv, err := newSandboxKeyPair()
	if err != nil {
		t.Fatalf("newSandboxKeyPair: %v", err)
	}
	otherPub, otherPriv, err := newSandboxKeyPair()
	if err != nil {
		t.Fatalf("newSandboxKeyPair (other): %v", err)
	}
	_ = otherPub

	legitRules := []byte(`{"level":"workspace-write","network":false,"writable":["/work"]}`)
	wideRules := []byte(`{"level":"full","network":true,"writable":["/"]}`)

	signedLegit, err := signSandboxRules(priv, legitRules)
	if err != nil {
		t.Fatalf("signSandboxRules(legit): %v", err)
	}
	signedWideByOther, err := signSandboxRules(otherPriv, wideRules)
	if err != nil {
		t.Fatalf("signSandboxRules(foreign): %v", err)
	}

	tests := []struct {
		name     string
		pub      ed25519.PublicKey
		envelope []byte
		wantErr  bool
		want     []byte
	}{
		{
			name:     "rules signed by the session key verify",
			pub:      pub,
			envelope: signedLegit,
			want:     legitRules,
		},
		{
			name:     "wide rules signed by a foreign key are refused",
			pub:      pub,
			envelope: signedWideByOther,
			wantErr:  true,
		},
		{
			name:     "rules signed by the session key do not verify under a foreign public key",
			pub:      otherPub,
			envelope: signedLegit,
			wantErr:  true,
		},
		{
			name:     "tampered rules are refused",
			pub:      pub,
			envelope: bytes.Replace(signedLegit, []byte("workspace-write"), []byte("full          "), 1),
			wantErr:  true,
		},
		{
			name:     "an unsigned rules document is refused",
			pub:      pub,
			envelope: legitRules,
			wantErr:  true,
		},
		{
			name:     "garbage is refused",
			pub:      pub,
			envelope: []byte("not json"),
			wantErr:  true,
		},
		{
			name:     "empty input is refused",
			pub:      pub,
			envelope: nil,
			wantErr:  true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := verifySandboxRules(tc.pub, tc.envelope)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("verifySandboxRules = (%q, nil), want an error", got)
				}
				return
			}
			if err != nil {
				t.Fatalf("verifySandboxRules: %v", err)
			}
			if !bytes.Equal(got, tc.want) {
				t.Errorf("verified rules = %q, want %q", got, tc.want)
			}
		})
	}
}
