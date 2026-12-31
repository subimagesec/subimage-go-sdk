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

## Update the API

The services and types are generated. Don't edit a file whose name ends with `.gen.go`.

1. Copy the published specification to `api/openapi.json`:

   ```bash
   make update-spec
   ```

2. Generate the code:

   ```bash
   make generate
   ```

   The command stops if the specification has something new that needs a decision, such as the name of a method, and says what to add to `api/names.txt`.

3. Add what it asks for, and run it again. The names become the public API of the SDK, so changing one later breaks programs that use it.

A workflow runs `make check-spec` each week, and fails if the API has changed.

## Change a public name

To see what your change breaks for programs that use the latest release, run `make check-compatible`. If a break is worth it, keep the old name for one more minor version, marked as deprecated, and describe the break and its fix in the pull request.

The examples in `example_test.go` appear in the documentation of the package. Add one for a call that needs more than its signature to understand.

## Open a pull request

Before you open a pull request, run `make check`.
