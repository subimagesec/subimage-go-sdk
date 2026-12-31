package subimage_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/subimagesec/subimage-go-sdk"
)

func TestResponseKeepsAnUnknownValue(t *testing.T) {
	inTime(t, func(t *testing.T) {
		tenant := newTenant(t, answer(200, `{"issue":{"id":"1","state":"merged","new_field":{"a":1}},"new_field":1}`))

		details, err := tenant.client(t).Issues.Get(t.Context(), "1")

		if err != nil {
			t.Fatal(err)
		}
		if got := details.Issue.State; got != "merged" {
			t.Errorf("state = %q, want the one from the API", got)
		}
	})
}

func outpostWith(target string) string {
	return fmt.Sprintf(`{"outpost_id":"1","hostname":"example","target":%s,"created_at":"2026-12-31T00:00:00Z","updated_at":"2026-12-31T00:00:00Z"}`, target)
}

func TestTargetOfAnOutpost(t *testing.T) {
	for name, test := range map[string]struct {
		target string
		want   subimage.OutpostTarget
	}{
		"known":        {`{"kind":"eks_cluster","arn":"arn:example"}`, &subimage.EKSClusterTarget{ARN: "arn:example"}},
		"another one":  {`{"kind":"server","url":null}`, &subimage.ServerTarget{}},
		"null":         {`null`, nil},
		"unknown":      {`{"kind":"nomad","id":7}`, &subimage.UnknownOutpostTarget{Kind: "nomad", Raw: json.RawMessage(`{"kind":"nomad","id":7}`)}},
		"without kind": {`{"id":7}`, &subimage.UnknownOutpostTarget{Raw: json.RawMessage(`{"id":7}`)}},
		"not a struct": {`"nomad"`, &subimage.UnknownOutpostTarget{Raw: json.RawMessage(`"nomad"`)}},
	} {
		t.Run(name, func(t *testing.T) {
			inTime(t, func(t *testing.T) {
				tenant := newTenant(t, answer(200, outpostWith(test.target)))

				outpost, err := tenant.client(t).Outposts.Get(t.Context(), "1")

				if err != nil {
					t.Fatal(err)
				}
				if !reflect.DeepEqual(outpost.Target, test.want) {
					t.Errorf("target = %#v, want %#v", outpost.Target, test.want)
				}
				if outpost.ID != "1" || outpost.Hostname != "example" {
					t.Errorf("outpost = %v, want the other fields too", outpost)
				}
			})
		})
	}
}

// A caller can read an outpost and save it again with a target that the SDK doesn't know.
func TestTargetIsSentWithItsKind(t *testing.T) {
	for want, target := range map[string]subimage.OutpostTarget{
		`{"hostname":"example","target":{"arn":"arn:example","kind":"eks_cluster"}}`: &subimage.EKSClusterTarget{ARN: "arn:example"},
		`{"hostname":"example","target":{"kind":"nomad","id":7}}`:                    &subimage.UnknownOutpostTarget{Kind: "nomad", Raw: json.RawMessage(`{"kind":"nomad","id":7}`)},
		`{"hostname":"example"}`: nil,
	} {
		inTime(t, func(t *testing.T) {
			tenant := newTenant(t, answer(200, outpostWith("null")))

			if _, err := tenant.client(t).Outposts.Create(t.Context(), &subimage.OutpostCreateParams{Hostname: "example", Target: target}); err != nil {
				t.Fatal(err)
			}

			if got := sorted(t, tenant.received()[0].body); got != sorted(t, want) {
				t.Errorf("sent %s, want %s", got, want)
			}
		})
	}
}

// sorted writes JSON with its keys in order.
func sorted(t *testing.T, raw string) string {
	t.Helper()
	var value any
	if err := json.Unmarshal([]byte(raw), &value); err != nil {
		t.Fatalf("%s: %v", raw, err)
	}
	written, _ := json.Marshal(value)
	return string(written)
}

