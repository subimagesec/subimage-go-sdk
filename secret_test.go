package subimage_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"
	"testing"

	"github.com/subimagesec/subimage-go-sdk"
)

type application struct {
	Name   string
	Secret subimage.Secret
	hidden subimage.Secret
}

func TestSecretIsRedacted(t *testing.T) {
	secret := subimage.NewSecret(testSecret)
	value := application{"example", secret, secret}
	written, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	var log bytes.Buffer
	slog.New(slog.NewJSONHandler(&log, nil)).Info("made", "secret", secret, "application", value)
	slog.New(slog.NewTextHandler(&log, nil)).Info("made", "secret", secret, "application", value)

	for name, printed := range map[string]string{
		"verbs":   fmt.Sprintf("%v %+v %#v %s %q %x %d", secret, secret, secret, secret, secret, secret, secret),
		"structs": fmt.Sprintf("%v %+v %#v", value, value, value),
		"pointer": fmt.Sprintf("%v %+v %#v", &value, &secret, &secret),
		"JSON":    string(written),
		"logs":    log.String(),
	} {
		if strings.Contains(printed, testSecret) || strings.Contains(printed, fmt.Sprintf("%x", testSecret)) {
			t.Errorf("%s: %s, want no secret", name, printed)
		}
		if !strings.Contains(printed, "[redacted]") {
			t.Errorf("%s: %s, want [redacted]", name, printed)
		}
	}
}

func TestSecretFromJSONIsRevealed(t *testing.T) {
	var value application
	if err := json.Unmarshal([]byte(`{"Secret":"value"}`), &value); err != nil {
		t.Fatal(err)
	}
	if got := value.Secret.Reveal(); got != "value" {
		t.Errorf("secret = %q, want value", got)
	}
}

func TestMissingSecret(t *testing.T) {
	var secret subimage.Secret
	if !secret.IsZero() || secret.Reveal() != "" || secret.String() != "" {
		t.Errorf("secret = %q, want an empty one that doesn't print as redacted", secret.Reveal())
	}
}
