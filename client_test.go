package subimage_test

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/subimagesec/subimage-go-sdk"
)

func TestClientSignsInWithItsCredentials(t *testing.T) {
	inTime(t, func(t *testing.T) {
		tenant := newTenant(t, answer(200, `{}`))

		if err := get(t.Context(), tenant.client(t)); err != nil {
			t.Fatal(err)
		}

		if got, want := tenant.receivedSignIns()[0].body, "client_id=client&client_secret="+testSecret+"&grant_type=client_credentials"; got != want {
			t.Errorf("sign-in form = %q, want %q", got, want)
		}
		if got := tenant.received()[0].header.Get("Authorization"); got != "Bearer token-1" {
			t.Errorf("Authorization = %q, want the token from the sign-in", got)
		}
	})
}

func TestCallsShareOneTokenUntilItExpires(t *testing.T) {
	inTime(t, func(t *testing.T) {
		tenant := newTenant(t, answer(200, `{}`))
		client := tenant.client(t)
		signInsAfter := func(wait time.Duration) int {
			time.Sleep(wait)
			if err := get(t.Context(), client); err != nil {
				t.Fatal(err)
			}
			return len(tenant.receivedSignIns())
		}

		if got := signInsAfter(0); got != 1 {
			t.Errorf("signed in %d times for the first call, want once", got)
		}
		if got := signInsAfter(59 * time.Minute); got != 1 {
			t.Errorf("signed in %d times before the token expires, want once", got)
		}
		// The token is valid for 5 more seconds, which can be too short for a request.
		if got := signInsAfter(55 * time.Second); got != 2 {
			t.Errorf("signed in %d times when the token is about to expire, want twice", got)
		}
	})
}

func TestTokenExpiresByTheTimeOfItsRequest(t *testing.T) {
	inTime(t, func(t *testing.T) {
		tenant := newTenant(t, answer(200, `{}`))
		quick := tenant.signIn
		tenant.signIn = func(w http.ResponseWriter, r *http.Request) {
			time.Sleep(time.Minute)
			quick(w, r)
		}
		client := tenant.client(t)

		_ = get(t.Context(), client)
		time.Sleep(59 * time.Minute)
		_ = get(t.Context(), client)

		if got := len(tenant.receivedSignIns()); got != 2 {
			t.Errorf("signed in %d times, want twice", got)
		}
	})
}

func TestUserAgentNamesTheProgramAndTheSDK(t *testing.T) {
	for name, test := range map[string]struct {
		options []subimage.ClientOption
		want    string
	}{
		"SDK alone":        {nil, "subimage-go/unknown"},
		"program that has": {[]subimage.ClientOption{subimage.WithUserAgent("example/1.2")}, "example/1.2 subimage-go/unknown"},
	} {
		t.Run(name, func(t *testing.T) {
			inTime(t, func(t *testing.T) {
				tenant := newTenant(t, answer(200, `{}`))

				if err := get(t.Context(), tenant.client(t, test.options...)); err != nil {
					t.Fatal(err)
				}

				if got := tenant.received()[0].header.Get("User-Agent"); got != test.want {
					t.Errorf("User-Agent = %q, want %q", got, test.want)
				}
			})
		})
	}
}

func TestTokenDoesNotFollowARedirect(t *testing.T) {
	inTime(t, func(t *testing.T) {
		tenant := newTenant(t, answer(307, "", "Location", "http://localhost/api/elsewhere"), answer(200, `{}`))
		following := &http.Client{
			Transport:     tenant.transport,
			CheckRedirect: func(*http.Request, []*http.Request) error { return nil },
		}

		err := get(t.Context(), tenant.client(t, subimage.WithHTTPClient(following)))

		if calls := tenant.received(); err == nil || len(calls) != 1 {
			t.Errorf("error = %v after %d requests, want one after 1", err, len(calls))
		}
	})
}

func TestEndpointHasOneSpelling(t *testing.T) {
	for endpoint, want := range map[string]string{
		"https://example.subimage.io":      "https://example.subimage.io",
		"https://Example.Subimage.io:443/": "https://example.subimage.io",
		"http://localhost:8000":            "http://localhost:8000",
		"http://127.0.0.1:80":              "http://127.0.0.1",
	} {
		client, err := subimage.NewClient(subimage.WithEndpoint(endpoint), subimage.WithClientCredentials("id", "secret"))
		if err != nil {
			t.Errorf("%q was refused: %v", endpoint, err)
			continue
		}
		if got := client.Endpoint(); got != want {
			t.Errorf("%q became %q, want %q", endpoint, got, want)
		}
	}
}

