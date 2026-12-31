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
package subimage
