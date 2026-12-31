package subimage

import (
	"fmt"
	"io"
	"log/slog"
)

const redacted = "[redacted]"

// Secret is a value that must not end up in a log. It prints as [redacted], also in JSON
// and in structured logs. Reveal returns the value itself.
type Secret struct {
	// A pointer, because fmt can't call the methods of a secret in an unexported field. It
	// then prints an address, and not the value.
	value *string
}

// CredentialSecret is the secret of a credential, as a [Secret] or as [SecretFields].
type CredentialSecret interface{ isCredentialSecret() }

// SecretFields is a secret with more than one part, such as a user name and a password.
type SecretFields map[string]Secret

func (Secret) isCredentialSecret()       {}
func (SecretFields) isCredentialSecret() {}

// NewSecret returns a secret with the value.
func NewSecret(value string) Secret {
	return Secret{value: &value}
}

// Reveal returns the value, which is empty if there is none.
func (s Secret) Reveal() string {
	if s.value == nil {
		return ""
	}
	return *s.value
}

// IsZero reports whether there is no value.
func (s Secret) IsZero() bool { return s.Reveal() == "" }

// String returns [redacted], or nothing if there is no value.
func (s Secret) String() string {
	if s.IsZero() {
		return ""
	}
	return redacted
}

// Format prints [redacted] for every verb.
func (s Secret) Format(state fmt.State, _ rune) { _, _ = io.WriteString(state, s.String()) }

// LogValue keeps the value out of structured logs.
func (s Secret) LogValue() slog.Value { return slog.StringValue(s.String()) }

// MarshalText keeps the value out of JSON. The requests of a [Client] still carry it.
func (s Secret) MarshalText() ([]byte, error) { return []byte(s.String()), nil }

// UnmarshalText reads the value from JSON.
func (s *Secret) UnmarshalText(text []byte) error {
	*s = NewSecret(string(text))
	return nil
}