func TestNewClientRefusesBadSettings(t *testing.T) {
	credentials := subimage.WithClientCredentials("id", "secret")
	endpoint := func(address string) []subimage.ClientOption {
		return []subimage.ClientOption{subimage.WithEndpoint(address), credentials}
	}
	good := endpoint("https://example.subimage.io")
	for name, options := range map[string][]subimage.ClientOption{
		"no endpoint":                  {credentials},
		"no credentials":               {subimage.WithEndpoint("https://example.subimage.io")},
		"no secret":                    append(good[:1:1], subimage.WithClientCredentials("id", "")),
		"endpoint without TLS":         endpoint("http://example.subimage.io"),
		"endpoint without a scheme":    endpoint("example.subimage.io"),
		"endpoint with a path":         endpoint("https://example.subimage.io/api"),
		"endpoint with a query":        endpoint("https://example.com?"),
		"endpoint with a password":     endpoint("https://user:password@example.com"),
		"endpoint with an empty query": endpoint("https://example.subimage.io?a=b"),
		"endpoint like localhost":      endpoint("http://localhost.example.com:8000/"),
		"token URL without TLS":        append(good[:2:2], subimage.WithTokenURL("http://example.com")),
		"negative retries":             append(good[:2:2], subimage.WithMaxRetries(-1)),
	} {
		_, err := subimage.NewClient(options...)
		if err == nil {
			t.Errorf("%s was accepted", name)
		} else if strings.Contains(err.Error(), "password@") {
			t.Errorf("%s: the error repeats the password: %v", name, err)
		}
	}
}

func setEnvironment(t *testing.T) {
	t.Setenv("SUBIMAGE_ENDPOINT", "https://from-environment.subimage.io")
	t.Setenv("SUBIMAGE_CLIENT_ID", "id")
	t.Setenv("SUBIMAGE_CLIENT_SECRET", "secret")
	t.Setenv("SUBIMAGE_TOKEN_URL", "")
}

func TestNewClientFromEnvReadsTheEnvironment(t *testing.T) {
	setEnvironment(t)

	client, err := subimage.NewClientFromEnv()

	if err != nil {
		t.Fatal(err)
	}
	if got, want := client.Endpoint(), "https://from-environment.subimage.io"; got != want {
		t.Errorf("endpoint = %q, want %q", got, want)
	}
}

func TestNewClientFromEnvReadsTheTokenURL(t *testing.T) {
	setEnvironment(t)
	t.Setenv("SUBIMAGE_TOKEN_URL", "http://not-encrypted.example.com")

	if _, err := subimage.NewClientFromEnv(); err == nil || !strings.Contains(err.Error(), "token URL") {
		t.Errorf("error = %v, want one about the token URL", err)
	}
}

func TestOptionsWinOverTheEnvironment(t *testing.T) {
	setEnvironment(t)

	client, err := subimage.NewClientFromEnv(subimage.WithEndpoint("https://example.subimage.io"))

	if err != nil {
		t.Fatal(err)
	}
	if got, want := client.Endpoint(), "https://example.subimage.io"; got != want {
		t.Errorf("endpoint = %q, want %q", got, want)
	}
}

func TestNewClientIgnoresTheEnvironment(t *testing.T) {
	setEnvironment(t)

	if _, err := subimage.NewClient(); err == nil {
		t.Error("the settings came from the environment")
	}
}

func TestDoReadsJSON(t *testing.T) {
	inTime(t, func(t *testing.T) {
		tenant := newTenant(t, answer(200, `{"name":"example","added_later":true}`))
		var result struct{ Name string }

		err := tenant.client(t).Do(t.Context(), "get", "/api/things?limit=1", nil, &result)

		if err != nil || result.Name != "example" {
			t.Errorf("result = %+v, %v, want the name", result, err)
		}
		if call := tenant.received()[0]; call.method != "GET" || call.path != "/api/things" || call.query != "limit=1" {
			t.Errorf("sent %s %s with %q", call.method, call.path, call.query)
		}
	})
}

func TestDoReadsText(t *testing.T) {
	inTime(t, func(t *testing.T) {
		tenant := newTenant(t, answer(200, "line 1\nline 2", "Content-Type", "text/plain; charset=utf-8"))
		var log string

		err := tenant.client(t).Do(t.Context(), "GET", "/api/log", nil, &log)

		if err != nil || log != "line 1\nline 2" {
			t.Errorf("log = %q, %v, want both lines", log, err)
		}
	})
}