func TestHistoryOfAnIssue(t *testing.T) {
	inTime(t, func(t *testing.T) {
		tenant := newTenant(t, answer(200, `{"issue":{"id":"1","lifecycle_events":[
			{"type":"closed","created_at":"2026-12-31T00:00:00Z"},
			{"type":"teleported"}
		]}}`))

		details, err := tenant.client(t).Issues.Get(t.Context(), "1")

		if err != nil {
			t.Fatal(err)
		}
		events := details.Issue.LifecycleEvents
		if len(events) != 2 {
			t.Fatalf("got %d events, want 2", len(events))
		}
		if closed, ok := events[0].(*subimage.IssueClosedEvent); !ok || !closed.CreatedAt.Equal(time.Date(2026, 12, 31, 0, 0, 0, 0, time.UTC)) {
			t.Errorf("the first event is %#v, want the close with its time", events[0])
		}
		if unknown, ok := events[1].(*subimage.UnknownIssueEvent); !ok || unknown.Kind != "teleported" {
			t.Errorf("the second event is %#v, want an unknown one", events[1])
		}
	})
}

// Only its fields say which kind of owner it is, and Subimage can add fields.
func TestOwnerOfAnAPIKey(t *testing.T) {
	inTime(t, func(t *testing.T) {
		tenant := newTenant(t, answer(200, `{"total_count":6,"items":[
			{"id":"1","owner":{"id":"a","account_id":"a"}},
			{"id":"2","owner":{"id":"b","user_id":"b"}},
			{"id":"3","owner":{"id":"c","robot_id":"c"}},
			{"id":"4","owner":null},
			{"id":"5","owner":{"id":"d","user_id":"d","account_id":"d"}},
			{"id":"6","owner":{"id":"e","user_id":5}}
		]}`))

		keys, err := subimage.Collect(tenant.client(t).Inventory.ListAPIKeys(t.Context(), nil))

		if err != nil || len(keys) != 6 {
			t.Fatalf("got %d keys with the error %v, want 6", len(keys), err)
		}
		if owner, ok := keys[0].Owner.(*subimage.InventoryAccount); !ok || owner.AccountID != "a" {
			t.Errorf("the first owner is %#v, want an account", keys[0].Owner)
		}
		if owner, ok := keys[1].Owner.(*subimage.InventoryUser); !ok || owner.UserID != "b" {
			t.Errorf("the second owner is %#v, want a user", keys[1].Owner)
		}
		for _, i := range []int{2, 4, 5} {
			if _, ok := keys[i].Owner.(*subimage.UnknownInventoryAPIKeyOwner); !ok {
				t.Errorf("the owner of key %s is %#v, want an unknown one", keys[i].ID, keys[i].Owner)
			}
		}
		if keys[3].Owner != nil {
			t.Errorf("the fourth owner is %#v, want none", keys[3].Owner)
		}
	})
}

func TestIDThatWouldReachAnotherOperationIsRefused(t *testing.T) {
	for _, id := range []string{"", ".", ".."} {
		inTime(t, func(t *testing.T) {
			tenant := newTenant(t, answer(200, `{}`))

			err := tenant.client(t).Configurations.Delete(t.Context(), id, nil)

			if err == nil || !strings.Contains(err.Error(), "configuration_id") || len(tenant.received()) > 0 {
				t.Errorf("the ID %q gave %v after %d requests, want an error that names it before the first one", id, err, len(tenant.received()))
			}
		})
	}
}

func TestDeprecationDoesNotNameTheItem(t *testing.T) {
	inTime(t, func(t *testing.T) {
		tenant := newTenant(t, deprecated(answer, 200, `{"configuration_id":"cfg-1"}`))
		var operations []string
		client := tenant.client(t, subimage.WithDeprecationHandler(func(_ context.Context, d subimage.Deprecation) {
			operations = append(operations, d.Operation)
		}))

		if _, err := client.Configurations.Get(t.Context(), "cfg-1"); err != nil {
			t.Fatal(err)
		}

		if len(operations) != 1 || operations[0] != "GET /api/configurations/{configuration_id}" {
			t.Errorf("operations = %q, want the path without the ID", operations)
		}
	})
}

