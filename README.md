# Subimage SDK for Go

Read your security issues, inventory, and attack paths from [Subimage](https://subimage.io), and manage its settings, from a Go program.

The SDK is in beta, so its methods can change from one minor version to the next. It depends on nothing outside Go's standard library.

## Call the API

You need Go 1.26 or later, and an [M2M application](https://docs.subimage.io/docs/m2m_auth) with the role that your calls need. The documentation of each method names the role.

To list your open issues, follow these steps:

1. Add the SDK to your module:

   ```shell
   go get github.com/subimagesec/subimage-go-sdk
   ```

1. Set the address of your tenant, and the client ID and the client secret of your application:

   ```shell
   export SUBIMAGE_ENDPOINT="https://example.subimage.io"
   export SUBIMAGE_CLIENT_ID="YOUR_CLIENT_ID"
   export SUBIMAGE_CLIENT_SECRET="YOUR_CLIENT_SECRET"
   ```

   Replace `https://example.subimage.io` with the address of your tenant, and `YOUR_CLIENT_ID` and `YOUR_CLIENT_SECRET` with the values of your application.

1. Run this program:

   ```go
   package main

   import (
   	"context"
   	"fmt"
   	"log"

   	"github.com/subimagesec/subimage-go-sdk"
   )

   func main() {
   	client, err := subimage.NewClientFromEnv()
   	if err != nil {
   		log.Fatal(err)
   	}
   	for issue, err := range client.Issues.List(context.Background(), nil) {
   		if err != nil {
   			log.Fatal(err)
   		}
   		fmt.Println(issue.PriorityScore, issue.Title)
   	}
   }
   ```

To pass the three values yourself, use `subimage.NewClient`, which reads no environment variables. A client is safe for concurrent use.

[`example_test.go`](example_test.go) has more programs, such as one that creates a configuration.

## Find a method

Each operation in the [API reference](https://docs.subimage.io/api) that isn't deprecated has a method. The client groups the methods by what they work on, such as `client.Issues`, `client.Vulnerabilities`, and `client.Configurations`. To find the method for an operation, search [`api/names.txt`](api/names.txt) for the operation's ID, or [`services.gen.go`](services.gen.go) for its path.

A method takes a context, the IDs and other values that it always needs, and then a struct with the rest of the parameters, if it has any. The struct can be `nil` if you need none of them. Options come last, such as `subimage.WithScope("SCOPE_ID")`.

In a request, an optional field is a pointer if its zero value means something. Set it with Go's `new`, such as `new(false)`. An update keeps the value of each field that you leave out, unless its documentation says that it replaces them. If a field has the type `Nullable`, `subimage.Null` clears it.

For an operation that your version of the SDK doesn't have yet, use `client.Do`.

### Read a list

A method that starts with `List` reads every page while you loop over it. To read one page, use the method whose name ends in `Page`. The page has the total, which is -1 if Subimage doesn't give one. To get a slice, use `subimage.Collect`:

```go
configurations, err := subimage.Collect(client.Configurations.List(ctx, nil))
```

### Read a secret

A secret in a response prints as `[redacted]`, also in JSON and in structured logs. To read it, call its `Reveal` method.

## Handle errors

The text of an error never holds a secret. To tell errors apart, use `errors.Is` or `errors.AsType`:

| Error | When |
|---|---|
| `*Error` | Subimage refused the request. Read `StatusCode`, `Code`, `Message`, `Fields`, and `Details`. If `Code` is empty, something other than the Subimage API answered, such as a proxy. |
| `ErrNotFound` | The item doesn't exist. |
| `ErrRevisionConflict` | Somebody changed the item after you read the revision that you expected. |
| `ErrRetired` | Subimage removed the operation. Upgrade the SDK. |
| `*SignInError` | The client got no access token, so it couldn't send the request, or couldn't repeat it. |
| `ErrSecretLost` | Subimage created the item, but the response with its secret was lost. The call returns the item too. Make a new secret for it, or delete it. |

The first three `Err` values are also an `*Error`. For another case, compare `Code`, because the text of `Message` can change.

If `subimage.MayHaveApplied(err)` is true, Subimage can have made the change although the call failed. Read the item before you try again.

### Retries

The SDK repeats a request that fails for a moment, up to 3 times, and waits longer each time. It repeats a request that changes something only when that can't make the change twice. For a create operation that supports it, the SDK sends an idempotency key, so a repeated create makes one item. Each call has a new key. If your program repeats the call itself, pass the same key each time with `subimage.WithIdempotencyKey`.

To change the number, set `subimage.WithMaxRetries` for a client or for one call. To end a call sooner, cancel its context.

## Keep up with the API

Subimage keeps a deprecated operation for at least 90 days. During that time, the SDK logs a warning with `log/slog` the first time that a client calls the operation. The warning gives the last day that the operation works, and what replaces it. To handle it yourself, for example to fail your tests, use `subimage.WithDeprecationHandler`.

Subimage can add fields and values to a response at any time. The SDK ignores a field that it doesn't know, and keeps a value that it doesn't know as it is.

## What a new version can change

Until version 1.0, a patch version doesn't break your code, and a minor version can. The release notes list each break and its fix. When a name in the SDK changes, the old one still works for one more minor version, marked as deprecated.

The text of errors and logs can change in any version.

## Contribute

See [CONTRIBUTING.md](CONTRIBUTING.md). To report a vulnerability, see [SECURITY.md](SECURITY.md).

## License

Apache License 2.0. See [LICENSE](LICENSE).
