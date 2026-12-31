package subimage_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/subimagesec/subimage-go-sdk"
)

func code(err error) string {
	if refusal, ok := errors.AsType[*subimage.Error](err); ok {
		return refusal.Code
	}
	return ""
}

const invalid = `{"success":false,"error":"validation_error","message":"Request validation failed","details":{
	"errors":[{"type":"missing","loc":["body","clusters",0,"name"],"msg":"Field required","input":"` + testSecret + `"},{"input":"` + testSecret + `"}],
	"sample_findings":["arn:aws:iam::123456789012:role/private"]}}`

func TestErrorSaysWhatToFix(t *testing.T) {
	inTime(t, func(t *testing.T) {
		err := post(t.Context(), newTenant(t, answer(422, invalid)).client(t))

		want := "Request validation failed (HTTP 422, validation_error)\n- body.clusters.0.name: Field required"
		if err == nil || err.Error() != want {
			t.Errorf("error = %q, want %q", err, want)
		}
	})
}

func TestErrorHasItsParts(t *testing.T) {
	inTime(t, func(t *testing.T) {
		err := post(t.Context(), newTenant(t, answer(422, invalid)).client(t))

		refusal, ok := errors.AsType[*subimage.Error](err)
		if !ok {
			t.Fatalf("error = %v, want an *Error", err)
		}
		if refusal.StatusCode != 422 || refusal.Code != "validation_error" || refusal.Message != "Request validation failed" {
			t.Errorf("error = %d, %q, %q", refusal.StatusCode, refusal.Code, refusal.Message)
		}
		if len(refusal.Fields) != 1 || refusal.Fields[0] != (subimage.FieldError{Path: "body.clusters.0.name", Message: "Field required"}) {
			t.Errorf("fields = %v", refusal.Fields)
		}
		var details struct {
			SampleFindings []string `json:"sample_findings"`
		}
		if err := json.Unmarshal(refusal.Details, &details); err != nil || len(details.SampleFindings) != 1 {
			t.Errorf("details = %s, want the sample findings", refusal.Details)
		}
	})
}

// The API repeats a wrong value, which can be a secret.
func TestErrorDropsTheValueThatWasSent(t *testing.T) {
	inTime(t, func(t *testing.T) {
		err := post(t.Context(), newTenant(t, answer(422, invalid)).client(t))

		if refusal, _ := errors.AsType[*subimage.Error](err); strings.Contains(string(refusal.Details), testSecret) {
			t.Errorf("details = %s, want no secret", refusal.Details)
		}
	})
}

func TestErrorKeepsItsCodeWhenTheDetailsHaveAnotherShape(t *testing.T) {
	for _, details := range []string{`null`, `"text"`, `[1]`, `{"errors":"text"}`, `{"errors":[1,{"loc":1}]}`} {
		inTime(t, func(t *testing.T) {
			tenant := newTenant(t, answer(409, `{"details":`+details+`,"success":false,"error":"outpost_in_use","message":"In use."}`))

			err := post(t.Context(), tenant.client(t))

			if want := "In use. (HTTP 409, outpost_in_use)"; err == nil || err.Error() != want {
				t.Errorf("details %s: error = %q, want %q", details, err, want)
			}
		})
	}
}

func TestErrorForARetiredOperationAsksForAnUpgrade(t *testing.T) {
	inTime(t, func(t *testing.T) {
		tenant := newTenant(t, answer(410, `{"success":false,"error":"endpoint_retired","message":"GET /api/old was removed. Use GET /api/new instead.","details":{"replacement":"GET /api/new"}}`))

		err := get(t.Context(), tenant.client(t))

		want := "GET /api/old was removed. Use GET /api/new instead. (HTTP 410, endpoint_retired)\nThis version of the Subimage SDK is too old for your tenant. Upgrade it."
		if err == nil || err.Error() != want {
			t.Errorf("error = %q, want %q", err, want)
		}
		if refusal, _ := errors.AsType[*subimage.Error](err); refusal.Replacement != "GET /api/new" {
			t.Errorf("replacement = %q, want GET /api/new", refusal.Replacement)
		}
	})
}