func TestUpdateSendsOnlyWhatIsSet(t *testing.T) {
	for name, test := range map[string]struct {
		params *subimage.ConfigurationUpdateParams
		want   string
	}{
		"nothing": {nil, `{}`},
		"zero values": {
			&subimage.ConfigurationUpdateParams{Enabled: new(false), ExpectedRevision: new(0), Bindings: []subimage.BindingParams{}, State: map[string]any{}},
			`{"bindings":[],"enabled":false,"expected_revision":0,"state":{}}`,
		},
		"null": {
			&subimage.ConfigurationUpdateParams{OutpostID: subimage.Null[string](), TargetOutpostIDs: subimage.Null[map[string]string](), State: map[string]any{"regions": nil}},
			`{"outpost_id":null,"state":{"regions":null},"target_outpost_ids":null}`,
		},
		"value": {
			&subimage.ConfigurationUpdateParams{OutpostID: subimage.Value("outpost-1"), Bindings: []subimage.BindingParams{{Slot: "scan_role"}}},
			`{"bindings":[{"slot":"scan_role"}],"outpost_id":"outpost-1"}`,
		},
	} {
		t.Run(name, func(t *testing.T) {
			inTime(t, func(t *testing.T) {
				tenant := newTenant(t, answer(200, `{"configuration_id":"cfg-1"}`))

				if _, err := tenant.client(t).Configurations.Update(t.Context(), "cfg-1", test.params); err != nil {
					t.Fatal(err)
				}

				if got := sorted(t, tenant.received()[0].body); got != test.want {
					t.Errorf("sent %s, want %s", got, test.want)
				}
			})
		})
	}
}

// A required list that nobody filled in is an empty list for the API, not null.
func TestRequiredListIsNeverNull(t *testing.T) {
	inTime(t, func(t *testing.T) {
		tenant := newTenant(t, answer(200, `{"total":0,"results":[]}`))

		if _, err := tenant.client(t).Findings.SetAcceptances(t.Context(), "rule-1", nil); err != nil {
			t.Fatal(err)
		}

		if got, want := tenant.received()[0].body, `{"accepted":false,"finding_ids":[]}`; got != want {
			t.Errorf("sent %s, want %s", got, want)
		}
	})
}

func TestCredentialIsSentWithItsSecret(t *testing.T) {
	for want, secret := range map[string]subimage.CredentialSecret{
		`"` + testSecret + `"`: subimage.NewSecret(testSecret),
		`{"password":"` + testSecret + `","username":"reader"}`: subimage.SecretFields{
			"username": subimage.NewSecret("reader"), "password": subimage.NewSecret(testSecret),
		},
	} {
		inTime(t, func(t *testing.T) {
			tenant := newTenant(t, answer(201, `{"credential_id":"cred-1"}`))
			params := &subimage.CredentialCreateParams{TypeID: "example", Secret: secret}

			if _, err := tenant.client(t).Credentials.Create(t.Context(), params); err != nil {
				t.Fatal(err)
			}

			if got, want := sorted(t, tenant.received()[0].body), `{"secret":`+want+`,"type_id":"example"}`; got != want {
				t.Errorf("sent %s, want %s", got, want)
			}
			if printed := fmt.Sprintf("%v %+v", *params, params.Secret); strings.Contains(printed, testSecret) {
				t.Errorf("the parameters print as %s", printed)
			}
		})
	}
}

// The API refuses an empty secret. Leaving it out would keep the old one, as if the caller
// had not wanted to change it.
func TestEmptySecretIsSentAndAMissingOneIsNot(t *testing.T) {
	var missing *subimage.Secret
	for name, test := range map[string]struct {
		secret subimage.CredentialSecret
		want   string
	}{
		"empty":           {subimage.NewSecret(""), `{"secret":""}`},
		"missing":         {nil, `{}`},
		"missing pointer": {missing, `{}`},
		"zero value":      {subimage.Secret{}, `{"secret":""}`},
		"empty pointer":   {new(subimage.NewSecret("")), `{"secret":""}`},
		"pointer":         {new(subimage.NewSecret(testSecret)), `{"secret":"` + testSecret + `"}`},
	} {
		t.Run(name, func(t *testing.T) {
			inTime(t, func(t *testing.T) {
				tenant := newTenant(t, answer(200, `{"credential_id":"cred-1"}`))

				if _, err := tenant.client(t).Credentials.Update(t.Context(), "cred-1", &subimage.CredentialUpdateParams{Secret: test.secret}); err != nil {
					t.Fatal(err)
				}

				if got := tenant.received()[0].body; got != test.want {
					t.Errorf("sent %s, want %s", got, test.want)
				}
			})
		})
	}
}

