# Contribute to the SDK

Open an issue before you start a large change.

## Keep private data out

Everything in this repository is public, including its history, pull requests, comments, and CI logs. Don't add any of the following:

- Names of customers, tenants, or people.
- Credentials, tokens, or real account IDs, host names, or resource names.
- Links to internal systems, or internal ticket numbers.
- Responses from a real tenant.

Use invented names, such as `example`, and the account ID `123456789012`.

## Change the code

The SDK depends on nothing outside Go's standard library. Keep it that way.

Test what a program that uses the SDK can see. `tenant_test.go` has a fake tenant that answers over HTTP, and a clock that skips waits.

Before you open a pull request, run `make check`.