func TestErrorKinds(t *testing.T) {
	kinds := map[string]error{
		"not found": subimage.ErrNotFound, "conflict": subimage.ErrRevisionConflict, "retired": subimage.ErrRetired,
	}
	for name, test := range map[string]struct {
		answer http.HandlerFunc
		want   string
	}{
		"the API has no such item":     {refuse(404, "configuration_not_found"), "not found"},
		"a proxy answers 404":          {webPage(404), ""},
		"the tenant lacks the path":    {http.NotFound, ""},
		"a gateway answers in JSON":    {answer(404, `{"error":"route_not_found"}`), ""},
		"access is refused":            {refuse(403, "forbidden"), ""},
		"somebody changed the setting": {refuse(409, "configuration_changed"), "conflict"},
		"somebody changed the secret":  {refuse(409, "credential_changed"), "conflict"},
		"another conflict":             {refuse(409, "outpost_in_use"), ""},
		"the operation was removed":    {refuse(410, "endpoint_retired"), "retired"},
	} {
		t.Run(name, func(t *testing.T) {
			inTime(t, func(t *testing.T) {
				err := get(t.Context(), newTenant(t, test.answer).client(t))

				if err == nil {
					t.Fatal("no error")
				}
				for kind, target := range kinds {
					if got := errors.Is(err, target); got != (kind == test.want) {
						t.Errorf("%v is %s: %t", err, kind, got)
					}
				}
			})
		})
	}
}

func TestAnswerFromSomethingElseSaysToCheckTheEndpoint(t *testing.T) {
	for name, answer := range map[string]http.HandlerFunc{
		"error":   webPage(403),
		"success": webPage(200),
	} {
		t.Run(name, func(t *testing.T) {
			inTime(t, func(t *testing.T) {
				err := get(t.Context(), newTenant(t, answer).client(t))

				if err == nil || !strings.Contains(err.Error(), "Check that it's your tenant's address") {
					t.Errorf("error = %v, want one about the endpoint", err)
				}
			})
		})
	}
}

func TestRefusedSignIn(t *testing.T) {
	inTime(t, func(t *testing.T) {
		tenant := newTenant(t)
		tenant.signIn = answer(401, `{"error":"invalid_client","error_description":"no match for `+testSecret+`"}`)

		err := post(t.Context(), tenant.client(t))

		signIn, ok := errors.AsType[*subimage.SignInError](err)
		if !ok || signIn.Temporary() || !strings.Contains(err.Error(), "invalid_client") {
			t.Errorf("error = %v, want a sign-in error that names invalid_client and isn't temporary", err)
		}
		if signIns := len(tenant.receivedSignIns()); signIns != 1 {
			t.Errorf("signed in %d times, want once", signIns)
		}
		if subimage.MayHaveApplied(err) {
			t.Error("MayHaveApplied = true for a request that was never sent")
		}
	})
}

func TestSignInErrorNeverRepeatsTheAnswer(t *testing.T) {
	inTime(t, func(t *testing.T) {
		tenant := newTenant(t)
		tenant.signIn = answer(400, `{"error":"a_secret"}`)

		err := get(t.Context(), tenant.client(t, subimage.WithClientCredentials("client", "a_secret")))

		if printed := fmt.Sprintf("%v %+v %#v", err, err, err); err == nil || strings.Contains(printed, "a_secret") {
			t.Errorf("error = %s, want one without the secret", printed)
		}
	})
}

// The create was never sent, so it's safe to try again without a key.
func TestSignInIsRepeatedAfterAnOutage(t *testing.T) {
	inTime(t, func(t *testing.T) {
		tenant := newTenant(t, answer(201, `{}`))
		working := tenant.signIn
		tenant.signIn = func(w http.ResponseWriter, r *http.Request) {
			if len(tenant.receivedSignIns()) == 1 {
				answer(503, `{}`)(w, r)
				return
			}
			working(w, r)
		}

		if err := post(t.Context(), tenant.client(t)); err != nil {
			t.Errorf("error = %v, want a success on the second try", err)
		}
	})
}

func TestSignInWaitsAsLongAsTheServiceAsks(t *testing.T) {
	inTime(t, func(t *testing.T) {
		tenant := newTenant(t)
		tenant.signIn = answer(429, `{`, "Retry-After", "3600", "Content-Length", "100")
		start := time.Now()

		err := get(t.Context(), tenant.client(t))

		if waited := time.Since(start); err == nil || waited != 0 || len(tenant.receivedSignIns()) != 1 {
			t.Errorf("error = %v after %s and %d tries, want one at once", err, waited, len(tenant.receivedSignIns()))
		}
	})
}

func TestSignInOutageIsTemporary(t *testing.T) {
	inTime(t, func(t *testing.T) {
		tenant := newTenant(t)
		tenant.signIn = answer(503, `{}`)

		err := get(t.Context(), tenant.client(t))

		if signIn, ok := errors.AsType[*subimage.SignInError](err); !ok || !signIn.Temporary() {
			t.Errorf("error = %v, want a temporary sign-in error", err)
		}
	})
}

func TestMissingSignInServiceIsNotAMissingItem(t *testing.T) {
	inTime(t, func(t *testing.T) {
		tenant := newTenant(t)
		tenant.signIn = answer(404, `{"success":false,"error":"not_found"}`)

		if err := get(t.Context(), tenant.client(t)); err == nil || errors.Is(err, subimage.ErrNotFound) {
			t.Errorf("error = %v, want one that isn't a missing item", err)
		}
	})
}