// The API never does this on purpose.
func TestErrorDropsASecretThatTheAPIRepeats(t *testing.T) {
	inTime(t, func(t *testing.T) {
		tenant := newTenant(t, answer(422, `{"success":false,"error":"validation_error","message":"`+testSecret+` or 42 is wrong","details":{
			"errors":[{"loc":["body","secret"],"msg":"Not a key: `+testSecret+`"}],"replacement":"/api/`+testSecret+`","tried":[{"`+testSecret+`":"`+testSecret+`"}],"size":9007199254740993}}`))
		params := &subimage.CredentialCreateParams{Secret: subimage.SecretFields{"key": subimage.NewSecret(testSecret), "part": subimage.NewSecret(testSecret[:5]), "short": subimage.NewSecret("42"), "empty": subimage.NewSecret("")}}

		_, err := tenant.client(t).Credentials.Create(t.Context(), params)

		if want := "[redacted] or [redacted] is wrong (HTTP 422, validation_error)\n- body.secret: Not a key: [redacted]"; err == nil || err.Error() != want {
			t.Errorf("error = %v, want %s", err, want)
		}
		refusal, _ := errors.AsType[*subimage.Error](err)
		if refusal.Replacement != "/api/[redacted]" {
			t.Errorf("replacement = %s, want no secret", refusal.Replacement)
		}
		if strings.Contains(string(refusal.Details), testSecret) || !strings.Contains(string(refusal.Details), `"size":9007199254740993,"tried":[{"[redacted]":"[redacted]"}]`) {
			t.Errorf("details = %s, want no secret", refusal.Details)
		}
	})
}

func TestErrorAboutAnAnswerDropsASecretThatTheAPIRepeats(t *testing.T) {
	inTime(t, func(t *testing.T) {
		tenant := newTenant(t, answer(201, `{"credential_id":"cred-1","created_at":"`+testSecret+`"}`))

		_, err := tenant.client(t).Credentials.Create(t.Context(), &subimage.CredentialCreateParams{Secret: subimage.NewSecret(testSecret)})

		if err == nil || strings.Contains(err.Error(), testSecret) || !strings.Contains(err.Error(), "can't read the response") {
			t.Errorf("error = %v, want one about the response, without the secret", err)
		}
	})
}

// An end in the past is a mistake that the API must see. Without an end, the issue would
// stay snoozed.
func TestZeroTimeIsSent(t *testing.T) {
	inTime(t, func(t *testing.T) {
		tenant := newTenant(t, answer(200, `{"id":"issue-1"}`))

		if _, err := tenant.client(t).Issues.Snooze(t.Context(), "issue-1", &subimage.IssueSnoozeParams{Until: new(time.Time)}); err != nil {
			t.Fatal(err)
		}

		if got, want := tenant.received()[0].body, `{"until":"0001-01-01T00:00:00Z"}`; got != want {
			t.Errorf("sent %s, want %s", got, want)
		}
	})
}

// Filters belong in the path of Do. As a body, they must not become one field without a name.
func TestDoSendsFieldsWithoutAJSONName(t *testing.T) {
	inTime(t, func(t *testing.T) {
		tenant := newTenant(t, answer(200, `{}`))

		if err := tenant.client(t).Do(t.Context(), "POST", "/api/things", &subimage.AuditEventListParams{Limit: 5, Cursor: "a"}, nil); err != nil {
			t.Fatal(err)
		}

		if got := tenant.received()[0].body; !strings.Contains(got, `"Limit":5`) || !strings.Contains(got, `"Cursor":"a"`) {
			t.Errorf("sent %s, want both fields by their names", got)
		}
	})
}