func TestDoKeepsTheAddressOfTheTenant(t *testing.T) {
	inTime(t, func(t *testing.T) {
		tenant := newTenant(t, answer(200, `{}`))

		err := tenant.client(t).Do(t.Context(), "GET", ".example.com/api", nil, nil)

		if err == nil || len(tenant.receivedSignIns()) != 0 {
			t.Errorf("error = %v after %d sign-ins, want one before the first", err, len(tenant.receivedSignIns()))
		}
	})
}

// put sends a body, and returns what the tenant received.
func put(t *testing.T, body any) (string, error) {
	t.Helper()
	tenant := newTenant(t, answer(200, `{}`))
	if err := tenant.client(t).Do(t.Context(), "PUT", "/api/things/1", body, nil); err != nil {
		if len(tenant.received()) != 0 {
			t.Error("the request was sent in spite of the error")
		}
		return "", err
	}
	return tenant.received()[0].body, nil
}

// upper has a MarshalJSON method that only a pointer to it has.
type upper struct{ text string }

func (u *upper) MarshalJSON() ([]byte, error) { return json.Marshal(strings.ToUpper(u.text)) }

// joined is a list that writes itself as one string.
type joined []string

func (j joined) MarshalJSON() ([]byte, error) { return json.Marshal(strings.Join(j, ",")) }

func TestRequestBody(t *testing.T) {
	type base struct {
		Name string `json:"name"`
	}
	type thing struct {
		base
		Name  string          `json:"name"`
		At    time.Time       `json:"at"`
		Raw   json.RawMessage `json:"raw"`
		Count *int            `json:"count,string"`
		Upper upper           `json:"upper"`
	}
	secret := subimage.NewSecret(testSecret)
	for name, test := range map[string]struct {
		body any
		want string
	}{
		"secret":                  {secret, `"` + testSecret + `"`},
		"secret in a map":         {map[string]any{"a": secret, "b": &secret}, `{"a":"` + testSecret + `","b":"` + testSecret + `"}`},
		"secret behind a number":  {map[int]subimage.Secret{7: secret}, `{"7":"` + testSecret + `"}`},
		"secret in a list":        {[]any{[]subimage.Secret{secret}}, `[["` + testSecret + `"]]`},
		"secret in a nullable":    {map[string]any{"a": subimage.Value(secret)}, `{"a":"` + testSecret + `"}`},
		"no secret":               {map[string]any{"a": (*subimage.Secret)(nil), "b": nil}, `{"a":null,"b":null}`},
		"bytes":                   {map[string]any{"a": []byte("text")}, `{"a":"dGV4dA=="}`},
		"nil list and empty list": {map[string]any{"a": []string(nil), "b": []string{}}, `{"a":null,"b":[]}`},
		"struct": {
			&thing{base: base{"base"}, Name: "example", At: time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC), Raw: json.RawMessage(`{"a":1}`), Upper: upper{"up"}},
			`{"name":"example","at":"2026-01-02T03:04:05Z","raw":{"a":1},"count":null,"upper":"UP"}`,
		},
		"list that writes itself": {map[string]any{"a": joined{"b", "c"}}, `{"a":"b,c"}`},
		"structs in a list":       {[]upper{{"up"}}, `["UP"]`},
	} {
		t.Run(name, func(t *testing.T) {
			inTime(t, func(t *testing.T) {
				if got, err := put(t, test.body); err != nil || got != test.want {
					t.Errorf("body = %s, %v\nwant   %s", got, err, test.want)
				}
			})
		})
	}
}

func TestRequestBodyThatCannotBeSent(t *testing.T) {
	type nested struct{ Entries []map[string]any }
	loop, list := map[string]any{}, make([]any, 1)
	loop["a"], loop["b"], list[0] = loop, loop, list
	secret := subimage.NewSecret(testSecret)
	for name, body := range map[string]any{
		"map in itself":               loop,
		"list in itself":              list,
		"struct with a map in itself": nested{[]map[string]any{loop}},
		"secret in a struct":          &application{Secret: secret},
		"secret deep in a struct":     map[string]any{"a": nested{[]map[string]any{{"b": &secret}}}},
		"function":                    map[string]any{"a": func() {}},
	} {
		t.Run(name, func(t *testing.T) {
			inTime(t, func(t *testing.T) {
				got, err := put(t, body)

				if err == nil || strings.Contains(err.Error(), testSecret) {
					t.Errorf("body = %s, %v, want an error without the secret", got, err)
				}
			})
		})
	}
}

