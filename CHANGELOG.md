# Changelog

## 0.1.0 - 2026-12-29

The first version.

- First version: sign-in with an access key or a signing key, safe retries,
  waiting, availability zones, VPCs, subnets, security groups and their rules.
- `datadacktest`, a DataDack API in memory for tests.
- SSH keys, static IPs, disks, VMs, machine types and images.
- Hourly billing for VMs, `VMs.SetBillingCycle` and `Client.BillingCycle`.
- `IsConflict`.
- `OpenProfile` uses a sign-in that the DataDack CLI keeps.
- A write that is not safe to repeat no longer carries an `Idempotency-Key`. Go's
  HTTP client repeats such a request by itself when the connection drops.