func TestNilOptionIsIgnored(t *testing.T) {
	inTime(t, func(t *testing.T) {
		if _, err := newTenant(t, answer(200, `{"issue":{"id":"issue-1"}}`)).client(t).Issues.Get(t.Context(), "issue-1", nil); err != nil {
			t.Error(err)
		}
	})
}

// Without this, a delete that a proxy answered would look done.
func TestAnswerWithoutAMessageIsAnError(t *testing.T) {
	inTime(t, func(t *testing.T) {
		tenant := newTenant(t, answer(200, `{"status":"queued"}`), answer(200, `{"message":"Deleted"}`))
		client := tenant.client(t)

		if err := client.Credentials.Delete(t.Context(), "cred-1"); err == nil || !subimage.MayHaveApplied(err) {
			t.Errorf("err = %v, want an error that says that the delete may have worked", err)
		}
		if err := client.Credentials.Delete(t.Context(), "cred-1"); err != nil {
			t.Error(err)
		}
	})
}

// Something else can answer in JSON too. Its answer must not look like an empty item.
func TestAnswerWithoutTheItemIsAnError(t *testing.T) {
	for _, body := range []string{`{}`, `{"status":"queued"}`, `{"name":"Example"}`, `{"scope_id":null}`, `null`} {
		t.Run(body, func(t *testing.T) {
			inTime(t, func(t *testing.T) {
				tenant := newTenant(t, answer(202, body), answer(202, body))
				client := tenant.client(t)

				scope, err := client.Scopes.Get(t.Context(), "scope-1")
				refusal, ok := errors.AsType[*subimage.Error](err)
				if !ok || refusal.StatusCode != 202 || refusal.Code != "" || !strings.Contains(err.Error(), "Check that it's your tenant's address. If it is, your tenant needs a newer version of Subimage") {
					t.Errorf("the scope is %v with the error %v, want an *Error with the status that says to check the endpoint", scope, err)
				}
				if subimage.MayHaveApplied(err) {
					t.Error("MayHaveApplied = true for a read")
				}
				if _, err := client.Scopes.Create(t.Context(), nil); err == nil || !subimage.MayHaveApplied(err) {
					t.Errorf("the create gave %v, want an error that says that it may have worked", err)
				}
			})
		})
	}
}

func TestAnswerWithoutAnythingFromTheSpecificationIsAnError(t *testing.T) {
	inTime(t, func(t *testing.T) {
		tenant := newTenant(t, answer(200, `{"status":"queued"}`))

		if counts, err := tenant.client(t).Issues.Count(t.Context()); err == nil {
			t.Errorf("the counts are %v, want an error", counts)
		}
	})
}

func TestAnswerThatCanBeEmpty(t *testing.T) {
	inTime(t, func(t *testing.T) {
		client := newTenant(t, answer(200, `{ }`), answer(200, `{"status":"queued"}`)).client(t)

		if _, err := client.Settings.GetAI(t.Context()); err != nil {
			t.Error(err)
		}
		if _, err := client.Settings.GetAI(t.Context()); err == nil {
			t.Error("there is no error for an answer from something else")
		}
	})
}

func TestLargeNumberKeepsEachDigit(t *testing.T) {
	inTime(t, func(t *testing.T) {
		tenant := newTenant(t, answer(200, `{"rows":[[9007199254740993]],"nodes":[{"node_id":9007199254740993,"properties":{"size":9007199254740993}}]}`))

		result, err := tenant.client(t).Graph.Query(t.Context(), nil)

		if err != nil {
			t.Fatal(err)
		}
		const want = "9007199254740993"
		if row, property := fmt.Sprint(result.Rows[0][0]), fmt.Sprint(result.Nodes[0].Properties["size"]); row != want || property != want {
			t.Errorf("the row has %s and the property is %s, want %s", row, property, want)
		}
		if id := result.Nodes[0].NodeID; id != 9007199254740993 {
			t.Errorf("the ID is %d, want %s", id, want)
		}
	})
}

