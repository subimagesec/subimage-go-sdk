package subimage

import (
	"context"
	"io"
	"net/http"
	"time"
)

// patient is [http.DefaultTransport], except that a request fails when nothing arrives for
// too long: longestSilence before the response, and longestPause inside it. The Timeout of
// an [http.Client] limits the whole response instead, and an export that keeps arriving
// can take many minutes.
type patient struct{}

func (patient) RoundTrip(request *http.Request) (*http.Response, error) {
	ctx, cancel := context.WithCancelCause(request.Context())
	timer := time.AfterFunc(longestSilence, func() { cancel(silence(longestSilence)) })
	response, err := http.DefaultTransport.RoundTrip(request.WithContext(ctx))
	timer.Stop()
	if err != nil {
		err = causeOf(ctx, err)
		cancel(nil)
		return nil, err
	}
	pause := time.AfterFunc(longestPause, func() { cancel(silence(longestPause)) })
	response.Body = &patientBody{response.Body, ctx, cancel, pause}
	return response, nil
}

type patientBody struct {
	io.ReadCloser
	ctx    context.Context
	cancel context.CancelCauseFunc
	pause  *time.Timer
}

func (b *patientBody) Read(p []byte) (int, error) {
	b.pause.Reset(longestPause)
	n, err := b.ReadCloser.Read(p)
	b.pause.Stop()
	if err != nil && err != io.EOF {
		err = causeOf(b.ctx, err)
	}
	return n, err
}

func (b *patientBody) Close() error {
	b.pause.Stop()
	err := b.ReadCloser.Close()
	b.cancel(nil)
	return err
}

// causeOf returns why a request ended: the silence, if that's what stopped it.
func causeOf(ctx context.Context, err error) error {
	if cause, ok := context.Cause(ctx).(silence); ok {
		return cause
	}
	return err
}

// silence is a [net.Error] and matches [context.DeadlineExceeded], as a timeout of
// net/http does.
type silence time.Duration

func (s silence) Error() string { return "nothing arrived for " + time.Duration(s).String() }
func (silence) Timeout() bool   { return true }
func (silence) Temporary() bool { return true }

func (silence) Is(target error) bool { return target == context.DeadlineExceeded }
