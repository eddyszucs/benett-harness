package sandbox

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
)

// The signed rules envelope of the Linux launcher.
//
// The parent benett process holds an ephemeral Ed25519 keypair for the
// session. It signs the rules document of every command it wraps and
// hands the envelope to the launcher over an inherited pipe; the
// launcher receives only the public key (in its environment) and
// verifies the signature before it applies anything. A payload inside
// the sandbox holds neither the private key nor a channel the launcher
// trusts: re-invoking the launcher with forged rules fails verification
// under the session public key, and the kernel no_new_privs gate in the
// launcher refuses the re-invocation outright (see sandbox_linux.go).
// The public key is not a secret and may travel in the environment; the
// rules themselves never do.

const (
	// EnvRulesPubKey carries the hex of the session public key to the
	// Linux launcher. It is removed from the environment before the
	// payload runs.
	EnvRulesPubKey = "BENNETT_SANDBOX_PUBKEY"

	// EnvRulesFD carries the number of the inherited pipe descriptor
	// the signed rules arrive on. It is removed before the payload
	// runs, and the descriptor is closed by the launcher.
	EnvRulesFD = "BENNETT_SANDBOX_RULES_FD"
)

// signedRulesEnvelope is the signed rules document the pipe carries: the
// rules JSON itself and the hex Ed25519 signature of those exact bytes
// under the session key.
type signedRulesEnvelope struct {
	Rules     json.RawMessage `json:"rules"`
	Signature string          `json:"signature"`
}

// newSandboxKeyPair returns a fresh ephemeral session keypair.
func newSandboxKeyPair() (ed25519.PublicKey, ed25519.PrivateKey, error) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, nil, fmt.Errorf("generate the sandbox signing key: %w", err)
	}
	return pub, priv, nil
}

// signSandboxRules wraps a rules document in its signed envelope.
func signSandboxRules(priv ed25519.PrivateKey, rulesJSON []byte) ([]byte, error) {
	envelope := signedRulesEnvelope{
		Rules:     json.RawMessage(rulesJSON),
		Signature: hex.EncodeToString(ed25519.Sign(priv, rulesJSON)),
	}
	data, err := json.Marshal(envelope)
	if err != nil {
		return nil, fmt.Errorf("encode the signed sandbox rules: %w", err)
	}
	return data, nil
}

// verifySandboxRules checks an envelope against the session public key
// and returns the verified rules document. Anything unsigned, tampered
// or signed by another key is refused.
func verifySandboxRules(pub ed25519.PublicKey, envelope []byte) ([]byte, error) {
	if len(pub) != ed25519.PublicKeySize {
		return nil, fmt.Errorf("the sandbox launcher has no usable public key")
	}
	var signed signedRulesEnvelope
	if err := json.Unmarshal(envelope, &signed); err != nil {
		return nil, fmt.Errorf("parse the signed sandbox rules: %w", err)
	}
	if len(signed.Rules) == 0 {
		return nil, fmt.Errorf("the signed sandbox rules carry no rules")
	}
	signature, err := hex.DecodeString(signed.Signature)
	if err != nil {
		return nil, fmt.Errorf("parse the sandbox rules signature: %w", err)
	}
	if !ed25519.Verify(pub, signed.Rules, signature) {
		return nil, fmt.Errorf("the sandbox rules are not signed by this session: refusing to run")
	}
	return []byte(signed.Rules), nil
}