func TestResultThatCannotBeFilled(t *testing.T) {
	for name, result := range map[string]any{
		"nil raw message": (*json.RawMessage)(nil),
		"nil string":      (*string)(nil),
		"not a pointer":   map[string]any{},
	} {
		t.Run(name, func(t *testing.T) {
			inTime(t, func(t *testing.T) {
				tenant := newTenant(t, answer(200, `{}`))

				err := tenant.client(t).Do(t.Context(), "POST", "/api/things", nil, result)

				if err == nil || len(tenant.received()) != 0 {
					t.Errorf("error = %v after %d requests, want one before the first", err, len(tenant.received()))
				}
			})
		})
	}
}

func TestTextResultIsTheWholeResponse(t *testing.T) {
	for mediaType, want := range map[string]string{"application/json": `{"id": 1}`, "text/csv": "id\n1\n"} {
		t.Run(mediaType, func(t *testing.T) {
			inTime(t, func(t *testing.T) {
				var text string

				err := newTenant(t, answer(200, want, "Content-Type", mediaType)).client(t).Do(t.Context(), "GET", "/api/things/1", nil, &text)

				if err != nil || text != want {
					t.Errorf("text = %q, %v, want %q", text, err, want)
				}
			})
		})
	}
}

func TestTokenURLStaysAsItIs(t *testing.T) {
	inTime(t, func(t *testing.T) {
		tenant := newTenant(t, answer(200, `{}`))

		_ = get(t.Context(), tenant.client(t, subimage.WithTokenURL("http://localhost/token/")))

		if first := tenant.received()[0].path; first != "/token/" {
			t.Errorf("signed in at %s, want /token/", first)
		}
	})
}

func TestNullableTellsNullFromLeftOut(t *testing.T) {
	type patch struct {
		Name subimage.Nullable[string] `json:"name,omitzero"`
	}
	for name, test := range map[string]struct {
		body patch
		want string
	}{
		"left out": {patch{}, `{}`},
		"null":     {patch{subimage.Null[string]()}, `{"name":null}`},
		"value":    {patch{subimage.Value("")}, `{"name":""}`},
	} {
		t.Run(name, func(t *testing.T) {
			inTime(t, func(t *testing.T) {
				tenant := newTenant(t, answer(200, `{}`))

				if err := tenant.client(t).Do(t.Context(), "PATCH", "/api/things/1", test.body, nil); err != nil {
					t.Fatal(err)
				}

				if got := tenant.received()[0].body; got != test.want {
					t.Errorf("body = %s, want %s", got, test.want)
				}
			})
		})
	}
}

func TestCallOptions(t *testing.T) {
	inTime(t, func(t *testing.T) {
		tenant := newTenant(t, answer(200, `{}`))

		if err := post(t.Context(), tenant.client(t), subimage.WithScope("production"), subimage.WithIdempotencyKey("a-key-for-one-item")); err != nil {
			t.Fatal(err)
		}

		header := tenant.received()[0].header
		if got := header.Get("X-Scope-Id"); got != "production" {
			t.Errorf("X-Scope-Id = %q, want production", got)
		}
		if got := header.Get("Idempotency-Key"); got != "a-key-for-one-item" {
			t.Errorf("Idempotency-Key = %q, want the one that was given", got)
		}
	})
}

func TestCallRefusesABadOption(t *testing.T) {
	for name, option := range map[string]subimage.RequestOption{
		"short key":        subimage.WithIdempotencyKey("short"),
		"long key":         subimage.WithIdempotencyKey(strings.Repeat("k", 256)),
		"key of spaces":    subimage.WithIdempotencyKey(strings.Repeat(" ", 20)),
		"empty scope":      subimage.WithScope(""),
		"scope of spaces":  subimage.WithScope(" \t"),
		"negative retries": subimage.WithMaxRetries(-1),
	} {
		t.Run(name, func(t *testing.T) {
			inTime(t, func(t *testing.T) {
				tenant := newTenant(t, answer(200, `{}`))

				err := post(t.Context(), tenant.client(t), option)

				if err == nil || subimage.MayHaveApplied(err) || len(tenant.received()) != 0 {
					t.Errorf("error = %v after %d requests, want one before the first", err, len(tenant.received()))
				}
			})
		})
	}
}
