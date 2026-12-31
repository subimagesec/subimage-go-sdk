package subimage_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"time"

	"github.com/subimagesec/subimage-go-sdk"
)

// In a program, ctx is the context that ends the call, such as the one of a request.
var ctx = context.Background()

func Example() {
	client, err := subimage.NewClientFromEnv()
	if err != nil {
		log.Fatal(err)
	}
	for issue, err := range client.Issues.List(ctx, &subimage.IssueListParams{State: subimage.IssueStateOpen}) {
		if err != nil {
			log.Fatal(err)
		}
		fmt.Println(issue.PriorityScore, issue.Title)
	}
}

func ExampleNewClient() {
	client, err := subimage.NewClient(
		subimage.WithEndpoint("https://example.subimage.io"),
		subimage.WithClientCredentials("YOUR_CLIENT_ID", "YOUR_CLIENT_SECRET"),
		subimage.WithUserAgent("example-tool/1.2"),
		subimage.WithHTTPClient(&http.Client{Timeout: 30 * time.Second}),
	)
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println(client.Endpoint())
	// Output: https://example.subimage.io
}

// ListPage reads one page, and says how many items the whole list has.
func ExampleIssuesService_ListPage() {
	client, err := subimage.NewClientFromEnv()
	if err != nil {
		log.Fatal(err)
	}
	page, err := client.Issues.ListPage(ctx, &subimage.IssueListParams{Limit: 10})
	if err != nil {
		log.Fatal(err)
	}
	fmt.Printf("%d of %d issues\n", len(page.Items), page.Total)
}

func ExampleCollect() {
	client, err := subimage.NewClientFromEnv()
	if err != nil {
		log.Fatal(err)
	}
	configurations, err := subimage.Collect(client.Configurations.List(ctx, nil))
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println(len(configurations), "configurations")
}

// Create sends an idempotency key, so when the SDK repeats the request, it never makes a
// second configuration.
func ExampleConfigurationsService_Create() {
	client, err := subimage.NewClientFromEnv()
	if err != nil {
		log.Fatal(err)
	}
	configuration, err := client.Configurations.Create(ctx, &subimage.ConfigurationCreateParams{
		TypeID:  "kubernetes.self_managed",
		Enabled: new(false),
		State:   map[string]any{"clusters": []any{map[string]any{"name": "example"}}},
	})
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println(configuration.ID)
}

// Update changes only the fields that you set. With ExpectedRevision, it changes nothing
// if somebody else changed the configuration first.
func ExampleConfigurationsService_Update() {
	client, err := subimage.NewClientFromEnv()
	if err != nil {
		log.Fatal(err)
	}
	configuration, err := client.Configurations.Get(ctx, "CONFIGURATION_ID")
	if err != nil {
		log.Fatal(err)
	}
	_, err = client.Configurations.Update(ctx, configuration.ID, &subimage.ConfigurationUpdateParams{
		Enabled:          new(true),
		OutpostID:        subimage.Null[string](), // Removes the outpost.
		ExpectedRevision: &configuration.Revision,
	})
	if errors.Is(err, subimage.ErrRevisionConflict) {
		log.Fatal("Somebody else changed the configuration. Read it again.")
	}
	if err != nil {
		log.Fatal(err)
	}
}

func ExampleOutpostsService_Get() {
	client, err := subimage.NewClientFromEnv()
	if err != nil {
		log.Fatal(err)
	}
	outpost, err := client.Outposts.Get(ctx, "OUTPOST_ID")
	if err != nil {
		log.Fatal(err)
	}
	switch target := outpost.Target.(type) {
	case *subimage.EKSClusterTarget:
		fmt.Println("EKS cluster", target.ARN)
	case *subimage.SelfManagedClusterTarget:
		fmt.Println("Cluster", target.Name)
	case nil:
		fmt.Println("No target")
	default:
		fmt.Println("Another kind of target")
	}
}

// Subimage shows a client secret only once, so save it before you do anything else.
func ExampleM2MApplicationsService_Create() {
	client, err := subimage.NewClientFromEnv()
	if err != nil {
		log.Fatal(err)
	}
	application, err := client.M2MApplications.Create(ctx, &subimage.M2MApplicationCreateParams{
		Name:        "nightly-report",
		Description: "Reads the open issues",
		Role:        "viewer",
	})
	if errors.Is(err, subimage.ErrSecretLost) {
		// The application exists, but the connection was lost before its secret arrived.
		application, err = client.M2MApplications.RotateSecret(ctx, application.ID)
	}
	if err != nil {
		log.Fatal(err)
	}
	save := func(id, secret string) { /* Write both to your secret store. */ }
	save(application.ClientID, application.ClientSecret.Reveal())
}

func ExampleSecret() {
	secret := subimage.NewSecret("a-password")
	fmt.Println(secret)
	fmt.Println(secret.Reveal())
	// Output:
	// [redacted]
	// a-password
}

func ExampleError() {
	client, err := subimage.NewClientFromEnv()
	if err != nil {
		log.Fatal(err)
	}
	err = client.Credentials.Delete(ctx, "CREDENTIAL_ID")
	refusal, refused := errors.AsType[*subimage.Error](err)
	switch {
	case err == nil || errors.Is(err, subimage.ErrNotFound):
		fmt.Println("The credential is gone.")
	case refused && refusal.Code == "credential_in_use":
		fmt.Println("A configuration still uses the credential.")
	case subimage.MayHaveApplied(err):
		fmt.Println("The connection was lost. Check whether the credential still exists.")
	default:
		log.Fatal(err)
	}
}

// The handler gets the context of the call, so it can tell which part of your program
// made it.
func ExampleWithDeprecationHandler() {
	client, err := subimage.NewClientFromEnv(
		subimage.WithDeprecationHandler(func(_ context.Context, notice subimage.Deprecation) {
			if notice.Sunset.IsZero() {
				log.Printf("%s is deprecated.", notice.Operation)
				return
			}
			log.Printf("%s stops working on %s.", notice.Operation, notice.Sunset.Format(time.DateOnly))
		}),
	)
	if err != nil {
		log.Fatal(err)
	}
	if _, err := client.Scopes.Get(ctx, "SCOPE_ID"); err != nil {
		log.Fatal(err)
	}
}

// A setting for one call wins over the setting of the client.
func ExampleWithMaxRetries() {
	client, err := subimage.NewClientFromEnv(subimage.WithMaxRetries(6))
	if err != nil {
		log.Fatal(err)
	}
	if _, err := client.Issues.Get(ctx, "ISSUE_ID", subimage.WithMaxRetries(0)); err != nil {
		log.Fatal(err)
	}
}

// Do calls any path of the API, also one that this version of the SDK has no method for.
// This path has one, [subimage.IssuesService.Count], so you can compare the two.
func ExampleClient_Do() {
	client, err := subimage.NewClientFromEnv()
	if err != nil {
		log.Fatal(err)
	}
	var counts json.RawMessage
	if err := client.Do(ctx, http.MethodGet, "/api/issues/count", nil, &counts); err != nil {
		log.Fatal(err)
	}
	fmt.Println(string(counts))
}