// Without an offset, the API returns the newest lines, and with 0 the oldest ones.
func TestLogsFromTheirStart(t *testing.T) {
	inTime(t, func(t *testing.T) {
		tenant := newTenant(t, answer(200, `{"lines":[]}`))

		if _, err := tenant.client(t).OutpostDevices.GetLogs(t.Context(), "device-1", &subimage.OutpostDeviceGetLogsParams{Offset: new(0)}); err != nil {
			t.Fatal(err)
		}

		if got := queries(tenant)[0]; got != "offset=0" {
			t.Errorf("query = %s, want offset=0", got)
		}
	})
}

func TestSecretThatSubimageShowsOnce(t *testing.T) {
	inTime(t, func(t *testing.T) {
		tenant := newTenant(t, answer(201, `{"app_id":"app-1","client_secret":"`+testSecret+`"}`))

		application, err := tenant.client(t).M2MApplications.Create(t.Context(), &subimage.M2MApplicationCreateParams{Name: "example"})

		if err != nil {
			t.Fatal(err)
		}
		if got := application.ClientSecret.Reveal(); got != testSecret {
			t.Errorf("the secret is %q, want the one from the API", got)
		}
	})
}

func TestCreateWithoutItsSecretIsAnError(t *testing.T) {
	inTime(t, func(t *testing.T) {
		tenant := newTenant(t,
			disconnect, answer(201, `{"app_id":"app-1","client_secret":null}`),
			disconnect, answer(201, `{"username":"reader","password":null}`))
		client := tenant.client(t)

		application, err := client.M2MApplications.Create(t.Context(), nil)
		if !errors.Is(err, subimage.ErrSecretLost) || !subimage.MayHaveApplied(err) {
			t.Errorf("err = %v, want one that says that the secret was lost, and that the item exists", err)
		}
		if application == nil || application.ID != "app-1" {
			t.Errorf("the application is %v, want the one that was made", application)
		}

		user, err := client.Neo4jUsers.Create(t.Context(), nil)
		if !errors.Is(err, subimage.ErrSecretLost) || user == nil || user.Username != "reader" {
			t.Errorf("the user is %v with the error %v, want both", user, err)
		}
	})
}

// A POST is repeated only if it changes nothing or has a key.
func TestWhichPostsAreRepeated(t *testing.T) {
	for name, test := range map[string]struct {
		call func(testing *testing.T, client *subimage.Client) error
		want int
	}{
		"query": {func(t *testing.T, client *subimage.Client) error {
			_, err := client.Graph.Query(t.Context(), &subimage.GraphQueryParams{Query: "RETURN 1"})
			return err
		}, 2},
		"create": {func(t *testing.T, client *subimage.Client) error {
			_, err := client.Scopes.Create(t.Context(), &subimage.ScopeCreateParams{Name: "example"})
			return err
		}, 2},
		"start": {func(t *testing.T, client *subimage.Client) error {
			_, err := client.ConfigurationTypes.StartRuns(t.Context(), "aws.accounts")
			return err
		}, 1},
	} {
		t.Run(name, func(t *testing.T) {
			inTime(t, func(t *testing.T) {
				tenant := newTenant(t, refuse(503, "unavailable"), answer(200, `{"scope_id":"scope-1","query":"RETURN 1"}`))

				err := test.call(t, tenant.client(t))

				if got := len(tenant.received()); got != test.want {
					t.Errorf("sent %d requests, want %d", got, test.want)
				}
				if (err == nil) != (test.want == 2) {
					t.Errorf("err = %v", err)
				}
			})
		})
	}
}

func TestLogIsText(t *testing.T) {
	inTime(t, func(t *testing.T) {
		tenant := newTenant(t, answer(200, "line 1\nline 2\n", "Content-Type", "text/plain; charset=utf-8"))

		log, err := tenant.client(t).ConfigurationRuns.GetLog(t.Context(), "cfg-1", "run-1", &subimage.ConfigurationRunGetLogParams{Full: new(false)})

		if err != nil || log != "line 1\nline 2\n" {
			t.Errorf("log = %q with the error %v, want both lines", log, err)
		}
		if got := tenant.received()[0]; got.query != "full=false" || got.header.Get("Accept") != "text/plain" {
			t.Errorf("sent %q and accepted %q", got.query, got.header.Get("Accept"))
		}
	})
}

