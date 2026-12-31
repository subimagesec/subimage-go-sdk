package subimage

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"
)

// Deprecation says that Subimage is going to remove an operation. A newer version of the
// SDK uses the replacement.
type Deprecation struct {
	// Operation is the method and the path, such as GET /api/issues/{issue_id}.
	Operation string
	// Sunset is when the operation stops working. It's zero if Subimage gave no date.
	Sunset time.Time
	// Replacement is the path to use instead. It can be empty.
	Replacement string
}

func (d Deprecation) String() string {
	text := d.Operation + " is deprecated"
	if !d.Sunset.IsZero() {
		text += " and stops working after " + d.Sunset.UTC().Format(time.DateOnly)
	}
	text += "."
	if d.Replacement != "" {
		text += fmt.Sprintf(" Its replacement is %s.", d.Replacement)
	}
	return text + " Upgrade the Subimage SDK to a version that uses the replacement."
}

var successor = regexp.MustCompile(`<([^>]*)>\s*;[^,]*rel="?successor-version"?`)

// readDeprecation returns the notice that a deprecated operation sends with every answer.
func readDeprecation(operation string, header http.Header) (Deprecation, bool) {
	if header.Get("Deprecation") == "" {
		return Deprecation{}, false
	}
	notice := Deprecation{Operation: operation}
	// A notice without a date that can be read still counts.
	notice.Sunset, _ = http.ParseTime(header.Get("Sunset"))
	if link := successor.FindStringSubmatch(strings.Join(header.Values("Link"), ", ")); link != nil {
		// The query repeats what the caller asked for, which doesn't belong in a log.
		if target, err := url.Parse(link[1]); err == nil {
			notice.Replacement = target.EscapedPath()
		}
	}
	return notice, true
}

// logDeprecations returns a handler that logs each operation once.
func logDeprecations() func(context.Context, Deprecation) {
	var logged sync.Map
	return func(ctx context.Context, notice Deprecation) {
		if _, again := logged.LoadOrStore(notice.Operation, true); !again {
			slog.WarnContext(ctx, notice.String())
		}
	}
}
