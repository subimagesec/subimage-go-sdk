// Package subimage calls the Subimage REST API.
//
// Create a [Client] with the address of your tenant and the credentials of an API
// client:
//
//	client, err := subimage.NewClient(
//		subimage.WithEndpoint("https://example.subimage.io"),
//		subimage.WithClientCredentials(id, secret),
//	)
//
// [NewClientFromEnv] reads the same settings from environment variables.
//
// A Client is safe for concurrent use. Share one, because its calls then share an
// access token.
//
// # Calls
//
// A Client has a service for each part of the API, such as [Client.Issues]. Each method
// takes the IDs of what it works on, and then the other parameters in a struct. The struct
// can be nil if you need none of them:
//
//	issue, err := client.Issues.Get(ctx, "issue-1")
//	scope, err := client.Scopes.Get(ctx, "scope-1")
//
// An optional field of a request has a pointer type if its zero value means something.
// Set it with new, such as new(false).
//
// An update keeps the fields that you leave out, unless its documentation says that it
// replaces them. To clear a [Nullable] field, set it to [Null].
//
// # Lists
//
// A method that starts with List reads every page while you loop over it:
//
//	for issue, err := range client.Issues.List(ctx, nil) {
//		if err != nil {
//			return err
//		}
//		fmt.Println(issue.Title)
//	}
//
// [Collect] turns a list into a slice. For each such method, one that ends with Page
// reads a single page, with the total if Subimage knows it.
//
// # New values
//
// Subimage adds to its API without notice. A constant type, such as [IssueState], can have
// a value that this package has no constant for. A type with several shapes, such as
// [OutpostTarget], then has its Unknown shape, which holds the JSON. Neither is an error,
// so have a default case for both.
//
// A number in a value of type any, such as a cell of a [GraphQueryResult], is a
// [encoding/json.Number].
//
// # Secrets
//
// A [Secret] prints as redacted, and only [Secret.Reveal] returns its value. Subimage
// returns a secret that it makes only once, so save it before you do anything else.
package subimage