func TestLogThatIsNotThere(t *testing.T) {
	const missing = "Log not found."
	for name, test := range map[string]struct {
		answer   http.HandlerFunc
		message  string
		notFound bool
	}{
		"the API says so":             {answer(404, missing+"\n", "Content-Type", "text/plain; charset=utf-8"), missing, true},
		"the API can't read it":       {answer(500, "The log is unavailable.", "Content-Type", "text/plain"), "The log is unavailable.", false},
		"the run isn't there":         {refuse(404, "configuration_not_found"), "No.", true},
		"a proxy answers 404":         {webPage(404), "Check that it's your tenant's address", false},
		"a proxy answers with a text": {answer(403, "Denied.", "Content-Type", "text/plain"), "Check that it's your tenant's address", false},
		"nothing says why":            {answer(404, "", "Content-Type", "text/plain"), "Check that it's your tenant's address", false},
	} {
		t.Run(name, func(t *testing.T) {
			inTime(t, func(t *testing.T) {
				client := newTenant(t, test.answer).client(t)

				_, ofRun := client.ConfigurationRuns.GetLog(t.Context(), "cfg-1", "run-1", nil)
				_, ofJob := client.DerivedJobs.GetLog(t.Context(), "job-1", "wave-1", nil)

				for _, err := range []error{ofRun, ofJob} {
					if refusal, ok := errors.AsType[*subimage.Error](err); !ok || !strings.Contains(refusal.Message, test.message) {
						t.Errorf("error = %v, want %q", err, test.message)
					}
					if got := errors.Is(err, subimage.ErrNotFound); got != test.notFound {
						t.Errorf("%v is ErrNotFound: %t, want %t", err, got, test.notFound)
					}
				}
			})
		})
	}
}

func TestFilters(t *testing.T) {
	inTime(t, func(t *testing.T) {
		tenant := newTenant(t, answer(200, `{"items":[],"total_count":0}`))
		client := tenant.client(t)
		start := time.Date(2026, 12, 31, 10, 0, 0, 5000, time.FixedZone("", 3600))

		if _, err := client.AuditEvents.ListPage(t.Context(), &subimage.AuditEventListParams{StartTime: start}); err != nil {
			t.Fatal(err)
		}
		if _, err := client.DestinationRoutes.ListPage(t.Context(), &subimage.DestinationRouteListParams{EventKind: []subimage.DestinationEventKind{"a", "b"}}); err != nil {
			t.Fatal(err)
		}

		if got, want := queries(tenant)[0], "start_time=2026-12-31T10%3A00%3A00.000005%2B01%3A00"; got != want {
			t.Errorf("query = %s, want %s", got, want)
		}
		if got, want := queries(tenant)[1], "event_kind=a&event_kind=b"; got != want {
			t.Errorf("query = %s, want %s", got, want)
		}
	})
}

// The search text and the image are what the operation is about, so they aren't in the
// optional parameters.
func TestRequiredQueryIsAnArgument(t *testing.T) {
	inTime(t, func(t *testing.T) {
		tenant := newTenant(t, answer(200, `{"results":[],"accepted_by":"a@example.com"}`))
		client := tenant.client(t)

		if _, err := client.Search.Find(t.Context(), "a&b", &subimage.SearchFindParams{Limit: 5}); err != nil {
			t.Fatal(err)
		}
		if _, err := client.Vulnerabilities.Accept(t.Context(), "CVE-2026-1", "example/image:1", &subimage.RiskAcceptanceParams{}); err != nil {
			t.Fatal(err)
		}

		if got, want := queries(tenant)[0], "limit=5&q=a%26b"; got != want {
			t.Errorf("query = %s, want %s", got, want)
		}
		if got, want := queries(tenant)[1], "service_image=example%2Fimage%3A1"; got != want {
			t.Errorf("query = %s, want %s", got, want)
		}
	})
}
