# Working on the SDK

Run `make check` before opening a pull request.

- One file per resource. Each has a struct for reading, one for creating and
  one for updating, and the same method names: Get, Create, Update, Delete, and
  WaitAvailable and WaitGone where the API works in the background.
- `call` repeats writes by itself. Add a create only if its route honours
  `Idempotency-Key`. Otherwise use `Do` with `SafeToRetry: false`.
- Teach `datadacktest` every new route in the same change, with the real API's
  refusals. It fails a test that sends a field the API does not know.
- No internal details in code, comments or pull requests.
